package daemon

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/scm2342/nixda/internal/api"
	"github.com/scm2342/nixda/internal/provider"
)

// The metrics of 02 §2 and 09 §2.5 in the text format of Prometheus (no dependency for this).

type metricKey struct{ name, labels string }

// metricHelp has the help text and the type of each metric.
var metricHelp = map[string][2]string{
	"nixda_launches_total":              {"counter", "Launches of workers by result (ok, no_capacity, permanent, error)."},
	"nixda_workers_lost_total":          {"counter", "Workers that were lost (no heartbeat, VM gone)."},
	"nixda_spot_events_total":           {"counter", "Spot events of workers (instance-action, rebalance)."},
	"nixda_builds_total":                {"counter", "Builds that ended, by outcome (success, failure)."},
	"nixda_build_retries_total":         {"counter", "Failed builds that move to another worker."},
	"nixda_cache_pushes_total":          {"counter", "Copies of the inputs of a build to the cache in the region, by result."},
	"nixda_cache_push_paths_total":      {"counter", "Store paths that the hook copied to the cache in the region."},
	"nixda_cache_push_seconds_total":    {"counter", "The time of the copies of the inputs to the cache in the region."},
	"nixda_workers":                     {"gauge", "Workers by pool and state."},
	"nixda_pool_slots":                  {"gauge", "Slots of the ready workers."},
	"nixda_pool_free_slots":             {"gauge", "Free slots of the ready workers."},
	"nixda_pool_waiting":                {"gauge", "Builds that wait for a slot."},
	"nixda_pool_oldest_wait_seconds":    {"gauge", "The wait of the oldest waiting build."},
	"nixda_pool_error":                  {"gauge", "1 when the pool has a permanent launch error."},
	"nixda_pool_limited":                {"gauge", "1 when a cost guard stops the launches of the pool."},
	"nixda_instance_hours_today":        {"gauge", "Instance hours of the cloud workers today (UTC), by instance type."},
	"nixda_cost_estimate_today_dollars": {"gauge", "Instance hours today × the spot price (USD; spot workers only)."},
}

// label returns the labels in the text format ({k="v",…}).
func label(kv ...string) string {
	if len(kv) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteByte('{')
	for i := 0; i+1 < len(kv); i += 2 {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%s=\"%s\"", kv[i], labelEscaper.Replace(kv[i+1]))
	}
	b.WriteByte('}')
	return b.String()
}

// labelEscaper escapes a label value (the text format of Prometheus knows only these three escapes).
var labelEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

// inc adds one to a counter. Locked.
func (d *Daemon) inc(name string, kv ...string) {
	if d.counters == nil {
		d.counters = map[metricKey]float64{}
	}
	d.counters[metricKey{name, label(kv...)}]++
}

// add adds v to a counter. Locked.
func (d *Daemon) add(name string, v float64, kv ...string) {
	if d.counters == nil {
		d.counters = map[metricKey]float64{}
	}
	d.counters[metricKey{name, label(kv...)}] += v
}

// costEstimate is the cost of the instance hours of today with the spot prices. Locked.
func (d *Daemon) costEstimate() (float64, bool) {
	sum, ok := 0.0, false
	for t, h := range d.usage.Hours {
		if p, found := d.prices[t]; found {
			sum += h * p
			ok = true
		}
	}
	return sum, ok
}

// usageKey is the key of an instance in the usage file: the type, with " on-demand" for on-demand instances (the
// estimate uses the spot prices only).
func usageKey(inst provider.Instance) string {
	switch {
	case inst.Type == "":
		return "-"
	case inst.Market == "on-demand":
		return inst.Type + " on-demand"
	}
	return inst.Type
}

