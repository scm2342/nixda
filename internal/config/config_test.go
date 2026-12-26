package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func awsConfig() Config {
	return Config{CoordinatorID: "c", SSHKeyFile: "/k", SSHPublicKey: "ssh-ed25519 A",
		Providers: Providers{AWS: &AWS{Region: "eu-central-1", SubnetIDs: []string{"subnet-a"},
			SecurityGroupIDs: []string{"sg-1"}}},
		Pools: []Pool{{Name: "kvm", Provider: "aws", System: "x86_64-linux", MaxWorkers: 2,
			InstanceTypes: []string{"m8i.2xlarge"}, ImageTag: "worker"}}}
}

func TestAWSDefaults(t *testing.T) {
	c := awsConfig()
	c.Defaults()
	if err := c.Check(); err != nil {
		t.Fatal(err)
	}
	if p := c.Pools[0]; p.Market != "spot" || p.VolumeSize != 200 || c.Providers.AWS.Connect != "private" {
		t.Fatalf("defaults %+v %+v", p, c.Providers.AWS)
	}
}

func TestAWSChecks(t *testing.T) {
	cases := map[string]func(*Config){
		"the provider aws has no configuration": func(c *Config) { c.Providers.AWS = nil },
		"needs sshPublicKey":                    func(c *Config) { c.SSHPublicKey = "" },
		"instanceTypes is empty":                func(c *Config) { c.Pools[0].InstanceTypes = nil },
		"exactly one of imageId and imageTag":   func(c *Config) { c.Pools[0].ImageID = "ami-1" },
		"market must be spot or on-demand":      func(c *Config) { c.Pools[0].Market = "reserved" },
		"subnetIds":                             func(c *Config) { c.Providers.AWS.SubnetIDs = nil },
		"connect must be private or public":     func(c *Config) { c.Providers.AWS.Connect = "ipv6" },
	}
	for want, change := range cases {
		c := awsConfig()
		change(&c)
		c.Defaults()
		if err := c.Check(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v", want, err)
		}
	}
}

func TestInstanceVCPUs(t *testing.T) {
	for typ, want := range map[string]int{"m8i.large": 2, "m8i.xlarge": 4, "m8i.4xlarge": 16, "c8i.48xlarge": 192,
		"m8i.metal-48xl": 0, "bad": 0, "t3.medium": 1} {
		if got := InstanceVCPUs(typ); got != want {
			t.Errorf("%s: %d, want %d", typ, got, want)
		}
	}
	p := Pool{InstanceTypes: []string{"m8i.2xlarge", "c8i.4xlarge"}}
	if p.MaxVCPUs() != 16 {
		t.Fatal(p.MaxVCPUs())
	}
	c := awsConfig()
	c.Limits.MaxVcpus = 64
	c.Pools[0].InstanceTypes = []string{"m8i.metal-48xl"}
	c.Defaults()
	if err := c.Check(); err == nil || !strings.Contains(err.Error(), "not known") {
		t.Fatal(err)
	}
}

func TestLoadRefusesUnknownFields(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(p, []byte(`{"coordinatorId":"c","sshKeyFile":"/k","limits":{"maxVcpu":4}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "maxVcpu") {
		t.Fatalf("error %v", err)
	}
}

func TestRequireAnyFeature(t *testing.T) {
	p := Pool{System: "x86_64-linux", Features: []string{"kvm", "nixos-test", "big-parallel", "cloud"}}
	if !p.Matches("x86_64-linux", nil) {
		t.Fatal("without requireAnyFeature, a build without features matches")
	}
	p.RequireAnyFeature = []string{"kvm", "big-parallel", "cloud"}
	cases := []struct {
		features []string
		want     bool
	}{
		{nil, false},
		{[]string{"nixos-test"}, false},
		{[]string{"nixos-test", "kvm"}, true},
		{[]string{"big-parallel"}, true},
		{[]string{"cloud"}, true},
		{[]string{"cloud", "benchmark"}, false}, // benchmark is not a feature of the pool
	}
	for _, c := range cases {
		if got := p.Matches("x86_64-linux", c.features); got != c.want {
			t.Errorf("features %v: got %v", c.features, got)
		}
	}
	if p.Matches("aarch64-linux", []string{"kvm"}) {
		t.Error("another system matches")
	}
}

func TestRequireAnyFeatureCheck(t *testing.T) {
	c := awsConfig()
	c.Pools[0].RequireAnyFeature = []string{"cloud"}
	c.Defaults()
	if err := c.Check(); err == nil || !strings.Contains(err.Error(), "requireAnyFeature: cloud is not in features") {
		t.Fatalf("error %v", err)
	}
}

func TestSSHRuleCheck(t *testing.T) {
	c := awsConfig()
	c.Providers.AWS.SSHRule = &SSHRule{}
	c.Defaults()
	err := c.Check()
	if err == nil || !strings.Contains(err.Error(), "sshRule: securityGroupId is empty") ||
		!strings.Contains(err.Error(), "sshRule needs connect = public") {
		t.Fatalf("error %v", err)
	}
}

func TestCacheCheck(t *testing.T) {
	c := awsConfig()
	c.Cache = &Cache{ReadURL: "s3://bucket", PublicKey: "no-key"}
	c.Defaults()
	err := c.Check()
	if err == nil || !strings.Contains(err.Error(), "cache.readUrl must be an HTTP URL") ||
		!strings.Contains(err.Error(), "cache.publicKey must be <name>:<key>") {
		t.Fatalf("error %v", err)
	}
	c.Cache = &Cache{ReadURL: "https://b.s3.eu-central-1.amazonaws.com", PublicKey: "nixda-1:AAAA"}
	if err := c.Check(); err != nil {
		t.Fatal(err)
	}
}

func TestLocalPool(t *testing.T) {
	local := Pool{Name: "local", Provider: ProviderLocal, System: "x86_64-linux", MaxJobs: 4}
	c := awsConfig()
	c.Pools = append([]Pool{local}, c.Pools...)
	c.Defaults()
	if err := c.Check(); err != nil {
		t.Fatal(err)
	}
	if p := c.Pools[0]; p.MinWorkers != 1 || p.MaxWorkers != 1 || !p.Local() || p.Cloud() || !c.Pools[1].Cloud() {
		t.Fatalf("pool %+v", p)
	}
	cases := map[string]func(*Config){
		"exactly one worker": func(c *Config) { c.Pools[0].MaxWorkers = 2 },
		"more than one pool of the provider local": func(c *Config) {
			l := local
			l.Name = "local2"
			c.Pools = append(c.Pools, l)
		},
	}
	for want, change := range cases {
		c := awsConfig()
		c.Pools = append([]Pool{local}, c.Pools...)
		change(&c)
		c.Defaults()
		if err := c.Check(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v", want, err)
		}
	}
}
