// Package provider is the interface between the nixda daemon and a cloud (plans/02 §8, plans/09 step a).
package provider

import (
	"context"
	"errors"
	"time"

	"github.com/scm2342/nixda/internal/bootdata"
	"github.com/scm2342/nixda/internal/config"
)

// ErrNoCapacity is returned by Launch when the provider has no capacity now (for example no spot capacity, a quota,
// or no free static host). The daemon tries again later with a back-off.
var ErrNoCapacity = errors.New("no capacity")

// ErrPermanent marks an error that does not go away by itself (permissions, parameters, a missing image). The pool
// goes to the state "error", and the daemon tries again only after a long pause (plans/09 §2.1).
var ErrPermanent = errors.New("permanent error")

// Instance is one VM.
type Instance struct {
	ID      string
	Pool    string
	Address string
	// HostKey is the public SSH host key of the VM. A cloud provider returns the key of LaunchSpec.HostKey (or "":
	// the daemon then uses it).
	HostKey string
	Created time.Time
	// Details for the status (empty for the static provider).
	Type   string // for example m8i.4xlarge
	Zone   string // for example eu-central-1a
	Market string // spot or on-demand
}

// LaunchSpec is the request for a new VM.
type LaunchSpec struct {
	Pool     config.Pool
	WorkerID string
	// Boot is the boot data of the worker (plans/04 §4). A cloud provider gives it to the VM (on AWS: user data).
	// The static provider ignores it: its hosts have a fixed configuration.
	Boot *bootdata.Data
	// HostKey is the public key of Boot.HostKey.
	HostKey string
}

// Pricer is an optional interface of a provider: the spot price of one instance hour (USD) for each instance type
// (for the cost estimate, 09 §2.4).
type Pricer interface {
	SpotPrices(ctx context.Context, types []string) (map[string]float64, error)
}

// Provider starts and stops VMs.
type Provider interface {
	Launch(ctx context.Context, spec LaunchSpec) (Instance, error)
	Terminate(ctx context.Context, id string) error
	// List returns the VMs of this coordinator, also the VMs that the daemon does not know.
	List(ctx context.Context) ([]Instance, error)
}
