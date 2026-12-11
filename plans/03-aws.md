# 03 – The AWS provider

## 1. Instance types and nested virtualization

The builds need `/dev/kvm` for NixOS VM tests. Since 2026, EC2 supports nested virtualization on instances that are
not bare metal:

- Only the 8th generation of Intel instances: `c8i`, `m8i`, `r8i` and their `-flex` variants. Graviton (`m8g`) and
  AMD (`m8a`) do not have it.
- It is a CPU option at the launch: `CpuOptions.NestedVirtualization = enabled` (`aws ec2 run-instances --cpu-options
  NestedVirtualization=enabled`). The Go SDK has it from `service/ec2` v1.288.0.
- KVM is a supported L1 hypervisor. The option turns off Virtual Secure Mode (no effect on Linux).
- AWS says that nested virtualization is slower than bare metal. For VM tests this is acceptable. Spike S-1 measures
  it.

Thus, "m8" in the request of the user means **`m8i`** (ADR-0006, question 5). `c8i` and `r8i` are the fallback types
for spot capacity (§4).

Spike S-1 (plans/spikes/s1-nested-kvm.md): nested virtualization works on spot instances. A NixOS VM test with two
nodes runs about 1.4 times slower than on a local KVM host. `eu-north-1` (Stockholm) has no `m8i`; `eu-central-1`
has `m8i`, `c8i` and `r8i` in all three zones.

Default size of a worker: `m8i.4xlarge` (16 vCPUs, 64 GiB). A NixOS VM test with some nodes needs some GiB of memory
for each node. The operator sets the size for each pool.

## 2. The launch of a worker

nixda uses `RunInstances` with one instance for each call:

| Parameter | Value |
|-----------|-------|
| `ImageId` | The worker image of the pool (refer to 04). |
| `InstanceType` | The first type of the list of the pool that has capacity (§4). |
| `CpuOptions` | `NestedVirtualization = enabled` (when the pool has the feature `kvm`). |
| `InstanceMarketOptions` | `spot`, `one-time`, interruption behavior `terminate` (when the pool has `market = spot`). |
| `InstanceInitiatedShutdownBehavior` | `terminate` (the dead-man check of 02 §6). |
| `MetadataOptions` | IMDSv2 only (`HttpTokens = required`), `HttpPutResponseHopLimit = 1`. |
| `UserData` | The boot data of 04 §4. |
| `BlockDeviceMappings` | Root volume `gp3`, size of the pool (default 200 GiB), `DeleteOnTermination = true`. |
| `SubnetId`, `SecurityGroupIds` | From the configuration. The pool manager spreads workers over the subnets (availability zones). |
| `TagSpecifications` | §6 (on the instance and on the volume). |
| `IamInstanceProfile` | None. A worker has no AWS credentials (02 §7.2). |

`RunInstances` is simple and gives a clear error for each instance type (`InsufficientInstanceCapacity`).
`CreateFleet` (type `instant`, allocation `price-capacity-optimized`) is better for spot capacity. It needs a launch
template. Spike S-1 showed that `CreateFleet` accepts the CPU option for nested virtualization. Thus, Phase 2 uses
`CreateFleet` (instant, spot, all subnets of the pool as overrides). The parameters of the table above go into the
launch template of the pool; the user data goes into a new template version for each worker (09 §2.1).

## 3. The boot time

The time from the request to the first build is important for the use "on demand". Targets:

| Step | Target |
|------|--------|
| `RunInstances` to the state `running` | < 30 s |
| `running` to SSH ready with a prepared image | < 60 s |
| First build starts | < 2 minutes after the request |

With nixos-anywhere on a normal Linux image, the install adds some minutes (kexec, partitions, copy of the system,
reboot). Thus, the default is a prepared NixOS image (ADR-0008, refer to 04). Spikes S-2 and S-3 measure both.

S-2 (2026-12-11, `plans/spikes/s2-image.md`): with a prepared image on `m8i.large` spot, `CreateFleet` to `running`
takes about 5 s, and the request to an active `sshd` takes 33 to 35 s. Both targets are met. S-3
(`plans/spikes/s3-install.md`): option B (official NixOS AMI + switch) 52 s, option C (nixos-anywhere on Debian)
111 s.

## 4. Spot instances

- **Capacity**: `CreateFleet` with `price-capacity-optimized` over all types and subnets of the pool (question 14):
  AWS selects the cheapest type with good capacity; the order of the list has no effect. When the fleet gets no
  instance, the pool manager waits (exponential back-off, maximum 5 minutes). The
  builds wait in the queue. A pool can permit `on-demand` as the last fallback (`fallbackOnDemand`, default `false`,
  question 7).
