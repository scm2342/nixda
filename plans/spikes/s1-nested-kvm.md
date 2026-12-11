# Spike S-1: nested virtualization on `m8i` spot instances

- Date: 2026-12-11
- Account: the member account `nixda` (refer to the AWS setup of the user), region `eu-central-1` (Frankfurt)
- Image: `ami-0f6fd54ad89f65c5d` (`nixos/26.05.15642.64ac961a07ff-x86_64-linux`, the official NixOS image)
- Code: `spikes/s1-nested-kvm/` (`launch.sh`, `user-data.sh`, `test.nix`)
- Cost: three short runs of `m8i.2xlarge` spot (about 2 minutes each), less than 0.05 USD in total
- Result: **the concept works on AWS.** Nested virtualization works on spot instances, `CreateFleet` accepts the CPU
  option, and a NixOS VM test runs about 1.4 times slower than on a local KVM host.

## 1. Questions

1. Does nested virtualization work on `m8i` **spot** instances?
2. Does a NixOS VM test run there, and how fast (compared with a local KVM host)?
3. Does `CreateFleet` accept the CPU option for nested virtualization?
4. What do the spot prices look like?

## 2. The method

- A launch template: `m8i.2xlarge`, `CpuOptions.NestedVirtualization = enabled`, `InstanceInitiatedShutdownBehavior
  = terminate`, IMDSv2 only, root volume 30 GiB `gp3` with `DeleteOnTermination`, the tags of nixda.
- No SSH, no key pair, no open port: the user data (a script; `amazon-init` of NixOS runs it) runs the test and
  writes the results to the serial console. The agent reads them with `GetConsoleOutput`. Then the instance switches
  itself off, and thus terminates. A timer (`shutdown -h +50`) is the second limit.
- The test (`test.nix`): `runNixOSTest` with two nodes (boot, `multi-user.target`, `ping`). A nonce in the name makes
  the derivation new, so Nix runs the test and does not substitute it. "cold": the first run on the instance (with
  the download of nixpkgs and the build of the node configurations); "warm": the second run.
- The same `test.nix` on a local KVM host (20 cores) gives the comparison.

## 3. Results

### 3.1 Nested virtualization on spot

Yes. Both instances were spot (`InstanceLifecycle = spot`) with `NestedVirtualization = enabled`. On the instance:
the CPU flag `vmx`, `/dev/kvm` exists, and Nix has the system features `benchmark big-parallel kvm nixos-test`
without configuration. The test VMs also have a `/dev/kvm` (one more level; nixda does not need it).

### 3.2 The VM test

| | `m8i.2xlarge` spot (8 vCPUs, 30 GiB), nested | Local KVM host (20 cores) |
|---|---|---|
| Test script, cold | 23.1 s (run 2), 20.7 s (run 3) | 15.8 s |
| Total, cold (evaluation, download, build, test) | 46 s, 44 s | 30 s |
| Test script, warm | not recorded (the log was cut at the shutdown) | 16.4 s |
| Boot of the first VM to `multi-user.target` | 20 to 22 s cold, 17.6 s warm | – |

The factor of the test script is about **1.4** (20.7 to 23.1 s against 15.8 s). That is acceptable for VM tests
(03 §1). The test is small; a large test with more nodes can have another factor (more measurements in Phase 2).

### 3.3 The boot time (a first value for S-2 and S-3)

`RunInstances`/`CreateFleet` at 17:08:37, the user data starts at 17:08:59: **22 seconds** from the request to a
running NixOS with the official image. The target of 03 §3 (`running` to ready in less than 60 s) is realistic for a
prepared NixOS image.

### 3.4 `CreateFleet`

Yes: `CreateFleet` (type `instant`, `DefaultTargetCapacityType = spot`, `price-capacity-optimized`, all three
subnets of the default VPC as overrides) with the launch template started a spot instance with nested
virtualization. The fleet selected `eu-central-1a`; no errors.

IAM: `ec2:CreateFleet` is also authorized against the subnet, the launch template, the image and the other resources
of the request, not only against the fleet. A condition on `aws:RequestTag` must thus apply only to the fleet (and
`RunInstances` checks the instance type and the tags of the instances separately, also with the tags of the launch
template). The policy of the coordinator (03 §6) must have this form.

### 3.5 Spot prices (`eu-central-1`, 2026-12-11, about 17:00 UTC, USD per hour)

| Type | 1a | 1b | 1c |
|---|---|---|---|
| `m8i.large` | 0.0560 | 0.0567 | 0.0529 |
| `m8i.xlarge` | 0.1070 | 0.1158 | 0.1070 |
| `m8i.2xlarge` | 0.2200 | 0.2233 | 0.2028 |
| `c8i.2xlarge` | 0.1954 | 0.1896 | 0.1965 |
| `r8i.2xlarge` | 0.2507 | 0.3198 | 0.2239 |

The spot placement score of one `m8i.2xlarge` was 3 (of 10) in each zone. Both launches got capacity at once.
`eu-north-1` (Stockholm) has no `m8i` (only `c8i` and `r8i`).

## 4. Other findings

- `ec2:GetConsoleOutput` is not part of `ec2:Describe*`. The coordinator does not need it (it uses SSH); an agent or
  a debug tool needs it.
- A spot request of `RunInstances` stays `active` in a filtered list for some seconds after the termination; the
  request itself is `closed`. It costs nothing.
- The serial console loses the last lines at a fast `poweroff`: write the results before, and wait some seconds.

## 5. Consequences

- The concept of nixda on AWS works (`m8i` spot with nested virtualization). Phase 2 can start.
- 03 §2: `CreateFleet` (instant, spot, `price-capacity-optimized`, all subnets) is the launch method of Phase 2.
- 03 §6: the IAM policy of the coordinator allows `ec2:CreateFleet` on the existing resources; only the new fleet
  and the new instances need the tag.
- Open: the warm time of the test script on EC2, and larger tests (more nodes): measure in Phase 2.
