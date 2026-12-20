# 09 – Phase 2: AWS on demand (release 0.2)

This plan details Phase 2 of 05. It uses the results of the spikes S-1 to S-5 (`plans/spikes/`). The core of Phase 1
(08) stays: the build hook, the daemon, the scheduler, the worker lifecycle, the moves of builds. Phase 2 adds the
provider `aws`, the worker image, the cost guards, the metrics and the MCP server (IDEA-0007).

## 1. Steps

| Step | Content | Test |
|------|---------|------|
| a | Provider interface for clouds: boot data, a new host key for each worker, instance details (type, zone, market, launch time), error classes (no capacity, quota, permanent), events (spot notice, rebalance) | unit tests with the fake provider |
| b | `nixda mcp` (IDEA-0007): an MCP server (stdio) on the Unix socket; read tools first | unit tests; VM test `basic` (subtest) |
| c | `internal/provider/aws`: launch templates, `CreateFleet`, `TerminateInstances`, `DescribeInstances` by tag, the error mapping | unit tests with a fake EC2 API |
| d | The worker on AWS: boot data from the metadata service, the spot watcher, `nixosConfigurations.worker-aws`, `packages.worker-image-aws` | VM test `aws-worker` with a fake metadata service; evaluation check `worker-aws` |
| e | `nixda aws upload-image`, `nixda aws images list|prune`; the image of a pool by ID or by tag | unit tests with fake EBS and EC2 APIs; one upload on AWS (level C, together with step i) |
| f | The daemon on AWS: spot notice and rebalance → `draining`; launch errors → back-off and fallback; the comparison with the cloud; the cost guards | unit tests with a fake clock |
| g | Metrics (Prometheus), `nixda status` with instance hours and a cost estimate; the MCP tools for these | unit tests; VM test |
| h | The NixOS module options for AWS, the IAM policy of the coordinator as a file, the OpenTofu example (`examples/aws/`) | `check` (module evaluation, `tofu validate`) |
| i | Level C tests (`aws-e2e`) and the exit test of 05 | on AWS, with the agreement of the user |

The MCP server comes early (step b), so that the agent can use it to examine the daemon during steps c to i.

Status: step a done (2026-12-11): `internal/bootdata`, `internal/sshkey` (ed25519 keys in the OpenSSH format
without a dependency), the provider interface (`LaunchSpec` with boot data, `ErrPermanent`, instance details), the
heartbeat report with the spot events (02 §8), `nixda status` with the reason, the type and the error of a pool.
Step b done (2026-12-11): `nixda mcp` (§2.5).
Step c done (2026-12-11): `internal/provider/aws`, the configuration of the provider and of its pools (§2.1), the
AWS SDK as the first dependency.
Step d done (2026-12-11): `nixda worker boot` and `nixda worker spot-watch`, `services.nixda-worker.cloud`, the
system `worker-aws` and the package `worker-image-aws`, the VM test `aws-worker` (§2.2).
Step e done (2026-12-11) without the upload on AWS: the first upload is the first step of the level C tests (§3),
because an upload alone repeats S-2.
Step f done (2026-12-11): the comparison with the cloud, the cost guards, the heartbeat of spot workers every 10 s,
the reason of a postpone for the client (§2.4).
Step g done (2026-12-11): the metrics, the cost estimate, the MCP tools `metrics` and `worker_journal` (§2.5).
Step h done (2026-12-11): the module options for AWS, `examples/aws/` (the IAM policy, the OpenTofu example), the
checks `module-aws` and `aws-example`, `nixda config check` (§2.6, §2.7). Next: step i, with the user (§3).
Step i, the harness done (2026-12-11): `aws-e2e`, the development coordinator, the check `aws-e2e` (§3.1).
Step i, the level C test with the local coordinator passed (2026-12-11, §3.2).
Step i done (2026-12-12): the exit test with an EC2 coordinator from the OpenTofu example passed (§3.4). Phase 2 is
done. The release 0.2 waits for the user (tag and push).

