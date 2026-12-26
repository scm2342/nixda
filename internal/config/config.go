// Package config is the configuration of the nixda daemon (a JSON file; the NixOS module services.nixda writes it).
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Duration is a time.Duration that is a string in JSON ("10m").
type Duration time.Duration

// UnmarshalJSON parses "10m" or a number of seconds.
func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		var n float64
		if err2 := json.Unmarshal(b, &n); err2 != nil {
			return fmt.Errorf("duration: %w", err)
		}
		*d = Duration(n * float64(time.Second))
		return nil
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// MarshalJSON writes the duration as a string.
func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(time.Duration(d).String()) }

// D returns the time.Duration.
func (d Duration) D() time.Duration { return time.Duration(d) }

// Config is the configuration of nixda serve.
type Config struct {
	CoordinatorID string `json:"coordinatorId"`
	Socket        string `json:"socket"`
	StateDir      string `json:"stateDir"`
	// SSHKeyFile is the private key for the connections to the workers.
	SSHKeyFile string `json:"sshKeyFile"`
	// SSHPublicKey is the public key of SSHKeyFile. Cloud workers get it in the boot data (plans/04 §4).
	SSHPublicKey string `json:"sshPublicKey,omitempty"`
	// SSH is the ssh binary (default "ssh").
	SSH string `json:"ssh"`
	// Metrics is the address of the Prometheus endpoint (default 127.0.0.1:9469; "none": off).
	Metrics string `json:"metrics,omitempty"`
	// WorkerUser is the user on the workers (default "nixda").
	WorkerUser string    `json:"workerUser"`
	Limits     Limits    `json:"limits"`
	Intervals  Intervals `json:"intervals"`
	Providers  Providers `json:"providers"`
	Pools      []Pool    `json:"pools"`
	// Cache is the binary cache in the region of the workers (plans/13 §2.3); nil: no cache.
	Cache *Cache `json:"cache,omitempty"`
}

// Cache is the part of the cache that the workers need: they read it, and they trust the key of the coordinator.
// The hook writes it (its own configuration).
type Cache struct {
	ReadURL   string `json:"readUrl"`
	PublicKey string `json:"publicKey"`
}

// Limits are the cost guards (plans/02 §6).
type Limits struct {
	// MaxWorkers is the maximum of workers of all pools (0: no limit except the pools).
	MaxWorkers int `json:"maxWorkers"`
	// MaxVcpus is the maximum of vCPUs of all cloud workers (0: no limit). A launch counts with the largest instance
	// type of its pool.
	MaxVcpus int `json:"maxVcpus,omitempty"`
	// MaxInstanceHoursPerDay is the maximum of instance hours of the cloud workers in one day (UTC; 0: no limit).
	// At the limit, the daemon starts no workers; the running workers continue.
	MaxInstanceHoursPerDay float64 `json:"maxInstanceHoursPerDay,omitempty"`
}

// InstanceVCPUs returns the vCPUs of an EC2 instance type from its size (m8i.4xlarge: 16), or 0 when the size is
// not known (for example metal).
func InstanceVCPUs(t string) int {
	_, size, ok := strings.Cut(t, ".")
	if !ok {
		return 0
	}
	switch size {
	case "medium":
		return 1
	case "large":
		return 2
	case "xlarge":
		return 4
	}
	n, err := strconv.Atoi(strings.TrimSuffix(size, "xlarge"))
	if err != nil || !strings.HasSuffix(size, "xlarge") || n < 1 {
		return 0
	}
	return 4 * n
}

// ProviderLocal is the provider of the pool local: its one worker is the coordinator host (plans/12 §2.2).
const ProviderLocal = "local"

// Local tells if the pool is the pool of the host (the provider local).
func (p *Pool) Local() bool { return p.Provider == ProviderLocal }

// Cloud tells if the workers of the pool are cloud instances: the cost guards count only these (plans/02 §6).
func (p *Pool) Cloud() bool { return p.Provider != "static" && !p.Local() }

// MaxVCPUs returns the vCPUs of the largest instance type of the pool (0 for a pool without instance types).
func (p *Pool) MaxVCPUs() int {
	m := 0
	for _, t := range p.InstanceTypes {
		m = max(m, InstanceVCPUs(t))
	}
	return m
}

