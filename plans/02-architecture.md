# 02 – Architecture

## 1. Overview

```
 user (nix client)                coordinator (NixOS)                          cloud (AWS)
 ─────────────────                ───────────────────                          ───────────
                     ssh-ng   ┌──────────────────────────────┐
 nix build --store ──────────►│ sshd ─► nix-daemon --stdio   │
 builders = …                 │            │                 │
                              │            │ /nix/store      │
                              │            │ (the store of   │
 substituter ◄── HTTP ────────│ harmonia ◄─┘  nixda)         │
                              │            │                 │
                              │            ▼ build-hook      │   ssh-ng    ┌──────────────┐
                              │   nixda build-hook ──────────┼────────────►│ worker 1     │
                              │            │ unix socket     │             │ NixOS,       │
                              │            ▼                 │             │ nix-daemon,  │
                              │   nixda daemon               │  EC2 API    │ /dev/kvm     │
                              │   (pools, scheduler,         ├────────────►│ worker 2 …   │
                              │    provider, watchdog)       │             └──────────────┘
                              └──────────────────────────────┘
```

nixda does not implement the Nix store or the Nix protocol in Phase 1 and Phase 2. A normal `nix-daemon` on the
coordinator does this work. nixda adds only the decision **where** a build runs, and the control of the workers
(ADR-0007).

## 2. Components

### 2.1 Coordinator

One NixOS host: an EC2 on-demand instance in the region of the workers (question 4). Kubernetes is IDEA-0006.
The NixOS module `services.nixda` configures:

- `sshd` with one Unix user `nixda` for all Nix users of nixda (forced command `nix-daemon --stdio`; the operator
  sets the SSH keys). Thus, the users are **not** `trusted-users` of the daemon (refer to §7).
- `nix-daemon` with:
  - `max-jobs = 0`: the coordinator builds nothing itself;
  - `build-hook = nixda build-hook`;
  - `builders-use-substitutes = true`: the workers get the inputs from `cache.nixos.org` when possible;
  - `secret-key-files`: the key that signs the results;
  - `system-features` that agree with the pools (for example `kvm nixos-test big-parallel benchmark`).
- `harmonia`: the HTTP binary cache of the store (goal G3).
- `nixda serve`: the nixda daemon.
- A garbage collection with a size limit (`min-free`, `max-free`), because the store is a cache.

### 2.2 The nixda daemon (`nixda serve`)

One Go process. It has these parts:

| Part | Task |
|------|------|
| Pool manager | Keeps the workers of each pool between 0 and the maximum. Starts a worker when a build waits for a slot. Stops a worker after the idle time. |
| Scheduler | Gives the slots of the workers to the waiting builds (§4). |
| Provider | Starts, stops and lists the VMs at the cloud (§8; first: AWS, refer to 03). |
| Worker monitor | Checks each worker (SSH, the Nix store, the heartbeat), and the interruption notices of spot instances. |
| Watchdog | Removes orphaned VMs (§6). |
| API | A Unix socket for the build hook and for the CLI (`nixda status`, `nixda worker …`). |
| Metrics | Prometheus: workers by state, slots, waiting builds, starts, interruptions, instance hours. |

The daemon keeps no database. The cloud is the source of truth for the workers: each VM has the tags of its pool
and of its coordinator (refer to 03 §6). After a restart, the daemon reads the VMs from the cloud and continues.
The queue of waiting builds lives only in memory. After a restart, `nix-daemon` asks the hook again, so no build
is lost.

### 2.3 The build hook (`nixda build-hook`)

`nix-daemon` starts the build hook and asks it for each derivation that it must build. This is the same mechanism
that the normal remote builds of Nix use (`nix __build-remote`). For each derivation, the hook receives the system,
the required features and the derivation path. It answers with one of these:

| Answer | When |
|--------|------|
| `accept` | A slot on a ready worker is reserved for this build. The hook then copies the inputs, runs the build on the worker, and copies the outputs back. |
| `postpone` | A worker for this build starts, or all slots are busy. `nix-daemon` asks again later. |
| `decline-permanently` | No pool has this system and these features. The build then fails with a clear message. |

The hook asks the daemon through the Unix socket. The daemon keeps the queue and starts the workers.

The hook is a **decision proxy** in front of `nix __build-remote` (ADR-0010, spike S-4). For an `accept`, it starts
the normal `build-remote` of Nix with only the chosen worker in `builders`, replays the settings and the `try`
message to it, and connects the pipes. Thus, Nix does the transfer of the inputs and outputs, the trust rules and the
output locks. After a successful build, the hook signs the outputs with the key of nixda (`build-remote` copies them
without a signature). The protocol details are in `plans/spikes/s4-build-hook.md`.

### 2.4 Worker

A NixOS VM with a `nix-daemon`, an `sshd` that accepts only the key of the coordinator, and nothing else. Refer to 04.

## 3. The path of a build

### 3.1 Remote store mode

