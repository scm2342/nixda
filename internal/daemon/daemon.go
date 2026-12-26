// Package daemon is the nixda daemon (nixda serve): the pools, the queue, the leases of the build hook, the worker
// lifecycle, the worker monitor (plans/02 §4, §5; plans/08 §3, §4).
package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/scm2342/nixda/internal/api"
	"github.com/scm2342/nixda/internal/bootdata"
	"github.com/scm2342/nixda/internal/config"
	"github.com/scm2342/nixda/internal/provider"
	"github.com/scm2342/nixda/internal/sshkey"
)

// PermanentPause is the pause after a permanent launch error (plans/09 §2.1).
const PermanentPause = 15 * time.Minute

// LocalLeaseGrace is the minimum time of a local lease (plans/12 §2.2): between "decline" and the local build,
// nix-daemon releases the output locks for a short time.
const LocalLeaseGrace = 10 * time.Second

// LocalSkipTime: after a local lease without the output locks (nix-daemon had no free build slot), the next requests
// of the same build skip the pool local for this time (plans/12 §2.2).
const LocalSkipTime = 30 * time.Minute

// State is the state of a worker (plans/02 §5).
type State string

// The states. A worker that is gone is removed from the list.
const (
	Booting     State = "booting"
	Ready       State = "ready"
	Draining    State = "draining"
	Terminating State = "terminating"
	Lost        State = "lost"
)

// Prober checks a worker and writes its heartbeat (ssh … nixda worker heartbeat). The report has the spot events
// of a cloud worker.
type Prober interface {
	Heartbeat(ctx context.Context, inst provider.Instance) (api.HeartbeatReport, error)
}

type worker struct {
	id        string
	pool      *config.Pool
	inst      provider.Instance
	state     State
	reason    string
	leases    map[string]bool
	created   time.Time
	lastBusy  time.Time
	heartbeat time.Time
	failures  int
	probing   bool
	lastProbe time.Time
}

type lease struct {
	id, worker, drv  string
	created, expires time.Time
	// lost: the worker of the lease is lost; the renewal tells the hook to stop the build and move it.
	lost bool
	// local: a lease of the pool local; it ends when no process holds the output locks (locks).
	local bool
	locks []string
	// held: nix-daemon held the output locks at least once (the local build started).
	held bool
	// phase of the build (plans/13 §2.4), and its start.
	phase      string
	phaseSince time.Time
}

type entry struct {
	// pool is the pool for the demand: the first pool of the build that can launch workers.
	drv, pool   string
	first, last time.Time
	// pools are the names of all pools that can take the build.
	pools []string
}

type poolState struct {
	launching   int
	nextLaunch  time.Time
	backoff     time.Duration
	lastFailure string
	// permanent is the message of a permanent launch error; empty after a success.
	permanent string
	// limited is the reason why a cost guard stops the launches of the pool (empty: no limit).
	limited string
}

// Daemon is the state of nixda serve.
type Daemon struct {
	cfg       *config.Config
	now       func() time.Time
	providers map[string]provider.Provider
	prober    Prober
	log       *slog.Logger
	// Locks tells if nix-daemon holds the output locks of a local build (ProcLocks in production).
	Locks LockWatcher
	kick  chan struct{}

	mu      sync.Mutex
	workers map[string]*worker
	leases  map[string]*lease
	queue   map[string]*entry
	// skipLocal: builds whose local lease ended without the output locks, and the time until which their requests
	// skip the pool local (LocalSkipTime).
	skipLocal map[string]time.Time
	// released: the leases that the hook released, and the time of the release. A renewal that was on the way
	// during the release must not restore them. Kept for LeaseTimeout.
	released map[string]time.Time
	pools    map[string]*poolState
	usage    usage
	usageAt  time.Time
	// The metrics (counters) and the spot prices (USD per hour, by instance type).
	counters map[metricKey]float64
	prices   map[string]float64
	pricesAt time.Time
}

// New returns a daemon. now is the clock (time.Now in production).
func New(cfg *config.Config, providers map[string]provider.Provider, prober Prober, now func() time.Time,
	log *slog.Logger) *Daemon {
	d := &Daemon{cfg: cfg, now: now, providers: providers, prober: prober, log: log, kick: make(chan struct{}, 1),
		workers: map[string]*worker{}, leases: map[string]*lease{}, queue: map[string]*entry{},
		skipLocal: map[string]time.Time{}, released: map[string]time.Time{},
		pools: map[string]*poolState{}, Locks: ProcLocks("/proc/locks")}
	for i, p := range cfg.Pools {
		d.pools[p.Name] = &poolState{}
		if p.Local() {
			// The host: always ready, no heartbeat, never launched or terminated (plans/12 §2.2).
			w := d.addWorker(&cfg.Pools[i], provider.Instance{ID: "local", Pool: p.Name, Address: "localhost"}, "local")
			w.state = Ready
		}
	}
	return d
}