// Intervals of the loops. The defaults are for production; the tests use shorter ones.
type Intervals struct {
	Tick            Duration `json:"tick"`            // default 2s
	Monitor         Duration `json:"monitor"`         // default 30s
	BootProbe       Duration `json:"bootProbe"`       // default 3s
	LeaseTimeout    Duration `json:"leaseTimeout"`    // default 2m
	QueueStale      Duration `json:"queueStale"`      // default 15s: an older entry no longer blocks newer ones
	QueueExpire     Duration `json:"queueExpire"`     // default 60s
	MonitorFailures int      `json:"monitorFailures"` // default 3
	// MonitorSpot is the interval of the heartbeat of spot workers (default 10s; S-5: the notice comes about 2
	// minutes before the stop).
	MonitorSpot Duration `json:"monitorSpot"`
	// Reconcile is the interval of the comparison with the cloud (default 1m).
	Reconcile Duration `json:"reconcile"`
}

// Providers has the configuration of each provider.
type Providers struct {
	Static *Static `json:"static,omitempty"`
	AWS    *AWS    `json:"aws,omitempty"`
}

// AWS is the provider of EC2 instances (plans/03, plans/09 §2.1). The credentials come from the environment (the
// default chain of the AWS SDK: an instance profile, AWS_PROFILE, and so on).
type AWS struct {
	Region string `json:"region"`
	// SubnetIDs: the subnets of the workers; CreateFleet selects one (one subnet for each availability zone).
	SubnetIDs []string `json:"subnetIds"`
	// SecurityGroupIDs: the security groups of the workers (in: SSH from the coordinator; 03 §5).
	SecurityGroupIDs []string `json:"securityGroupIds"`
	// Connect is the address that the coordinator uses: "private" (default; the coordinator is in the VPC) or
	// "public" (the coordinator is outside AWS, for example the host of the operator during the development).
	Connect string `json:"connect,omitempty"`
	// SSHRule: nixda keeps a rule for SSH from its public address in a security group of the workers (a
	// coordinator with a dynamic address outside AWS; plans/10 §2.3).
	SSHRule *SSHRule `json:"sshRule,omitempty"`
}

// SSHRule is the rule for SSH from the public address of the coordinator.
type SSHRule struct {
	SecurityGroupID string `json:"securityGroupId"`
	// AddressURL returns the public IPv4 address of the coordinator (default https://checkip.amazonaws.com).
	AddressURL string `json:"addressUrl,omitempty"`
}

// Static is the provider of fixed hosts.
type Static struct {
	Hosts []StaticHost `json:"hosts"`
}

// StaticHost is one fixed host.
type StaticHost struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	// HostKey is the public SSH host key ("ssh-ed25519 AAAA…"). It is necessary: no trust on first use.
	HostKey string `json:"hostKey"`
	// Pools that can use the host (empty: all pools of the provider static).
	Pools []string `json:"pools,omitempty"`
}

// Pool is a set of workers of one type.
type Pool struct {
	Name     string   `json:"name"`
	Provider string   `json:"provider"`
	System   string   `json:"system"`
	Features []string `json:"features"`
	// RequireAnyFeature: when not empty, the pool takes only the builds that require one or more of these features
	// (plans/10 §2.1). Each one must also be in Features.
	RequireAnyFeature []string `json:"requireAnyFeature,omitempty"`
	MaxWorkers        int      `json:"maxWorkers"`
	MinWorkers        int      `json:"minWorkers"`
	MaxJobs           int      `json:"maxJobs"`
	IdleTimeout       Duration `json:"idleTimeout"` // default 10m
	MaxLifetime       Duration `json:"maxLifetime"` // default 12h
	BootTimeout       Duration `json:"bootTimeout"` // default 5m
	// Cores is the setting "cores" of nix-daemon on the worker (0: all cores). Only cloud workers (boot data).
	Cores int `json:"cores,omitempty"`
	// HeartbeatMaxAge: a cloud worker shuts down without a heartbeat for this time (default 15m; plans/02 §6).
	HeartbeatMaxAge Duration `json:"heartbeatMaxAge,omitempty"`

	// Only the provider aws (plans/03 §2).
	InstanceTypes []string `json:"instanceTypes,omitempty"` // CreateFleet selects one (question 14)
	Market        string   `json:"market,omitempty"`        // spot (default) or on-demand
	ImageID       string   `json:"imageId,omitempty"`       // the AMI, or:
	ImageTag      string   `json:"imageTag,omitempty"`      // the newest AMI of the coordinator with this nixda:image tag
	VolumeSize    int      `json:"volumeSize,omitempty"`    // GiB of the root volume (default 200)
}

