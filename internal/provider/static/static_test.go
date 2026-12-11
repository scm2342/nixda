package static

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/scm2342/nixda/internal/config"
	"github.com/scm2342/nixda/internal/provider"
)

func TestLaunchOrder(t *testing.T) {
	now := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	p := New(&config.Static{Hosts: []config.StaticHost{
		{Name: "a", Address: "a", HostKey: "k"},
		{Name: "b", Address: "b", HostKey: "k"},
		{Name: "c", Address: "c", HostKey: "k", Pools: []string{"other"}},
	}}, func() time.Time { return now })
	spec := provider.LaunchSpec{Pool: config.Pool{Name: "kvm"}}
	ctx := context.Background()
	i1, _ := p.Launch(ctx, spec)
	if i1.ID != "a" {
		t.Fatalf("first %s", i1.ID)
	}
	if err := p.Terminate(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	// a was released, b never used: b first.
	i2, _ := p.Launch(ctx, spec)
	i3, _ := p.Launch(ctx, spec)
	if i2.ID != "b" || i3.ID != "a" {
		t.Fatalf("order %s %s", i2.ID, i3.ID)
	}
	if _, err := p.Launch(ctx, spec); !errors.Is(err, provider.ErrNoCapacity) {
		t.Fatalf("no capacity expected (c is for another pool): %v", err)
	}
	l, _ := p.List(ctx)
	if len(l) != 2 {
		t.Fatalf("list %v", l)
	}
}