1. The client evaluates locally (`--eval-store auto`) and copies the `.drv` files and the sources to the coordinator
   (`ssh-ng`, as a not trusted user).
2. The client asks for `BuildPaths` of the derivations.
3. `nix-daemon` on the coordinator substitutes what it can. For each derivation that it must build, it asks the
   build hook.
4. The hook asks the daemon for a slot. If no worker is ready, the daemon starts one, and the hook answers
   `postpone`. `nix-daemon` asks again after `build-poll-interval` (5 s) or when another build ends.
5. When a slot is free, the hook answers `accept` and starts `build-remote` for the worker. It copies the closure of
   the inputs to the worker. The worker gets the paths that `cache.nixos.org` has from there
   (`builders-use-substitutes`).
6. The worker builds. `build-remote` copies the outputs to the coordinator. The hook signs them.
7. The outputs stay in the store of the coordinator. The client can copy them (`nix copy --from`) or substitute them.

### 3.2 Spot interruption during a build

1. AWS gives the notice two minutes before it stops a spot instance (refer to 03 §4).
2. The worker monitor sets the worker to `draining`. The scheduler gives it no new builds.
3. The hook of a running build sees the failure of the SSH connection or of the build.
4. The hook does **not** report a failure to `nix-daemon`. It asks the daemon for a slot on another worker. It replays
   the saved messages (settings, `try`, inputs, outputs) to a new `build-remote` for that worker (goal G9). A maximum
   of 3 attempts (default) prevents an endless loop.

A real build failure (the builder exits with an error) is not repeated. The hook separates the two cases: a lost
connection or a worker in `draining` state is an infrastructure failure; all else is a build failure.

### 3.3 Remote builder mode

In this mode, the local `nix-daemon` of the client runs `build-remote` with the coordinator as the machine. Spike S-4
showed (Nix 2.34.9):

- A client that is **not** trusted on the coordinator copies the closure of the `.drv` file and uses `BuildPaths`.
  The `nix-daemon` of the coordinator then asks the hook, and the build runs on a worker.
- A **trusted** client uses `BuildDerivation`. The `.drv` file is then not in the store of the coordinator, and
  `nix-daemon` does not ask the hook. Thus, the users must not be `trusted-users` (§7.1).
- The client copies the inputs to the coordinator. Each input must be content-addressed, or signed by a key that the
  coordinator trusts. Paths from `cache.nixos.org` and paths that nixda built are signed. An input that the client
  built itself is refused (`lacks a signature by a trusted key`). Default: strict; the operator can trust the
  signing key of one user (`users.<name>.trustedPublicKey`, default off; question 11).

## 4. Scheduler

- A build waits in the queue of the pools that match it: the system is equal, and the pool has all required features.
  If more pools match, the first in the configuration wins (the operator orders the pools from small to large).
- A worker has `slots = max-jobs` of the pool. Each build uses one slot. Builds with the feature `big-parallel`
  can use a pool with fewer, larger slots (configuration of the pool).
- The pool manager starts a new worker when the waiting builds are more than the free slots plus the slots of the
  workers that start. It does not start more workers than the maximum of the pool.
- Order: first in, first out. There are no priorities in Phase 2.
- A worker with no build for `idleTimeout` (default 10 minutes) stops. A pool can have `minWorkers > 0` (default 0)
  to keep workers ready.
- Locality: the scheduler prefers a worker that ran an input of the build before (its store has the inputs). Phase 2
  uses only a simple form: the worker that built the most recent build of the same client session.

## 5. Worker lifecycle

```
 requested ─► booting ─► ready ⇄ busy ─► draining ─► terminating ─► gone
     │            │         │      │        ▲
     └──── failed ┘         └──────┴────────┘ (idle timeout, spot notice, max lifetime, operator)
```

| State | Meaning | Exit |
|-------|---------|------|
| `requested` | The provider accepted the request (for example `RunInstances`). | The VM has an address → `booting`. No capacity → `failed`. |
| `booting` | The VM starts. | SSH answers with the expected host key, and `nix store ping` works → `ready`. After `bootTimeout` (default 5 minutes) → `terminating`. |
| `ready` / `busy` | Free slots / all slots used. | — |
| `draining` | No new builds. Running builds continue (idle timeout, maximum lifetime) or move (spot notice). | No running builds → `terminating`. |
| `terminating` | The provider stops the VM. | The provider reports it as stopped → `gone`. |
| `failed` | The start failed. | The pool manager waits (back-off) and tries again, or uses the next instance type (refer to 03 §4). |

Limits for each worker: a maximum lifetime (default 12 hours). Then the worker goes to `draining`. This limits the
damage of a worker in a bad state, and of a forgotten worker.

## 6. Cost safety (goal G8)

Three independent controls make sure that no VM runs without control:

1. **The daemon**: it stops idle workers. At each start, and every 5 minutes, it compares the VMs in the cloud (by
   tag) with its own list. It stops each VM with its tags that it does not know.