// Load reads and checks a configuration file.
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields() // a misspelled option is an error, not a default
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	c.Defaults()
	if err := c.Check(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &c, nil
}

func def[T comparable](v *T, d T) {
	var zero T
	if *v == zero {
		*v = d
	}
}

// Defaults sets the defaults of the empty fields.
func (c *Config) Defaults() {
	def(&c.Socket, "/run/nixda/nixda.sock")
	def(&c.StateDir, "/var/lib/nixda")
	def(&c.SSH, "ssh")
	def(&c.WorkerUser, "nixda")
	def(&c.Metrics, "127.0.0.1:9469")
	i := &c.Intervals
	def(&i.Tick, Duration(2*time.Second))
	def(&i.Monitor, Duration(30*time.Second))
	def(&i.BootProbe, Duration(3*time.Second))
	def(&i.LeaseTimeout, Duration(2*time.Minute))
	def(&i.QueueStale, Duration(15*time.Second))
	def(&i.QueueExpire, Duration(60*time.Second))
	def(&i.MonitorFailures, 3)
	def(&i.MonitorSpot, Duration(10*time.Second))
	def(&i.Reconcile, Duration(time.Minute))
	for k := range c.Pools {
		p := &c.Pools[k]
		def(&p.MaxJobs, 1)
		def(&p.IdleTimeout, Duration(10*time.Minute))
		def(&p.MaxLifetime, Duration(12*time.Hour))
		def(&p.BootTimeout, Duration(5*time.Minute))
		def(&p.HeartbeatMaxAge, Duration(15*time.Minute))
		if p.Local() {
			def(&p.MaxWorkers, 1)
			def(&p.MinWorkers, 1)
		}
		if p.Provider == "aws" {
			def(&p.Market, "spot")
			def(&p.VolumeSize, 200)
		}
	}
	if a := c.Providers.AWS; a != nil {
		def(&a.Connect, "private")
	}
}

