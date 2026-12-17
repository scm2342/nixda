# 11 – Phase 2c: a small EC2 coordinator that the operator stops and starts

The user wants to run the checks of a project (for example `~/plang/go/magrathea`, 57 NixOS VM tests) through nixda.
The coordinator is on EC2 (09, `docs/tutorial-aws.md`), not on box1: on a hybrid host (10), the builds
without a feature of `requireAnyFeature` stay on the slow host. On an EC2 coordinator, all builds go to the spot
workers (`localBuilds.maxJobs = 0`).

The coordinator runs only when the user needs it: the user starts it before a run and stops it after the run. A
stopped instance costs only its disk. Phase 2b (10) stays: steps a to d are done; steps e and f wait. The change of
`~/nixos` for box1 was removed at the request of the user (2026-12-12).

Questions 22 to 24 (06) are decided.

## 1. Steps

| Step | Content | Test |
|------|---------|------|
| a | The OpenTofu example: the variables `coordinator_volume_size` and `coordinator_cpu_credits`; the output `coordinator_instance_id` (§2.1) | the check `aws-example` (`tofu test`) |
| b | The command `nixda-coordinator` (`up`, `down`, `status`): start and stop the instance (§2.2) | shellcheck; a test with a fake `aws` and a fake `ssh` |
| c | The policy of the operator role for `nixda-coordinator` (§2.3, question 22) | the check `aws-example` |
| d | The documents: a section "a small coordinator that you stop" in `docs/tutorial-aws.md` (§2.4, §2.6) | the check `tutorial-aws` |
| e | The coordinator configuration of the user (the pool for magrathea, §2.5; the Nebula network, §2.6), prepared by the agent | the evaluation, offline |
| f | The user: `tofu apply`, the deploy, the join to the Nebula network, the upload of the worker image, the first run of the magrathea checks (level C) | on AWS, with the agreement of the user |

Status: steps a and c done (2026-12-12): the variables `coordinator_volume_size` and `coordinator_cpu_credits`, the
tag `nixda:coordinator-instance`, the outputs `coordinator_instance_id` and `operator_policy`, the test run `small`
of the OpenTofu example.
Step b done (2026-12-12): the package `nixda-coordinator` (`nix/coordinator/`), the check `nixda-coordinator` (a fake
`aws` and a fake `ssh`). `down` also terminates the idle workers before the stop: else they run until the dead-man
check stops them.
Step d done (2026-12-12): `docs/tutorial-aws.md` §8, the README; the checks `tutorial-aws` and `tutorial-home` pass.
Step e prepared (2026-12-12) in `~/nixda-aws` (not in git): `tofu/` (the example and `terraform.tfvars`),
`coordinator/` (a flake with the inputs nixda and magrathea from gitea, the minimal package `magrathea-agent`, the
declarative join with `joinFile`), `README.md` (the steps of the user). The system evaluates offline with the local
nixda and magrathea v0.41.0 (`--override-input`), and `nixda config check` accepts its config. The lock of the gitea
inputs is an action of the user (after the push of nixda). Next: step f (the user).
Step f started (2026-12-17): the instance exists (`tofu apply`). Two problems on the way:
- The portal login of the old admin user failed (the same email as the Builder ID of the user). The user invited
  a new admin user in Identity Center.
- The SCP `nixda-guardrails` permits only the types `m8i`, `c8i` and `r8i`. The user added `t3a.small` to the two
  lists of instance types (`docs/aws-setup/policies/scp-nixda-guardrails.json`, not in git). An account with this
  SCP must do the same before `tofu apply`.
- EC2 key pairs take only RSA and ED25519; the YubiKey of the user offers ECDSA in its agent. The first login uses
  a bootstrap key (ED25519). A new key pair does not replace the instance (the same key name): use
  `tofu apply -replace`.
The coordinator operates (2026-12-17): the deploy, the join to the Nebula network and the policy are done;
`ssh root@10.20.0.251 nixda status` shows the pool `kvm`. Next: close the public SSH, the worker image, the first
run.
First run (2026-12-17), three findings:
- `check-remote` of magrathea (`nix flake check --store ssh-ng://…`) builds nothing remotely: it does not copy the
  derivations. `nix build --eval-store auto --store ssh-ng://nixda` with all checks operates.
- 2 GiB memory are not sufficient ("unable to fork" after about 500 small builds): 4 GiB swap on the coordinator.
- The isolation of the workers dropped DNS: the resolver of the VPC is on a private address. Fixed in the worker
  module (port 53 open for the build users, plans/02 §7.2); the worker image must be built and uploaded again.
- Later findings: the Android SDK needs `i686-linux` (a second pool `i686`, IDEA-0010); a stale Maven hash in
  magrathea (its bug); the disk was full (now 80 GB); the CPU credits of the `t3a.small` ran out (steal 50 to 70 %,
  each copy to a worker was slow). The user set `coordinator_cpu_credits = "unlimited"`. Open: change the default
  of the example and §2.1 after a full run with it.

## 2. Technical defaults (decided by the agent, 2026-12-12)

### 2.1 The instance

- Type `t3a.small` (2 vCPU with burst, 2 GiB memory; about 0.022 USD per hour in `eu-central-1`). The coordinator
  does not build: it receives the derivations, copies the inputs and outputs, and controls the workers.
- CPU credits `standard` (the new variable `coordinator_cpu_credits`; the AWS default of `t3a` is `unlimited`). When
  the credits are empty, the instance is slow, but it costs no more (ADR-0002: cost safety before speed). Record of
  the conflict: many copies at the same time can use all credits. Then the operator can set `unlimited`.
