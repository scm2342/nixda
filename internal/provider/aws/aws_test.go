package aws

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/smithy-go"

	"github.com/scm2342/nixda/internal/bootdata"
	"github.com/scm2342/nixda/internal/config"
	"github.com/scm2342/nixda/internal/provider"
	"github.com/scm2342/nixda/internal/sshkey"
)

var t0 = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

// fakeEC2 keeps the state of the calls in memory.
type fakeEC2 struct {
	mu        sync.Mutex
	images    []types.Image
	templates map[string]string // name → ID
	versions  map[string]*types.RequestLaunchTemplateData
	nextVer   int64
	deleted   []string
	fleets    []*ec2.CreateFleetInput
	instances map[string]types.Instance
	// fleetResult: the result of the next CreateFleet (nil: one instance).
	fleetErr    error
	fleetErrors []types.CreateFleetError
	noAddress   int // the number of DescribeInstances calls without an address
	terminated  []string
	calls       map[string]int
	// The rules of the security group sg-ssh (sshRule, plans/10 §2.3).
	sgRules      []types.SecurityGroupRule
	nextRule     int
	authorizeErr error
}

func newFake() *fakeEC2 {
	return &fakeEC2{templates: map[string]string{}, versions: map[string]*types.RequestLaunchTemplateData{},
		instances: map[string]types.Instance{}, calls: map[string]int{}, nextVer: 1,
		images: []types.Image{
			{ImageId: aws.String("ami-old"), CreationDate: aws.String("2026-12-01T00:00:00.000Z"),
				RootDeviceName: aws.String("/dev/xvda")},
			{ImageId: aws.String("ami-new"), CreationDate: aws.String("2026-12-10T00:00:00.000Z"),
				RootDeviceName: aws.String("/dev/xvda")},
		}}
}

func apiErr(code string) error {
	return &smithy.GenericAPIError{Code: code, Message: code + " message"}
}

func (f *fakeEC2) DescribeImages(_ context.Context, in *ec2.DescribeImagesInput, _ ...func(*ec2.Options)) (
	*ec2.DescribeImagesOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["DescribeImages"]++
	if len(in.ImageIds) > 0 {
		for _, im := range f.images {
			if aws.ToString(im.ImageId) == in.ImageIds[0] {
				return &ec2.DescribeImagesOutput{Images: []types.Image{im}}, nil
			}
		}
		return nil, apiErr("InvalidAMIID.NotFound")
	}
	for _, fl := range in.Filters {
		if aws.ToString(fl.Name) == "tag:"+TagImage && fl.Values[0] != "worker" {
			return &ec2.DescribeImagesOutput{}, nil
		}
	}
	return &ec2.DescribeImagesOutput{Images: f.images}, nil
}

func (f *fakeEC2) DescribeLaunchTemplates(_ context.Context, in *ec2.DescribeLaunchTemplatesInput,
	_ ...func(*ec2.Options)) (*ec2.DescribeLaunchTemplatesOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["DescribeLaunchTemplates"]++
	if id, ok := f.templates[in.LaunchTemplateNames[0]]; ok {
		return &ec2.DescribeLaunchTemplatesOutput{LaunchTemplates: []types.LaunchTemplate{
			{LaunchTemplateId: aws.String(id)}}}, nil
	}
	return nil, apiErr("InvalidLaunchTemplateName.NotFoundException")
}

func (f *fakeEC2) CreateLaunchTemplate(_ context.Context, in *ec2.CreateLaunchTemplateInput,
	_ ...func(*ec2.Options)) (*ec2.CreateLaunchTemplateOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["CreateLaunchTemplate"]++
	id := fmt.Sprintf("lt-%d", len(f.templates)+1)
	f.templates[aws.ToString(in.LaunchTemplateName)] = id
	return &ec2.CreateLaunchTemplateOutput{LaunchTemplate: &types.LaunchTemplate{LaunchTemplateId: aws.String(id)}}, nil
}

