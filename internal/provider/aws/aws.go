// Package aws is the provider of EC2 instances (plans/03, plans/09 §2.1).
//
// The launch: one launch template for each pool (nixda-<coordinator>-<pool>). For each worker, the provider makes a
// new version of the template with the full launch data, the boot data of the worker (user data) and its tags.
// CreateFleet (type instant, one instance, price-capacity-optimized, each instance type × each subnet) launches the
// instance. Then the provider deletes the version: the user data has the private host key of the worker.
package aws

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/smithy-go"

	"github.com/scm2342/nixda/internal/config"
	"github.com/scm2342/nixda/internal/provider"
)

// The tags of 03 §6.
const (
	TagCoordinator = "nixda:coordinator"
	TagPool        = "nixda:pool"
	TagWorker      = "nixda:worker"
	TagImage       = "nixda:image"
	// TagHostKey is the public host key of the worker. A daemon that starts again reads it, so that it can use the
	// workers that run (no trust on first use). Only the private key is secret.
	TagHostKey = "nixda:host-key"
)

// EC2 is the part of the EC2 API that the provider uses (*ec2.Client).
type EC2 interface {
	DescribeImages(context.Context, *ec2.DescribeImagesInput, ...func(*ec2.Options)) (*ec2.DescribeImagesOutput, error)
	DescribeLaunchTemplates(context.Context, *ec2.DescribeLaunchTemplatesInput,
		...func(*ec2.Options)) (*ec2.DescribeLaunchTemplatesOutput, error)
	CreateLaunchTemplate(context.Context, *ec2.CreateLaunchTemplateInput,
		...func(*ec2.Options)) (*ec2.CreateLaunchTemplateOutput, error)
	CreateLaunchTemplateVersion(context.Context, *ec2.CreateLaunchTemplateVersionInput,
		...func(*ec2.Options)) (*ec2.CreateLaunchTemplateVersionOutput, error)
	DeleteLaunchTemplateVersions(context.Context, *ec2.DeleteLaunchTemplateVersionsInput,
		...func(*ec2.Options)) (*ec2.DeleteLaunchTemplateVersionsOutput, error)
	CreateFleet(context.Context, *ec2.CreateFleetInput, ...func(*ec2.Options)) (*ec2.CreateFleetOutput, error)
	DescribeInstances(context.Context, *ec2.DescribeInstancesInput,
		...func(*ec2.Options)) (*ec2.DescribeInstancesOutput, error)
	TerminateInstances(context.Context, *ec2.TerminateInstancesInput,
		...func(*ec2.Options)) (*ec2.TerminateInstancesOutput, error)
	DescribeSpotPriceHistory(context.Context, *ec2.DescribeSpotPriceHistoryInput,
		...func(*ec2.Options)) (*ec2.DescribeSpotPriceHistoryOutput, error)
	DescribeSecurityGroupRules(context.Context, *ec2.DescribeSecurityGroupRulesInput,
		...func(*ec2.Options)) (*ec2.DescribeSecurityGroupRulesOutput, error)
	AuthorizeSecurityGroupIngress(context.Context, *ec2.AuthorizeSecurityGroupIngressInput,
		...func(*ec2.Options)) (*ec2.AuthorizeSecurityGroupIngressOutput, error)
	RevokeSecurityGroupIngress(context.Context, *ec2.RevokeSecurityGroupIngressInput,
		...func(*ec2.Options)) (*ec2.RevokeSecurityGroupIngressOutput, error)
}

// Provider is the provider aws.
type Provider struct {
	API         EC2
	Config      config.AWS
	Coordinator string
	Log         *slog.Logger
	Now         func() time.Time
	// Sleep waits between the reads of a new instance (tests: no wait).
	Sleep func(context.Context, time.Duration) error
	// AddressTimeout: the maximum time until a new instance has its address (default 60 s).
	AddressTimeout time.Duration
	// PublicAddress returns the public IPv4 address of the coordinator (sshRule; tests: a fake).
	PublicAddress func(context.Context) (string, error)

	mu        sync.Mutex
	templates map[string]string // pool → launch template ID
	images    map[string]cachedImage
	sshAddr   string // the address of the SSH rule, and the time of the check
	sshAt     time.Time
}