- **Interruption notice**: AWS gives a notice two minutes before the stop. It is in the metadata service of the worker
  (`/latest/meta-data/spot/instance-action`). A small service on the worker (as root) asks for it every 5 seconds and
  writes it to a file. The worker monitor of the coordinator reads this file every 10 seconds through the SSH
  connection that it keeps open. Then the worker goes to `draining`, and its builds move (02 §3.2). An EventBridge rule
  with an SQS queue is an alternative without the worker. It needs more AWS resources, so it is not the default.
  S-5 (`plans/spikes/s5-spot-interruption.md`): with FIS, the notice is in the metadata service about 118 s before
  the stop; the stop is a normal shutdown of the OS. A Nix client that is connected directly to the worker gets an
  error at once, so the coordinator must catch the lost worker (02 §3.2).
- **Rebalance recommendation**: AWS can tell earlier that the risk of an interruption is high. nixda then sets the
  worker to `draining` (no new builds; running builds continue).
- **Price**: nixda sets no maximum price. The spot price cannot be more than the on-demand price.

## 5. Network

Default (a small technical default; the operator can change it):

- A VPC with one public subnet in each availability zone that the operator wants to use.
- Workers get a public IPv4 address (to reach `cache.nixos.org` without a NAT gateway; a NAT gateway costs more than
  the addresses). IPv6 only, with an egress-only internet gateway, is an option for later.
- Security group of the workers:
  - in: TCP 22 only from the security group of the coordinator (or from its address, if it is not in the VPC);
  - out: all (a security group has no deny rules).
- The `nftables` rules on the worker drop the traffic of the build users to private and link-local networks
  (02 §7.2). Thus, a fixed-output derivation can reach the internet, but not the VPC and not the metadata service.
- IPv6 addresses of a VPC are global addresses, not private addresses. When the VPC has IPv6, put its IPv6 CIDR into
  `services.nixda-worker.isolation.blockedIPv6`. The VM tests found this gap (08 §5).
- The coordinator connects to the private address of a worker when both are in the same VPC. Traffic in one
  availability zone is free. Thus, the pool manager prefers the zone of the coordinator, when it has capacity.

## 6. Tags and IAM

Each instance and each volume gets these tags:

| Tag | Value |
|-----|-------|
| `nixda:coordinator` | The ID of the coordinator (from the configuration). |
| `nixda:pool` | The name of the pool. |
| `nixda:worker` | The ID of the worker (the daemon makes it). |
| `Name` | `nixda-<pool>-<worker>` |

The IAM policy of the coordinator (an instance profile, or keys of an IAM user when the coordinator is not on AWS):

- `ec2:RunInstances` and `ec2:CreateTags` only with the tag `nixda:coordinator = <id>` in the request
  (`aws:RequestTag`), only for the permitted AMIs, subnets and security groups, and only for `c8i`, `m8i`, `r8i` types.
- `ec2:CreateFleet` and `ec2:CreateLaunchTemplate`: the tag condition applies only to the new fleet and the new
  template. AWS also authorizes `CreateFleet` against the subnets, the launch template and the image (S-1 §3.4).
- `ec2:RegisterImage` (the upload of an image, 04 §3): the tag condition applies to the new image. AWS also
  authorizes `RegisterImage` against the snapshot; allow it only for snapshots with the tag `nixda:coordinator`
  (S-2 §3.4). `ebs:StartSnapshot` with the tag; `ebs:PutSnapshotBlock` and `ebs:CompleteSnapshot` on tagged snapshots.
- `ec2:TerminateInstances` only for instances with the tag `nixda:coordinator = <id>` (`aws:ResourceTag`).
- `ec2:Describe*` (instances, spot price history, images).
- `iam:PassRole` is not necessary (workers have no role).

The repository gives an OpenTofu example for the VPC, the security groups and the IAM role (Phase 1).

## 7. Cost guards and steps of the operator

- nixda: maximum workers for each pool, maximum vCPUs in total, maximum instance hours for each day (02 §6).
- AWS: the operator sets an alarm in AWS Budgets, and checks the EC2 quotas (vCPU quota for spot instances of the
  standard families, "All Standard Spot Instance Requests"). A new account has a small quota. The increase is a
  request in the Service Quotas console (an action of the operator).
- `nixda status` shows the instance hours of the day and an estimate of the cost (from the spot price history).
