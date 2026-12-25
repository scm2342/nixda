# 05 – Roadmap

## Phase 0: concept and spikes (done)

Step a (done 2026-12-10): the repository, the devshell, the concept (plans 01 to 07), the first ADRs.

Step b (done 2026-12-10): the answers to the questions 1 to 10 of Phase 0 (06).

Step c (done 2026-12-10): spike S-4 (no AWS account), result in `plans/spikes/s4-build-hook.md`: the build hook
works as a decision proxy in front of `nix __build-remote` (ADR-0010).

The AWS account of the user is ready (2026-12-11): a member account `nixda` in an AWS Organization, region
`eu-central-1`, SCPs, a budget with an automatic stop, a limited permission set for the agent.

Step d (S-1 done 2026-12-11, result in `plans/spikes/s1-nested-kvm.md`): nested virtualization works on `m8i` spot
instances; `CreateFleet` accepts the CPU option; a NixOS VM test runs about 1.4 times slower than on a local KVM
host.

S-2 done 2026-12-11 (`plans/spikes/s2-image.md`): the prepared image works; upload with the EBS direct API and tags;
33 to 35 s from the request to an active `sshd`.

S-3 done 2026-12-11 (`plans/spikes/s3-install.md`): option B (official NixOS AMI, `nix copy`, switch) 52 s, option
C (nixos-anywhere on Debian) 111 s from the request to SSH on the new system. ADR-0008 (option A) stays.

S-5 done 2026-12-11 (`plans/spikes/s5-spot-interruption.md`): with FIS, the interruption notice is in the metadata
service about 118 s before a normal shutdown of the OS; a Nix client connected to the worker gets an error at once.
All spikes of Phase 0 are done.

The spikes on AWS: Each spike is throwaway code in `spikes/<name>/` (a separate Go module or a Nix file), and a
result in `plans/spikes/<name>.md`. The spikes on AWS cost money: the operator runs them, or permits them with a
budget (an action of the user).

| Spike | Question | Needs AWS |
|-------|----------|-----------|
| S-1 (done) | Does nested virtualization work on `m8i` **spot** instances? Does a NixOS VM test run there, and how fast (compared with a local KVM host)? Does `CreateFleet` accept the CPU option? What do the spot prices look like? | yes |
| S-2 (done) | The prepared image (04 option A): build, upload with the EBS direct API, register. The time from `RunInstances` to SSH ready. | yes |
| S-3 (done) | nixos-anywhere (04 option C) on a Debian image, and option B. The time to ready. | yes |
| S-4 (done) | The build hook protocol of the pinned Nix: a hook in Go that answers `postpone` and `accept`. Remote store mode as a user that is not trusted. Remote builder mode: does `BuildDerivation` reach the hook (02 §3.3)? | no (VM test) |
| S-5 (done) | A spot interruption with AWS FIS: the notice in the metadata service, the time until the stop, what the client sees. | yes |

S-4 runs first: it needs no AWS account. S-1 decides if the concept works on AWS.

## Phase 1: the core without a cloud (release 0.1, done)

Status 2026-12-11: the steps a to f of 08 are done. The exit test passes (the VM test `worker-lost`). The release
0.1 waits for the user (tag and push).

- The `nixda` binary: `serve`, `build-hook`, `worker`, `status`, `workers list|drain|terminate`.
- The provider `static` (02 §8): a fixed list of hosts.
- The scheduler, the queue, the worker lifecycle, the moves of builds after an infrastructure failure.
- The NixOS modules `services.nixda` (coordinator) and `services.nixda-worker`.
- The VM tests of 07 level B.
- Exit test: a client builds through a coordinator on two static workers in a VM test. A worker fails during a
  build, and the build completes on the other worker.

## Phase 2: AWS on demand (release 0.2, done)

Status 2026-12-12: the steps a to i of 09 are done. The exit test passes on AWS with an EC2 coordinator (09 §3.4).
The release 0.2 waits for the user (tag and push).

The detailed plan is 09. Questions 12 to 15 are decided (06).


- The provider `aws` (03): launch, terminate, list, tags, spot, fallback types, the interruption notice.
- The worker image and `nixda aws upload-image` (04).
- Start on demand from zero, idle timeout, maximum lifetime, the dead-man check, the cost guards (02 §6).
- The OpenTofu example for the AWS resources.
- The metrics and `nixda status` with the instance hours.
- `nixda mcp` (IDEA-0007): an MCP server (stdio) on the Unix socket of the daemon, for debugging and development.
  Tools that read the state; tools that change something only when the operator enables them. A VM test of level B.
- Exit test (level C, on the account of the operator): a NixOS VM test of a real project builds through nixda from
  zero workers. After the idle timeout, no instance runs. A forced spot interruption (FIS) does not fail the build.

## Phase 2b: a coordinator outside AWS (release 0.3, done)

The detailed plan is 10. Questions 18 to 21 are decided (06).

- The hybrid host: the host builds for itself; only the selected builds go to EC2.
- IAM Roles Anywhere for the credentials; the SSH rule of the workers follows a dynamic address.
- The home server box1 of the user is the first coordinator outside AWS.

Status 2026-12-12: steps a to d of 10 are done. The user removed the change of `~/nixos` (step e); Phase 2c is first.

Status 2026-12-26: Phase 2d (12) replaces steps e and f of 10. A fast host with KVM is the coordinator outside
AWS, not box1.

## Phase 2c: a small EC2 coordinator that the operator stops (release 0.3, done except one run)

The detailed plan is 11. Questions 22 to 24 are decided (06).

- A `t3a.small` coordinator with a small disk; the operator starts it before a run and stops it after.
- The command `nixda-coordinator` (`up`, `down`, `status`); the access through the Nebula network of the user.
- The first project: the checks of magrathea (remote store mode).

Status 2026-12-26: the coordinator operates (11 §1 step f). Open: one full run of the magrathea checks with
`coordinator_cpu_credits = "unlimited"`. Phase 2e (13, part 2) makes this instance the coordinator that the clients
start.

## Phase 2d: a hybrid host that builds first (release 0.3, done)

The detailed plan is 12. Question 25 is decided (06).

- The host is a worker of a pool `local`; nixda counts its builds for all connections. The rest goes to EC2.
- A fast host with KVM replaces box1 in steps e and f of 10.

Status 2026-12-20: the steps a to e of 12 are done. The test on AWS passed (12 §3).
Status 2026-12-26: two fixes after large runs. Release 0.3.1 has the fix for a local lease without the output locks
(12 §5). The fix for a lease that the daemon does not know (12 §6) comes after 0.3.1.

## Phase 2e: a cache in the region, and a coordinator in AWS that starts on demand (next)

The detailed plan is 13. Questions 26 to 28 are decided (06). IDEA-0012 (change 3) and IDEA-0013 are promoted to
this phase.

- Part 1: an S3 binary cache in the region of the workers. Each input goes through the connection of the client
  one time, and each later worker substitutes it in the region.
- Part 2: the coordinator is a fixed EC2 instance. The clients start it with an SSH `ProxyCommand`, and it stops
  itself when idle. No host at home is special.

## Phase 3: the remote builder mode and more (no release set)

- The remote builder mode, if S-4 shows that the build hook is not sufficient (02 §3.3): the server side of the Nix
  protocol in nixda (IDEA-0002).
- Then the ideas, in an order that the user decides.
