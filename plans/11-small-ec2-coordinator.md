# 11 – Phase 2c: a small EC2 coordinator that the operator stops and starts

The user wants to run the checks of a project (for example `~/plang/go/magrathea`, 57 NixOS VM tests) through nixda.
The coordinator is on EC2 (09, `docs/tutorial-aws.md`), not on box1: on a hybrid host (10), the builds
without a feature of `requireAnyFeature` stay on the slow host. On an EC2 coordinator, all builds go to the spot
workers (`localBuilds.maxJobs = 0`).

The coordinator runs only when the user needs it: the user starts it before a run and stops it after the run. A
stopped instance costs only its disk. Phase 2b (10) stays: steps a to d are done; steps e and f wait. The change of
`~/nixos` for box1 was removed at the request of the user (2026-12-12).

Questions 22 and 24 (06) are decided; question 23 is in discussion.

## 1. Steps

| Step | Content | Test |
|------|---------|------|
| a | The OpenTofu example: the variables `coordinator_volume_size` and `coordinator_cpu_credits`; the output `coordinator_instance_id` (§2.1) | the check `aws-example` (`tofu test`) |
| b | The command `nixda-coordinator` (`up`, `down`, `status`): start and stop the instance, the SSH rule of the client, the SSH config (§2.2) | shellcheck; a test with a fake `aws` and a fake `ssh` |
| c | The policy of the operator role for `nixda-coordinator` (§2.3, question 22) | the check `aws-example` |
| d | The documents: a section "a small coordinator that you stop" in `docs/tutorial-aws.md` (§2.4) | the check `tutorial-aws` |
| e | The coordinator configuration of the user (the pool for magrathea, §2.5), prepared by the agent | the evaluation, offline |
| f | The user: `tofu apply`, the deploy, the upload of the worker image, the first run of the magrathea checks (level C) | on AWS, with the agreement of the user |

## 2. Technical defaults (decided by the agent, 2026-12-12)

### 2.1 The instance

- Type `t3a.small` (2 vCPU with burst, 2 GiB memory; about 0.022 USD per hour in `eu-central-1`). The coordinator
  does not build: it receives the derivations, copies the inputs and outputs, and controls the workers.
- CPU credits `standard` (the new variable `coordinator_cpu_credits`; the AWS default of `t3a` is `unlimited`). When
  the credits are empty, the instance is slow, but it costs no more (ADR-0002: cost safety before speed). Record of
  the conflict: many copies at the same time can use all credits. Then the operator can set `unlimited`.
- Disk: the new variable `coordinator_volume_size` (default 100 GB, as before). The user sets 40 GB (about 3.80 USD
  per month). The coordinator configuration sets `nix.settings.min-free` (5 GB) and `max-free` (15 GB): the Nix
  daemon deletes old results when the disk is full. The results of nixda are not roots.
- No Elastic IP. The public address changes at each start; `nixda-coordinator up` writes the new address into the
  SSH config (§2.2). A public IPv4 address costs 0.005 USD per hour, also an Elastic IP of a stopped instance.
- `binaryCache.enable = false`: the checks need no HTTP cache. A client gets a result with
  `nix copy --from ssh-ng://nixda`.

### 2.2 The command `nixda-coordinator`

A shell script (awscli, ssh, jq), a flake app of nixda: `nix run NIXDA#nixda-coordinator -- up`. It finds the
instance by the tag `Name = nixda-<coordinator ID>-coordinator` (the OpenTofu example).

| Command | Function |
|---------|----------|
| `up` | Gets the public IPv4 address of the client (`https://checkip.amazonaws.com`). Sets the SSH rule of the coordinator security group to this address (description `nixda client`; question 23). Starts the instance and waits until SSH answers. Writes `~/.ssh/nixda-coordinator.conf`: `Host nixda` (user `nixda`) and `Host nixda-root` (user `root`), each with the new `HostName` and `HostKeyAlias nixda-<ID>`. The host key does not change, because the disk stays. |
| `down` | Reads `nixda status --json` (as `nixda-root`). If builds run or wait, it stops (the option `--force` continues). Stops the instance. Running workers power off through the dead-man check (02 §6). |
| `status` | The state of the instance, its address, and `nixda status` when it runs. |

- The user adds `Include ~/.ssh/nixda-coordinator.conf` to `~/.ssh/config` one time.
- Environment: `AWS_PROFILE` (default `nixda-operator`, question 22), `NIXDA_COORDINATOR_ID` (default `nixda`),
  `AWS_REGION` (default `eu-central-1`).
- After a start, the daemon compares its state with the cloud (orphans, 08). The tag of the coordinator stays the
  same, so the old workers are known.

### 2.3 The operator role

The script needs few permissions: `ec2:DescribeInstances`, `ec2:DescribeSecurityGroupRules`; `ec2:StartInstances`
and `ec2:StopInstances` only on instances with the tag `nixda:coordinator-instance=<ID>`;
`ec2:AuthorizeSecurityGroupIngress` and `ec2:RevokeSecurityGroupIngress` only on the coordinator security group.
The OpenTofu example writes this policy as the output `operator_policy`. The user makes a permission set from it
(question 22). The instance gets the tag `nixda:coordinator-instance=<ID>` (step a). It must not get the tag
`nixda:coordinator`: nixda lists its workers by this tag, and the policy of the coordinator permits
`ec2:TerminateInstances` on it. The coordinator would see itself as an orphan. Step a adds a test of the OpenTofu
example: the coordinator instance has no tag `nixda:coordinator`.

### 2.4 The use with magrathea

magrathea has the devshell command `check-remote` (remote store mode, evaluation on the client). Without changes:

```sh
nix run NIXDA#nixda-coordinator -- up
MAGRATHEA_REMOTE_STORE=ssh-ng://nixda check-remote
nix run NIXDA#nixda-coordinator -- down
```

### 2.5 The pool for magrathea

- `instanceTypes = [ "m8i.2xlarge" ]` (8 vCPU, 32 GiB), `maxJobs = 2`, `maxWorkers = 4`, `idleTimeout = "10m"`.
  The VM test `gui` of magrathea timed out with too little CPU.
- `limits.maxVcpus = 32` (the spot quota of the account), `limits.maxInstanceHoursPerDay = 10`.

## 3. Cost (estimates, `eu-central-1`)

| Item | Cost |
|------|------|
| Stopped coordinator (40 GB gp3) | about 3.80 USD per month |
| Running coordinator (`t3a.small` and public IPv4) | about 0.027 USD per hour |
| A full run of the magrathea checks | not measured; estimate 0.50 to 1 USD of spot workers |

Example: 40 hours of the coordinator in one month and 10 full runs: about 15 USD. The budget of the account is
30 USD per month (the SCP `nixda-stop`).

## 4. Risks

- 2 GiB memory: the Nix daemon of the coordinator copies large closures (NixOS systems of the VM tests). Step f
  measures the memory.
- The first run of magrathea builds all Go packages and NixOS systems on the workers; the coordinator copies each
  output. A run after it gets most outputs from the store of the coordinator.
- When the user forgets `down`, the coordinator runs (about 20 USD per month). IDEA-0008 (the coordinator stops
  itself) can solve this later.
