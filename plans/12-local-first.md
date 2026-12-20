# 12 – Phase 2d: a hybrid coordinator that builds on the host first

The hybrid host of Phase 2b (10) selects by feature: a pool with `requireAnyFeature` takes each build that needs
one of its features. This is correct for a slow host (box1). A fast host with KVM can run a NixOS VM test itself.
There, EC2 is necessary only when the host has no free build slot. Question 25 (06) is decided.

An example of a client: a tool that sends each build through its own connection to the Nix daemon of the host
(the remote builder mode).

## 1. Steps

| Step | Content | Test |
|------|---------|------|
| a | The pool option `overflowOnly` and the rule of the hook (§2.1) | unit tests; the VM test `hybrid` |
| b | The documents: `docs/tutorial-home.md`, `examples/home/coordinator.nix` (§2.3) | the check `tutorial-home` |
| c | The configuration of the new host (replaces step e of 10) | the evaluation, offline |
| d | The first build through the new host, and one forced overflow (replaces step f of 10) | on AWS, with the agreement of the user |

## 2. Technical defaults (decided by the agent, 2026-12-20)

### 2.1 The rule "local first"

- The Nix daemon sends the field `amWilling` with each `try` of the hook protocol (S-4): 1 when the daemon can
  build the derivation on the host now.
- A pool gets the option `overflowOnly` (default off). With it, the hook declines a build while `amWilling` is 1.
  The daemon then builds on the host. When `amWilling` is 0, the hook uses the pool as today. The other rules of a
  pool stay (`features`, `requireAnyFeature`).
- `services.nixda.localBuilds.maxJobs` is the number of builds on the host. It is the point of the overflow.
- The module adds `kvm` to `system-features` of the host only when the host has it. This is the default of NixOS;
  the module does not change it.
- The cost guards (02 §6) do not change.

### 2.2 To check in the VM test `hybrid`

- The value of `amWilling` when all local slots are in use, and when the host does not have a feature of the build.
- A build that waits for a worker does not keep a local slot.
- With an idle worker and a free local slot, the build runs on the host. This is accepted: the idle timeout stops
  the worker.

### 2.3 The documents

- The tutorial for a coordinator at home gets a section for a fast host: `overflowOnly`, and `localBuilds.maxJobs`
  as a number, not `auto` (a VM test needs more than one CPU).

## 3. Risks

- A full run of large checks fills the local slots at once; the rest starts EC2 workers. The cost guards are the
  limit.
- The home connection: each EC2 build copies its inputs from the host or from the substituters of the worker (10).
- The builds of all users run on the host. The users of nixda are not `trusted-users` (02 §7.1).