// Check returns an error for an invalid configuration.
func (c *Config) Check() error {
	var errs []error
	if c.CoordinatorID == "" {
		errs = append(errs, errors.New("coordinatorId is empty"))
	}
	if c.SSHKeyFile == "" {
		errs = append(errs, errors.New("sshKeyFile is empty"))
	}
	if c.Cache != nil {
		if !strings.HasPrefix(c.Cache.ReadURL, "https://") && !strings.HasPrefix(c.Cache.ReadURL, "http://") {
			errs = append(errs, errors.New("cache.readUrl must be an HTTP URL"))
		}
		if name, key, ok := strings.Cut(c.Cache.PublicKey, ":"); !ok || name == "" || key == "" {
			errs = append(errs, errors.New("cache.publicKey must be <name>:<key> (nix key convert-secret-to-public)"))
		}
	}
	names := map[string]bool{}
	locals := 0
	for _, p := range c.Pools {
		switch {
		case p.Name == "":
			errs = append(errs, errors.New("a pool has no name"))
		case names[p.Name]:
			errs = append(errs, fmt.Errorf("pool %s: the name is not unique", p.Name))
		}
		names[p.Name] = true
		if p.System == "" {
			errs = append(errs, fmt.Errorf("pool %s: system is empty", p.Name))
		}
		if p.Cores < 0 {
			errs = append(errs, fmt.Errorf("pool %s: cores must not be negative", p.Name))
		}
		for _, f := range p.RequireAnyFeature {
			if !slices.Contains(p.Features, f) {
				errs = append(errs, fmt.Errorf("pool %s: requireAnyFeature: %s is not in features", p.Name, f))
			}
		}
		if p.MaxWorkers < p.MinWorkers || p.MaxWorkers < 1 {
			errs = append(errs, fmt.Errorf("pool %s: maxWorkers must be at least 1 and at least minWorkers", p.Name))
		}
		switch p.Provider {
		case "static":
			if c.Providers.Static == nil {
				errs = append(errs, fmt.Errorf("pool %s: the provider static has no configuration", p.Name))
			}
		case "aws":
			errs = append(errs, c.checkAWSPool(&p)...)
		case ProviderLocal:
			locals++
			if p.MinWorkers != 1 || p.MaxWorkers != 1 {
				errs = append(errs, fmt.Errorf("pool %s: a pool of the provider local has exactly one worker "+
					"(minWorkers and maxWorkers 1)", p.Name))
			}
			if locals == 2 {
				errs = append(errs, errors.New("more than one pool of the provider local: nixda counts the builds "+
					"of the host in one pool"))
			}
		default:
			errs = append(errs, fmt.Errorf("pool %s: unknown provider %q", p.Name, p.Provider))
		}
	}
	if a := c.Providers.AWS; a != nil {
		if a.Region == "" || len(a.SubnetIDs) == 0 || len(a.SecurityGroupIDs) == 0 {
			errs = append(errs, errors.New("providers.aws: region, subnetIds and securityGroupIds are necessary"))
		}
		if r := a.SSHRule; r != nil {
			if r.SecurityGroupID == "" {
				errs = append(errs, errors.New("providers.aws: sshRule: securityGroupId is empty"))
			}
			if a.Connect != "public" {
				errs = append(errs, errors.New("providers.aws: sshRule needs connect = public"))
			}
		}
		if a.Connect != "private" && a.Connect != "public" {
			errs = append(errs, fmt.Errorf("providers.aws: connect must be private or public, not %q", a.Connect))
		}
	}
	if s := c.Providers.Static; s != nil {
		for _, h := range s.Hosts {
			if h.Name == "" || h.Address == "" || h.HostKey == "" {
				errs = append(errs, fmt.Errorf("static host %q: name, address and hostKey are necessary", h.Name))
			}
			for _, p := range h.Pools {
				if !names[p] {
					errs = append(errs, fmt.Errorf("static host %s: unknown pool %s", h.Name, p))
				}
			}
		}
	}
	return errors.Join(errs...)
}

func (c *Config) checkAWSPool(p *Pool) []error {
	var errs []error
	bad := func(f string, a ...any) {
		errs = append(errs, fmt.Errorf("pool %s: "+f, append([]any{p.Name}, a...)...))
	}
	if c.Providers.AWS == nil {
		bad("the provider aws has no configuration")
	}
	if c.SSHPublicKey == "" {
		bad("the provider aws needs sshPublicKey (the boot data of the workers)")
	}
	if len(p.InstanceTypes) == 0 {
		bad("instanceTypes is empty")
	}
	if (p.ImageID == "") == (p.ImageTag == "") {
		bad("set exactly one of imageId and imageTag")
	}
	if p.Market != "spot" && p.Market != "on-demand" {
		bad("market must be spot or on-demand, not %q", p.Market)
	}
	if p.VolumeSize < 8 {
		bad("volumeSize must be at least 8 GiB")
	}
	if c.Limits.MaxVcpus > 0 {
		for _, t := range p.InstanceTypes {
			if InstanceVCPUs(t) == 0 {
				bad("limits.maxVcpus: the vCPUs of %s are not known", t)
			}
		}
	}
	return errs
}

// Matches tells if the pool can build a derivation for the system with the required features.
func (p *Pool) Matches(system string, features []string) bool {
	if p.System != system {
		return false
	}
	for _, f := range features {
		if !slices.Contains(p.Features, f) {
			return false
		}
	}
	if len(p.RequireAnyFeature) == 0 {
		return true
	}
	for _, f := range features {
		if slices.Contains(p.RequireAnyFeature, f) {
			return true
		}
	}
	return false
}
