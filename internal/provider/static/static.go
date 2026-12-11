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

	mu       sync.Mutex
	active   map[string]provider.Instance // by host name
	released map[string]time.Time
}

// New returns the provider for the hosts.
func New(c *config.Static, now func() time.Time) *Provider {
	return &Provider{hosts: c.Hosts, now: now, active: map[string]provider.Instance{}, released: map[string]time.Time{}}
}

// Launch implements provider.Provider. It takes the free host that was released longest ago (a host that was never
// used first), so that a host that failed is not taken again at once.
func (p *Provider) Launch(_ context.Context, spec provider.LaunchSpec) (provider.Instance, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var best *config.StaticHost
	for i := range p.hosts {
		h := &p.hosts[i]
		if _, busy := p.active[h.Name]; busy {
			continue
		}
		if len(h.Pools) > 0 && !slices.Contains(h.Pools, spec.Pool.Name) {
			continue
		}
		if best == nil || p.released[h.Name].Before(p.released[best.Name]) {
			best = h
		}
	}
	if best == nil {
		return provider.Instance{}, provider.ErrNoCapacity
	}
	inst := provider.Instance{ID: best.Name, Pool: spec.Pool.Name, Address: best.Address, HostKey: best.HostKey,
		Created: p.now()}
	p.active[best.Name] = inst
	return inst, nil
}

// Terminate implements provider.Provider.
func (p *Provider) Terminate(_ context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.active, id)
	p.released[id] = p.now()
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