func newID(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}

func (d *Daemon) pool(name string) *config.Pool {
	for i := range d.cfg.Pools {
		if d.cfg.Pools[i].Name == name {
			return &d.cfg.Pools[i]
		}
	}
	return nil
}

func (d *Daemon) wake() {
	select {
	case d.kick <- struct{}{}:
	default:
	}
}

// Adopt reads the VMs of all providers (after a start of the daemon) and adds them as booting: the boot probe makes
// them ready, or they are removed after the boot timeout. VMs of an unknown pool and VMs without a host key are
// terminated.
func (d *Daemon) Adopt(ctx context.Context) {
	for name, p := range d.providers {
		insts, err := p.List(ctx)
		if err != nil {
			d.log.Error("list the VMs", "provider", name, "err", err)
			continue
		}
		for _, inst := range insts {
			pool := d.pool(inst.Pool)
			reason := ""
			switch {
			case pool == nil || pool.Provider != name:
				reason = "the pool is unknown"
			case inst.HostKey == "":
				reason = "it has no host key (no trust on first use)"
			}
			if reason != "" {
				d.log.Warn("terminate a VM", "instance", inst.ID, "pool", inst.Pool, "reason", reason)
				if err := p.Terminate(ctx, inst.ID); err != nil {
					d.log.Error("terminate", "instance", inst.ID, "err", err)
				}
				continue
			}
			d.mu.Lock()
			d.addWorker(pool, inst, newID("w-"))
			d.mu.Unlock()
		}
	}
}

func (d *Daemon) addWorker(pool *config.Pool, inst provider.Instance, id string) *worker {
	now := d.now()
	w := &worker{id: id, pool: pool, inst: inst, state: Booting, leases: map[string]bool{}, created: now,
		lastBusy: now}
	if !inst.Created.IsZero() && inst.Created.Before(now) {
		w.created = inst.Created
	}
	d.workers[w.id] = w
	d.log.Info("worker added", "worker", w.id, "pool", pool.Name, "instance", inst.ID, "address", inst.Address)
	return w
}

// candidates returns the pools that can take the build, in the order of the configuration (plans/12 §2.2). The pool
// local takes a build only when the connection of nix-daemon has a free local slot (amWilling). local is true when a
// pool local matches the build.
func (d *Daemon) candidates(req api.AcquireRequest) (ps []*config.Pool, local bool) {
	for i := range d.cfg.Pools {
		p := &d.cfg.Pools[i]
		if !p.Matches(req.System, req.Features) {
			continue
		}
		if p.Local() {
			local = true
			if !req.AmWilling {
				continue
			}
		}
		ps = append(ps, p)
	}
	if until, ok := d.skipLocal[req.DrvPath]; ok && d.now().Before(until) &&
		slices.ContainsFunc(ps, func(p *config.Pool) bool { return !p.Local() }) {
		ps = slices.DeleteFunc(ps, func(p *config.Pool) bool { return p.Local() })
	}
	return ps, local
}

// olderWaits tells if an older build in the queue (asked again recently) can also take the pool: it gets the free
// slot first. Locked.
func (d *Daemon) olderWaits(e *entry, pool string, now time.Time) bool {
	stale := d.cfg.Intervals.QueueStale.D()
	for _, o := range d.queue {
		if o != e && o.first.Before(e.first) && now.Sub(o.last) <= stale && slices.Contains(o.pools, pool) {
			return true
		}
	}
	return false
}

// Acquire is the request of the build hook for a slot. The build goes to the first pool that takes it and has a
// free slot (plans/12 §2.2).
func (d *Daemon) Acquire(req api.AcquireRequest) api.AcquireResponse {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	cands, local := d.candidates(req)
	if len(cands) == 0 {
		if local {
			// Only the pool local takes the build, and the connection has no free slot: nix-daemon asks again.
			return api.AcquireResponse{Decision: api.Postpone}
		}
		return api.AcquireResponse{Decision: api.Decline, Reason: fmt.Sprintf(
			"no pool of nixda builds %s with the features [%s]", req.System, strings.Join(req.Features, " "))}
	}
	// The demand goes to the first pool that can launch workers.
	home := cands[0]
	for _, p := range cands {
		if !p.Local() {
			home = p
			break
		}
	}
	e := d.queue[req.DrvPath]
	if e == nil || e.pool != home.Name {
		e = &entry{drv: req.DrvPath, pool: home.Name, first: now}
		d.queue[req.DrvPath] = e
	}
	e.last = now
	e.pools = e.pools[:0]
	for _, p := range cands {
		e.pools = append(e.pools, p.Name)
	}
	for _, p := range cands {
		if d.olderWaits(e, p.Name, now) {
			continue
		}
		if w := d.freeWorker(p.Name); w != nil {
			return d.grant(req, p, w, now)
		}
	}
	d.wake()
	return api.AcquireResponse{Decision: api.Postpone, Reason: d.pools[home.Name].limited}
}

