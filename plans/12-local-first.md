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
- The pools have an order. A build goes to the first pool that takes it and has a free slot. When the pool `local`
  is full, the build goes to the next pool (EC2), which starts a worker as today.
- `services.nixda.localBuilds.maxJobs` of the Nix daemon stays more than 0, so that the host builds all builds
  itself when the nixda daemon does not run (10 §2.1).
- The features of the pool `local` are the features that the host has (for example `kvm`). A build that needs
  another feature goes to the next pool.

### 2.1 A finding: no second entry to the Nix daemon of the host (2026-12-20)

The first plan was: the hook sends a build of the pool `local` through a second entry to the Nix daemon of the
host. The second entry has no build hook (SSH to `localhost`, or a second socket). This plan does not work:

- nix-daemon locks the outputs of a derivation (the files `<output>.lock`) before it asks the hook. It keeps the
  locks while the hook builds. A second entry to the same store must get the same locks: it waits forever.
- The source of the pinned Nix (2.35, `derivation-building-goal.cc`) says the same: "we might need to use the
  local store as a build remote, but that would cause a deadlock".

### 2.2 Decisions (2026-12-20)

These are technical defaults (AGENTS.md). They replace the open points of the first version of this plan.

1. **A local lease.** The answer of nixda for a slot of the pool `local` is `local`. The hook then answers
   `decline`, and nix-daemon builds on the host in the same connection. There is no second entry, no SSH and no
   copy. nixda counts the build with a lease, as the build of a worker.
2. **The end of a local lease.** The hook does not know when the local build ends: nix-daemon kills the hook after
   each remote build. Thus the nixda daemon watches the output locks of the derivation:
   - The lock files are `<output path>.lock`, or `<drv path>.<output>.lock` for an output with no known path
     (floating content-addressed). nixda reads the output paths from the `.drv` file.
   - When `/proc/locks` has the inode of the lock file, a process holds the lock. `stat` and `/proc/locks` need
     no root.
   - The lease ends when no process holds a lock and the lease is older than 10 s. (Between `decline` and the
     local build, nix-daemon releases the locks for a short time.)
   - When nixda cannot read the locks (for example no `/proc/locks`), the lease ends after 10 s. Then nixda counts
     too few builds on the host, not too many.
   - When the build cannot start (the connection has no free slot), nix-daemon releases the locks and asks the
     hook again later. The lease ends. The next `try` gets a new lease.
   - Changed (2026-12-24, §5): a local lease can end with no process that held its locks at any time. Then the
     next requests of the same build skip the pool `local` for 30 minutes, if another pool takes the build. The
     build then goes to the next pool. The metric outcome of such a lease is `no-locks`.
3. **The provider `local`.** It has one instance: the host. The instance is always ready. It gets no heartbeat
   and no dead-man check. nixda does not start or terminate it. The cost guards (02 §6) do not count it. A pool of
   the provider `local` has `minWorkers = maxWorkers = 1` (a configuration check).
4. **amWilling.** The `try` of nix-daemon tells if the connection has a free local slot (S-4). Without a free slot
   in the connection, nixda gives no slot of the pool `local`: the build goes to the next pool.
5. **The order of the pools** is the order in the configuration. A build takes the first pool that takes it and
   has a free slot. An older build in the queue gets a free slot first. When a local slot and a slot of an EC2
   worker become free at the same time, the order decides: the local slot. A build that waits counts as demand for
   the first pool that takes it and can start workers (the EC2 pool).
6. **The signature.** A local build is a build of nix-daemon, not of the hook. Thus the host signs its builds
   with `secret-key-files` (the signing key of nixda) when it has a pool `local`.
7. **Builds that nixda does not count.** nixda does not count these builds on the host:
   - the builds with `preferLocalBuild` (nix-daemon does not ask the hook)
   - the builds when the nixda daemon does not run (10 §2.1)
   - the builds of other Nix clients on the host

   The limit of the host is `localBuilds.maxJobs` of each connection (§1). Thus `localBuilds.maxJobs` must be at
   least `maxJobs` of the pool `local` (a configuration check), so that a connection can take a local lease.
