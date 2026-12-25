package daemon

import (
	"strings"
	"testing"
	"time"

	"github.com/scm2342/nixda/internal/api"
	"github.com/scm2342/nixda/internal/provider"
)

func TestVcpuLimit(t *testing.T) {
	cfg := testConfig()
	cfg.Pools[0].MaxJobs = 1
	cfg.Pools[0].InstanceTypes = []string{"m8i.4xlarge"} // 16 vCPUs
	cfg.Limits.MaxVcpus = 20
	e := newEnv(t, cfg)
	e.p.instType = "m8i.4xlarge"
	e.d.Acquire(req(1))
	e.d.Acquire(req(2))
	e.boot()
	if len(e.p.launched) != 1 {
		t.Fatalf("launched %v: 2 workers have 32 vCPUs", e.p.launched)
	}
	mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	r := mustDecision(t, e.d.Acquire(req(2)), api.Postpone)
	if !strings.Contains(r.Reason, "20 vCPUs") {
		t.Fatalf("reason %q", r.Reason)
	}
}

func TestInstanceHoursLimit(t *testing.T) {
	cfg := testConfig()
	cfg.Pools[0].MaxJobs = 1
	cfg.Limits.MaxInstanceHoursPerDay = 1
	cfg.StateDir = t.TempDir()
	e := newEnv(t, cfg)
	e.c.t = time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	e.d.Acquire(req(1))
	e.boot()
	mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	for range 7 { // 70 minutes with a busy worker (the lease is renewed)
		e.c.add(10 * time.Minute)
		for id := range e.d.leases {
			_ = e.d.Renew(id, api.RenewRequest{})
		}
		e.d.Tick(e.ctx)
	}
	if h := e.d.usage.total(); h < 1.1 || h > 1.2 {
		t.Fatalf("hours %v", h)
	}
	e.d.Acquire(req(2))
	e.d.Tick(e.ctx)
	if len(e.p.launched) != 1 {
		t.Fatalf("launched %v after the daily limit", e.p.launched)
	}
	r := mustDecision(t, e.d.Acquire(req(2)), api.Postpone)
	if !strings.Contains(r.Reason, "daily limit") {
		t.Fatalf("reason %q", r.Reason)
	}

	// The usage stays over a restart: the file of the state directory.
	e.d.Reconcile(e.ctx)
	e2 := newEnv(t, cfg)
	e2.c.t = e.c.t
	e2.d.mu.Lock()
	e2.d.loadUsage()
	e2.d.mu.Unlock()
	if h := e2.d.usage.total(); h < 1.1 || h > 1.2 {
		t.Fatalf("hours after a restart %v", h)
	}

	// A new day (UTC): new workers again.
	e.c.t = time.Date(2026, 12, 12, 0, 1, 0, 0, time.UTC)
	e.d.Acquire(req(2))
	e.d.Tick(e.ctx)
	e.d.Acquire(req(2))
	e.d.Tick(e.ctx)
	if len(e.p.launched) != 2 {
		t.Fatalf("launched %v on the next day (hours %v)", e.p.launched, e.d.usage)
	}
}

func TestStaticWorkersAreFree(t *testing.T) {
	cfg := testConfig()
	cfg.Pools[0].Provider = "static"
	cfg.Limits.MaxInstanceHoursPerDay = 0.01
	e := newEnv(t, cfg)
	e.d.providers = map[string]provider.Provider{"static": e.p}
	e.d.Acquire(req(1))
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	e.c.add(time.Minute)
	_ = e.d.Renew(r.LeaseID, api.RenewRequest{})
	e.d.Tick(e.ctx)
	e.d.Acquire(req(2))
	e.d.Acquire(req(3))
	e.d.Tick(e.ctx)
	if e.d.usage.total() != 0 || len(e.p.launched) != 2 {
		t.Fatalf("hours %v launched %v", e.d.usage.total(), e.p.launched)
	}
}

func TestSpotWorkersMoreHeartbeats(t *testing.T) {
	e := newEnv(t, testConfig())
	e.p.market = "spot"
	e.d.Acquire(req(1))
	e.boot()
	e.p.market = ""
	e.d.Acquire(req(2))
	e.d.Acquire(req(3))
	e.boot() // i-2: not spot
	e.pr.setDown("i-1", true)
	e.pr.setDown("i-2", true)
	for range 3 {
		e.c.add(10 * time.Second)
		e.d.Monitor(e.ctx)
	}
	st := map[string]string{}
	for _, w := range e.d.Status().Workers {
		st[w.Instance] = w.State
	}
	if st["i-1"] != "lost" || st["i-2"] != "ready" {
		t.Fatalf("states %v: the spot worker every 10 s, the other one every 30 s", st)
	}
}

func TestReconcile(t *testing.T) {
	e := newEnv(t, testConfig())
	e.d.Acquire(req(1))
	e.boot()
	e.p.listed = []provider.Instance{
		{ID: "i-orphan", Pool: "kvm", Created: e.c.t.Add(-time.Hour)},
		{ID: "i-new", Pool: "kvm", Created: e.c.t}, // maybe a launch in progress
	}
	e.d.Reconcile(e.ctx)
	if e.states()["ready"] != 1 {
		t.Fatalf("a young worker is lost: %v", e.states())
	}
	e.c.add(OrphanAge + time.Second)
	e.d.Reconcile(e.ctx)
	if e.states()["lost"] != 1 {
		t.Fatalf("states %v: the VM of i-1 is not in the list", e.states())
	}
	if strings.Join(e.p.terminated, ",") != "i-orphan,i-new" {
		t.Fatalf("terminated %v", e.p.terminated)
	}
}