// grant gives the build a slot of the worker w. Locked.
func (d *Daemon) grant(req api.AcquireRequest, pool *config.Pool, w *worker, now time.Time) api.AcquireResponse {
	l := &lease{id: newID("l-"), worker: w.id, drv: req.DrvPath, created: now,
		expires: now.Add(d.cfg.Intervals.LeaseTimeout.D()), local: pool.Local()}
	if l.local {
		var err error
		if l.locks, err = LockFiles(req.DrvPath); err != nil {
			d.log.Warn("the output locks of a local build are unknown; the lease ends after the grace time",
				"drv", req.DrvPath, "err", err)
		}
	}
	d.leases[l.id] = l
	w.leases[l.id] = true
	w.lastBusy = now
	delete(d.queue, req.DrvPath)
	d.log.Info("lease", "lease", l.id, "worker", w.id, "drv", req.DrvPath, "attempt", req.Attempt)
	if l.local {
		return api.AcquireResponse{Decision: api.Local, LeaseID: l.id}
	}
	return api.AcquireResponse{Decision: api.Accept, LeaseID: l.id, Worker: &api.WorkerRef{
		ID:       w.id,
		StoreURI: "ssh-ng://" + d.cfg.WorkerUser + "@" + w.inst.Address,
		HostKey:  w.inst.HostKey,
		System:   pool.System,
		Features: pool.Features,
	}}
}

// freeWorker returns the ready worker of the pool with a free slot and the most leases (so that other workers can go
// idle); for equal leases the oldest one.
func (d *Daemon) freeWorker(pool string) *worker {
	var best *worker
	for _, w := range d.workers {
		if w.pool.Name != pool || w.state != Ready || len(w.leases) >= w.pool.MaxJobs {
			continue
		}
		if best == nil || len(w.leases) > len(best.leases) ||
			(len(w.leases) == len(best.leases) && w.created.Before(best.created)) {
			best = w
		}
	}
	return best
}

// ErrUnknownLease is returned for a lease that does not exist (any more). The hook continues its build: after a
// restart, the daemon does not know the leases of the running builds.
var ErrUnknownLease = errors.New("unknown lease")

// ErrWorkerLost is returned by Renew when the worker of the lease is lost: the hook stops the build and moves it.
var ErrWorkerLost = errors.New("the worker of the lease is lost")

// Renew extends a lease.
func (d *Daemon) Renew(id string, from api.RenewRequest) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	l := d.leases[id]
	if l == nil {
		return d.restore(id, from)
	}
	if l.lost {
		return ErrWorkerLost
	}
	l.expires = d.now().Add(d.cfg.Intervals.LeaseTimeout.D())
	l.setPhase(from.Phase, d.now())
	return nil
}

func (l *lease) setPhase(p string, now time.Time) {
	if p != "" && p != l.phase {
		l.phase, l.phaseSince = p, now
	}
}

// ReleaseWith ends a lease with the report of the hook: it writes one log line for the build and counts the copy to
// the cache (plans/13 §2.4).
func (d *Daemon) ReleaseWith(ctx context.Context, id string, req api.ReleaseRequest) api.ReleaseResponse {
	d.mu.Lock()
	pool := "-"
	l := d.leases[id]
	if l != nil {
		if w := d.workers[l.worker]; w != nil {
			pool = w.pool.Name
		}
	}
	args := []any{"lease", id, "pool", pool, "outcome", req.Outcome}
	if l != nil {
		args = append(args, "worker", l.worker, "drv", l.drv, "duration", d.now().Sub(l.created).Round(time.Second))
	}
	if c := req.Cache; c != nil {
		result := "ok"
		if c.Failed {
			result = "failed"
		}
		d.inc("nixda_cache_pushes_total", "pool", pool, "result", result)
		d.add("nixda_cache_push_paths_total", float64(c.Paths), "pool", pool)
		d.add("nixda_cache_push_seconds_total", c.Seconds, "pool", pool)
		args = append(args, "cachePaths", c.Paths, "cacheTime", time.Duration(c.Seconds*float64(time.Second)).Round(time.Second))
		if c.Failed {
			args = append(args, "cacheFailed", true)
		}
	}
	d.mu.Unlock()
	d.log.Info("build done", args...)
	return d.Release(ctx, id, req.Outcome)
}