## 2. Technical defaults (decided by the agent, 2026-12-11)

### 2.1 The launch

- `CreateFleet` (type `instant`, one instance, `DefaultTargetCapacityType` from the pool, allocation
  `price-capacity-optimized`, question 14) with a launch template of the pool. Overrides: each instance type of the
  pool × each subnet (S-1 §3.4).
- `CreateFleet` cannot set the user data for each request. The boot data is different for each worker (its host
  key, 04 §4). Thus, the daemon makes a **new version of the launch template for each worker** (with the user data),
  launches with this version, and deletes the version after the launch. A template has a maximum of 10000 versions;
  the deletion keeps the count low.
- Security: the user data has the private host key of the worker. Principals with `ec2:DescribeLaunchTemplateVersions`
  or `ec2:DescribeInstanceAttribute` in the account can read it. The key is valid only for this one worker, and only
  the coordinator trusts it. The deletion of the version after the launch makes the time shorter. The account of
  nixda is in the trust domain of the operator (02 §7.1).
- One launch template for each pool: `nixda-<coordinator>-<pool>`, with the tags of 03 §6. The provider makes it at
  the first launch of the pool. Each version of a worker has the full launch data (not only the user data), so a
  change of the configuration needs no change of the template.
- The AWS SDK for Go v2 (`aws-sdk-go-v2`: `config`, `service/ec2`; license Apache-2.0) is the first dependency of
  nixda. The signatures (SigV4) and the chain of the credentials (SSO, instance profile) are security code; nixda
  does not implement them itself (ADR-0002). The binary has 12 MB.
- The public host key of the worker is also in the tag `nixda:host-key` of the instance. After a restart, the daemon
  reads it (`List`) and can use the running workers without trust on first use. A VM without this tag is terminated.
- The configuration (02 §9): `providers.aws` = `region`, `subnetIds`, `securityGroupIds`, `connect` (`private`,
  default: the coordinator is in the VPC; `public`: the coordinator is outside AWS, for example during the
  development). A public address comes from the setting of the subnet (`MapPublicIpOnLaunch`), not from the launch
  template. The pools: `instanceTypes`, `market` (`spot`, default, or `on-demand`), `imageId` or `imageTag`,
  `volumeSize` (default 200 GiB). The provider waits a maximum of 60 s for the address of a new instance; then it
  terminates the instance.
- Errors: `InsufficientInstanceCapacity`, `MaxSpotInstanceCountExceeded`, `VcpuLimitExceeded` and an empty fleet
  without an error are "no capacity" (back-off, 03 §4). A fleet with a capacity error for one override is also "no
  capacity". Throttling and server errors are transient (back-off). An error of the permissions or of the parameters
  (codes `Invalid…`, `Unauthorized…`, `AuthFailure`, `MissingParameter`, `OptInRequired`) is permanent: the pool
  goes to the state `error`, `nixda status` shows the message, and the daemon tries again only after 15 minutes.

### 2.2 The worker on AWS

- `nixda worker boot` (a service before `sshd`): it reads the boot data from the metadata service (IMDSv2, as root),
  writes the host key and the authorized key, and the settings (`max-jobs`, `cores`, `heartbeatMaxAge`,
  `hardDeadline`). Without boot data, the worker shuts down after 10 minutes (it cannot be used).
- `nixda worker spot-watch`: it reads `spot/instance-action` and `events/recommendations/rebalance` every 5 seconds
  and writes them to `/run/nixda-worker/spot.json`. The heartbeat command of 08 §4 gives this file to the daemon.
  The worker monitor asks every 10 seconds on AWS (S-5: about 118 s from the notice to the stop).
- The image: the Amazon image module of nixpkgs, raw, UEFI (S-2), the module `services.nixda-worker` and the AWS part
  of it. The time to ready of S-2 is 33 to 35 s; a smaller image is optional work.
