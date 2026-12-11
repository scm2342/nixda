package config

import (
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
