package aws

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/scm2342/nixda/internal/config"
	"github.com/scm2342/nixda/internal/provider"
)

func (f *fakeEC2) DescribeSecurityGroupRules(_ context.Context, in *ec2.DescribeSecurityGroupRulesInput,
	_ ...func(*ec2.Options)) (*ec2.DescribeSecurityGroupRulesOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["DescribeSecurityGroupRules"]++
	if len(in.Filters) != 1 || aws.ToString(in.Filters[0].Name) != "group-id" || in.Filters[0].Values[0] != "sg-ssh" {
		return nil, fmt.Errorf("unexpected filters %+v", in.Filters)
	}
	return &ec2.DescribeSecurityGroupRulesOutput{SecurityGroupRules: append([]types.SecurityGroupRule(nil),
		f.sgRules...)}, nil
}

func (f *fakeEC2) AuthorizeSecurityGroupIngress(_ context.Context, in *ec2.AuthorizeSecurityGroupIngressInput,
	_ ...func(*ec2.Options)) (*ec2.AuthorizeSecurityGroupIngressOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["AuthorizeSecurityGroupIngress"]++
	if f.authorizeErr != nil {
		return nil, f.authorizeErr
	}
	perm := in.IpPermissions[0]
	f.nextRule++
	f.sgRules = append(f.sgRules, types.SecurityGroupRule{SecurityGroupRuleId: aws.String(fmt.Sprintf("sgr-%d", f.nextRule)),
		GroupId: in.GroupId, IsEgress: aws.Bool(false), IpProtocol: perm.IpProtocol, FromPort: perm.FromPort,
		ToPort: perm.ToPort, CidrIpv4: perm.IpRanges[0].CidrIp, Description: perm.IpRanges[0].Description})
	return &ec2.AuthorizeSecurityGroupIngressOutput{}, nil
}

func (f *fakeEC2) RevokeSecurityGroupIngress(_ context.Context, in *ec2.RevokeSecurityGroupIngressInput,
	_ ...func(*ec2.Options)) (*ec2.RevokeSecurityGroupIngressOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["RevokeSecurityGroupIngress"]++
	var keep []types.SecurityGroupRule
	for _, r := range f.sgRules {
		revoke := false
		for _, id := range in.SecurityGroupRuleIds {
			revoke = revoke || aws.ToString(r.SecurityGroupRuleId) == id
		}
		if !revoke {
			keep = append(keep, r)
		}
	}
	f.sgRules = keep
	return &ec2.RevokeSecurityGroupIngressOutput{}, nil
}

func sshRuleSetup(f *fakeEC2, addr *string) (*Provider, *clock) {
	p, c := setup(f)
	p.Config.Connect = "public"
	p.Config.SSHRule = &config.SSHRule{SecurityGroupID: "sg-ssh"}
	p.PublicAddress = func(context.Context) (string, error) {
		if *addr == "" {
			return "", errors.New("no network")
		}
		return *addr, nil
	}
	return p, c
}

func rule(id, cidr, desc string, port int32) types.SecurityGroupRule {
	return types.SecurityGroupRule{SecurityGroupRuleId: aws.String(id), GroupId: aws.String("sg-ssh"),
		IsEgress: aws.Bool(false), IpProtocol: aws.String("tcp"), FromPort: aws.Int32(port), ToPort: aws.Int32(port),
		CidrIpv4: aws.String(cidr), Description: aws.String(desc)}
}

func cidrs(f *fakeEC2) string {
	var s []string
	for _, r := range f.sgRules {
		s = append(s, aws.ToString(r.CidrIpv4)+" "+aws.ToString(r.Description))
	}
	return strings.Join(s, ", ")
}

func TestSSHRuleFollowsTheAddress(t *testing.T) {
	f := newFake()
	// A rule of the operator (another description) stays; the old rule of nixda goes.
	f.sgRules = []types.SecurityGroupRule{rule("sgr-op", "10.0.0.0/8", "operator", 22),
		rule("sgr-old", "198.51.100.1/32", "nixda test", 22)}
	addr := "203.0.113.7"
	p, c := sshRuleSetup(f, &addr)
	s := spec("w-1")
	if _, err := p.Launch(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if got := cidrs(f); got != "10.0.0.0/8 operator, 203.0.113.7/32 nixda test" {
		t.Fatalf("rules: %s", got)
	}

	// The same address: no change. Within 5 minutes, no new check.
	if err := p.ensureSSHRule(context.Background()); err != nil || f.calls["DescribeSecurityGroupRules"] != 1 {
		t.Fatalf("%v; describe calls %d", err, f.calls["DescribeSecurityGroupRules"])
	}
	c.t = c.t.Add(6 * time.Minute)
	if err := p.ensureSSHRule(context.Background()); err != nil || f.calls["AuthorizeSecurityGroupIngress"] != 1 {
		t.Fatalf("%v; authorize calls %d", err, f.calls["AuthorizeSecurityGroupIngress"])
	}

	// A new address.
	addr = "203.0.113.99"
	c.t = c.t.Add(6 * time.Minute)
	if err := p.ensureSSHRule(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := cidrs(f); got != "10.0.0.0/8 operator, 203.0.113.99/32 nixda test" {
		t.Fatalf("rules: %s", got)
	}
}

func TestSSHRuleErrors(t *testing.T) {
	f := newFake()
	addr := ""
	p, _ := sshRuleSetup(f, &addr)
	s := spec("w-1")
	if _, err := p.Launch(context.Background(), s); err == nil || !strings.Contains(err.Error(), "public address") {
		t.Fatalf("no address: error %v", err)
	}
	if len(f.fleets) != 0 {
		t.Fatal("a launch without the SSH rule")
	}
	addr = "not an address"
	if err := p.ensureSSHRule(context.Background()); err == nil {
		t.Fatal("a wrong address is accepted")
	}
	addr = "203.0.113.7"
	f.authorizeErr = apiErr("UnauthorizedOperation")
	err := p.ensureSSHRule(context.Background())
	if !errors.Is(err, provider.ErrPermanent) {
		t.Fatalf("no permission: error %v", err)
	}
	// Two launches at the same time: the second one finds the rule of the first one.
	f.authorizeErr = apiErr("InvalidPermission.Duplicate")
	if err := p.ensureSSHRule(context.Background()); err != nil {
		t.Fatalf("duplicate: error %v", err)
	}
}