- VM tests: a fake metadata service (a small HTTP server of the test on its own node; the option
  `services.nixda-worker.cloud.metadataEndpoint` points to it). It gives the boot data, and on request a spot
  notice. The coordinator of the test uses the static provider with the host key of the boot data. Thus, the boot
  path, the build and the spot notice (notice → spot watcher → heartbeat → `draining`) have level B tests without AWS.
- The files of the boot data: the host key in `/etc/ssh/ssh_host_ed25519_key` (0600), the key of the coordinator in
  `/run/nixda-worker/authorized_keys` (an `AuthorizedKeysFile` of sshd), `max-jobs` and `cores` in
  `/run/nixda-worker/nix.conf` (`!include`), the dead-man settings in `/run/nixda-worker/boot.json`. `sshd` needs
  the boot service: without boot data, sshd does not start (no key of its own), and the dead-man check (10 minutes
  without a heartbeat) shuts the worker down.
- The Amazon image of nixpkgs has `amazon-init`: it executes the user data (a shell script, or a NixOS configuration
  with `nixos-rebuild`). `worker-aws` turns it off, and the SSM agent also. The check `worker-aws` asserts this.
  `fetch-ec2-metadata` keeps a copy of the user data in `/etc/ec2-metadata/user-data` (only root can read it); this
  is the same exposure as the host key file.
- The check `worker-image-aws` builds the image. The image has a root file system of 8 GiB: the 4 GiB of nixos-26.11
  have too few inodes for the worker system. The image of nixos-26.11 booted on AWS in 34 s (2026-12-20, m8i.2xlarge
  spot).
- The boot of the image: S-2 measured it (UEFI, 33 to 35 s). The image of nixda gets its first boot on AWS in step
  e (upload) or i. A local boot check in QEMU is optional work.

### 2.3 The images

- `nixda aws upload-image [--label L] <image>`: the code of S-2 (EBS direct API, 32 parallel blocks, blocks of zeros
  are not sent), the wait until the snapshot is `completed`, then `RegisterImage` (boot mode and architecture from
  `image-info.json`, ENA, IMDSv2 only) with the tags `nixda:coordinator`, `nixda:image` (the label, default
  `worker`) and `nixda:source` (the store path of the image; `image-info.json` has no path of the system). It prints
  the AMI ID. When an AMI with the same `nixda:source` exists, the command prints its ID and uploads nothing. When a
  step after `StartSnapshot` fails, the command deletes the snapshot (a snapshot without an AMI costs money).
- The command reads the region and the coordinator ID from the configuration (`--config`), and the credentials from
  the environment (`AWS_PROFILE`).
- Phase 2 does not upload images automatically. The operator runs the command once for each new worker system (from
  a host in AWS it is fast; from a home network it took 10 minutes for 2.5 GB in S-2).
- A pool names its image by `imageId`, or by `imageTag` (the newest AMI with this `nixda:image` tag).
- `nixda aws images list` shows the AMIs of the coordinator and the pools that use them (by `imageId`, or the newest
  AMI of an `imageTag`). `nixda aws images prune [--min-age 168h] [--dry-run]` deletes the AMIs and snapshots of the
  coordinator that no pool uses and that are older than `--min-age` (default 7 days).

### 2.4 Cost guards and state

- Limits of 02 §6: `maxWorkers` for each pool, `limits.maxVcpus` in total, `limits.maxInstanceHoursPerDay`. Only
  cloud workers count (not the provider `static`).
- The vCPUs of an instance type come from its size (`large` 2, `xlarge` 4, `4xlarge` 16). A running worker counts
  with its type; a launch counts with the largest type of its pool. With `maxVcpus`, the configuration check refuses
  a type with an unknown size (for example `metal`).
