package daemon

import (
	"strings"
	"testing"
	"time"

	"github.com/scm2342/nixda/internal/api"
	"github.com/scm2342/nixda/internal/provider"
)

func TestLabelEscape(t *testing.T) {
	if got := label("pool", `a"b\c`+"\n"); got != `{pool="a\"b\\c\n"}` {
		t.Fatal(got)
	}
}

func TestMetrics(t *testing.T) {
	cfg := testConfig()
	cfg.Pools[0].MaxJobs = 1
	cfg.Pools[0].InstanceTypes = []string{"m8i.2xlarge"}
	e := newEnv(t, cfg)
	e.p.instType, e.p.market = "m8i.2xlarge", "spot"
	e.d.Acquire(req(1))
	e.boot()
	r := mustDecision(t, e.d.Acquire(req(1)), api.Accept)
	e.d.Release(e.ctx, r.LeaseID, api.Success)
	busy := mustDecision(t, e.d.Acquire(req(5)), api.Accept)
	for range 12 { // 2 hours with a busy worker
		e.c.add(10 * time.Minute)
		_ = e.d.Renew(busy.LeaseID, api.RenewRequest{})
	}
	e.d.Acquire(req(2))
	e.p.failWith = provider.ErrNoCapacity
	e.d.Tick(e.ctx) // the hours; a launch without capacity
	e.c.add(30 * time.Second)
	for i := 2; i <= 4; i++ {
		e.d.Acquire(req(i))
	}
	e.d.refreshPrices(e.ctx)
	e.pr.setReport("i-1", api.HeartbeatReport{InstanceAction: &api.SpotAction{Action: "terminate"}})
	e.d.Monitor(e.ctx)
	m := string(e.d.Metrics())
	for _, want := range []string{
		`nixda_launches_total{pool="kvm",result="ok"} 1`,
		`nixda_launches_total{pool="kvm",result="no_capacity"} 1`,
		`nixda_builds_total{pool="kvm",outcome="success"} 1`,
		`nixda_spot_events_total{pool="kvm",event="instance-action"} 1`,
		`nixda_workers{pool="kvm",state="draining"} 1`,
		`nixda_workers{pool="kvm",state="ready"} 0`,
		`nixda_pool_waiting{pool="kvm"} 3`,
		`nixda_pool_oldest_wait_seconds{pool="kvm"} 30`,
		`nixda_instance_hours_today{type="m8i.2xlarge"} 2`,
		`nixda_cost_estimate_today_dollars 1`,
		"# TYPE nixda_launches_total counter",
		"# TYPE nixda_workers gauge",
	} {
		if !strings.Contains(m, want+"\n") {
			t.Errorf("no %q in\n%s", want, m)
		}
	}
	st := e.d.Status()
	if st.CostEstimate == nil || *st.CostEstimate != 1 {
		t.Fatalf("cost estimate %v", st.CostEstimate)
	}
}

func TestWorkerJournal(t *testing.T) {
	e := newEnv(t, testConfig())
	e.d.Acquire(req(1))
	e.boot()
	id := e.d.Status().Workers[0].ID
	j, err := e.d.WorkerJournal(e.ctx, id, 5000)
	if err != nil || j != "journal of i-1, 2000 lines" {
		t.Fatalf("%q %v", j, err)
	}
	if _, err := e.d.WorkerJournal(e.ctx, "w-unknown", 10); err == nil {
		t.Fatal("no error for an unknown worker")
	}
}