// restore makes a lease again that the daemon does not know: it expired while the hook still builds, or the daemon
// started again during the build. Without it, the worker has no lease, and the pool manager terminates it under the
// build after the idle timeout (plans/12 §6). Locked.
func (d *Daemon) restore(id string, from api.RenewRequest) error {
	if _, ok := d.released[id]; ok || from.Worker == "" {
		return ErrUnknownLease
	}
	w := d.workers[from.Worker]
	if w == nil || w.pool.Local() {
		// After a start, the comparison with the cloud adopts the worker; the next renewal restores the lease.
		return ErrUnknownLease
	}
	switch w.state {
	case Lost, Terminating:
		return ErrWorkerLost
	}
	now := d.now()
	d.leases[id] = &lease{id: id, worker: w.id, drv: from.DrvPath, created: now,
		expires: now.Add(d.cfg.Intervals.LeaseTimeout.D())}
	d.leases[id].setPhase(from.Phase, now)
	w.leases[id] = true
	w.lastBusy = now
	if len(w.leases) > w.pool.MaxJobs {
		d.log.Warn("lease restored; the worker has more builds than slots", "lease", id, "worker", w.id,
			"drv", from.DrvPath, "builds", len(w.leases), "slots", w.pool.MaxJobs)
	} else {
		d.log.Info("lease restored", "lease", id, "worker", w.id, "drv", from.DrvPath)
	}
	return nil
}

// Release ends a lease. For a failure, it checks the worker and tells the hook whether to build again elsewhere.
func (d *Daemon) Release(ctx context.Context, id string, outcome api.Outcome) api.ReleaseResponse {
	d.mu.Lock()
	pool := "-"
	if l := d.leases[id]; l != nil {
		if w := d.workers[l.worker]; w != nil {
			pool = w.pool.Name
		}
	}
	d.inc("nixda_builds_total", "pool", pool, "outcome", string(outcome))
	d.mu.Unlock()
	r := d.release(ctx, id, outcome)
	if r.Verdict == api.Retry {
		d.mu.Lock()
		d.inc("nixda_build_retries_total", "pool", pool)
		d.mu.Unlock()
	}
	return r
}

func (d *Daemon) release(ctx context.Context, id string, outcome api.Outcome) api.ReleaseResponse {
	d.mu.Lock()
	l := d.leases[id]
	if l == nil {
		d.mu.Unlock()
		if outcome == api.Failure {
			return api.ReleaseResponse{Verdict: api.Retry, Reason: "the lease expired"}
		}
		return api.ReleaseResponse{}
	}
	delete(d.leases, id)
	d.released[id] = d.now()
	w := d.workers[l.worker]
	if w != nil {
		delete(w.leases, id)
		w.lastBusy = d.now()
	}
	if l.lost && outcome == api.Failure {
		d.mu.Unlock()
		return api.ReleaseResponse{Verdict: api.Retry, Reason: "the worker is lost"}
	}
	if outcome == api.Success {
		d.mu.Unlock()
		d.wake()
		return api.ReleaseResponse{}
	}
	if w == nil {
		d.mu.Unlock()
		return api.ReleaseResponse{Verdict: api.Retry, Reason: "the worker is gone"}
	}
	switch w.state {
	case Lost, Draining, Terminating:
		reason := fmt.Sprintf("the worker is %s", w.state)
		if w.reason != "" {
			reason += " (" + w.reason + ")"
		}
		d.mu.Unlock()
		return api.ReleaseResponse{Verdict: api.Retry, Reason: reason}
	}
	inst := w.inst
	d.mu.Unlock()

	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	rep, err := d.prober.Heartbeat(pctx, inst)
	cancel()
	d.mu.Lock()
	defer d.mu.Unlock()
	if err == nil && rep.InstanceAction != nil {
		// The worker stops soon: the failure comes from the interruption, not from the build (plans/02 §3.2).
		if w := d.workers[l.worker]; w != nil {
			d.spotEvents(w, rep)
		}
		d.wake()
		return api.ReleaseResponse{Verdict: api.Retry, Reason: "the worker has a spot interruption notice"}
	}
	if err != nil {
		if w := d.workers[l.worker]; w != nil && (w.state == Ready || w.state == Booting) {
			d.setState(w, Lost, "no answer after a failed build: "+err.Error())
		}
		d.wake()
		return api.ReleaseResponse{Verdict: api.Retry, Reason: "the worker does not answer"}
	}
	d.wake()
	return api.ReleaseResponse{Verdict: api.Final}
}