func (f *fakeEC2) CreateLaunchTemplateVersion(_ context.Context, in *ec2.CreateLaunchTemplateVersionInput,
	_ ...func(*ec2.Options)) (*ec2.CreateLaunchTemplateVersionOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextVer++
	f.versions[fmt.Sprint(f.nextVer)] = in.LaunchTemplateData
	return &ec2.CreateLaunchTemplateVersionOutput{LaunchTemplateVersion: &types.LaunchTemplateVersion{
		VersionNumber: aws.Int64(f.nextVer)}}, nil
}

func (f *fakeEC2) DeleteLaunchTemplateVersions(_ context.Context, in *ec2.DeleteLaunchTemplateVersionsInput,
	_ ...func(*ec2.Options)) (*ec2.DeleteLaunchTemplateVersionsOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, in.Versions...)
	return &ec2.DeleteLaunchTemplateVersionsOutput{}, nil
}

func (f *fakeEC2) CreateFleet(_ context.Context, in *ec2.CreateFleetInput, _ ...func(*ec2.Options)) (
	*ec2.CreateFleetOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fleets = append(f.fleets, in)
	if f.fleetErr != nil {
		return nil, f.fleetErr
	}
	if f.fleetErrors != nil {
		return &ec2.CreateFleetOutput{Errors: f.fleetErrors}, nil
	}
	id := fmt.Sprintf("i-%d", len(f.fleets))
	o := in.LaunchTemplateConfigs[0].Overrides[0]
	data := f.versions[aws.ToString(in.LaunchTemplateConfigs[0].LaunchTemplateSpecification.Version)]
	f.instances[id] = types.Instance{InstanceId: aws.String(id), InstanceType: o.InstanceType,
		PrivateIpAddress: aws.String("10.0.0.5"), PublicIpAddress: aws.String("3.3.3.3"),
		Placement: &types.Placement{AvailabilityZone: aws.String("eu-central-1a")}, LaunchTime: aws.Time(t0),
		InstanceLifecycle: types.InstanceLifecycleTypeSpot, Tags: data.TagSpecifications[0].Tags}
	return &ec2.CreateFleetOutput{Instances: []types.CreateFleetInstance{{InstanceIds: []string{id},
		InstanceType: o.InstanceType, AvailabilityZone: aws.String("eu-central-1a"),
		Lifecycle: types.InstanceLifecycleSpot}}}, nil
}

func (f *fakeEC2) DescribeInstances(_ context.Context, in *ec2.DescribeInstancesInput, _ ...func(*ec2.Options)) (
	*ec2.DescribeInstancesOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []types.Instance
	if len(in.InstanceIds) > 0 {
		i, ok := f.instances[in.InstanceIds[0]]
		if !ok {
			return nil, apiErr("InvalidInstanceID.NotFound")
		}
		if f.noAddress > 0 {
			f.noAddress--
			i.PrivateIpAddress, i.PublicIpAddress = nil, nil
		}
		out = append(out, i)
	} else {
		for _, i := range f.instances {
			out = append(out, i)
		}
	}
	return &ec2.DescribeInstancesOutput{Reservations: []types.Reservation{{Instances: out}}}, nil
}

func (f *fakeEC2) TerminateInstances(_ context.Context, in *ec2.TerminateInstancesInput, _ ...func(*ec2.Options)) (
	*ec2.TerminateInstancesOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.instances[in.InstanceIds[0]]; !ok {
		return nil, apiErr("InvalidInstanceID.NotFound")
	}
	delete(f.instances, in.InstanceIds[0])
	f.terminated = append(f.terminated, in.InstanceIds...)
	return &ec2.TerminateInstancesOutput{}, nil
}

