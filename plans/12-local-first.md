# 12 – Phase 2d: a hybrid coordinator that builds on the host first

The hybrid host of Phase 2b (10) selects by feature: a pool with `requireAnyFeature` takes each build that needs
one of its features. This is correct for a slow host (box1). A fast host with KVM can run a NixOS VM test itself.
There, EC2 is necessary only when the host has no free build slot. Question 25 (06) is decided.

An example of a client: a tool that sends each build through its own connection to the Nix daemon of the host
(the remote builder mode).

## 1. A finding: `max-jobs` is a limit of one connection (2026-12-20)

The first design was: the Nix daemon tells the hook with each `try` if a local build slot is free (`amWilling`,
S-4); the hook declines while it is free, and the daemon builds on the host. This design is wrong.

- Measured in the VM test `hybrid` (a temporary step, not in git): `localBuilds.maxJobs = 1`, two builds of 45 s
  each, from two client connections at the same time. Both were done after 46 s. Thus each connection has its own
  build slots: `max-jobs` is a limit of one connection to the Nix daemon, not of the host.
- `amWilling` counts the same slots. With one connection for each build it is always 1.
- A client that sends each build through its own connection (the remote builder mode) has a free slot for each
  build. With the first design, no build of this client goes to EC2, and the host gets too many builds at the same
  time.
- The first design is correct only for one large command of one client (for example one `nix flake check`).

Thus nixda must count the builds on the host itself, for all connections.

## 2. The design: the host is a worker

nixda already counts the slots of each worker for all connections (the leases). Thus the host becomes a worker of
its own pool:

- The pool `local` is an option (the user, 2026-12-20). Without it, a coordinator is as today: an EC2 coordinator
  that builds nothing, or a hybrid host that selects by feature (10 §2.1). nixda does not need local builds.
- A pool `local` with one worker: the host. Its `maxJobs` is the number of builds on the host, for all clients.
- The hook sends an accepted build to the host through a second entry to the Nix daemon of the host that has no
  build hook (else the build comes back to nixda). The store is the same: no copy of the inputs and outputs.
- The pools have an order. A build goes to the first pool that takes it and has a free slot. When the pool `local`
  is full, the build goes to the next pool (EC2), which starts a worker as today.
- `services.nixda.localBuilds.maxJobs` of the Nix daemon stays more than 0, so that the host builds all builds
  itself when the nixda daemon does not run (10 §2.1).
- The features of the pool `local` are the features that the host has (for example `kvm`). A build that needs
  another feature goes to the next pool.

Open points of the design (to decide before the code):

- The second entry: a Unix user with a forced command (`nix-daemon --stdio` with an empty `build-hook`) over SSH
  to `localhost`, or a second socket. The first one uses the code path of a worker as it is.
- The worker module on the coordinator host: the heartbeat and the dead-man check of a worker must not apply to
  the host. A new provider `local` is probably cleaner than a `static` host with the address `localhost`.
- The rule for a build in the queue when a local slot and a new EC2 worker become free at the same time.
- A build that a client sends with `preferLocalBuild` does not ask the hook. It builds on the host and is not
  counted.

## 3. Steps

| Step | Content | Test |
|------|---------|------|
| a | The provider `local` and the second entry to the Nix daemon (§2) | a VM test: a build through the pool `local`, no copy, the signature |
| b | The order of the pools: the first pool with a free slot | unit tests; a VM test: two connections, one local slot, the second build goes to a worker |
| c | The documents: `docs/tutorial-home.md`, `examples/home/coordinator.nix` | the check `tutorial-home` |
| d | The configuration of the new host (replaces step e of 10) | the evaluation, offline |
| e | The first build through the new host, and one forced overflow (replaces step f of 10) | on AWS, with the agreement of the user |

## 4. Risks

- A full run of large checks fills the local slots at once; the rest starts EC2 workers. The cost guards (02 §6)
  are the limit.
- The home connection: each EC2 build copies its inputs from the host or from the substituters of the worker (10).
- The builds of all users run on the host. The users of nixda are not `trusted-users` (02 §7.1).
