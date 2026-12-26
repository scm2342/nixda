package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/scm2342/nixda/internal/api"
	"github.com/scm2342/nixda/internal/config"
	"github.com/scm2342/nixda/internal/provider"
	"github.com/scm2342/nixda/internal/sshkey"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }
func newClock() *clock               { return &clock{t: time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)} }
func drvN(i int) string              { return fmt.Sprintf("/nix/store/%032d-d%d.drv", i, i) }
func req(i int) api.AcquireRequest {
	return api.AcquireRequest{DrvPath: drvN(i), System: "x86_64-linux", Attempt: 1}
}
func reqF(i int, f ...string) api.AcquireRequest {
	r := req(i)
	r.Features = f
	return r
}

type fakeProvider struct {
	mu         sync.Mutex
	n          int
	capacity   int // -1: unlimited
	launched   []string
	terminated []string
	failWith   error
	listed     []provider.Instance
	specs      []provider.LaunchSpec
	noHostKey  bool // like a cloud provider: the daemon uses the key of the boot data
	instType   string
	market     string
}

func (p *fakeProvider) Launch(_ context.Context, s provider.LaunchSpec) (provider.Instance, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.failWith != nil {
		return provider.Instance{}, p.failWith
	}
	if p.capacity >= 0 && len(p.launched)-len(p.terminated) >= p.capacity {
		return provider.Instance{}, provider.ErrNoCapacity
	}
	p.n++
	id := fmt.Sprintf("i-%d", p.n)
	p.launched = append(p.launched, id)
	p.specs = append(p.specs, s)
	hk := "ssh-ed25519 AAAA" + id
	if p.noHostKey {
		hk = ""
	}
	return provider.Instance{ID: id, Pool: s.Pool.Name, Address: "10.0.0." + fmt.Sprint(p.n), HostKey: hk,
		Type: p.instType, Market: p.market}, nil
}

func (p *fakeProvider) Terminate(_ context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.terminated = append(p.terminated, id)
	p.listed = slices.DeleteFunc(p.listed, func(i provider.Instance) bool { return i.ID == id })
	return nil
}

func (p *fakeProvider) List(context.Context) ([]provider.Instance, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.listed), nil
}

type fakeProber struct {
	mu      sync.Mutex
	down    map[string]bool
	reports map[string]api.HeartbeatReport
}

func (p *fakeProber) Heartbeat(_ context.Context, inst provider.Instance) (api.HeartbeatReport, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.down[inst.ID] {
		return api.HeartbeatReport{}, errors.New("connection refused")
	}
	return p.reports[inst.ID], nil
}

func (p *fakeProber) Journal(_ context.Context, inst provider.Instance, lines int) ([]byte, error) {
	return fmt.Appendf(nil, "journal of %s, %d lines", inst.ID, lines), nil
}

func (p *fakeProvider) SpotPrices(_ context.Context, types []string) (map[string]float64, error) {
	m := map[string]float64{}
	for _, t := range types {
		m[t] = 0.5
	}
	return m, nil
}

func (p *fakeProber) setReport(id string, r api.HeartbeatReport) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reports[id] = r
}

func (p *fakeProber) setDown(id string, down bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.down[id] = down
}

func testConfig() *config.Config {
	c := &config.Config{CoordinatorID: "test", SSHKeyFile: "/k", Pools: []config.Pool{{
		Name: "kvm", Provider: "fake", System: "x86_64-linux", Features: []string{"kvm", "nixos-test"},
		MaxWorkers: 2, MaxJobs: 2,
	}}}
	c.Defaults()
	return c
}

type env struct {
	d   *Daemon
	c   *clock
	p   *fakeProvider
	pr  *fakeProber
	ctx context.Context
}