// Metrics returns the metrics in the text format of Prometheus.
func (d *Daemon) Metrics() []byte {
	st := d.Status()
	d.mu.Lock()
	values := maps.Clone(d.counters)
	if values == nil {
		values = map[metricKey]float64{}
	}
	cost, costOK := d.costEstimate()
	d.mu.Unlock()
	now := d.now()
	for _, p := range st.Pools {
		for _, s := range []State{Booting, Ready, Draining, Terminating, Lost} {
			values[metricKey{"nixda_workers", label("pool", p.Name, "state", string(s))}] = 0
		}
		values[metricKey{"nixda_pool_slots", label("pool", p.Name)}] = float64(p.Slots)
		values[metricKey{"nixda_pool_free_slots", label("pool", p.Name)}] = float64(p.FreeSlots)
		values[metricKey{"nixda_pool_waiting", label("pool", p.Name)}] = float64(p.Waiting)
		values[metricKey{"nixda_pool_oldest_wait_seconds", label("pool", p.Name)}] = 0
		values[metricKey{"nixda_pool_error", label("pool", p.Name)}] = b2f(p.Error != "")
		values[metricKey{"nixda_pool_limited", label("pool", p.Name)}] = b2f(p.Limited != "")
	}
	for _, w := range st.Workers {
		values[metricKey{"nixda_workers", label("pool", w.Pool, "state", w.State)}]++
	}
	for _, q := range st.Queue { // the oldest first
		k := metricKey{"nixda_pool_oldest_wait_seconds", label("pool", q.Pool)}
		if values[k] == 0 {
			values[k] = now.Sub(q.Since).Seconds()
		}
	}
	for t, h := range st.InstanceHours {
		values[metricKey{"nixda_instance_hours_today", label("type", t)}] = h
	}
	if costOK {
		values[metricKey{"nixda_cost_estimate_today_dollars", ""}] = cost
	}
	byName := map[string][]metricKey{}
	for k := range values {
		byName[k.name] = append(byName[k.name], k)
	}
	var b strings.Builder
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		h := metricHelp[name]
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n", name, h[1], name, h[0])
		keys := byName[name]
		slices.SortFunc(keys, func(a, b metricKey) int { return strings.Compare(a.labels, b.labels) })
		for _, k := range keys {
			fmt.Fprintf(&b, "%s%s %g\n", name, k.labels, values[k])
		}
	}
	return []byte(b.String())
}

func b2f(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// PriceInterval is the age of the spot prices before the daemon reads them again (09 §2.4).
const PriceInterval = time.Hour

// refreshPrices reads the spot prices of the instance types of the pools (providers with provider.Pricer), at most
// once in PriceInterval.
func (d *Daemon) refreshPrices(ctx context.Context) {
	d.mu.Lock()
	if !d.pricesAt.IsZero() && d.now().Sub(d.pricesAt) < PriceInterval {
		d.mu.Unlock()
		return
	}
	d.pricesAt = d.now()
	types := map[string][]string{}
	for _, p := range d.cfg.Pools {
		types[p.Provider] = append(types[p.Provider], p.InstanceTypes...)
	}
	d.mu.Unlock()
	for name, ts := range types {
		pr, ok := d.providers[name].(provider.Pricer)
		if !ok || len(ts) == 0 {
			continue
		}
		prices, err := pr.SpotPrices(ctx, slices.Compact(slices.Sorted(slices.Values(ts))))
		if err != nil {
			d.log.Warn("read the spot prices", "provider", name, "err", err)
			continue
		}
		d.mu.Lock()
		if d.prices == nil {
			d.prices = map[string]float64{}
		}
		maps.Copy(d.prices, prices)
		d.mu.Unlock()
	}
}

// Journaler is an optional interface of the Prober: the journal of a worker.
type Journaler interface {
	Journal(ctx context.Context, inst provider.Instance, lines int) ([]byte, error)
}

// WorkerJournal returns the last lines of the journal of a worker (nixda worker journal through SSH). The content
// comes from the worker: it is untrusted data (IDEA-0007).
func (d *Daemon) WorkerJournal(ctx context.Context, id string, lines int) (string, error) {
	d.mu.Lock()
	w := d.workers[id]
	var inst provider.Instance
	if w != nil {
		inst = w.inst
	}
	d.mu.Unlock()
	if w == nil {
		return "", fmt.Errorf("unknown worker %s", id)
	}
	j, ok := d.prober.(Journaler)
	if !ok {
		return "", fmt.Errorf("the prober cannot read journals")
	}
	lines = min(max(lines, 1), 2000)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := j.Journal(ctx, inst, lines)
	return string(out), err
}

// statusCost adds the cost estimate to the status. Locked.
func (d *Daemon) statusCost(s *api.Status) {
	if c, ok := d.costEstimate(); ok {
		s.CostEstimate = &c
	}
}
