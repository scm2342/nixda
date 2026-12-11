// Package provider is the interface between the nixda daemon and a cloud (plans/02 §8).
package provider

import (
	"context"
	"errors"
	"time"

	"github.com/scm2342/nixda/internal/config"
)

// ErrNoCapacity is returned by Launch when the provider has no capacity now (for example no spot capacity, or no
// free static host). The daemon tries again later.
var ErrNoCapacity = errors.New("no capacity")

// Instance is one VM.
type Instance struct {
	ID      string
	Pool    string
	Address string
	// HostKey is the public SSH host key of the VM.
	HostKey string
	Created time.Time
}

// LaunchSpec is the request for a new VM.
type LaunchSpec struct {
	Pool     config.Pool
	WorkerID string
}

// Provider starts and stops VMs.
type Provider interface {
	Launch(ctx context.Context, spec LaunchSpec) (Instance, error)
	Terminate(ctx context.Context, id string) error
	// List returns the VMs of this coordinator, also the VMs that the daemon does not know.
	List(ctx context.Context) ([]Instance, error)
}
