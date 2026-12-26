// Package api has the types of the API between the build hook (and the CLI) and the nixda daemon, and a client. The
// API is HTTP with JSON on a Unix socket (plans/08 §3).
package api

import "time"

// Decision is the answer of the daemon to an acquire request.
type Decision string

// The decisions.
const (
	Accept   Decision = "accept"
	Postpone Decision = "postpone"
	Decline  Decision = "decline"
	// Local: a slot of the pool local (plans/12 §2.2). The hook answers "decline", and nix-daemon builds on the
	// host. The daemon ends the lease when nix-daemon releases the output locks.
	Local Decision = "local"
)

// AcquireRequest asks for a slot for one derivation.
type AcquireRequest struct {
	DrvPath  string   `json:"drvPath"`
	System   string   `json:"system"`
	Features []string `json:"features"`
	// Attempt is 1 for the first build, more for a build that moves after an infrastructure failure.
	Attempt int `json:"attempt"`
	// AmWilling: the connection of nix-daemon has a free local build slot (the "try" of the hook protocol). Only
	// then can the build go to the pool local.
	AmWilling bool `json:"amWilling,omitempty"`
}

// WorkerRef tells the hook how to reach a worker.
type WorkerRef struct {
	ID string `json:"id"`
	// StoreURI is for example ssh-ng://nixda@10.0.0.5.
	StoreURI string `json:"storeUri"`
	// HostKey is the public SSH host key ("ssh-ed25519 AAAA…").
	HostKey  string   `json:"hostKey"`
	System   string   `json:"system"`
	Features []string `json:"features"`
}

// AcquireResponse is the answer.
type AcquireResponse struct {
	Decision Decision   `json:"decision"`
	Reason   string     `json:"reason,omitempty"`
	LeaseID  string     `json:"leaseId,omitempty"`
	Worker   *WorkerRef `json:"worker,omitempty"`
}

// Outcome is the result of a build on a lease.
type Outcome string

// The outcomes.
const (
	Success Outcome = "success"
	Failure Outcome = "failure"
)

// RenewRequest extends a lease. Worker and DrvPath let the daemon restore a lease that it does not know (any more):
// the lease expired, or the daemon started again during the build (plans/12 §6). Both are optional.
type RenewRequest struct {
	Worker  string `json:"worker,omitempty"`
	DrvPath string `json:"drvPath,omitempty"`
	// Phase is the phase of the build (plans/13 §2.4): PhaseCache, PhaseBuild. Empty: no change.
	Phase string `json:"phase,omitempty"`
}

// The phases of a build on a worker (plans/13 §2.4).
const (
	// PhaseCache: the hook copies the inputs to the cache in the region.
	PhaseCache = "cache"
	// PhaseBuild: build-remote copies the other inputs, builds on the worker, and copies the outputs back.
	PhaseBuild = "build"
	// PhaseLocal: a build of the pool local.
	PhaseLocal = "local"
)

// CacheStats is the copy of the inputs to the cache of one build (plans/13 §2.4).
type CacheStats struct {
	Paths   int     `json:"paths"`
	Seconds float64 `json:"seconds"`
	Failed  bool    `json:"failed,omitempty"`
}

// ReleaseRequest ends a lease.
type ReleaseRequest struct {
	Outcome Outcome `json:"outcome"`
	// Cache: the copy of the inputs to the cache; only in the first release of a build.
	Cache *CacheStats `json:"cache,omitempty"`
}

// Verdict tells the hook what to do after a failure.
type Verdict string

// The verdicts.
const (
	// Final: a build failure; report it to nix-daemon.
	Final Verdict = "final"
	// Retry: an infrastructure failure; build again on another worker.
	Retry Verdict = "retry"
)

// ReleaseResponse is the answer to a release.
type ReleaseResponse struct {
	Verdict Verdict `json:"verdict"`
	Reason  string  `json:"reason,omitempty"`
}

// Status is the state of the daemon (nixda status).
type Status struct {
	CoordinatorID string `json:"coordinatorId"`
	// InstanceHours are the instance hours of the cloud workers today (UTC), by instance type.
	InstanceHours map[string]float64 `json:"instanceHours,omitempty"`
	// CostEstimate is InstanceHours × the spot prices (USD; only spot instances with a known price).
	CostEstimate *float64      `json:"costEstimate,omitempty"`
	Pools        []PoolStatus  `json:"pools"`
	Workers      []WorkerState `json:"workers"`
	Builds       []BuildState  `json:"builds"`
	Queue        []QueueEntry  `json:"queue"`
}

// Text is an answer with a text: the metrics, the journal of a worker.
type Text struct {
	Text string `json:"text"`
}

// PoolStatus is the state of one pool.
type PoolStatus struct {
	Name       string `json:"name"`
	Provider   string `json:"provider"`
	System     string `json:"system"`
	Workers    int    `json:"workers"`
	MaxWorkers int    `json:"maxWorkers"`
	Slots      int    `json:"slots"`
	FreeSlots  int    `json:"freeSlots"`
	Waiting    int    `json:"waiting"`
	// LastFailure is the error of the last launch that failed (empty after a success).
	LastFailure string `json:"lastFailure,omitempty"`
	// Error is set when the pool cannot launch (a permanent error, plans/09 §2.1).
	Error string `json:"error,omitempty"`
	// Limited is set when a cost guard stops the launches of the pool (plans/09 §2.4).
	Limited string `json:"limited,omitempty"`
}

// WorkerState is the state of one worker.
type WorkerState struct {
	ID        string    `json:"id"`
	Pool      string    `json:"pool"`
	Instance  string    `json:"instance"`
	Address   string    `json:"address"`
	State     string    `json:"state"`
	Reason    string    `json:"reason,omitempty"` // the reason of the last change of the state
	Type      string    `json:"type,omitempty"`
	Zone      string    `json:"zone,omitempty"`
	Market    string    `json:"market,omitempty"`
	Slots     int       `json:"slots"`
	Leases    []string  `json:"leases"`
	Created   time.Time `json:"created"`
	LastBusy  time.Time `json:"lastBusy"`
	Heartbeat time.Time `json:"heartbeat"`
}

// BuildState is one lease: a build on a worker.
type BuildState struct {
	Lease   string    `json:"lease"`
	Worker  string    `json:"worker"`
	DrvPath string    `json:"drvPath"`
	Phase   string    `json:"phase,omitempty"`
	Started time.Time `json:"started"`
	// PhaseSince is the start of the phase.
	PhaseSince time.Time `json:"phaseSince"`
}

// QueueEntry is one waiting derivation.
type QueueEntry struct {
	DrvPath string    `json:"drvPath"`
	Pool    string    `json:"pool"`
	Since   time.Time `json:"since"`
}

// WorkerAction is a request of the operator (nixda workers drain|terminate).
type WorkerAction struct {
	Action string `json:"action"`
}

// HeartbeatReport is the output of `nixda worker heartbeat` (JSON, optional: an empty output is an empty report).
// A cloud worker reports the spot events of the metadata service (plans/09 §2.2).
type HeartbeatReport struct {
	// InstanceAction is the interruption notice of a spot instance (spot/instance-action): the action
	// (terminate, stop, hibernate) and the time of the stop.
	InstanceAction *SpotAction `json:"instanceAction,omitempty"`
	// Rebalance is the time of a rebalance recommendation (events/recommendations/rebalance).
	Rebalance *time.Time `json:"rebalance,omitempty"`
}

// SpotAction is an interruption notice.
type SpotAction struct {
	Action string    `json:"action"`
	Time   time.Time `json:"time"`
}