func (d *Daemon) setState(w *worker, s State, reason string) {
	if w.state == s {
		return
	}
	d.log.Info("worker state", "worker", w.id, "from", string(w.state), "to", string(s), "reason", reason)
	if s == Lost {
		d.inc("nixda_workers_lost_total", "pool", w.pool.Name)
	}
	w.state, w.reason = s, reason
	if s == Lost {
		for id := range w.leases {
			if l := d.leases[id]; l != nil {
				l.lost = true
			}
		}
	}
}

type action struct {
	launch    *config.Pool
	terminate *worker
}

// Tick runs one round of the pool manager: expired leases and queue entries, idle and old workers, terminations,
// launches. The cloud calls run outside the lock.
func (d *Daemon) Tick(ctx context.Context) {
	acts := d.plan()
	for _, a := range acts {
		if a.terminate != nil {
			d.terminate(ctx, a.terminate)
		} else {
			d.launch(ctx, a.launch)
		}
	}
}

func (d *Daemon) plan() []action {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	var acts []action
	d.account(now)
	for drv, until := range d.skipLocal {
		if !now.Before(until) {
			delete(d.skipLocal, drv)
		}
	}
	for id, at := range d.released {
		if now.Sub(at) > d.cfg.Intervals.LeaseTimeout.D() {
			delete(d.released, id)
		}
	}
	for id, l := range d.leases {
		if l.local {
			if d.Locks.Held(l.locks) {
				l.held = true
				l.expires = now.Add(d.cfg.Intervals.LeaseTimeout.D())
				continue
			}
			if now.Sub(l.created) < LocalLeaseGrace {
				l.expires = now.Add(d.cfg.Intervals.LeaseTimeout.D())
				continue
			}
			outcome := "local"
			if l.held {
				d.log.Info("local build done", "lease", id, "drv", l.drv)
			} else {
				// No output locks for the whole lease: in most cases nix-daemon had no free build slot after the
				// decline (builds that nixda does not count fill them), and it asks again later. Then the build
				// goes to the next pool (plans/12 §2.2). A very short build can also end between two ticks.
				outcome = "no-locks"
				d.skipLocal[l.drv] = now.Add(LocalSkipTime)
				d.log.Info("local lease without the output locks; the next request of the build skips the pool local",
					"lease", id, "drv", l.drv)
			}
			delete(d.leases, id)
			if w := d.workers[l.worker]; w != nil {
				d.inc("nixda_builds_total", "pool", w.pool.Name, "outcome", outcome)
				delete(w.leases, id)
				w.lastBusy = now
			}
			continue
		}
		if now.After(l.expires) {
			d.log.Warn("lease expired", "lease", id, "worker", l.worker, "drv", l.drv)
			delete(d.leases, id)
			if w := d.workers[l.worker]; w != nil {
				delete(w.leases, id)
			}
		}
	}
	for drv, e := range d.queue {
		if now.Sub(e.last) > d.cfg.Intervals.QueueExpire.D() {
			delete(d.queue, drv)
		}
	}
	active := map[string]int{}
	for _, w := range d.workers {
		if w.state == Booting || w.state == Ready {
			active[w.pool.Name]++
		}
	}
	for _, w := range d.sortedWorkers() {
		p := w.pool
		if p.Local() {
			continue // the host is always ready
		}
		switch w.state {
		case Ready:
			if now.Sub(w.created) > p.MaxLifetime.D() {
				d.setState(w, Draining, "maximum lifetime")
				active[p.Name]--
			} else if len(w.leases) == 0 && now.Sub(w.lastBusy) > p.IdleTimeout.D() && active[p.Name] > p.MinWorkers {
				d.setState(w, Draining, "idle")
				active[p.Name]--
			}
		case Booting:
			if now.Sub(w.created) > p.BootTimeout.D() {
				d.setState(w, Terminating, "boot timeout")
				active[p.Name]--
				acts = append(acts, action{terminate: w})
				continue
			}
		case Lost:
			d.setState(w, Terminating, w.reason)
			acts = append(acts, action{terminate: w})
			continue
		}
		if w.state == Draining && len(w.leases) == 0 {
			d.setState(w, Terminating, w.reason)
			acts = append(acts, action{terminate: w})
		}
	}
	total, vcpus := 0, 0
	for _, w := range d.workers {
		if (w.state == Booting || w.state == Ready) && !w.pool.Local() {
			total++
		}
		if w.pool.Cloud() && w.state != Lost {
			if v := config.InstanceVCPUs(w.inst.Type); v > 0 {
				vcpus += v
			} else {
				vcpus += w.pool.MaxVCPUs()
			}
		}
	}
	for i := range d.cfg.Pools {
		vcpus += d.pools[d.cfg.Pools[i].Name].launching * d.cfg.Pools[i].MaxVCPUs()
	}
	for i := range d.cfg.Pools {
		p := &d.cfg.Pools[i]
		ps := d.pools[p.Name]
		total += ps.launching
		if p.Local() || now.Before(ps.nextLaunch) {
			continue
		}
		demand, capacity := 0, ps.launching*p.MaxJobs
		for _, e := range d.queue {
			if e.pool == p.Name {
				demand++
			}
		}
		for _, w := range d.workers {
			if w.pool.Name != p.Name {
				continue
			}
			switch w.state {
			case Ready:
				capacity += p.MaxJobs - len(w.leases)
			case Booting:
				capacity += p.MaxJobs
			}
		}
		n := 0
		if demand > capacity {
			n = (demand - capacity + p.MaxJobs - 1) / p.MaxJobs
		}
		if have := active[p.Name] + ps.launching; have+n < p.MinWorkers {
			n = p.MinWorkers - have
		}
		if room := p.MaxWorkers - active[p.Name] - ps.launching; n > room {
			n = room
		}
		if max := d.cfg.Limits.MaxWorkers; max > 0 && total+n > max {
			n = max - total
		}
		pl := poolLimit{static: !p.Cloud(), vcpus: p.MaxVCPUs()}
		ps.limited = ""
		for range max(n, 0) {
			if r := d.limit(pl, vcpus); r != "" {
				if ps.limited == "" {
					d.log.Warn("cost guard: no new worker", "pool", p.Name, "reason", r)
				}
				ps.limited = r
				break
			}
			ps.launching++
			total++
			vcpus += pl.vcpus
			acts = append(acts, action{launch: p})
		}
	}
	return acts
}