2. **The worker itself (dead-man check)**: the coordinator writes a heartbeat to each worker every minute (through
   SSH). A timer on the worker shuts it down when the heartbeat is older than 15 minutes, or when the maximum lifetime
   plus one hour is over. On AWS, a shutdown from inside terminates the instance (`InstanceInitiatedShutdownBehavior =
   terminate`). Thus, a worker stops also when the coordinator is lost.
3. **The provider limits**: the maximum of each pool, a total maximum of vCPUs, and an instance-hour budget for each
   day. When the budget is used, nixda starts no new workers and reports this. The operator should also set an alarm
   in AWS Budgets (a step of the operator, refer to 03 §7).

## 7. Security

### 7.1 Trust model

- The coordinator and the workers are in the trust domain of the operator.
- The users are not `trusted-users` of the `nix-daemon` of the coordinator. This is also a technical requirement of
  the remote builder mode (§3.3). Thus, the normal rules of Nix protect the store: a user cannot add an input-addressed
  path without a valid signature. Each output in the store comes from a build on a worker of nixda, or from a trusted
  substituter.
- All users share one store and the same workers (question 3). A build of one user can read all paths in the store
  (as with each Nix store). A user who escapes from the build sandbox on a worker could change the outputs of other
  builds on the same worker. Thus, Phase 1 and Phase 2 are for users who trust each other (one team). Isolation
  between users is IDEA-0002.

### 7.2 Workers

- A worker has no cloud credentials (no IAM role on AWS).
- A worker accepts SSH only from the coordinator (security group and key). The coordinator knows the host key of
  each worker before the first connection (refer to 04 §4).
- Builds with network access (fixed-output derivations) must not reach:
  - the metadata service of the cloud (`169.254.169.254`, it has the boot data of the worker): an `nftables` rule
    on the worker permits it only for root;
  - the private networks (RFC 1918, link-local, the VPC): an `nftables` rule on the worker drops this traffic for
    the build users (group `nixbld`). Security groups cannot do this, because they have no deny rules (refer to
    03 §5).
  - Exception: port 53 (DNS, TCP and UDP). The fixed-output derivations use the resolver of the host, and this
    resolver is often on such an address (on AWS `10.x.0.2` or `169.254.169.253`). Without it, no download
    operates (found in Phase 2c, plans/11 step f).
- A worker is used for a limited time and then removed (maximum lifetime). It never comes back.

### 7.3 Coordinator

- It has the signing key of the results, the SSH key for the workers, and the cloud credentials (on AWS: an instance
  profile with the minimum permissions; refer to 03 §6).
- The IAM policy permits it to stop only VMs with the tag of nixda.

## 8. Provider interface

The daemon uses a provider through a small Go interface. A sketch:

```go
type Provider interface {
	// Launch starts one VM for the pool. The spec has the boot data (the host key and the authorized key, 04 §4).
	// Errors: ErrNoCapacity (back-off), ErrPermanent (the pool waits 15 minutes and shows the error).
	Launch(ctx context.Context, spec LaunchSpec) (Instance, error)
	Terminate(ctx context.Context, id string) error
	// List gives all VMs with the tags of this coordinator, also VMs that the daemon does not know.
	List(ctx context.Context) ([]Instance, error)
}
```

The spot events (interruption notice, rebalance recommendation) do not come from the provider: the worker reads
them from the metadata service and gives them in the output of the heartbeat (09 §2.2). The daemon makes the host
key of each new worker (ed25519) and the boot data; a provider gives the boot data to the VM.

A second provider `static` uses a fixed list of hosts that already exist (no start, no stop). The VM tests use it
(refer to 07), and an operator can use it for own machines.

A third provider `local` has one worker: the coordinator host (12 §2.2). It is not a provider of the Go interface:
the daemon has the worker from the start, always ready, with no heartbeat. The hook answers `decline` for a slot of
this pool, and nix-daemon builds on the host. The pools have an order: a build goes to the first pool that takes it
and has a free slot.

## 9. Configuration

The NixOS module writes one JSON file for `nixda serve`. A sketch of the options:

```nix
services.nixda = {
  enable = true;
  signingKeyFile = "/run/secrets/nixda-signing-key";
  users.alice.sshKeys = [ "ssh-ed25519 …" ];
  limits = { maxVcpus = 256; maxInstanceHoursPerDay = 200; };
  providers.aws = { region = "eu-central-1"; subnetIds = [ "subnet-…" ]; securityGroupIds = [ "sg-…" ]; };
  pools.x86-kvm = {
    provider = "aws";
    system = "x86_64-linux";
    features = [ "kvm" "nixos-test" "big-parallel" "benchmark" ];
    instanceTypes = [ "m8i.4xlarge" "c8i.4xlarge" "r8i.4xlarge" ];  # AWS selects (question 14)
    market = "spot";
    imageTag = "worker";  # the newest AMI with this tag (09 §2.3)
    maxWorkers = 4;
    minWorkers = 0;
    maxJobs = 4;  # slots of a worker
    idleTimeout = "10m";
  };
};
```
