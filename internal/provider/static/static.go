// Package static is the provider of fixed hosts that already exist (plans/02 §8). Launch takes a free host of the
// list; Terminate frees it again. The host keeps running.
package static

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/scm2342/nixda/internal/config"
	"github.com/scm2342/nixda/internal/provider"
)

// Provider is the static provider.
type Provider struct {
	hosts []config.StaticHost
	now   func() time.Time

	mu     sync.Mutex
	active map[string]provider.Instance // by host name
}

// New returns the provider for the hosts.
func New(c *config.Static, now func() time.Time) *Provider {
	return &Provider{hosts: c.Hosts, now: now, active: map[string]provider.Instance{}}
}

// Launch implements provider.Provider.
func (p *Provider) Launch(_ context.Context, spec provider.LaunchSpec) (provider.Instance, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, h := range p.hosts {
		if _, busy := p.active[h.Name]; busy {
			continue
		}
		if len(h.Pools) > 0 && !slices.Contains(h.Pools, spec.Pool.Name) {
			continue
		}
		inst := provider.Instance{ID: h.Name, Pool: spec.Pool.Name, Address: h.Address, HostKey: h.HostKey,
			Created: p.now()}
		p.active[h.Name] = inst
		return inst, nil
	}
	return provider.Instance{}, provider.ErrNoCapacity
}

// Terminate implements provider.Provider.
func (p *Provider) Terminate(_ context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.active, id)
	return nil
}

// List implements provider.Provider.
func (p *Provider) List(context.Context) ([]provider.Instance, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var l []provider.Instance
	for _, i := range p.active {
		l = append(l, i)
	}
	return l, nil
}