func (d *Daemon) sortedWorkers() []*worker {
	l := make([]*worker, 0, len(d.workers))
	for _, w := range d.workers {
		l = append(l, w)
	}
	sort.Slice(l, func(i, j int) bool { return l[i].created.Before(l[j].created) })
	return l
}

// launchSpec makes the request for a new worker: a new host key, and the boot data (plans/04 §4). Without the public
// key of the coordinator there is no boot data (enough for the static provider).
func (d *Daemon) launchSpec(p *config.Pool, id string) (provider.LaunchSpec, error) {
	spec := provider.LaunchSpec{Pool: *p, WorkerID: id}
	if d.cfg.SSHPublicKey == "" {
		return spec, nil
	}
	key, err := sshkey.Ed25519(id)
	if err != nil {
		return spec, err
	}
	spec.HostKey = key.Public
	spec.Boot = &bootdata.Data{Version: bootdata.Version, WorkerID: id, HostKey: string(key.Private),
		AuthorizedKey: d.cfg.SSHPublicKey, MaxJobs: p.MaxJobs, Cores: p.Cores, HeartbeatMaxAge: p.HeartbeatMaxAge,
		HardDeadline: d.now().Add(p.MaxLifetime.D() + time.Hour).UTC().Truncate(time.Second)}
	if c := d.cfg.Cache; c != nil {
		spec.Boot.Substituters = []string{c.ReadURL}
		spec.Boot.TrustedPublicKeys = []string{c.PublicKey}
	}
	if err := spec.Boot.Check(); err != nil {
		return spec, fmt.Errorf("%w: boot data: %v", provider.ErrPermanent, err)
	}
	return spec, nil
}

