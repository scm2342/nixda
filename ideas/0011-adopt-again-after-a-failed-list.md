# IDEA-0011: Adopt the workers again after a failed list

- Status: New
- Date: 2026-12-20
- Related ADRs: ADR-0009 (the dead-man check ends a worker that the coordinator does not know)

## Idea

When `nixda serve` starts, it adopts the workers of each provider (`Adopt`). When the list of the VMs fails (for
example, the network of the host is not ready yet), nixda does not try the adoption again. Try it again, for
example in each round of `Reconcile`, until the list of each provider is successful once. Only then terminate the
unknown VMs.

## Reason

On a hybrid host, the network can start later than nixda (a deploy that restarts the network, Wi-Fi). Seen on
2026-12-20: the first list failed with "network is unreachable" one second after the start. With no workers, this
has no effect. With running workers, `Reconcile` sees them as unknown VMs and terminates them after `OrphanAge`
(3 min): their builds move to other workers, and the work is lost.

## Notes

- A small change in the daemon. Test: a unit test with a provider whose first `List` fails.
- Alternative: the service waits for a network check before the start. The retry is more general.