func (f *fakeEC2) DescribeSpotPriceHistory(_ context.Context, in *ec2.DescribeSpotPriceHistoryInput,
	_ ...func(*ec2.Options)) (*ec2.DescribeSpotPriceHistoryOutput, error) {
	var h []types.SpotPrice
	for _, t := range in.InstanceTypes {
		for i, z := range []string{"a", "b"} {
			h = append(h, types.SpotPrice{InstanceType: t, AvailabilityZone: aws.String("eu-central-1" + z),
				SpotPrice: aws.String(fmt.Sprintf("0.%d00000", i+1))})
		}
	}
	return &ec2.DescribeSpotPriceHistoryOutput{SpotPriceHistory: h}, nil
}

func TestSpotPrices(t *testing.T) {
	p, _ := setup(newFake())
	prices, err := p.SpotPrices(context.Background(), []string{"m8i.2xlarge"})
	if err != nil || prices["m8i.2xlarge"] != 0.2 {
		t.Fatalf("%v %v: the highest price of the zones", prices, err)
	}
}

type clock struct{ t time.Time }

func setup(f *fakeEC2) (*Provider, *clock) {
	c := &clock{t: t0}
	p := New(f, config.AWS{Region: "eu-central-1", SubnetIDs: []string{"subnet-a", "subnet-b"},
		SecurityGroupIDs: []string{"sg-1"}, Connect: "private"}, "test", slog.New(slog.DiscardHandler))
	p.Now = func() time.Time { return c.t }
	p.Sleep = func(context.Context, time.Duration) error { c.t = c.t.Add(2 * time.Second); return nil }
	return p, c
}

func pool() config.Pool {
	return config.Pool{Name: "kvm", Provider: "aws", System: "x86_64-linux", Features: []string{"kvm"},
		InstanceTypes: []string{"m8i.2xlarge", "c8i.2xlarge"}, Market: "spot", ImageTag: "worker", VolumeSize: 200}
}

var hostKey = func() sshkey.Pair {
	k, err := sshkey.Ed25519("test")
	if err != nil {
		panic(err)
	}
	return k
}()

func spec(id string) provider.LaunchSpec {
	return provider.LaunchSpec{Pool: pool(), WorkerID: id, HostKey: "ssh-ed25519 AAAAhost",
		Boot: &bootdata.Data{Version: bootdata.Version, WorkerID: id, HostKey: string(hostKey.Private),
			AuthorizedKey: hostKey.Public, MaxJobs: 1, HeartbeatMaxAge: config.Duration(15 * time.Minute),
			HardDeadline: t0.Add(13 * time.Hour)}}
}