8. **A client with its own limit**: its limit of parallel builds must be more than the local slots, else
   no build goes to EC2. This is a rule for the client. nixda does not check it.

## 3. Steps

| Step | Content | Test |
|------|---------|------|
| a | The provider `local`, the local lease and its end (§2.2, 1 to 4, 6) | a VM test: a build through the pool `local`, no copy, the signature, the end of the lease |
| b | The order of the pools: the first pool with a free slot | unit tests; a VM test: two connections, one local slot, the second build goes to a worker |
| c | The documents: `docs/tutorial-home.md`, `examples/home/coordinator.nix` | the check `tutorial-home` |
| d | The configuration of the new host (replaces step e of 10) | the evaluation, offline |
| e | The first build through the new host, and one forced overflow (replaces step f of 10) | on AWS, with the agreement of the user |

Status 2026-12-20: the steps a to c are done. The VM test `local-first` passes: a build of 45 s keeps its local
lease for 45 s (the output locks), and with one local slot and two connections, the second build goes to a worker.

Status 2026-12-20: the steps d and e are done. On AWS, with a host of 3 local slots: four builds of 120 s from four
connections. Three builds kept their local leases for 120 s (the output locks). The fourth build went to an
`m8i.2xlarge` spot worker and came back with the signature of nixda. Cost: about 0.03 USD. A finding about the
start of the daemon: IDEA-0011.

## 4. Risks

- A full run of large checks fills the local slots at once; the rest starts EC2 workers. The cost guards (02 §6)
  are the limit.
- The home connection: each EC2 build copies its inputs from the host or from the substituters of the worker (10).
- The builds of all users run on the host. The users of nixda are not `trusted-users` (02 §7.1).

## 5. Findings of a large run (2026-12-24)

A full check of Magrathea through the host: about 2561 builds of one client connection in 137 minutes. The pool
`local` had 3 slots. The pool `kvm` had 4 workers with 2 slots each. All builds passed. The journal of nixda shows:

- 57 builds went to EC2 workers. Each build had one lease (attempt 1). No lease expired, and no build came back to
  the host. The client log showed a second `building` line for each of these builds. That line is the start of the
  build on the worker, after the copy of the inputs. (Nix sends the activities of the worker to the client.)
- The copy of the inputs took 10 to 34 minutes for each build. For two builds it took about 100 minutes: their
  inputs are large and are not on `cache.nixos.org`. The host copied these inputs to empty workers through the home
  connection (§4). nixda does not show this phase. Refer to IDEA-0012 and question 26.
- 87 of 164 local leases ended after the grace time with no output locks at any time. For 29 builds, nix-daemon
  asked again 2 to 4 times. Each time, nixda gave the pool `local`. 7 of these builds waited 7 to 22 minutes before
  they went to EC2.
- The cause: the connection had no free build slot after the decline. Builds that nixda does not count (§2.2, 7)
  fill the slots of the connection. Also, nix-daemon can give `amWilling` to more requests than it has free slots.
  The fix is in §2.2, 2 (`no-locks`).

## 6. A lease that the daemon does not know (2026-12-26)

The review of the run of 2026-12-24 (§5) found a defect. It did not occur in that run.

- A lease expires when the daemon gets no renewal for `leaseTimeout` (2 minutes). The daemon also loses all leases
  when it starts again, for example at a deploy during a run.
- The hook continues its build when the daemon does not know the lease. This is necessary, because the build on the
  worker continues.
- But the worker then has no lease. After `idleTimeout` the pool manager terminates it, and the build ends.

The fix: each renewal sends the worker and the derivation of the lease. When the daemon does not know the lease, it
makes the lease again on this worker. Rules:

- A lease that the hook released is not made again (a renewal can arrive after the release). The daemon keeps the
  released leases for `leaseTimeout`.
- When the worker is `lost` or `terminating`, the renewal answers "worker lost". The hook stops the build and
  moves it.
- The daemon does not know the worker after a start, until the comparison with the cloud. Then the hook continues.
  The next renewal tries again.
- The restored lease can give the worker more builds than slots, when the daemon gave the slot to another build.
  The daemon writes a warning.