- The instance hours of the day (UTC) are in `usage.json` in the state directory (`StateDir`), by instance type.
  The daemon counts them at each round of the pool manager and writes the file at each comparison with the cloud
  (each minute). This is not a database: the cloud stays the source of truth for the workers (02 §2.2). After a
  restart, the daemon adds the hours of the running workers from the time of the last write (or from their launch
  times, at the earliest from the start of the day).
- At a limit, the daemon starts no new workers; the running workers continue. Waiting builds get `postpone` with
  the reason; the build hook shows it to the client once, and again when it changes ("nixda: the build waits: the
  daily limit of instance hours (200) is reached; …"). `nixda status` shows it as the problem of the pool, and the
  instance hours of the day.
- The comparison with the cloud (each minute, `intervals.reconcile`): a VM with the tag of the coordinator that the
  daemon does not know is terminated; a worker whose VM is not in the list is `lost` (its builds move). Both only
  for VMs older than 3 minutes (a launch takes up to a minute; the lists of EC2 are eventually consistent).
- The heartbeat of spot workers comes every 10 s (`intervals.monitorSpot`), of the other workers every 30 s.
- The cost estimate of `nixda status` and of the metrics: the instance hours of each type × the spot price
  (`DescribeSpotPriceHistory`, Linux, the highest price of the zones; read again after one hour). The hours of
  on-demand instances have their own key (`<type> on-demand`) and no estimate: EC2 has no API for the on-demand
  prices (only the Pricing API, which needs other permissions).

### 2.5 Metrics and MCP

- Metrics: a Prometheus endpoint on `127.0.0.1:9469` (`metrics` in the configuration, `none`: off; the module
  passes it through `services.nixda.settings`). Own code for the text format (no dependency). The metrics:
  `nixda_launches_total{pool,result}` (ok, no_capacity, permanent, error), `nixda_workers_lost_total`,
  `nixda_spot_events_total{pool,event}`, `nixda_builds_total{pool,outcome}`, `nixda_build_retries_total`,
  `nixda_workers{pool,state}`, `nixda_pool_slots`, `nixda_pool_free_slots`, `nixda_pool_waiting`,
  `nixda_pool_oldest_wait_seconds`, `nixda_pool_error`, `nixda_pool_limited`, `nixda_instance_hours_today{type}`,
  `nixda_cost_estimate_today_dollars`.
- `nixda mcp`: transport stdio, connects to the Unix socket (the same rights as the CLI). Read tools: status, pools,
  workers, queue, leases, the reason for a wait, the journal of a worker (through SSH), metrics. Change tools
  (drain, terminate) only with `--allow-changes`. Build logs and journals are marked as untrusted data.
- An own small implementation of the stdio transport (`internal/mcp`), not the Go SDK for MCP: JSON-RPC 2.0 with one
  message on each line, and only `initialize`, `ping`, `tools/list` and `tools/call`. Thus nixda stays without a
  dependency for the MCP server (ADR-0004), with less risk in the supply chain (ADR-0002).
- The tools of step b: `status`, `pools`, `workers`, `queue`, `why_waiting`; with `--allow-changes` also
  `drain_worker` and `terminate_worker`. Step g adds `metrics` and `worker_journal`: the daemon API has
  `GET /v1/metrics` and `GET /v1/workers/{id}/journal?lines=N`. The daemon runs `nixda worker journal` through the
  SSH connection of the heartbeat; the worker reads a fixed list of units (the nixda units, `nix-daemon`, `sshd`;
  the user `nixda` is in the group `systemd-journal`). The tool marks the journal as untrusted.

### 2.6 IAM

The IAM policy of the coordinator is a file in the repository (`examples/aws/coordinator-policy.json.tftpl`, a
template with `${region}`, `${account}` and `${coordinator}`), from 03 §6 and the findings of the spikes. Each
condition on a tag requires the value of this coordinator (not only the key, as the policy of the spikes):

- `ec2:CreateFleet` on the fleet with `aws:RequestTag`, and on the existing resources (S-1 §3.4); `ec2:RunInstances`
  with the instance types and the tag; `ec2:CreateTags` only at creation.
- `ec2:CreateLaunchTemplate` with the tag, `ec2:CreateLaunchTemplateVersion` and `ec2:DeleteLaunchTemplateVersions`
  only for templates with the tag; `ec2:DescribeLaunchTemplates`.
- `ec2:TerminateInstances` only with `aws:ResourceTag/nixda:coordinator`.
- For `upload-image`: `ebs:StartSnapshot` with the tag, `ebs:PutSnapshotBlock` and `ebs:CompleteSnapshot` on tagged
  snapshots, `ec2:RegisterImage` on the image (tag) and on tagged snapshots (S-2 §3.4), `ec2:DeregisterImage` and
  `ec2:DeleteSnapshot` on tagged resources, `ec2:DescribeSnapshots`. `ebs:StartSnapshot` with tags also needs
  `ec2:CreateTags` on `arn:aws:ec2:<region>::snapshot/*` (the first run of step i, 2026-12-11: AccessDenied). AWS does
  not document the value of `ec2:CreateAction` for this call. Thus, the policy has two statements, and each one is
  sufficient: `StartSnapshot` in the list of `ec2:CreateAction`, and `ec2:CreateTags` on snapshots with the tag of
  this coordinator in the resource and in the request. S-2 had a similar statement on the resource tag. Both
  statements do not let the coordinator tag the snapshots of others.
- `ec2:Describe*` (instances, images, spot prices, subnets).
- `iam:CreateServiceLinkedRole` for `spot.amazonaws.com` and `ec2fleet.amazonaws.com` (the first spot launch of an
  account needs it).
- To verify on AWS (step i): the tags of a launch template version are request tags (`aws:RequestTag`) for the
  instance and the volume of `RunInstances` in `CreateFleet`; `ebs:StartSnapshot` accepts the condition on
  `aws:RequestTag`. A pool with an `imageId` of an AMI without the tag `nixda:coordinator` needs a wider statement.

### 2.7 The NixOS module and the OpenTofu example

- `services.nixda`: `sshPublicKey`, `providers.aws` (`region`, `subnetIds`, `securityGroupIds`, `connect`,
  `environmentFile` for the credentials of a coordinator without an instance profile), the AWS options of a pool
  (`instanceTypes`, `market`, `imageId`, `imageTag`, `volumeSize`, `cores`), `limits.maxVcpus`,
  `limits.maxInstanceHoursPerDay`. Assertions: an `aws` pool needs `providers.aws` and `sshPublicKey`, and exactly
  one of `imageId` and `imageTag`.
- `nixda serve` refuses unknown fields in `config.json` (a misspelled option in `settings` is an error).
  `nixda config check` checks a file; the check `module-aws` uses it on the file of the module.
- `examples/aws/main.tf`: a VPC with one public subnet in each zone (public addresses at the launch, no NAT
  gateway), the security groups of the coordinator (SSH and port 5000 from `client_cidrs`) and of the workers (SSH
  only from the coordinator, or from `external_coordinator_cidrs` for a coordinator outside AWS), the IAM role and
  the instance profile of the coordinator, and an optional coordinator instance (`coordinator_ami`). These resources
  have the tag `nixda:infra`, not `nixda:coordinator`: the coordinator cannot change them. The output `nixos_module`
  gives the values for `services.nixda`. The check `aws-example` runs `tofu validate` (the AWS provider of nixpkgs,
  without network) and checks the policy as JSON.

## 3. The exit test (level C)

`aws-e2e` (a devshell command) runs the exit test of 05 on the account of the operator:

0. `nixda aws upload-image` uploads `packages.worker-image-aws` (the level C test of step e); `nixda aws images
   list` shows the AMI.
1. The coordinator starts with zero workers. During the development it runs on the host of the operator, with the
   permission set `NixdaCoordinator` (questions 12, 13): a local NixOS VM (QEMU) with the module `services.nixda`,
   `connect = public`, and short-term credentials of the profile `nixda-coordinator` in an `environmentFile`
   (`aws configure export-credentials`). The network: the default VPC and one security group for each run (SSH
   only from the public address of the host), made and deleted by the test script with the profile `nixda`
   (question 16). The OpenTofu example runs only for the exit test; the user applies and destroys it with an
   administrator role (question 17). The exit test runs one time with an EC2 coordinator from
   the OpenTofu example. Budget: 10 USD for all level C tests of Phase 2 (question 15).
2. A client builds a NixOS VM test of nixpkgs with two or more nodes (needs `kvm`) through nixda in the remote store
   mode. A worker starts on demand; the build succeeds; the result is signed on the coordinator.
3. A second build starts; during it, FIS interrupts the worker (S-5). The build moves to a new worker and succeeds.
   The client sees a message about the move, not a failure.
4. After the idle timeout, no worker runs.
5. The end check: no instance, launch template version or volume with the tag of the test coordinator remains
   (07 level C).

### 3.1 The harness (decided by the agent, 2026-12-11)

- `nixosConfigurations.dev-coordinator` (`nix/e2e/coordinator.nix`): a QEMU VM with `services.nixda`, the
  coordinator ID `nixda-dev`, the provider aws with `connect = public`, one pool `kvm` (`m8i.large`, `m8i.xlarge`;
  spot; at most 2 workers; 2 slots; idle timeout 5 minutes; `imageTag = worker`). Low limits: `maxVcpus = 8`,
  `maxInstanceHoursPerDay = 4`.
- The values of a run are not in the Nix store. `aws-e2e` writes them into `.state/aws-e2e/vm/` (ignored by git):
  the keys, the AWS credentials (`aws configure export-credentials`), and `runtime.json` (the security group, the
  subnets, the public key). The VM gets this directory as `/mnt/e2e`. The unit `e2e-setup` copies the files to
  `/run/e2e` and merges `runtime.json` into `config.json` before nixda starts.
- The VM gets a new disk for each run. Thus, the test builds are never in the store of the coordinator.
- The test builds (`legacyPackages.x86_64-linux.e2e.quick` and `.long`, `nix/e2e/test.nix`): a NixOS VM test with
  two nodes. `long` has the same nodes and a sleep of 300 s, so that FIS can interrupt the worker during the build.
- The client is the Nix client of the host (remote store mode, `ssh-ng://nixda@127.0.0.1`, port forwarding). The
  script uses a separate root key for `nixda status` in the VM.
- `aws-e2e selftest` starts the VM without AWS (placeholder values) and checks the setup, the daemon and the access
  of the client. `aws-e2e cleanup` stops the VM, terminates the workers, and deletes the security groups, the FIS
  templates and the launch templates of the test. The AMIs stay for the next run.
- The security groups and the FIS templates have the tag `nixda:coordinator=nixda-e2e` (the permission set
  `NixdaSpikes` needs the tag key). The coordinator `nixda-dev` does not change them.

### 3.2 Results of the first runs (2026-12-11)

| Run | Result | Cause and fix |
|-----|--------|---------------|
| 1 | Fail at the upload (AccessDenied) | `ebs:StartSnapshot` with tags needs `ec2:CreateTags` (§2.6); the user changed the permission set |
| 2 | Fail in the test build after 15 minutes | nginx without a virtual host does not listen (a fault of the test, not of nixda) |
| 3 | Pass | - |

Run 3 (steps 0 to 5 of §3, with the local coordinator):

- The upload: 555 s (4746 blocks, 3446 zero blocks not sent; with the wait for the AMI). Again: 1 s (the tag
  `nixda:source`).
- `quick`: two spot workers (`m8i.large`) start from zero for the closures of the nodes; each is ready 30 to 36 s after
  the launch. The build takes 171 s with the start. The result has the signature of the coordinator.
- `long`: FIS sends the spot notice. nixda drains the worker at once, and the client gets the message
  "worker … failed (the worker is draining (spot interruption notice …)); building … again on another worker". The
  build moves to the other worker and succeeds (500 s in total).
- 304 s after the last build, no worker runs (idle timeout 5 minutes).
- `nixda status`: 0.35 instance hours, cost estimate 0.02 USD. The end check finds no instance, no worker version of
  a launch template and no volume of the coordinator.
- The cost of the three runs: below 0.30 USD (FIS about 0.20 USD).
- The launch template tags are request tags for the instances and volumes of `CreateFleet` (§2.6: verified). The
  subnets of the default VPC give public addresses with the overrides of `CreateFleet` (`connect = public`).
- The test is a NixOS VM test of nixda (`nix/e2e/test.nix`), not of nixpkgs: the tests of nixpkgs are in the public
  cache, and the worker would then not build them.

### 3.3 The exit test with an EC2 coordinator (decided by the agent, 2026-12-11)

- The coordinator ID stays `nixda-dev`: the AMI of the workers (tag `nixda:coordinator`) stays usable. The local VM
  and the EC2 coordinator do not run at the same time.
- The operator applies the OpenTofu example with an administrator role (question 17): `aws-e2e ec2-plan` prints the
  commands. The instance gets the official NixOS AMI (legacy BIOS) and the new optional key pair
  (`coordinator_ssh_key`, the root key of `aws-e2e`).
- `aws-e2e ec2-run` finds the instance, the subnets and the security group of the workers by the tag `nixda:infra`.
  It copies the values of the run to `/var/lib/nixda-e2e`, copies `nixosConfigurations.ec2-coordinator` with
  `nix copy --substitute-on-destination`, and switches (S-3 option B). The credentials come from the instance
  profile; the workers have `connect = private`. Then the steps 4 to 7 of §3, as with the VM.
- The cleanup stops the daemon and deletes the workers and the launch template; the operator then runs
  `tofu destroy`.
- Cost estimate: below 0.50 USD (the coordinator `m8i.large` on demand for about one hour, the workers, FIS).

### 3.4 Results of the exit test with the EC2 coordinator (2026-12-12)

| Run | Result | Cause and fix |
|-----|--------|---------------|
| 1 | Stop at step 0, no AWS resource made | The SSO token of `nixda-agent` was expired. The AWS CLI used cached role credentials, but the Go SDK of nixda must refresh the token and cannot write `~/.aws/sso/cache` in the agent sandbox. Fix: `aws-e2e` checks the expiry of the token before the run (at least 45 minutes; a new token lasts 60 minutes). |
| 2 | Fail at the copy of the system | The daemon of the instance rejected a path with a signature of a key that it does not trust, although the SSH user is root. Fix: `nix copy --no-check-sigs`. |
| 3 | Pass | - |

Run 3:

- The copy of the system and the switch: the coordinator is ready after 27 s (most paths come from the public cache
  with `--substitute-on-destination`).
- `quick`: 142 s with the start of the workers from zero. The result has the signature of the coordinator.
- `long`: FIS sends the spot notice; the client gets the message about the move; the build succeeds on another
  worker (494 s in total).
- The workers have private addresses (`connect = private`); the coordinator uses the instance profile.
- 304 s after the last build, no worker runs. `nixda status`: 0.34 instance hours, cost estimate 0.02 USD.
- The end check after the cleanup and after `tofu destroy` finds nothing of the coordinator `nixda-dev` and no
  resource with the tag `nixda:infra`.
- The cost of the three runs and of the coordinator instance: below 0.50 USD.

## 4. Risks

- Spot capacity for `m8i` (placement score 3 of 10 in S-1): the fallback types and the back-off. The exit test can
  wait for capacity.
- The boot data with the private host key in the user data (§2.1).
- The first read of a new volume is slow (S-2 §3.2: about 10 s). It is a part of the 35 s and acceptable.