func newEnv(t *testing.T, cfg *config.Config) *env {
	t.Helper()
	e := &env{c: newClock(), p: &fakeProvider{capacity: -1}, pr: &fakeProber{down: map[string]bool{}, reports: map[string]api.HeartbeatReport{}},
		ctx: context.Background()}
	e.d = New(cfg, map[string]provider.Provider{"fake": e.p}, e.pr, e.c.now, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return e
}

// monitor advances the clock by the interval of the heartbeat and runs the monitor once.
func (e *env) monitor() {
	e.c.add(e.d.cfg.Intervals.Monitor.D())
	e.d.Monitor(e.ctx)
}

// boot runs a tick (launches) and a boot probe (the new workers become ready).
func (e *env) boot() {
	e.d.Tick(e.ctx)
	e.d.ProbeBooting(e.ctx)
}

func (e *env) states() map[string]int {
	m := map[string]int{}
	for _, w := range e.d.Status().Workers {
		m[w.State]++
	}
	return m
}

func mustDecision(t *testing.T, got api.AcquireResponse, want api.Decision) api.AcquireResponse {
	t.Helper()
	if got.Decision != want {
		t.Fatalf("decision %s (%s), want %s", got.Decision, got.Reason, want)
	}
	return got
}

func TestScaleFromZero(t *testing.T) {
	e := newEnv(t, testConfig())
	mustDecision(t, e.d.Acquire(reqF(1, "kvm")), api.Postpone)
	e.d.Tick(e.ctx)
	if len(e.p.launched) != 1 {
		t.Fatalf("launched %v", e.p.launched)
	}
	mustDecision(t, e.d.Acquire(reqF(1, "kvm")), api.Postpone) // still booting
	e.d.Tick(e.ctx)
	if len(e.p.launched) != 1 {
		t.Fatalf("a second launch for the same demand: %v", e.p.launched)
	}
	e.d.ProbeBooting(e.ctx)
	r := mustDecision(t, e.d.Acquire(reqF(1, "kvm")), api.Accept)
	if r.Worker.StoreURI != "ssh-ng://nixda@10.0.0.1" || r.Worker.HostKey != "ssh-ed25519 AAAAi-1" {
		t.Fatalf("worker %+v", r.Worker)
	}
	if len(e.d.Status().Queue) != 0 {
		t.Fatal("the accepted entry is still in the queue")
	}
}

func TestMaxWorkersAndSlots(t *testing.T) {
	e := newEnv(t, testConfig())
	for i := range 7 {
		e.d.Acquire(req(i))
	}
	e.d.Tick(e.ctx)
	if len(e.p.launched) != 2 { // 7 waiting, 2 slots each, but at most 2 workers
		t.Fatalf("launched %v", e.p.launched)
	}
	e.d.ProbeBooting(e.ctx)
	accepted := 0
	for i := range 7 {
		if e.d.Acquire(req(i)).Decision == api.Accept {
			accepted++
		}
	}
	if accepted != 4 {
		t.Fatalf("accepted %d, want 4 (2 workers × 2 slots)", accepted)
	}
}

func TestGlobalLimit(t *testing.T) {
	cfg := testConfig()
	cfg.Limits.MaxWorkers = 1
	e := newEnv(t, cfg)
	for i := range 5 {
		e.d.Acquire(req(i))
	}
	e.d.Tick(e.ctx)
	if len(e.p.launched) != 1 {
		t.Fatalf("launched %v", e.p.launched)
	}
}

func TestOrderOldestFirst(t *testing.T) {
	cfg := testConfig()
	cfg.Pools[0].MaxJobs = 1
	cfg.Pools[0].MaxWorkers = 1
	e := newEnv(t, cfg)
	e.d.Acquire(req(1))
	e.c.add(time.Second)
	e.d.Acquire(req(2))
	e.boot()
	mustDecision(t, e.d.Acquire(req(2)), api.Postpone) // 1 is older and not stale
	mustDecision(t, e.d.Acquire(req(1)), api.Accept)
}

func TestStaleEntryDoesNotBlock(t *testing.T) {
	cfg := testConfig()
	cfg.Pools[0].MaxJobs = 1
	e := newEnv(t, cfg)
	e.d.Acquire(req(1))
	e.c.add(20 * time.Second) // 1 is not asked again: stale after 15 s
	e.d.Acquire(req(2))
	e.boot()
	mustDecision(t, e.d.Acquire(req(2)), api.Accept)
}

func TestDecline(t *testing.T) {
	e := newEnv(t, testConfig())
	mustDecision(t, e.d.Acquire(api.AcquireRequest{DrvPath: drvN(1), System: "aarch64-linux"}), api.Decline)
	mustDecision(t, e.d.Acquire(reqF(1, "big-parallel")), api.Decline)
}

func TestIdleTimeoutAndMinWorkers(t *testing.T) {
	cfg := testConfig()
	cfg.Pools[0].MinWorkers = 1
	cfg.Pools[0].MaxJobs = 1
	e := newEnv(t, cfg)
	e.boot() // minWorkers: one worker without demand
	if len(e.p.launched) != 1 {
		t.Fatalf("launched %v", e.p.launched)
	}
	r1 := mustDecision(t, e.d.Acquire(req(1)), api.Accept) // the minimum worker is ready
	mustDecision(t, e.d.Acquire(req(2)), api.Postpone)
	e.boot()
	r2 := mustDecision(t, e.d.Acquire(req(2)), api.Accept)
	e.d.Release(e.ctx, r1.LeaseID, api.Success)
	e.d.Release(e.ctx, r2.LeaseID, api.Success)
	e.c.add(11 * time.Minute)
	e.d.Tick(e.ctx) // one goes to draining and is terminated; the minimum stays
	e.d.Tick(e.ctx)
	if len(e.p.terminated) != 1 || e.states()["ready"] != 1 {
		t.Fatalf("terminated %v, states %v", e.p.terminated, e.states())
	}
}

func TestBusyWorkerIsNotIdle(t *testing.T) {
	e := newEnv(t, testConfig())
	e.d.Acquire(req(1))
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	for range 15 {
		e.c.add(time.Minute)
		if err := e.d.Renew(r.LeaseID, api.RenewRequest{}); err != nil {
			t.Fatal(err)
		}
		e.d.Tick(e.ctx)
	}
	if len(e.p.terminated) != 0 {
		t.Fatalf("a busy worker was terminated")
	}
}

func TestReleaseFailureWorkerLost(t *testing.T) {
	e := newEnv(t, testConfig())
	e.d.Acquire(req(1))
	e.d.Acquire(req(2))
	e.boot()
	r1 := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	r2 := mustDecision(t, e.d.Acquire(req(2)), api.Accept)
	e.pr.setDown("i-1", true)
	if v := e.d.Release(e.ctx, r1.LeaseID, api.Failure); v.Verdict != api.Retry {
		t.Fatalf("verdict %+v", v)
	}
	// The second build on the lost worker also gets retry, without a new probe.
	if v := e.d.Release(e.ctx, r2.LeaseID, api.Failure); v.Verdict != api.Retry {
		t.Fatalf("verdict %+v", v)
	}
	e.d.Tick(e.ctx)
	if len(e.p.terminated) != 1 {
		t.Fatalf("terminated %v", e.p.terminated)
	}
	// The moved build gets a new worker.
	mustDecision(t, e.d.Acquire(req(1)), api.Postpone)
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	if r.Worker.StoreURI != "ssh-ng://nixda@10.0.0.2" {
		t.Fatalf("worker %+v", r.Worker)
	}
}

func TestReleaseFailureBuildFailure(t *testing.T) {
	e := newEnv(t, testConfig())
	e.d.Acquire(req(1))
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	if v := e.d.Release(e.ctx, r.LeaseID, api.Failure); v.Verdict != api.Final {
		t.Fatalf("verdict %+v", v)
	}
	if e.states()["ready"] != 1 {
		t.Fatalf("states %v", e.states())
	}
}

func TestDrainingWorkerGivesRetry(t *testing.T) {
	e := newEnv(t, testConfig())
	e.d.Acquire(req(1))
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	if err := e.d.WorkerAction(r.Worker.ID, "drain"); err != nil {
		t.Fatal(err)
	}
	mustDecision(t, e.d.Acquire(req(2)), api.Postpone) // no new builds on a draining worker
	if v := e.d.Release(e.ctx, r.LeaseID, api.Failure); v.Verdict != api.Retry {
		t.Fatalf("verdict %+v", v)
	}
	e.d.Tick(e.ctx)
	if len(e.p.terminated) != 1 {
		t.Fatalf("terminated %v", e.p.terminated)
	}
}

func TestLeaseExpires(t *testing.T) {
	cfg := testConfig()
	cfg.Pools[0].MaxJobs = 1
	cfg.Pools[0].MaxWorkers = 1
	e := newEnv(t, cfg)
	e.d.Acquire(req(1))
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	mustDecision(t, e.d.Acquire(req(2)), api.Postpone)
	e.c.add(3 * time.Minute) // no renewal
	e.d.Tick(e.ctx)
	mustDecision(t, e.d.Acquire(req(2)), api.Accept)
	if err := e.d.Renew(r.LeaseID, api.RenewRequest{}); !errors.Is(err, ErrUnknownLease) {
		t.Fatalf("renew of an expired lease: %v", err)
	}
}

// The hook continues a build when its lease expired (or the daemon started again). The renewal restores the lease, so
// that the worker is not idle and the pool manager does not terminate it under the build.
func TestRenewRestoresAnExpiredLease(t *testing.T) {
	cfg := testConfig()
	cfg.Pools[0].MaxJobs = 1
	cfg.Pools[0].MaxWorkers = 1
	e := newEnv(t, cfg)
	e.d.Acquire(req(1))
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	e.c.add(3 * time.Minute) // no renewal
	e.d.Tick(e.ctx)
	from := api.RenewRequest{Worker: r.Worker.ID, DrvPath: drvN(1)}
	if err := e.d.Renew(r.LeaseID, from); err != nil {
		t.Fatalf("renew of an expired lease with its worker: %v", err)
	}
	mustDecision(t, e.d.Acquire(req(2)), api.Postpone) // the slot is used again
	for range 15 {                                     // longer than the idle timeout (10 minutes)
		e.c.add(time.Minute)
		if err := e.d.Renew(r.LeaseID, from); err != nil {
			t.Fatal(err)
		}
		e.d.Tick(e.ctx)
	}
	if len(e.p.terminated) != 0 {
		t.Fatalf("terminated %v under a running build", e.p.terminated)
	}
	if v := e.d.Release(e.ctx, r.LeaseID, api.Success); v.Verdict == api.Retry {
		t.Fatalf("verdict %+v", v)
	}
	mustDecision(t, e.d.Acquire(req(2)), api.Accept)
}

func TestRenewDoesNotRestoreAReleasedLease(t *testing.T) {
	e := newEnv(t, testConfig())
	e.d.Acquire(req(1))
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	e.d.Release(e.ctx, r.LeaseID, api.Success)
	// A renewal that was on the way during the release.
	err := e.d.Renew(r.LeaseID, api.RenewRequest{Worker: r.Worker.ID, DrvPath: drvN(1)})
	if !errors.Is(err, ErrUnknownLease) {
		t.Fatalf("renew after the release: %v", err)
	}
	if n := len(e.d.Status().Workers[0].Leases); n != 0 {
		t.Fatalf("%d leases after the release", n)
	}
}

func TestRenewOfAnUnknownLeaseOnAWorkerThatStops(t *testing.T) {
	e := newEnv(t, testConfig())
	e.d.Acquire(req(1))
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	e.c.add(3 * time.Minute)
	e.d.Tick(e.ctx)
	if err := e.d.WorkerAction(r.Worker.ID, "terminate"); err != nil {
		t.Fatal(err)
	}
	// The worker stops: the hook must stop the build and move it.
	err := e.d.Renew(r.LeaseID, api.RenewRequest{Worker: r.Worker.ID, DrvPath: drvN(1)})
	if !errors.Is(err, ErrWorkerLost) {
		t.Fatalf("renew: %v", err)
	}
	// A worker that the daemon does not know (yet, after a start): the hook continues and tries again.
	err = e.d.Renew("l-other", api.RenewRequest{Worker: "w-unknown", DrvPath: drvN(2)})
	if !errors.Is(err, ErrUnknownLease) {
		t.Fatalf("renew on an unknown worker: %v", err)
	}
}

// plans/13 §2.4: the phase of a build in nixda status, and the report of the copy to the cache at the release.
func TestBuildPhaseAndCacheReport(t *testing.T) {
	e := newEnv(t, testConfig())
	e.d.Acquire(req(1))
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	from := api.RenewRequest{Worker: r.Worker.ID, DrvPath: drvN(1), Phase: api.PhaseCache}
	if err := e.d.Renew(r.LeaseID, from); err != nil {
		t.Fatal(err)
	}
	e.c.add(time.Minute)
	from.Phase = api.PhaseBuild
	if err := e.d.Renew(r.LeaseID, from); err != nil {
		t.Fatal(err)
	}
	from.Phase = "" // a renewal without a phase keeps the phase
	if err := e.d.Renew(r.LeaseID, from); err != nil {
		t.Fatal(err)
	}
	b := e.d.Status().Builds
	if len(b) != 1 || b[0].Phase != api.PhaseBuild || b[0].DrvPath != drvN(1) || b[0].Worker != r.Worker.ID ||
		!b[0].PhaseSince.Equal(e.c.now()) || !b[0].Started.Equal(e.c.now().Add(-time.Minute)) {
		t.Fatalf("builds %+v", b)
	}
	e.d.ReleaseWith(e.ctx, r.LeaseID, api.ReleaseRequest{Outcome: api.Success,
		Cache: &api.CacheStats{Paths: 7, Seconds: 42}})
	m := string(e.d.Metrics())
	for _, want := range []string{
		`nixda_cache_pushes_total{pool="kvm",result="ok"} 1`,
		`nixda_cache_push_paths_total{pool="kvm"} 7`,
		`nixda_cache_push_seconds_total{pool="kvm"} 42`,
		`nixda_builds_total{pool="kvm",outcome="success"} 1`,
	} {
		if !strings.Contains(m, want) {
			t.Errorf("metrics without %s:\n%s", want, m)
		}
	}
	if b := e.d.Status().Builds; len(b) != 0 {
		t.Fatalf("builds after the release %+v", b)
	}
}

func TestBootTimeout(t *testing.T) {
	e := newEnv(t, testConfig())
	e.d.Acquire(req(1))
	e.d.Tick(e.ctx)
	e.pr.setDown("i-1", true)
	e.d.ProbeBooting(e.ctx)
	e.c.add(6 * time.Minute)
	e.d.Acquire(req(1)) // the build still waits
	e.d.Tick(e.ctx)
	if len(e.p.terminated) != 1 || len(e.p.launched) != 2 {
		t.Fatalf("launched %v terminated %v", e.p.launched, e.p.terminated)
	}
}

func TestMonitorMarksLost(t *testing.T) {
	e := newEnv(t, testConfig())
	e.d.Acquire(req(1))
	e.boot()
	e.pr.setDown("i-1", true)
	e.monitor()
	e.monitor()
	if e.states()["ready"] != 1 {
		t.Fatalf("lost too early: %v", e.states())
	}
	e.monitor()
	if e.states()["lost"] != 1 {
		t.Fatalf("states %v", e.states())
	}
	e.d.Tick(e.ctx)
	if len(e.p.terminated) != 1 {
		t.Fatalf("terminated %v", e.p.terminated)
	}
}

func TestLaunchFailureBackoff(t *testing.T) {
	e := newEnv(t, testConfig())
	e.p.failWith = errors.New("api error")
	e.d.Acquire(req(1))
	e.d.Tick(e.ctx)
	e.d.Tick(e.ctx) // in the back-off: no second call
	if e.p.n != 0 {
		t.Fatal("launched despite the error")
	}
	e.p.failWith = nil
	e.c.add(6 * time.Second)
	e.d.Acquire(req(1))
	e.d.Tick(e.ctx)
	if len(e.p.launched) != 1 {
		t.Fatalf("launched %v", e.p.launched)
	}
}

func TestOperatorTerminate(t *testing.T) {
	e := newEnv(t, testConfig())
	e.d.Acquire(req(1))
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	if err := e.d.WorkerAction(r.Worker.ID, "terminate"); err != nil {
		t.Fatal(err)
	}
	e.d.Tick(e.ctx)
	if len(e.p.terminated) != 1 {
		t.Fatalf("terminated %v", e.p.terminated)
	}
	if v := e.d.Release(e.ctx, r.LeaseID, api.Failure); v.Verdict != api.Retry {
		t.Fatalf("verdict %+v", v)
	}
	if err := e.d.WorkerAction("w-nothing", "drain"); err == nil {
		t.Fatal("no error for an unknown worker")
	}
}

func TestAdopt(t *testing.T) {
	e := newEnv(t, testConfig())
	e.p.listed = []provider.Instance{{ID: "i-old", Pool: "kvm", Address: "10.0.9.9", HostKey: "k"},
		{ID: "i-foreign", Pool: "removed-pool", HostKey: "k"}, {ID: "i-nokey", Pool: "kvm", Address: "10.0.9.8"}}
	e.d.Adopt(e.ctx)
	e.d.ProbeBooting(e.ctx)
	if e.states()["ready"] != 1 || len(e.p.terminated) != 2 || e.p.terminated[0] != "i-foreign" ||
		e.p.terminated[1] != "i-nokey" {
		t.Fatalf("states %v terminated %v", e.states(), e.p.terminated)
	}
}

func TestMaxLifetime(t *testing.T) {
	e := newEnv(t, testConfig())
	e.d.Acquire(req(1))
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	e.c.add(13 * time.Hour)
	_ = e.d.Renew(r.LeaseID, api.RenewRequest{})
	e.d.Tick(e.ctx)
	if e.states()["draining"] != 1 {
		t.Fatalf("states %v", e.states())
	}
	e.d.Release(e.ctx, r.LeaseID, api.Success)
	e.d.Tick(e.ctx)
	if len(e.p.terminated) != 1 {
		t.Fatalf("terminated %v", e.p.terminated)
	}
}

func TestAPIOverSocket(t *testing.T) {
	cfg := testConfig()
	cfg.Socket = filepath.Join(t.TempDir(), "nixda.sock")
	e := newEnv(t, cfg)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- e.d.Serve(ctx) }()
	c := api.NewClient(cfg.Socket)
	var r api.AcquireResponse
	var err error
	for range 100 {
		if r, err = c.Acquire(ctx, req(1)); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil || r.Decision != api.Postpone {
		t.Fatalf("acquire: %+v %v", r, err)
	}
	e.boot()
	r, err = c.Acquire(ctx, req(1))
	if err != nil || r.Decision != api.Accept {
		t.Fatalf("acquire: %+v %v", r, err)
	}
	if err := c.Renew(ctx, r.LeaseID, api.RenewRequest{}); err != nil {
		t.Fatal(err)
	}
	if err := c.Renew(ctx, "l-unknown", api.RenewRequest{}); err == nil {
		t.Fatal("renew of an unknown lease")
	}
	if rel, err := c.Release(ctx, r.LeaseID, api.ReleaseRequest{Outcome: api.Success}); err != nil || rel.Verdict != "" {
		t.Fatalf("release: %+v %v", rel, err)
	}
	st, err := c.Status(ctx)
	if err != nil || len(st.Workers) != 1 || st.Pools[0].FreeSlots != 2 {
		t.Fatalf("status: %+v %v", st, err)
	}
	if err := c.WorkerAction(ctx, st.Workers[0].ID, "explode"); err == nil {
		t.Fatal("unknown action accepted")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestLostWorkerLeases(t *testing.T) {
	e := newEnv(t, testConfig())
	e.d.Acquire(req(1))
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	e.pr.setDown("i-1", true)
	for range 3 {
		e.monitor()
	}
	if err := e.d.Renew(r.LeaseID, api.RenewRequest{}); !errors.Is(err, ErrWorkerLost) {
		t.Fatalf("renew: %v", err)
	}
	e.d.Tick(e.ctx) // terminated; the lease stays, still lost
	if err := e.d.Renew(r.LeaseID, api.RenewRequest{}); !errors.Is(err, ErrWorkerLost) {
		t.Fatalf("renew after the termination: %v", err)
	}
	if v := e.d.Release(e.ctx, r.LeaseID, api.Failure); v.Verdict != api.Retry {
		t.Fatalf("verdict %+v", v)
	}
	if err := e.d.Renew(r.LeaseID, api.RenewRequest{}); !errors.Is(err, ErrUnknownLease) {
		t.Fatalf("renew after the release: %v", err)
	}
}

func TestRenewLostOverSocket(t *testing.T) {
	cfg := testConfig()
	cfg.Socket = filepath.Join(t.TempDir(), "nixda.sock")
	e := newEnv(t, cfg)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = e.d.Serve(ctx) }()
	e.d.Acquire(req(1))
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	if err := e.d.WorkerAction(r.Worker.ID, "terminate"); err != nil {
		t.Fatal(err)
	}
	c := api.NewClient(cfg.Socket)
	var err error
	for range 100 {
		if err = c.Renew(ctx, r.LeaseID, api.RenewRequest{}); !isDial(err) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !errors.Is(err, api.ErrWorkerLost) {
		t.Fatalf("renew: %v", err)
	}
	if err := c.Renew(ctx, "l-unknown", api.RenewRequest{}); err == nil || errors.Is(err, api.ErrWorkerLost) {
		t.Fatalf("renew of an unknown lease: %v", err)
	}
}

func isDial(err error) bool {
	var he *api.HTTPError
	return err != nil && !errors.As(err, &he)
}

func TestBootDataAndHostKey(t *testing.T) {
	cfg := testConfig()
	cfg.SSHPublicKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAICoordinator nixda"
	cfg.Pools[0].Cores = 8
	e := newEnv(t, cfg)
	e.p.noHostKey = true
	e.d.Acquire(req(1))
	e.boot()
	if len(e.p.specs) != 1 {
		t.Fatalf("specs %v", e.p.specs)
	}
	s := e.p.specs[0]
	b := s.Boot
	if b == nil {
		t.Fatal("no boot data")
	}
	if b.WorkerID != s.WorkerID || b.AuthorizedKey != cfg.SSHPublicKey || b.MaxJobs != 2 || b.Cores != 8 ||
		b.HeartbeatMaxAge.D() != 15*time.Minute {
		t.Fatalf("boot data %+v", b)
	}
	if want := e.c.now().Add(13 * time.Hour); !b.HardDeadline.Equal(want) {
		t.Fatalf("hard deadline %s, want %s (max lifetime + 1 h)", b.HardDeadline, want)
	}
	pub, err := sshkey.PublicOf([]byte(b.HostKey))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s.HostKey, pub) {
		t.Fatalf("spec host key %q does not match the private key (%q)", s.HostKey, pub)
	}
	// The daemon uses the public key of the boot data, because the provider returned none.
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	if r.Worker.HostKey != s.HostKey {
		t.Fatalf("worker host key %q, want %q", r.Worker.HostKey, s.HostKey)
	}
}

func TestBootDataWithCache(t *testing.T) {
	cfg := testConfig()
	cfg.SSHPublicKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAICoordinator nixda"
	cfg.Cache = &config.Cache{ReadURL: "https://cache.example", PublicKey: "nixda-1:AAAA"}
	e := newEnv(t, cfg)
	e.d.Acquire(req(1))
	e.d.Tick(e.ctx)
	if len(e.p.specs) != 1 || e.p.specs[0].Boot == nil {
		t.Fatalf("specs %+v", e.p.specs)
	}
	b := e.p.specs[0].Boot
	if !slices.Equal(b.Substituters, []string{"https://cache.example"}) ||
		!slices.Equal(b.TrustedPublicKeys, []string{"nixda-1:AAAA"}) {
		t.Fatalf("boot data %+v", b)
	}
}

func TestNoBootDataWithoutPublicKey(t *testing.T) {
	e := newEnv(t, testConfig()) // the static case: no sshPublicKey
	e.d.Acquire(req(1))
	e.d.Tick(e.ctx)
	if len(e.p.specs) != 1 || e.p.specs[0].Boot != nil {
		t.Fatalf("specs %+v", e.p.specs)
	}
}

func TestPermanentLaunchError(t *testing.T) {
	e := newEnv(t, testConfig())
	e.p.failWith = fmt.Errorf("%w: UnauthorizedOperation", provider.ErrPermanent)
	e.d.Acquire(req(1))
	e.d.Tick(e.ctx)
	ps := e.d.Status().Pools[0]
	if !strings.Contains(ps.Error, "UnauthorizedOperation") {
		t.Fatalf("pool status %+v", ps)
	}
	e.p.failWith = nil
	e.c.add(10 * time.Minute) // a normal back-off would be over
	e.d.Acquire(req(1))
	e.d.Tick(e.ctx)
	if len(e.p.launched) != 0 {
		t.Fatal("launched during the pause after a permanent error")
	}
	e.c.add(6 * time.Minute)
	e.d.Acquire(req(1))
	e.d.Tick(e.ctx)
	if len(e.p.launched) != 1 {
		t.Fatalf("launched %v after the pause", e.p.launched)
	}
	if ps := e.d.Status().Pools[0]; ps.Error != "" || ps.LastFailure != "" {
		t.Fatalf("the error stays after a success: %+v", ps)
	}
}

func TestSpotNoticeDrains(t *testing.T) {
	e := newEnv(t, testConfig())
	e.d.Acquire(req(1))
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	stop := e.c.now().Add(2 * time.Minute)
	e.pr.setReport("i-1", api.HeartbeatReport{InstanceAction: &api.SpotAction{Action: "terminate", Time: stop}})
	e.monitor()
	w := e.d.Status().Workers[0]
	if w.State != string(Draining) || !strings.Contains(w.Reason, "spot interruption notice") {
		t.Fatalf("worker %+v", w)
	}
	// No new builds on it; the running build continues (its lease renews) until the worker goes away.
	mustDecision(t, e.d.Acquire(req(2)), api.Postpone)
	if err := e.d.Renew(r.LeaseID, api.RenewRequest{}); err != nil {
		t.Fatalf("renew: %v", err)
	}
	// The build fails when the worker stops: retry, and a new worker starts for the moved build.
	if v := e.d.Release(e.ctx, r.LeaseID, api.Failure); v.Verdict != api.Retry {
		t.Fatalf("verdict %+v", v)
	}
	e.d.Tick(e.ctx)
	if len(e.p.terminated) != 1 || len(e.p.launched) != 2 {
		t.Fatalf("launched %v, terminated %v", e.p.launched, e.p.terminated)
	}
}

func TestSpotNoticeAtReleaseGivesRetry(t *testing.T) {
	e := newEnv(t, testConfig())
	e.d.Acquire(req(1))
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	// The notice comes between two heartbeats; the check after the failure sees it.
	e.pr.setReport("i-1", api.HeartbeatReport{InstanceAction: &api.SpotAction{Action: "terminate",
		Time: e.c.now().Add(time.Minute)}})
	if v := e.d.Release(e.ctx, r.LeaseID, api.Failure); v.Verdict != api.Retry {
		t.Fatalf("verdict %+v, want retry", v)
	}
	if s := e.states(); s["draining"] != 1 {
		t.Fatalf("states %v, want the worker in draining", s)
	}
}

func TestRebalanceDrains(t *testing.T) {
	e := newEnv(t, testConfig())
	e.d.Acquire(req(1))
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	now := e.c.now()
	e.pr.setReport("i-1", api.HeartbeatReport{Rebalance: &now})
	e.monitor()
	if w := e.d.Status().Workers[0]; w.State != string(Draining) || w.Reason != "spot rebalance recommendation" {
		t.Fatalf("worker %+v", w)
	}
	// A failure on a draining worker gives retry (plans/08 §3): the build moves to a worker without the risk.
	if v := e.d.Release(e.ctx, r.LeaseID, api.Failure); v.Verdict != api.Retry {
		t.Fatalf("verdict %+v", v)
	}
}

func TestParseReport(t *testing.T) {
	for in, want := range map[string]bool{"": false, "\n": false,
		`{"instanceAction":{"action":"terminate","time":"2026-12-11T20:52:45Z"}}`: true} {
		r, err := ParseReport([]byte(in))
		if err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		if (r.InstanceAction != nil) != want {
			t.Fatalf("%q: %+v", in, r)
		}
	}
	if _, err := ParseReport([]byte("not json")); err == nil {
		t.Fatal("no error for garbage")
	}
}

type fakeLocks struct{ held bool }

func (f *fakeLocks) Held([]string) bool { return f.held }

// localConfig: the pool local (the host, one slot) before the cloud pool kvm (plans/12 §2.2).
func localConfig() *config.Config {
	c := testConfig()
	c.Pools = append([]config.Pool{{Name: "local", Provider: config.ProviderLocal, System: "x86_64-linux",
		Features: []string{"kvm", "nixos-test"}}}, c.Pools...)
	c.Pools[1].MaxJobs = 1
	c.Defaults()
	return c
}

func willing(i int, f ...string) api.AcquireRequest {
	r := reqF(i, f...)
	r.AmWilling = true
	return r
}

func newLocalEnv(t *testing.T) (*env, *fakeLocks) {
	e := newEnv(t, localConfig())
	l := &fakeLocks{}
	e.d.Locks = l
	return e, l
}

func localLeases(e *env) int {
	for _, w := range e.d.Status().Workers {
		if w.Pool == "local" {
			return len(w.Leases)
		}
	}
	return -1
}

func TestLocalPoolFirstThenOverflow(t *testing.T) {
	e, _ := newLocalEnv(t)
	if s := e.states(); s["ready"] != 1 {
		t.Fatalf("states %v: the host is one ready worker", s)
	}
	r := mustDecision(t, e.d.Acquire(willing(1, "kvm")), api.Local)
	if r.LeaseID == "" || r.Worker != nil {
		t.Fatalf("response %+v", r)
	}
	// The local slot is full: the next build waits for the pool kvm, which launches a worker.
	mustDecision(t, e.d.Acquire(willing(2, "kvm")), api.Postpone)
	e.boot()
	if len(e.p.launched) != 1 {
		t.Fatalf("launched %v", e.p.launched)
	}
	mustDecision(t, e.d.Acquire(willing(2, "kvm")), api.Accept)
}

func TestLocalNeedsAmWilling(t *testing.T) {
	e, _ := newLocalEnv(t)
	// The connection of nix-daemon has no free local slot: the build goes to the next pool.
	mustDecision(t, e.d.Acquire(reqF(1, "kvm")), api.Postpone)
	if localLeases(e) != 0 {
		t.Fatal("a local lease without amWilling")
	}
	e.boot()
	mustDecision(t, e.d.Acquire(reqF(1, "kvm")), api.Accept)
}

func TestOnlyLocalPool(t *testing.T) {
	cfg := localConfig()
	cfg.Pools = cfg.Pools[:1]
	e := newEnv(t, cfg)
	e.d.Locks = &fakeLocks{}
	mustDecision(t, e.d.Acquire(reqF(1, "kvm")), api.Postpone) // no free slot in the connection: ask again
	mustDecision(t, e.d.Acquire(willing(2, "big-parallel")), api.Decline)
	mustDecision(t, e.d.Acquire(willing(1, "kvm")), api.Local)
	mustDecision(t, e.d.Acquire(willing(3, "kvm")), api.Postpone)
	e.d.Tick(e.ctx)
	if len(e.p.launched) != 0 {
		t.Fatalf("launched %v for the pool local", e.p.launched)
	}
}

func TestLocalLeaseEndsWithTheLocks(t *testing.T) {
	e, locks := newLocalEnv(t)
	mustDecision(t, e.d.Acquire(willing(1, "kvm")), api.Local)
	// Without the locks, the lease stays for the grace time.
	e.c.add(LocalLeaseGrace / 2)
	e.d.Tick(e.ctx)
	if localLeases(e) != 1 {
		t.Fatal("the lease ended in the grace time")
	}
	// The build runs: nix-daemon holds the locks, longer than the lease timeout.
	locks.held = true
	for range 10 {
		e.c.add(time.Minute)
		e.d.Tick(e.ctx)
	}
	if localLeases(e) != 1 {
		t.Fatal("the lease ended while the build runs")
	}
	locks.held = false
	e.c.add(time.Second)
	e.d.Tick(e.ctx)
	if localLeases(e) != 0 {
		t.Fatal("the lease did not end after the build")
	}
	mustDecision(t, e.d.Acquire(willing(2, "kvm")), api.Local)
}

// A local lease without the output locks: nix-daemon had no free build slot after the decline (builds that nixda
// does not count fill its slots). It asks again later; this time the build goes to the next pool (plans/12 §2.2).
func TestLocalBuildThatDidNotStartGoesToTheNextPool(t *testing.T) {
	e, _ := newLocalEnv(t)
	mustDecision(t, e.d.Acquire(willing(1, "kvm")), api.Local)
	e.c.add(LocalLeaseGrace + time.Second)
	e.d.Tick(e.ctx)
	if localLeases(e) != 0 {
		t.Fatal("the lease did not end after the grace time")
	}
	mustDecision(t, e.d.Acquire(willing(1, "kvm")), api.Postpone)
	e.boot()
	mustDecision(t, e.d.Acquire(willing(1, "kvm")), api.Accept)
	// Other builds still go to the host first.
	mustDecision(t, e.d.Acquire(willing(2, "kvm")), api.Local)
}

func TestLocalSkipExpires(t *testing.T) {
	e, _ := newLocalEnv(t)
	mustDecision(t, e.d.Acquire(willing(1, "kvm")), api.Local)
	e.c.add(LocalLeaseGrace + time.Second)
	e.d.Tick(e.ctx)
	e.c.add(LocalSkipTime)
	e.d.Tick(e.ctx)
	mustDecision(t, e.d.Acquire(willing(1, "kvm")), api.Local)
}

// A local build that took the locks (it ran) gets the host again when nix-daemon asks again for it.
func TestLocalBuildThatRanStaysLocal(t *testing.T) {
	e, locks := newLocalEnv(t)
	mustDecision(t, e.d.Acquire(willing(1, "kvm")), api.Local)
	locks.held = true
	e.c.add(time.Second)
	e.d.Tick(e.ctx)
	locks.held = false
	e.c.add(LocalLeaseGrace)
	e.d.Tick(e.ctx)
	if localLeases(e) != 0 {
		t.Fatal("the lease did not end after the build")
	}
	mustDecision(t, e.d.Acquire(willing(1, "kvm")), api.Local)
}

// Without another pool, the build stays on the host.
func TestLocalSkipNeedsAnotherPool(t *testing.T) {
	cfg := localConfig()
	cfg.Pools = cfg.Pools[:1]
	e := newEnv(t, cfg)
	e.d.Locks = &fakeLocks{}
	mustDecision(t, e.d.Acquire(willing(1, "kvm")), api.Local)
	e.c.add(LocalLeaseGrace + time.Second)
	e.d.Tick(e.ctx)
	mustDecision(t, e.d.Acquire(willing(1, "kvm")), api.Local)
}

func TestLocalWorkerIsNotProbedOrCounted(t *testing.T) {
	cfg := localConfig()
	cfg.Limits.MaxWorkers = 1
	e := newEnv(t, cfg)
	e.d.Locks = &fakeLocks{held: true}
	e.pr.setDown("local", true)
	for range 5 {
		e.monitor()
	}
	e.c.add(24 * time.Hour) // longer than the idle timeout and the maximum lifetime
	e.d.Tick(e.ctx)
	if s := e.states(); s["ready"] != 1 || len(e.p.terminated) != 0 {
		t.Fatalf("states %v, terminated %v: the host stays ready", s, e.p.terminated)
	}
	// The global limit of workers does not count the host.
	mustDecision(t, e.d.Acquire(willing(1, "kvm")), api.Local)
	mustDecision(t, e.d.Acquire(willing(2, "kvm")), api.Postpone)
	e.d.Tick(e.ctx)
	if len(e.p.launched) != 1 {
		t.Fatalf("launched %v", e.p.launched)
	}
}

func TestOlderBuildGetsTheFreeLocalSlot(t *testing.T) {
	e, locks := newLocalEnv(t)
	locks.held = true
	mustDecision(t, e.d.Acquire(willing(0, "kvm")), api.Local)
	mustDecision(t, e.d.Acquire(willing(1, "kvm")), api.Postpone)
	e.c.add(time.Second)
	mustDecision(t, e.d.Acquire(willing(2, "kvm")), api.Postpone)
	e.c.add(LocalLeaseGrace)
	locks.held = false
	e.d.Tick(e.ctx) // the local build is done
	// 2 asks first, but 1 is older and can also take the local slot.
	mustDecision(t, e.d.Acquire(willing(2, "kvm")), api.Postpone)
	mustDecision(t, e.d.Acquire(willing(1, "kvm")), api.Local)
}