func (d *Daemon) launch(ctx context.Context, p *config.Pool) {
	id := newID("w-")
	spec, err := d.launchSpec(p, id)
	var inst provider.Instance
	if err == nil {
		inst, err = d.providers[p.Provider].Launch(ctx, spec)
	}
	if err == nil && inst.HostKey == "" {
		inst.HostKey = spec.HostKey
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	ps := d.pools[p.Name]
	ps.launching--
	result := "ok"
	switch {
	case errors.Is(err, provider.ErrPermanent):
		result = "permanent"
	case errors.Is(err, provider.ErrNoCapacity):
		result = "no_capacity"
	case err != nil:
		result = "error"
	}
	d.inc("nixda_launches_total", "pool", p.Name, "result", result)
	if err != nil && errors.Is(err, provider.ErrPermanent) {
		ps.permanent, ps.lastFailure = err.Error(), err.Error()
		ps.nextLaunch = d.now().Add(PermanentPause)
		d.log.Error("launch failed; the pool waits", "pool", p.Name, "err", err, "next", PermanentPause)
		return
	}
	if err != nil {
		if ps.backoff == 0 {
			ps.backoff = 5 * time.Second
		} else {
			ps.backoff = min(2*ps.backoff, 5*time.Minute)
		}
		ps.nextLaunch = d.now().Add(ps.backoff)
		ps.lastFailure = err.Error()
		lvl := slog.LevelError
		if errors.Is(err, provider.ErrNoCapacity) {
			lvl = slog.LevelWarn
		}
		d.log.Log(ctx, lvl, "launch failed", "pool", p.Name, "err", err, "next", ps.backoff)
		return
	}
	ps.backoff, ps.lastFailure, ps.permanent = 0, "", ""
	d.addWorker(p, inst, id)
}

func (d *Daemon) terminate(ctx context.Context, w *worker) {
	err := d.providers[w.pool.Provider].Terminate(ctx, w.inst.ID)
	d.mu.Lock()
	defer d.mu.Unlock()
	if err != nil {
		d.log.Error("terminate failed; next try in the next round", "worker", w.id, "err", err)
		w.state = Lost // the next plan() tries again
		return
	}
	// The leases stay until the hooks release them (or they expire): a renewal tells the hook that the worker is lost.
	for id := range w.leases {
		if l := d.leases[id]; l != nil {
			l.lost = true
		}
	}
	delete(d.workers, w.id)
	d.log.Info("worker gone", "worker", w.id, "instance", w.inst.ID, "reason", w.reason)
}

// ProbeBooting checks the booting workers once; a worker that answers becomes ready.
func (d *Daemon) ProbeBooting(ctx context.Context) {
	d.probe(ctx, func(w *worker) bool { return w.state == Booting }, true)
}

// Monitor writes the heartbeat of the ready and draining workers (plans/08 §4): of a spot worker each time (the loop
// runs every MonitorSpot), of the other workers every Monitor.
func (d *Daemon) Monitor(ctx context.Context) {
	now := d.now()
	d.probe(ctx, func(w *worker) bool {
		if w.state != Ready && w.state != Draining {
			return false
		}
		if w.inst.Market != "spot" && now.Sub(w.lastProbe) < d.cfg.Intervals.Monitor.D()-time.Second {
			return false
		}
		w.lastProbe = now
		return true
	}, false)
}

func (d *Daemon) probe(ctx context.Context, sel func(*worker) bool, boot bool) {
	d.mu.Lock()
	var ws []*worker
	for _, w := range d.workers {
		if !w.pool.Local() && sel(w) && !w.probing {
			w.probing = true
			ws = append(ws, w)
		}
	}
	d.mu.Unlock()
	var wg sync.WaitGroup
	for _, w := range ws {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			rep, err := d.prober.Heartbeat(pctx, w.inst)
			cancel()
			d.mu.Lock()
			defer d.mu.Unlock()
			w.probing = false
			if d.workers[w.id] != w {
				return
			}
			if err == nil {
				w.heartbeat, w.failures = d.now(), 0
				if boot && w.state == Booting {
					w.lastBusy = d.now()
					d.setState(w, Ready, "answers")
					d.wake()
				}
				d.spotEvents(w, rep)
				return
			}
			if boot {
				return // the boot timeout removes it
			}
			w.failures++
			d.log.Warn("heartbeat failed", "worker", w.id, "failures", w.failures, "err", err)
			if w.failures >= d.cfg.Intervals.MonitorFailures {
				d.setState(w, Lost, "no heartbeat: "+err.Error())
				d.wake()
			}
		}()
	}
	wg.Wait()
}

// spotEvents handles the spot events of a heartbeat (plans/02 §3.2, plans/03 §4): the worker gets no new builds.
// Its running builds continue; when the worker goes away, they move (the hook gets "retry"). Locked.
func (d *Daemon) spotEvents(w *worker, rep api.HeartbeatReport) {
	if w.state != Ready && w.state != Booting {
		return
	}
	switch {
	case rep.InstanceAction != nil:
		d.inc("nixda_spot_events_total", "pool", w.pool.Name, "event", "instance-action")
		d.setState(w, Draining, fmt.Sprintf("spot interruption notice (%s at %s)", rep.InstanceAction.Action,
			rep.InstanceAction.Time.UTC().Format(time.TimeOnly)))
	case rep.Rebalance != nil:
		d.inc("nixda_spot_events_total", "pool", w.pool.Name, "event", "rebalance")
		d.setState(w, Draining, "spot rebalance recommendation")
	default:
		return
	}
	d.wake()
}