type cachedImage struct {
	img types.Image
	at  time.Time
}

// imageCache is the time that the provider keeps the result of a search by imageTag.
const imageCache = 5 * time.Minute

// New returns the provider with the EC2 client.
func New(api EC2, c config.AWS, coordinator string, log *slog.Logger) *Provider {
	return &Provider{API: api, Config: c, Coordinator: coordinator, Log: log}
}

func (p *Provider) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *Provider) sleep(ctx context.Context, d time.Duration) error {
	if p.Sleep != nil {
		return p.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (p *Provider) log() *slog.Logger {
	if p.Log != nil {
		return p.Log
	}
	return slog.Default()
}

// TemplateName is the name of the launch template of a pool.
func (p *Provider) TemplateName(pool string) string { return "nixda-" + p.Coordinator + "-" + pool }

// The capacity errors of EC2 (03 §4): the daemon tries again with a back-off.
var capacityCodes = []string{
	"InsufficientInstanceCapacity", "InsufficientCapacity", "InsufficientHostCapacity", "MaxSpotInstanceCountExceeded",
	"VcpuLimitExceeded", "InstanceLimitExceeded", "SpotMaxPriceTooLow", "InsufficientFreeAddressesInSubnet",
	"UnfulfillableCapacity",
}

// permanent tells if an error code of EC2 does not go away by itself: permissions and parameters (09 §2.1).
func permanent(code string) bool {
	for _, pre := range []string{"Invalid", "Unauthorized", "AuthFailure", "MissingParameter", "OptInRequired",
		"UnsupportedOperation", "Unsupported", "Blocked", "PendingVerification"} {
		if strings.HasPrefix(code, pre) {
			return true
		}
	}
	return false
}

// classify wraps an error of the API: provider.ErrNoCapacity, provider.ErrPermanent, or the error (transient:
// throttling, network, a server error).
func classify(op string, err error) error {
	var ae smithy.APIError
	if errors.As(err, &ae) {
		switch code := ae.ErrorCode(); {
		case slices.Contains(capacityCodes, code):
			return fmt.Errorf("%s: %w: %s", op, provider.ErrNoCapacity, ae.ErrorMessage())
		case permanent(code):
			return fmt.Errorf("%s: %w: %s: %s", op, provider.ErrPermanent, code, ae.ErrorMessage())
		}
	}
	return fmt.Errorf("%s: %w", op, err)
}

func errorCode(err error) string {
	var ae smithy.APIError
	if errors.As(err, &ae) {
		return ae.ErrorCode()
	}
	return ""
}

// image returns the AMI of the pool: by imageId, or the newest AMI of the coordinator with the tag nixda:image.
func (p *Provider) image(ctx context.Context, pool *config.Pool) (types.Image, error) {
	key := "id:" + pool.ImageID
	if pool.ImageID == "" {
		key = "tag:" + pool.ImageTag
	}
	p.mu.Lock()
	c, ok := p.images[key]
	p.mu.Unlock()
	if ok && p.now().Sub(c.at) < imageCache {
		return c.img, nil
	}
	in := &ec2.DescribeImagesInput{}
	if pool.ImageID != "" {
		in.ImageIds = []string{pool.ImageID}
	} else {
		in.Owners = []string{"self"}
		in.Filters = []types.Filter{
			{Name: aws.String("tag:" + TagCoordinator), Values: []string{p.Coordinator}},
			{Name: aws.String("tag:" + TagImage), Values: []string{pool.ImageTag}},
			{Name: aws.String("state"), Values: []string{"available"}},
		}
	}
	out, err := p.API.DescribeImages(ctx, in)
	if err != nil {
		return types.Image{}, classify("describe images", err)
	}
	var best *types.Image
	for i := range out.Images {
		im := &out.Images[i]
		if best == nil || aws.ToString(im.CreationDate) > aws.ToString(best.CreationDate) {
			best = im
		}
	}
	if best == nil {
		return types.Image{}, fmt.Errorf("pool %s: %w: no image (%s)", pool.Name, provider.ErrPermanent, key)
	}
	p.mu.Lock()
	if p.images == nil {
		p.images = map[string]cachedImage{}
	}
	p.images[key] = cachedImage{img: *best, at: p.now()}
	p.mu.Unlock()
	return *best, nil
}

func tags(kv ...string) []types.Tag {
	var t []types.Tag
	for i := 0; i+1 < len(kv); i += 2 {
		t = append(t, types.Tag{Key: aws.String(kv[i]), Value: aws.String(kv[i+1])})
	}
	return t
}

// launchData is the launch data of 03 §2. Without a spec, it is the first version of the template (no worker).
func (p *Provider) launchData(pool *config.Pool, img types.Image, spec *provider.LaunchSpec) (
	*types.RequestLaunchTemplateData, error) {
	d := &types.RequestLaunchTemplateData{
		ImageId:                           img.ImageId,
		InstanceInitiatedShutdownBehavior: types.ShutdownBehaviorTerminate,
		SecurityGroupIds:                  p.Config.SecurityGroupIDs,
		MetadataOptions: &types.LaunchTemplateInstanceMetadataOptionsRequest{
			HttpEndpoint:            types.LaunchTemplateInstanceMetadataEndpointStateEnabled,
			HttpTokens:              types.LaunchTemplateHttpTokensStateRequired,
			HttpPutResponseHopLimit: aws.Int32(1),
		},
		BlockDeviceMappings: []types.LaunchTemplateBlockDeviceMappingRequest{{
			DeviceName: img.RootDeviceName,
			Ebs: &types.LaunchTemplateEbsBlockDeviceRequest{
				VolumeType:          types.VolumeTypeGp3,
				VolumeSize:          aws.Int32(int32(pool.VolumeSize)),
				DeleteOnTermination: aws.Bool(true),
			},
		}},
	}
	if slices.Contains(pool.Features, "kvm") {
		d.CpuOptions = &types.LaunchTemplateCpuOptionsRequest{
			NestedVirtualization: types.NestedVirtualizationSpecificationEnabled}
	}
	t := []string{TagCoordinator, p.Coordinator, TagPool, pool.Name}
	if spec != nil {
		if spec.Boot == nil {
			return nil, fmt.Errorf("pool %s: %w: no boot data (sshPublicKey)", pool.Name, provider.ErrPermanent)
		}
		ud, err := spec.Boot.Encode()
		if err != nil {
			return nil, fmt.Errorf("boot data: %w", err)
		}
		d.UserData = aws.String(base64.StdEncoding.EncodeToString(ud))
		t = append(t, TagWorker, spec.WorkerID, TagHostKey, spec.HostKey,
			"Name", "nixda-"+pool.Name+"-"+spec.WorkerID)
	}
	d.TagSpecifications = []types.LaunchTemplateTagSpecificationRequest{
		{ResourceType: types.ResourceTypeInstance, Tags: tags(t...)},
		{ResourceType: types.ResourceTypeVolume, Tags: tags(t...)},
	}
	return d, nil
}

// template returns the ID of the launch template of the pool; it makes the template when it does not exist.
func (p *Provider) template(ctx context.Context, pool *config.Pool, img types.Image) (string, error) {
	p.mu.Lock()
	id, ok := p.templates[pool.Name]
	p.mu.Unlock()
	if ok {
		return id, nil
	}
	name := p.TemplateName(pool.Name)
	out, err := p.API.DescribeLaunchTemplates(ctx, &ec2.DescribeLaunchTemplatesInput{LaunchTemplateNames: []string{name}})
	switch {
	case err == nil && len(out.LaunchTemplates) > 0:
		id = aws.ToString(out.LaunchTemplates[0].LaunchTemplateId)
	case err == nil || errorCode(err) == "InvalidLaunchTemplateName.NotFoundException":
		data, err := p.launchData(pool, img, nil)
		if err != nil {
			return "", err
		}
		c, err := p.API.CreateLaunchTemplate(ctx, &ec2.CreateLaunchTemplateInput{
			LaunchTemplateName: aws.String(name),
			LaunchTemplateData: data,
			VersionDescription: aws.String("the base; each worker gets its own version"),
			TagSpecifications: []types.TagSpecification{{ResourceType: types.ResourceTypeLaunchTemplate,
				Tags: tags(TagCoordinator, p.Coordinator, TagPool, pool.Name)}},
		})
		if err != nil {
			return "", classify("create launch template "+name, err)
		}
		id = aws.ToString(c.LaunchTemplate.LaunchTemplateId)
		p.log().Info("launch template created", "pool", pool.Name, "template", id)
	default:
		return "", classify("describe launch template "+name, err)
	}
	p.mu.Lock()
	if p.templates == nil {
		p.templates = map[string]string{}
	}
	p.templates[pool.Name] = id
	p.mu.Unlock()
	return id, nil
}

// Launch implements provider.Provider.
func (p *Provider) Launch(ctx context.Context, spec provider.LaunchSpec) (provider.Instance, error) {
	pool := &spec.Pool
	if err := p.ensureSSHRule(ctx); err != nil {
		return provider.Instance{}, err
	}
	img, err := p.image(ctx, pool)
	if err != nil {
		return provider.Instance{}, err
	}
	tid, err := p.template(ctx, pool, img)
	if err != nil {
		return provider.Instance{}, err
	}
	data, err := p.launchData(pool, img, &spec)
	if err != nil {
		return provider.Instance{}, err
	}
	v, err := p.API.CreateLaunchTemplateVersion(ctx, &ec2.CreateLaunchTemplateVersionInput{
		LaunchTemplateId:   aws.String(tid),
		LaunchTemplateData: data,
		VersionDescription: aws.String("worker " + spec.WorkerID),
	})
	if err != nil {
		if errorCode(err) == "InvalidLaunchTemplateId.NotFound" { // deleted by someone: make it again
			p.mu.Lock()
			delete(p.templates, pool.Name)
			p.mu.Unlock()
			return provider.Instance{}, fmt.Errorf("create launch template version: %w", err)
		}
		return provider.Instance{}, classify("create launch template version", err)
	}
	version := strconv.FormatInt(aws.ToInt64(v.LaunchTemplateVersion.VersionNumber), 10)
	defer p.deleteVersion(tid, version)

	var overrides []types.FleetLaunchTemplateOverridesRequest
	for _, t := range pool.InstanceTypes {
		for _, s := range p.Config.SubnetIDs {
			overrides = append(overrides, types.FleetLaunchTemplateOverridesRequest{
				InstanceType: types.InstanceType(t), SubnetId: aws.String(s)})
		}
	}
	capType := types.DefaultTargetCapacityTypeSpot
	if pool.Market == "on-demand" {
		capType = types.DefaultTargetCapacityTypeOnDemand
	}
	out, err := p.API.CreateFleet(ctx, &ec2.CreateFleetInput{
		Type:        types.FleetTypeInstant,
		ClientToken: aws.String(spec.WorkerID),
		TargetCapacitySpecification: &types.TargetCapacitySpecificationRequest{
			TotalTargetCapacity: aws.Int32(1), DefaultTargetCapacityType: capType},
		SpotOptions: &types.SpotOptionsRequest{
			AllocationStrategy:           types.SpotAllocationStrategyPriceCapacityOptimized,
			InstanceInterruptionBehavior: types.SpotInstanceInterruptionBehaviorTerminate},
		OnDemandOptions: &types.OnDemandOptionsRequest{AllocationStrategy: types.FleetOnDemandAllocationStrategyLowestPrice},
		LaunchTemplateConfigs: []types.FleetLaunchTemplateConfigRequest{{
			LaunchTemplateSpecification: &types.FleetLaunchTemplateSpecificationRequest{
				LaunchTemplateId: aws.String(tid), Version: aws.String(version)},
			Overrides: overrides,
		}},
		TagSpecifications: []types.TagSpecification{{ResourceType: types.ResourceTypeFleet,
			Tags: tags(TagCoordinator, p.Coordinator, TagPool, pool.Name, TagWorker, spec.WorkerID)}},
	})
	if err != nil {
		return provider.Instance{}, classify("create fleet", err)
	}
	var id string
	inst := provider.Instance{Pool: pool.Name, HostKey: spec.HostKey, Created: p.now()}
	for _, fi := range out.Instances {
		if len(fi.InstanceIds) > 0 {
			id = fi.InstanceIds[0]
			inst.Type = string(fi.InstanceType)
			inst.Zone = aws.ToString(fi.AvailabilityZone)
			inst.Market = market(fi.Lifecycle == types.InstanceLifecycleSpot)
			break
		}
	}
	if id == "" {
		return provider.Instance{}, fleetError(out.Errors)
	}
	inst.ID = id
	return p.waitAddress(ctx, inst)
}

func market(spot bool) string {
	if spot {
		return "spot"
	}
	return "on-demand"
}

// fleetError is the error of a fleet without an instance. A capacity error of one override is enough for "no
// capacity": the other overrides can have other errors (for example a type that a zone does not have).
func fleetError(errs []types.CreateFleetError) error {
	if len(errs) == 0 {
		return fmt.Errorf("create fleet: %w: no instance and no error", provider.ErrNoCapacity)
	}
	var msgs []string
	kind := error(nil)
	for _, e := range errs {
		code := aws.ToString(e.ErrorCode)
		msgs = append(msgs, code+": "+aws.ToString(e.ErrorMessage))
		switch {
		case slices.Contains(capacityCodes, code):
			kind = provider.ErrNoCapacity
		case permanent(code) && kind == nil:
			kind = provider.ErrPermanent
		}
	}
	slices.Sort(msgs)
	msgs = slices.Compact(msgs)
	if kind == nil {
		return fmt.Errorf("create fleet: %s", strings.Join(msgs, "; "))
	}
	return fmt.Errorf("create fleet: %w: %s", kind, strings.Join(msgs, "; "))
}

// deleteVersion deletes the version of one worker, also when the context of the launch has ended.
func (p *Provider) deleteVersion(tid, version string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := p.API.DeleteLaunchTemplateVersions(ctx, &ec2.DeleteLaunchTemplateVersionsInput{
		LaunchTemplateId: aws.String(tid), Versions: []string{version}})
	if err == nil && out != nil && len(out.UnsuccessfullyDeletedLaunchTemplateVersions) > 0 {
		e := out.UnsuccessfullyDeletedLaunchTemplateVersions[0].ResponseError
		if e != nil {
			err = fmt.Errorf("%s: %s", e.Code, aws.ToString(e.Message))
		}
	}
	if err != nil {
		p.log().Error("delete the launch template version (it has a private host key)", "template", tid,
			"version", version, "err", err)
	}
}

// waitAddress reads the instance until it has its address. Without an address after AddressTimeout, the provider
// terminates the instance.
func (p *Provider) waitAddress(ctx context.Context, inst provider.Instance) (provider.Instance, error) {
	timeout := p.AddressTimeout
	if timeout == 0 {
		timeout = 60 * time.Second
	}
	deadline := p.now().Add(timeout)
	for {
		out, err := p.API.DescribeInstances(ctx, &ec2.DescribeInstancesInput{InstanceIds: []string{inst.ID}})
		if err != nil && errorCode(err) != "InvalidInstanceID.NotFound" { // NotFound: eventual consistency
			p.log().Warn("describe the new instance", "instance", inst.ID, "err", err)
		}
		if err == nil {
			for _, r := range out.Reservations {
				for _, i := range r.Instances {
					if a := p.address(i); a != "" {
						inst.Address = a
						if inst.Type == "" {
							inst.Type = string(i.InstanceType)
						}
						if i.Placement != nil && inst.Zone == "" {
							inst.Zone = aws.ToString(i.Placement.AvailabilityZone)
						}
						if i.LaunchTime != nil {
							inst.Created = *i.LaunchTime
						}
						return inst, nil
					}
				}
			}
		}
		if !p.now().Before(deadline) || ctx.Err() != nil {
			terr := p.Terminate(context.WithoutCancel(ctx), inst.ID)
			return provider.Instance{}, errors.Join(fmt.Errorf("instance %s has no %s address after %s",
				inst.ID, p.Config.Connect, timeout), terr)
		}
		if err := p.sleep(ctx, 2*time.Second); err != nil {
			continue // the next round terminates the instance
		}
	}
}

func (p *Provider) address(i types.Instance) string {
	if p.Config.Connect == "public" {
		return aws.ToString(i.PublicIpAddress)
	}
	return aws.ToString(i.PrivateIpAddress)
}

// Terminate implements provider.Provider. An instance that does not exist is not an error.
func (p *Provider) Terminate(ctx context.Context, id string) error {
	_, err := p.API.TerminateInstances(ctx, &ec2.TerminateInstancesInput{InstanceIds: []string{id}})
	if err != nil && errorCode(err) != "InvalidInstanceID.NotFound" {
		return classify("terminate "+id, err)
	}
	return nil
}

// SpotPrices implements provider.Pricer: the current spot price of each type (Linux), the highest of the zones of
// the region (an estimate on the safe side).
func (p *Provider) SpotPrices(ctx context.Context, its []string) (map[string]float64, error) {
	in := &ec2.DescribeSpotPriceHistoryInput{StartTime: aws.Time(p.now()), ProductDescriptions: []string{"Linux/UNIX"}}
	for _, t := range its {
		in.InstanceTypes = append(in.InstanceTypes, types.InstanceType(t))
	}
	prices := map[string]float64{}
	for {
		out, err := p.API.DescribeSpotPriceHistory(ctx, in)
		if err != nil {
			return nil, classify("describe spot prices", err)
		}
		for _, sp := range out.SpotPriceHistory {
			v, err := strconv.ParseFloat(aws.ToString(sp.SpotPrice), 64)
			if err != nil {
				continue
			}
			t := string(sp.InstanceType)
			prices[t] = max(prices[t], v)
		}
		if aws.ToString(out.NextToken) == "" {
			return prices, nil
		}
		in.NextToken = out.NextToken
	}
}

// List implements provider.Provider: the instances with the tag of the coordinator that are not terminated.
func (p *Provider) List(ctx context.Context) ([]provider.Instance, error) {
	in := &ec2.DescribeInstancesInput{Filters: []types.Filter{
		{Name: aws.String("tag:" + TagCoordinator), Values: []string{p.Coordinator}},
		{Name: aws.String("instance-state-name"), Values: []string{"pending", "running", "stopping", "stopped"}},
	}}
	var l []provider.Instance
	for {
		out, err := p.API.DescribeInstances(ctx, in)
		if err != nil {
			return nil, classify("describe instances", err)
		}
		for _, r := range out.Reservations {
			for _, i := range r.Instances {
				inst := provider.Instance{ID: aws.ToString(i.InstanceId), Address: p.address(i),
					Type: string(i.InstanceType), Market: market(i.InstanceLifecycle == types.InstanceLifecycleTypeSpot)}
				if i.Placement != nil {
					inst.Zone = aws.ToString(i.Placement.AvailabilityZone)
				}
				if i.LaunchTime != nil {
					inst.Created = *i.LaunchTime
				}
				for _, t := range i.Tags {
					switch aws.ToString(t.Key) {
					case TagPool:
						inst.Pool = aws.ToString(t.Value)
					case TagHostKey:
						inst.HostKey = aws.ToString(t.Value)
					}
				}
				l = append(l, inst)
			}
		}
		if aws.ToString(out.NextToken) == "" {
			return l, nil
		}
		in.NextToken = out.NextToken
	}
}
