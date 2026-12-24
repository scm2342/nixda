# ADR-0009: Disposable workers with a dead-man check

- Status: Proposed
- Date: 2026-12-10

## Context

Workers cost money for each hour. A failure of the coordinator must not leave workers running (ADR-0002). A worker
also runs builds of different users; a long-lived worker collects state.

## Decision

- Workers are disposable. nixda never updates or reuses a stopped worker. Each worker has a maximum lifetime
  (default 12 hours).
- Three independent controls (02 §6): the daemon (idle timeout, orphans by tag), the worker (it shuts down without a
  heartbeat for 15 minutes, and at a hard deadline), and the limits (maximum workers, vCPUs, instance hours).
- The daemon keeps no database. The tags in the cloud are the source of truth for the workers.

## Consequences

- A coordinator that is offline for more than 15 minutes loses all workers. Running builds then fail; Nix asks the
  hook again when the coordinator is back.

## Related ideas

IDEA-0004 (ready workers that are stopped, not terminated: conflicts with "disposable").
IDEA-0006 (the coordinator on Kubernetes: easier, because the coordinator keeps no state except the store).
IDEA-0011 (adopt the workers again after a failed list: else `Reconcile` terminates the running workers).
IDEA-0012 (a fast and visible copy of the inputs: a new worker has an empty store, so the host copies the inputs
again for each worker).