// WorkerAction is a request of the operator: drain or terminate.
func (d *Daemon) WorkerAction(id, act string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	w := d.workers[id]
	if w == nil {
		return fmt.Errorf("unknown worker %s", id)
	}
	switch act {
	case "drain":
		if w.state == Ready || w.state == Booting {
			d.setState(w, Draining, "operator")
		}
	case "terminate":
		if w.state != Terminating {
			d.setState(w, Lost, "terminated by the operator")
		}
	default:
		return fmt.Errorf("unknown action %q (drain, terminate)", act)
	}
	d.wake()
	return nil
}

// Status returns the state for nixda status.
func (d *Daemon) Status() api.Status {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := api.Status{CoordinatorID: d.cfg.CoordinatorID, Workers: []api.WorkerState{}, Queue: []api.QueueEntry{}}
	if len(d.usage.Hours) > 0 {
		s.InstanceHours = maps.Clone(d.usage.Hours)
		d.statusCost(&s)
	}
	for _, p := range d.cfg.Pools {
		ps := api.PoolStatus{Name: p.Name, Provider: p.Provider, System: p.System, MaxWorkers: p.MaxWorkers,
			LastFailure: d.pools[p.Name].lastFailure, Error: d.pools[p.Name].permanent,
			Limited: d.pools[p.Name].limited}
		for _, w := range d.workers {
			if w.pool.Name != p.Name {
				continue
			}
			ps.Workers++
			if w.state == Ready {
				ps.Slots += p.MaxJobs
				ps.FreeSlots += p.MaxJobs - len(w.leases)
			}
		}
		for _, e := range d.queue {
			if e.pool == p.Name {
				ps.Waiting++
			}
		}
		s.Pools = append(s.Pools, ps)
	}
	for _, w := range d.sortedWorkers() {
		ws := api.WorkerState{ID: w.id, Pool: w.pool.Name, Instance: w.inst.ID, Address: w.inst.Address,
			State: string(w.state), Reason: w.reason, Type: w.inst.Type, Zone: w.inst.Zone, Market: w.inst.Market,
			Slots: w.pool.MaxJobs, Created: w.created, LastBusy: w.lastBusy,
			Heartbeat: w.heartbeat, Leases: []string{}}
		for l := range w.leases {
			ws.Leases = append(ws.Leases, d.leases[l].drv)
		}
		sort.Strings(ws.Leases)
		s.Workers = append(s.Workers, ws)
	}
	s.Builds = []api.BuildState{}
	for _, l := range d.leases {
		phase := l.phase
		if l.local {
			phase = api.PhaseLocal
		}
		since := l.phaseSince
		if since.IsZero() {
			since = l.created
		}
		s.Builds = append(s.Builds, api.BuildState{Lease: l.id, Worker: l.worker, DrvPath: l.drv, Phase: phase,
			Started: l.created, PhaseSince: since})
	}
	sort.Slice(s.Builds, func(i, j int) bool { return s.Builds[i].Started.Before(s.Builds[j].Started) })
	for _, e := range d.queue {
		s.Queue = append(s.Queue, api.QueueEntry{DrvPath: e.drv, Pool: e.pool, Since: e.first})
	}
	sort.Slice(s.Queue, func(i, j int) bool { return s.Queue[i].Since.Before(s.Queue[j].Since) })
	return s
}

// Run runs the loops until ctx ends.
func (d *Daemon) Run(ctx context.Context) {
	d.mu.Lock()
	d.loadUsage()
	d.mu.Unlock()
	d.Adopt(ctx)
	go d.loop(ctx, d.cfg.Intervals.BootProbe.D(), d.ProbeBooting)
	go d.loop(ctx, min(d.cfg.Intervals.Monitor.D(), d.cfg.Intervals.MonitorSpot.D()), d.Monitor)
	go d.loop(ctx, d.cfg.Intervals.Reconcile.D(), d.Reconcile)
	t := time.NewTicker(d.cfg.Intervals.Tick.D())
	defer t.Stop()
	for {
		d.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-d.kick:
		}
	}
}

func (d *Daemon) loop(ctx context.Context, every time.Duration, f func(context.Context)) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		f(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
