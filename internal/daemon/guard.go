package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/scm2342/nixda/internal/provider"
)

// The cost guards (plans/02 §6, plans/09 §2.4) and the comparison with the cloud.

// usage is the use of instance hours in one day (UTC). The file in the state directory keeps it over a restart; the
// cloud stays the source of truth for the workers (plans/02 §2.2).
type usage struct {
	Day   string             `json:"day"`   // 2006-01-02 (UTC)
	Hours map[string]float64 `json:"hours"` // by instance type ("-": no type, for example the static provider)
	Saved time.Time          `json:"saved"`
}

func (u *usage) total() float64 {
	t := 0.0
	for _, h := range u.Hours {
		t += h
	}
	return t
}

func day(t time.Time) string { return t.UTC().Format(time.DateOnly) }

func (d *Daemon) usageFile() string {
	if d.cfg.StateDir == "" {
		return ""
	}
	return filepath.Join(d.cfg.StateDir, "usage.json")
}

// loadUsage reads the usage file at the start. The time from the last save to now is not in the file: the next
// accounting adds it for the workers that run (from their launch times, at the earliest from the start of the day).
func (d *Daemon) loadUsage() {
	now := d.now()
	d.usage = usage{Day: day(now), Hours: map[string]float64{}}
	d.usageAt = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	f := d.usageFile()
	if f == "" {
		return
	}
	b, err := os.ReadFile(f)
	if err != nil {
		if !os.IsNotExist(err) {
			d.log.Error("read the usage file", "err", err)
		}
		return
	}
	var u usage
	if err := json.Unmarshal(b, &u); err != nil {
		d.log.Error("read the usage file", "err", err)
		return
	}
	if u.Day == d.usage.Day && u.Hours != nil {
		d.usage = u
		if u.Saved.After(d.usageAt) {
			d.usageAt = u.Saved
		}
	}
}

// saveUsage writes the usage file. Locked.
func (d *Daemon) saveUsage() {
	f := d.usageFile()
	if f == "" {
		return
	}
	d.usage.Saved = d.usageAt
	b, err := json.Marshal(d.usage)
	if err == nil {
		if err = os.WriteFile(f+".tmp", b, 0o640); err == nil {
			err = os.Rename(f+".tmp", f)
		}
	}
	if err != nil {
		d.log.Error("write the usage file", "err", err)
	}
}

// account adds the instance hours since the last accounting. Only cloud workers count. Locked.
func (d *Daemon) account(now time.Time) {
	if d.usage.Hours == nil {
		d.usage = usage{Day: day(now), Hours: map[string]float64{}}
		d.usageAt = now
	}
	for _, w := range d.workers {
		if w.pool.Provider == "static" {
			continue
		}
		from := d.usageAt
		if w.created.After(from) {
			from = w.created
		}
		if now.After(from) {
			t := w.inst.Type
			if t == "" {
				t = "-"
			}
			d.usage.Hours[t] += now.Sub(from).Hours()
		}
	}
	d.usageAt = now
	if day(now) != d.usage.Day { // the hours of the last tick go to the old day; a tick is short
		d.saveUsage()
		d.usage = usage{Day: day(now), Hours: map[string]float64{}}
	}
}

// limit returns the reason why the pool cannot launch one more worker, or "". vcpus is the sum of the vCPUs of the
// cloud workers and the launches. Locked.
func (d *Daemon) limit(p poolLimit, vcpus int) string {
	if p.static {
		return ""
	}
	l := d.cfg.Limits
	if l.MaxInstanceHoursPerDay > 0 && d.usage.total() >= l.MaxInstanceHoursPerDay {
		return fmt.Sprintf("the daily limit of instance hours (%g) is reached; no new workers until 00:00 UTC",
			l.MaxInstanceHoursPerDay)
	}
	if l.MaxVcpus > 0 && vcpus+p.vcpus > l.MaxVcpus {
		return fmt.Sprintf("the limit of %d vCPUs is reached", l.MaxVcpus)
	}
	return ""
}

type poolLimit struct {
	static bool
	vcpus  int
}

// Reconcile compares the workers with the VMs of the providers (plans/02 §2.2): a VM that the daemon does not know
// (older than OrphanAge) is terminated; a worker without its VM is lost.
func (d *Daemon) Reconcile(ctx context.Context) {
	for name, p := range d.providers {
		insts, err := p.List(ctx)
		if err != nil {
			d.log.Error("reconcile: list the VMs", "provider", name, "err", err)
			continue
		}
		now := d.now()
		listed := map[string]provider.Instance{}
		for _, i := range insts {
			listed[i.ID] = i
		}
		var orphans []string
		d.mu.Lock()
		known := map[string]bool{}
		for _, w := range d.workers {
			if w.pool.Provider != name {
				continue
			}
			known[w.inst.ID] = true
			if _, ok := listed[w.inst.ID]; !ok && w.state != Terminating && w.state != Lost &&
				now.Sub(w.created) > OrphanAge {
				d.setState(w, Lost, "the VM is gone (stopped outside nixda, for example a spot interruption)")
				d.wake()
			}
		}
		for id, i := range listed {
			if !known[id] && (i.Created.IsZero() || now.Sub(i.Created) > OrphanAge) {
				orphans = append(orphans, id)
			}
		}
		d.saveUsage()
		d.mu.Unlock()
		for _, id := range orphans {
			d.log.Warn("reconcile: terminate a VM that the daemon does not know", "provider", name, "instance", id)
			if err := p.Terminate(ctx, id); err != nil {
				d.log.Error("terminate", "instance", id, "err", err)
			}
		}
	}
}

// OrphanAge: a VM must be this old before the comparison with the cloud acts on it (a launch can take a minute, and
// the lists of the cloud are eventually consistent).
const OrphanAge = 3 * time.Minute
