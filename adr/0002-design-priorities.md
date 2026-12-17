# ADR-0002: Design priorities

- Status: Accepted (question 8)
- Date: 2026-12-10

## Context

nixda starts machines that cost money, and it gives build results to users that trust them. Some design choices
conflict, for example a short start time (keep workers ready) and low cost (stop them).

## Decision

The priorities, in this order:

1. **Cost safety and integrity of the results.** No VM runs without control, also after a failure of the
   coordinator. Each result in the store comes from a worker of nixda or from a trusted substituter.
2. **Ease of use.** Standard Nix settings on the client. A short setup for the operator.
3. **Speed.** Start time of a worker, throughput of the builds and of the transfers.
4. All other properties.

When two priorities conflict, the default is the higher one, and the operator can select the other one (for
example `minWorkers > 0`). Write each conflict down in the plans.

## Consequences

- Three independent controls against VMs without control (02 §6).
- Some defaults make nixda slower (idle timeout 10 minutes, no ready workers).

## Related ideas

IDEA-0007 (an MCP server: it must not give more access than the CLI).
IDEA-0008 (the coordinator stops itself: cost safety).
IDEA-0009 (small downloads on the coordinator: the same isolation of the build users as on a worker).