func TestLaunch(t *testing.T) {
	f := newFake()
	p, _ := setup(f)
	inst, err := p.Launch(context.Background(), spec("w-1"))
	if err != nil {
		t.Fatal(err)
	}
	if inst.ID != "i-1" || inst.Address != "10.0.0.5" || inst.HostKey != "ssh-ed25519 AAAAhost" ||
		inst.Type != "m8i.2xlarge" || inst.Zone != "eu-central-1a" || inst.Market != "spot" || inst.Pool != "kvm" {
		t.Fatalf("instance %+v", inst)
	}
	if f.templates["nixda-test-kvm"] != "lt-1" {
		t.Fatalf("templates %v", f.templates)
	}
	in := f.fleets[0]
	if in.Type != types.FleetTypeInstant || aws.ToString(in.ClientToken) != "w-1" ||
		in.TargetCapacitySpecification.DefaultTargetCapacityType != types.DefaultTargetCapacityTypeSpot ||
		in.SpotOptions.AllocationStrategy != types.SpotAllocationStrategyPriceCapacityOptimized {
		t.Fatalf("fleet %+v", in)
	}
	if o := in.LaunchTemplateConfigs[0].Overrides; len(o) != 4 {
		t.Fatalf("overrides: each type × each subnet: %+v", o)
	}
	v := aws.ToString(in.LaunchTemplateConfigs[0].LaunchTemplateSpecification.Version)
	d := f.versions[v]
	if aws.ToString(d.ImageId) != "ami-new" {
		t.Fatalf("image %s: the newest with the tag", aws.ToString(d.ImageId))
	}
	if d.CpuOptions == nil || d.CpuOptions.NestedVirtualization != types.NestedVirtualizationSpecificationEnabled {
		t.Fatal("no nested virtualization for a kvm pool")
	}
	if d.MetadataOptions.HttpTokens != types.LaunchTemplateHttpTokensStateRequired ||
		d.InstanceInitiatedShutdownBehavior != types.ShutdownBehaviorTerminate ||
		aws.ToInt32(d.BlockDeviceMappings[0].Ebs.VolumeSize) != 200 {
		t.Fatalf("launch data %+v", d)
	}
	ud, _ := base64.StdEncoding.DecodeString(aws.ToString(d.UserData))
	b, err := bootdata.Decode(ud)
	if err != nil || b.WorkerID != "w-1" || b.HostKey != string(hostKey.Private) {
		t.Fatalf("user data %q: %v", ud, err)
	}
	tg := map[string]string{}
	for _, x := range d.TagSpecifications[0].Tags {
		tg[aws.ToString(x.Key)] = aws.ToString(x.Value)
	}
	if tg[TagCoordinator] != "test" || tg[TagPool] != "kvm" || tg[TagWorker] != "w-1" ||
		tg[TagHostKey] != "ssh-ed25519 AAAAhost" || tg["Name"] != "nixda-kvm-w-1" {
		t.Fatalf("tags %v", tg)
	}
	if len(f.deleted) != 1 || f.deleted[0] != v {
		t.Fatalf("the version with the private key is not deleted: %v", f.deleted)
	}
	// The second launch uses the template and the image of the cache.
	if _, err := p.Launch(context.Background(), spec("w-2")); err != nil {
		t.Fatal(err)
	}
	if f.calls["CreateLaunchTemplate"] != 1 || f.calls["DescribeLaunchTemplates"] != 1 || f.calls["DescribeImages"] != 1 {
		t.Fatalf("calls %v", f.calls)
	}
}