- Disk: the new variable `coordinator_volume_size` (default 100 GB, as before). The user set 40 GB first; the first
  run of the magrathea checks filled it (step f). Now 80 GB (about 6.40 USD per month), with 4 GiB of it for swap.
  The coordinator configuration sets `nix.settings.min-free` (5 GB) and `max-free` (15 GB): the Nix daemon deletes
  old results when the disk is full. The results of nixda are not roots.
- No Elastic IP. The public address changes at each start; the clients use the fixed address in the Nebula network
  (§2.6). The instance keeps a public IPv4 address for its connections to the internet (the subnets have no NAT
  gateway); it costs 0.005 USD per hour while the instance runs.
- `binaryCache.enable = false`: the checks need no HTTP cache. A client gets a result with
  `nix copy --from ssh-ng://nixda`.

### 2.2 The command `nixda-coordinator`

A shell script (awscli, ssh, jq), a flake app of nixda: `nix run NIXDA#nixda-coordinator -- up`. It finds the
instance by the tag `Name = nixda-<coordinator ID>-coordinator` (the OpenTofu example).

| Command | Function |
|---------|----------|
| `up` | Starts the instance and waits until `nixda status` answers through SSH (`nixda-root`, the address in the Nebula network, §2.6). The time limit is 5 minutes. |
| `down` | Reads `nixda status --json` (as `nixda-root`). If builds run or wait, it stops (the option `--force` continues). Terminates the workers (`nixda workers terminate`) and stops the instance. Running workers power off through the dead-man check (02 §6). |
| `status` | The state of the instance, its address, and `nixda status` when it runs. |

- The SSH config of the client does not change (§2.6): `Host nixda` (user `nixda`) and `Host nixda-root` (user
  `root`), both with `HostName 10.20.0.251`.
- Environment: `AWS_PROFILE` (default `nixda-operator`, question 22), `NIXDA_COORDINATOR_ID` (default `nixda`),
  `AWS_REGION` (default `eu-central-1`), `NIXDA_COORDINATOR_SSH` (default `nixda-root`).
- After a start, the daemon compares its state with the cloud (orphans, 08). The tag of the coordinator stays the
  same, so the old workers are known.

### 2.3 The operator role

The script needs few permissions: `ec2:DescribeInstances`; `ec2:StartInstances` and `ec2:StopInstances` only on
instances with the tag `nixda:coordinator-instance=<ID>`. The OpenTofu example writes this policy as the output
`operator_policy`. The user makes a permission set from it (question 22). The instance gets the tag
`nixda:coordinator-instance=<ID>` (step a). It must not get the tag `nixda:coordinator`: nixda lists its workers by
this tag, and the policy of the coordinator permits `ec2:TerminateInstances` on it. The coordinator would see itself
as an orphan. Step a adds a test of the OpenTofu example: the coordinator instance has no tag `nixda:coordinator`.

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

### 2.6 The access through the Nebula network of the user (question 23)

- The coordinator is a device of the Nebula network `mesh` of the user (managed by magrathea), with the fixed
  address `10.20.0.251` and the device name `nixda`. The lighthouse (lighthouse) finds the coordinator after each
  start; the address of the client and the public address of the coordinator are not important.
- The coordinator security group has no rule for incoming traffic in normal operation. The Nebula agent opens the
  connections to the lighthouse; the direct paths work through the security group (it is stateful), else the relay
  (lighthouse) carries them. In the network, sshd answers on `10.20.0.251`.
- The policy of magrathea (the user): `allow from group:home to device:nixda tcp/22` and
  `allow from group:work to device:nixda tcp/22`. The device gets no group.
- The first deploy and the join need SSH through the public address: the user applies the OpenTofu example with
  `client_cidrs` set to the current address, deploys, joins the device, and then applies the example again with
  `client_cidrs = []`. The join state stays on the disk after a stop. The same way is the fallback when the Nebula
  network does not operate.
- The join token: `magrathea admin token create -ip4 10.20.0.251 -out nixda.mgjoin` (the user).
- The coordinator flake pins magrathea (its own lock). Record of the conflict (ADR-0002): nixda runs the checks of
  magrathea, and magrathea gives the access to nixda. A faulty release of magrathea on the coordinator can block the
  access. Thus the user updates magrathea on the coordinator only after the checks of the release pass.
- The traffic in the Nebula network is small: in the remote store mode, only the derivations and the sources go
  from the client to the coordinator. The copies between the coordinator and the workers stay in the VPC.

## 3. Cost (estimates, `eu-central-1`)

| Item | Cost |
|------|------|
| Stopped coordinator (80 GB gp3) | about 6.40 USD per month |
| Running coordinator (`t3a.small` and public IPv4) | about 0.027 USD per hour |
| A full run of the magrathea checks | not measured; estimate 0.50 to 1 USD of spot workers |

Example: 40 hours of the coordinator in one month and 10 full runs: about 18 USD. The budget of the account is
30 USD per month (the SCP `nixda-stop`).

## 4. Risks

- 2 GiB memory: the Nix daemon of the coordinator copies large closures (NixOS systems of the VM tests). Step f
  measures the memory.
- The first run of magrathea builds all Go packages and NixOS systems on the workers; the coordinator copies each
  output. A run after it gets most outputs from the store of the coordinator.
- The Nebula network is necessary for the access: when the lighthouse (lighthouse) does not operate, the user uses the
  fallback of §2.6.
- When the user forgets `down`, the coordinator runs (about 20 USD per month). IDEA-0008 (the coordinator stops
  itself) can solve this later.
- An SCP that limits the instance types refuses the type of the coordinator (step f). Add the type to the SCP.
