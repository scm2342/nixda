# ADR-0010: The build hook is a decision proxy in front of `nix __build-remote`

- Status: Proposed (spike S-4)
- Date: 2026-12-10

## Context

ADR-0007 makes nixda the build hook of `nix-daemon`. After `accept`, a hook must copy the inputs to the worker, run
the build, and copy the outputs back into the store of the coordinator. Spike S-4 showed:

- While the hook runs, the daemon holds the locks of the output paths. A hook that adds the outputs with the normal
  store commands waits for these locks for all time. The `build-remote` of Nix avoids this with an internal exception.
- `build-remote` already has the correct trust rules (`BuildDerivation` or `BuildPaths`), the CA outputs and the
  substitution on the worker.
- `build-remote` copies the outputs without a signature.

## Decision

- `nixda build-hook` decides (`postpone`, `accept`, `decline`) with the nixda daemon. For `accept`, it starts
  `nix __build-remote` of the pinned Nix with only the chosen worker in `builders`, replays the settings and the
  `try` message, and connects stdin, stderr, fd 4 and fd 5.
- The machine entry of the worker has a high `maxJobs`, so that `build-remote` never postpones. The nixda daemon
  counts the slots.
- After a successful build, the hook signs the outputs with the key of nixda.
- To move a build to another worker, the hook replays the saved messages to a new `build-remote`.

## Consequences

- nixda does not implement the Nix store protocol in Phases 1 and 2.
- nixda depends on two internal interfaces of Nix: the hook protocol and `nix __build-remote`. The VM tests run with
  the pinned Nix of the coordinator. A new Nix version needs a passed VM test.
- The error messages of a build come from `build-remote`. To separate an infrastructure failure from a build failure
  (plan 02 §3.2), the hook asks the nixda daemon for the state of the worker; it does not parse the messages.

## Related ideas

IDEA-0002 (the own protocol frontend would replace this proxy).