func TestExistingTemplateAndOnDemand(t *testing.T) {
	f := newFake()
	f.templates["nixda-test-kvm"] = "lt-old"
	p, _ := setup(f)
	s := spec("w-1")
	s.Pool.Market, s.Pool.Features, s.Pool.ImageTag, s.Pool.ImageID = "on-demand", nil, "", "ami-old"
	if _, err := p.Launch(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	in := f.fleets[0]
	if aws.ToString(in.LaunchTemplateConfigs[0].LaunchTemplateSpecification.LaunchTemplateId) != "lt-old" ||
		f.calls["CreateLaunchTemplate"] != 0 {
		t.Fatalf("the existing template is not used: %v", f.calls)
	}
	if in.TargetCapacitySpecification.DefaultTargetCapacityType != types.DefaultTargetCapacityTypeOnDemand {
		t.Fatal("not on-demand")
	}
	d := f.versions[aws.ToString(in.LaunchTemplateConfigs[0].LaunchTemplateSpecification.Version)]
	if d.CpuOptions != nil || aws.ToString(d.ImageId) != "ami-old" {
		t.Fatalf("launch data %+v", d)
	}
}

func TestLaunchErrors(t *testing.T) {
	cases := []struct {
		name    string
		set     func(*fakeEC2, *provider.LaunchSpec)
		want    error
		wantMsg string
	}{
		{"fleet capacity error", func(f *fakeEC2, _ *provider.LaunchSpec) {
			f.fleetErrors = []types.CreateFleetError{
				{ErrorCode: aws.String("InvalidFleetConfiguration"), ErrorMessage: aws.String("type not in zone")},
				{ErrorCode: aws.String("InsufficientInstanceCapacity"), ErrorMessage: aws.String("no spot")}}
		}, provider.ErrNoCapacity, "no spot"},
		{"empty fleet", func(f *fakeEC2, _ *provider.LaunchSpec) { f.fleetErrors = []types.CreateFleetError{} },
			provider.ErrNoCapacity, ""},
		{"fleet parameter error", func(f *fakeEC2, _ *provider.LaunchSpec) {
			f.fleetErrors = []types.CreateFleetError{{ErrorCode: aws.String("InvalidParameterValue"),
				ErrorMessage: aws.String("bad")}}
		}, provider.ErrPermanent, "InvalidParameterValue"},
		{"no permission", func(f *fakeEC2, _ *provider.LaunchSpec) { f.fleetErr = apiErr("UnauthorizedOperation") },
			provider.ErrPermanent, "UnauthorizedOperation"},
		{"vCPU quota", func(f *fakeEC2, _ *provider.LaunchSpec) { f.fleetErr = apiErr("VcpuLimitExceeded") },
			provider.ErrNoCapacity, ""},
		{"no image with the tag", func(_ *fakeEC2, s *provider.LaunchSpec) { s.Pool.ImageTag = "other" },
			provider.ErrPermanent, "no image"},
		{"unknown image", func(_ *fakeEC2, s *provider.LaunchSpec) { s.Pool.ImageTag, s.Pool.ImageID = "", "ami-x" },
			provider.ErrPermanent, "InvalidAMIID.NotFound"},
		{"no boot data", func(_ *fakeEC2, s *provider.LaunchSpec) { s.Boot = nil }, provider.ErrPermanent, "boot data"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFake()
			p, _ := setup(f)
			s := spec("w-1")
			c.set(f, &s)
			_, err := p.Launch(context.Background(), s)
			if !errors.Is(err, c.want) || !strings.Contains(fmt.Sprint(err), c.wantMsg) {
				t.Fatalf("error %v, want %v with %q", err, c.want, c.wantMsg)
			}
			if len(f.versions) != len(f.deleted) {
				t.Fatalf("versions %d, deleted %v", len(f.versions), f.deleted)
			}
		})
	}
	t.Run("throttling is transient", func(t *testing.T) {
		f := newFake()
		f.fleetErr = apiErr("RequestLimitExceeded")
		p, _ := setup(f)
		_, err := p.Launch(context.Background(), spec("w-1"))
		if err == nil || errors.Is(err, provider.ErrNoCapacity) || errors.Is(err, provider.ErrPermanent) {
			t.Fatalf("error %v", err)
		}
	})
}

func TestAddress(t *testing.T) {
	f := newFake()
	f.noAddress = 2
	p, _ := setup(f)
	p.Config.Connect = "public"
	inst, err := p.Launch(context.Background(), spec("w-1"))
	if err != nil || inst.Address != "3.3.3.3" {
		t.Fatalf("%+v %v", inst, err)
	}
	f.noAddress = 1000
	_, err = p.Launch(context.Background(), spec("w-2"))
	if err == nil || !strings.Contains(err.Error(), "no public address") || len(f.terminated) != 1 {
		t.Fatalf("error %v, terminated %v", err, f.terminated)
	}
}

func TestListAndTerminate(t *testing.T) {
	f := newFake()
	p, _ := setup(f)
	if _, err := p.Launch(context.Background(), spec("w-1")); err != nil {
		t.Fatal(err)
	}
	l, err := p.List(context.Background())
	if err != nil || len(l) != 1 {
		t.Fatalf("%v %v", l, err)
	}
	if i := l[0]; i.Pool != "kvm" || i.HostKey != "ssh-ed25519 AAAAhost" || i.Address != "10.0.0.5" ||
		!i.Created.Equal(t0) || i.Market != "spot" {
		t.Fatalf("listed %+v", i)
	}
	if err := p.Terminate(context.Background(), "i-1"); err != nil {
		t.Fatal(err)
	}
	if err := p.Terminate(context.Background(), "i-1"); err != nil {
		t.Fatalf("a second terminate: %v", err)
	}
}
