# 08 – Phase 1: the core without a cloud (release 0.1)

This plan details Phase 1 of 05. The provider is `static` (02 §8): fixed hosts that already exist. AWS comes in
Phase 2.

## 1. Steps

| Step | Content | Test |
|------|---------|------|
| a | Go module, the `nixda` binary with subcommands, the package in the flake, the checks `go-test`, `go-vet`, `golangci-lint`, `gofmt` | `check` |
| b | `internal/nixwire` (the wire format), `internal/hook` (the decision proxy, ADR-0010), the daemon API | unit tests |
| c | `internal/daemon`: pools, scheduler, the worker lifecycle, the worker monitor, `internal/provider/static` | unit tests with a fake provider and a fake clock |
| d | `nixda worker`: the heartbeat check (dead-man), the hard deadline | unit tests |
| e | NixOS modules `services.nixda` (coordinator) and `services.nixda-worker` | VM tests of 07 level B |
| f | `nixda status`, `nixda workers list|drain|terminate` (the worker side has `nixda worker run|heartbeat`) | VM tests |

## 2. Technical defaults (decided by the agent, 2026-12-11)

- Go module `github.com/scm2342/nixda` (the same owner as magrathea). One package `cmd/nixda`, the code in
  `internal/`.
- The daemon API is HTTP with JSON on a Unix socket (`/run/nixda/nixda.sock`). Only root and the daemon user can
  connect (mode 0660, group `nixda-serve`).
- Users on the coordinator:
  - `nixda`: the SSH entry of the Nix users (forced command `nix-daemon --stdio`; not trusted).
  - `nixda-serve`: the daemon. It gets a copy of the SSH key for the workers as a systemd credential
    (`LoadCredential`). It cannot read the signing key. The key file itself is root, mode 0400: OpenSSH refuses a
    key that the group can read.
  - root: `nix-daemon` and the build hook (a child of `nix-daemon`). Only the hook reads the signing key.
- Users on a worker: `nixda` (SSH, a `trusted-user` of the `nix-daemon` of the worker). The coordinator connects as
  `ssh-ng://nixda@<worker>`. The machine entry for `build-remote` has the SSH key and the host key of the worker
  (base64), so that no `known_hosts` file is necessary.

## 3. The hook and the daemon

The hook asks the daemon for a **lease** of one slot:

| Call | Content | Answer |
|------|---------|--------|
| `POST /v1/acquire` | `drvPath`, `system`, `features` | `accept` with the lease and the worker (store URI, SSH key, host key, features), or `postpone`, or `decline` |
| `POST /v1/leases/<id>/renew` | — | every 30 s while the build runs; the daemon frees a lease without a renewal after 2 minutes |
| `POST /v1/leases/<id>/release` | `outcome`: `success` or `failure` | for `failure`: `retry` (an infrastructure failure: the worker is lost or draining) or `final` (a build failure) |

- `postpone`: the daemon puts the derivation into the queue of the pool and starts a worker when necessary. A queue
  entry that is not asked again for 60 s goes away (the build was cancelled).
- Order: a free slot goes to the oldest queue entry of the pool. A newer entry gets `postpone` while an older entry
  waits, except when the older entry is stale (not asked for 15 s).
- For `failure`, the daemon checks the worker at once (`nix store info` through SSH, 10 s timeout). A worker that
  does not answer is `lost`; its other leases also get `retry`.
- `retry`: the hook asks again with `/v1/acquire` (every 5 s, maximum 30 minutes), and replays the saved messages
  to a new `build-remote`. It does not send the second `# accept` line to `nix-daemon`. Maximum 3 attempts.
- The hook signs the outputs after a success (`nix store sign`), and exits 0.
- When the daemon cannot be reached, the hook answers `postpone`, so that the builds wait and do not fail.
- Messages of the hook for the client are JSON log messages (`@nix {"action":"msg",...}`). After the accept,
  `nix-daemon` drops all other lines of the hook. Before the accept, other lines go only to the journal.
- When the lease is lost (renew answers 410), the hook kills the process group of `build-remote` with its `ssh`
  child. `build-remote` has its own process group and `Pdeathsig`, so that it also stops when the hook stops.

## 4. The worker monitor and the dead-man check

- Every 30 s, the monitor writes the heartbeat to each worker that is not `gone`:
  `ssh nixda@<worker> nixda worker heartbeat`. This command writes the heartbeat file and checks the socket of
  `nix-daemon`. Three failures in a row: the worker is `lost`.
- `nixda worker` (a service on the worker) shuts the worker down when the heartbeat is older than `heartbeatMaxAge`
  (default 15 minutes), or at `hardDeadline`. Before the first heartbeat, the boot time counts as the first heartbeat.
- The static provider: `Launch` takes a free host of the list, `Terminate` frees it (the host keeps running). The
  dead-man check of a static host is off by default, because a free host gets no heartbeat.

## 5. Results of the VM tests

The VM tests (07 level B) found these gaps. All are fixed:

- The worker key with mode 0440 was refused by OpenSSH for root (the hook).
- The hook messages after the accept did not reach the client.
- After a lost worker, the move took 60 s more than necessary (the SSH keepalive): the `ssh` child of
  `build-remote` kept the stderr pipe open.
- The isolation did not block the IPv6 network of the test (`2001:db8::/32`). A VPC with IPv6 has global addresses
  too (03 §5).
