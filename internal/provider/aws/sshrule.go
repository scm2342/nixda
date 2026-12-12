package aws

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
)

// sshRuleCheck is the time between two checks of the public address (plans/10 §2.3).
const sshRuleCheck = 5 * time.Minute

// ensureSSHRule keeps one rule for SSH from the public address of the coordinator in the security group of sshRule
// (plans/10 §2.3): a coordinator outside AWS with a dynamic address. The rules of nixda have the description
// "nixda <coordinator>"; other rules stay.
func (p *Provider) ensureSSHRule(ctx context.Context) error {
	r := p.Config.SSHRule
	if r == nil {
		return nil
	}
	p.mu.Lock()
	fresh := p.sshAddr != "" && p.now().Sub(p.sshAt) < sshRuleCheck
	p.mu.Unlock()
	if fresh {
		return nil
	}
	addr, err := p.publicAddress(ctx)
	if err != nil {
		return fmt.Errorf("the public address of the coordinator: %w", err)
	}
	if ip := net.ParseIP(addr); ip == nil || ip.To4() == nil {
		return fmt.Errorf("the public address of the coordinator: %q is not an IPv4 address", addr)
	}
	cidr, desc := addr+"/32", "nixda "+p.Coordinator
	var rules []types.SecurityGroupRule
	in := &ec2.DescribeSecurityGroupRulesInput{
		Filters: []types.Filter{{Name: aws.String("group-id"), Values: []string{r.SecurityGroupID}}}}
	for {
		out, err := p.API.DescribeSecurityGroupRules(ctx, in)
		if err != nil {
			return classify("describe security group rules", err)
		}
		rules = append(rules, out.SecurityGroupRules...)
		if aws.ToString(out.NextToken) == "" {
			break
		}
		in.NextToken = out.NextToken
	}
	have := false
	var old []string
	for _, rule := range rules {
		if aws.ToBool(rule.IsEgress) || aws.ToString(rule.Description) != desc {
			continue
		}
		if aws.ToString(rule.CidrIpv4) == cidr && aws.ToInt32(rule.FromPort) == 22 && aws.ToInt32(rule.ToPort) == 22 {
			have = true
		} else {
			old = append(old, aws.ToString(rule.SecurityGroupRuleId))
		}
	}
	if !have {
		_, err := p.API.AuthorizeSecurityGroupIngress(ctx, &ec2.AuthorizeSecurityGroupIngressInput{
			GroupId: aws.String(r.SecurityGroupID),
			IpPermissions: []types.IpPermission{{IpProtocol: aws.String("tcp"), FromPort: aws.Int32(22),
				ToPort: aws.Int32(22), IpRanges: []types.IpRange{{CidrIp: aws.String(cidr), Description: aws.String(desc)}}}},
		})
		// Duplicate: another launch at the same time added the rule.
		if err != nil && errorCode(err) != "InvalidPermission.Duplicate" {
			return classify("authorize the SSH rule", err)
		}
		p.log().Info("the SSH rule of the workers follows the public address", "securityGroup", r.SecurityGroupID,
			"cidr", cidr)
	}
	if len(old) > 0 {
		if _, err := p.API.RevokeSecurityGroupIngress(ctx, &ec2.RevokeSecurityGroupIngressInput{
			GroupId: aws.String(r.SecurityGroupID), SecurityGroupRuleIds: old}); err != nil {
			// Not a failure of the launch: the next check tries again.
			p.log().Warn("revoke the old SSH rules", "rules", old, "error", err)
		}
	}
	p.mu.Lock()
	p.sshAddr, p.sshAt = addr, p.now()
	p.mu.Unlock()
	return nil
}

func (p *Provider) publicAddress(ctx context.Context) (string, error) {
	if p.PublicAddress != nil {
		return p.PublicAddress(ctx)
	}
	url := p.Config.SSHRule.AddressURL
	if url == "" {
		url = "https://checkip.amazonaws.com"
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", errors.New(url + ": " + resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 100))
	return strings.TrimSpace(string(b)), err
}
