# ADR-0007: A normal nix-daemon on the coordinator, with nixda as the build hook

- Status: Accepted (question 9; spike S-4 checks the open points)
- Date: 2026-12-10

## Context

nixda must receive builds through the Nix protocol (`ssh-ng`), keep a store, and send the builds to workers. There
are three options:

1. A normal `nix-daemon` with a machines file that nixda writes. Simple, but nixda does not see the waiting builds.
   Thus, it cannot start workers on demand, and it cannot repeat a build after a spot interruption.
2. A normal `nix-daemon` with nixda as its **build hook**. The daemon asks the hook for each build. nixda sees each
   build, can start a worker (answer `postpone`), and can repeat a build on another worker.
3. An own implementation of the server side of the Nix protocol in Go (as nixbuild.net). Full control (accounts,
   isolation, accounting), but much work, and a risk of errors in the store logic.

## Decision

Option 2 for Phases 1 and 2. The Nix store, the protocol, the substitution, the signatures and the garbage
collection stay in Nix. nixda adds the decision where a build runs and the control of the workers.

## Consequences

- Less code, and the store logic of Nix is well tested.
- The build hook protocol is internal to Nix and can change. nixda pins the Nix version of the coordinator and tests
  the hook in a VM test with this version.
- The remote builder mode possibly does not reach the hook (02 §3.3). Spike S-4 examines this.
- Data goes through the coordinator (client → coordinator → worker → coordinator). The workers get most inputs from
  `cache.nixos.org` directly.

## Related ideas

IDEA-0002 (the own protocol frontend: option 3; this ADR delays it, but does not block it).
IDEA-0005 (an S3 binary cache: an addition to the store of the coordinator).
IDEA-0006 (the coordinator on Kubernetes: a nix-daemon in a pod, with the store on a volume).
ADR-0010 makes the hook a proxy in front of `nix __build-remote`; it does not change this decision.
