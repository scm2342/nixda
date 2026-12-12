# 07 – Testing

## Level A: unit tests (`check`, no cloud)

- Scheduler and pool manager with a fake provider and a fake clock: start on demand, the maximum, idle timeout,
  maximum lifetime, back-off, fallback types, the comparison with the cloud after a restart (orphans).
- The build hook protocol (parser and answers), with a fuzz target.
- Boot data: encoding, limits.
- `nixda-coordinator` (11 §2.2) with a fake `aws` and a fake `ssh` (the check `nixda-coordinator`).
- The AWS provider against a fake EC2 endpoint (the SDK permits an own endpoint): the parameters of `RunInstances`
  (03 §2), the tags, the errors for capacity.

## Level B: NixOS VM tests (`check`, no cloud)

The provider `static` uses test nodes as workers. The tests:

Six VM tests (`nix/tests/`, the checks `basic`, `worker-lost`, `dead-man`, `aws-worker`, `hybrid`,
`roles-anywhere`). The test `basic` has subtests:

| Test | Content |
|------|---------|
| `basic` | Remote store mode: a client builds with `--store ssh-ng://` as a user that is not trusted. The result is on the coordinator and signed. The client substitutes it through HTTP. |
| `basic` | A build that fails is not repeated. A system without a pool is declined at once, with the reason. |
| `basic` | Remote builder mode: the chain client → coordinator → worker. An input that the client built itself is refused (06 question 11). |
| `basic` | `nixda status`, `nixda workers list|drain|terminate`. The idle timeout frees the workers. |
| `basic` | Isolation: a build user (`nixbld1`) on a worker cannot reach the coordinator through IPv4 and IPv6. |
| `worker-lost` | A worker stops during a build. The build completes on the other worker; the client sees no failure, but a message about the move. |
| `dead-man` | The worker stays up with the heartbeats. The daemon stops; the worker shuts itself down after the heartbeat age. |
| `hybrid` | A hybrid host (10 §2.1): a build without a feature of `requireAnyFeature` stays on the coordinator; a build with `kvm` goes to the worker; without the daemon, the host builds everything. |
| `roles-anywhere` | IAM Roles Anywhere (10 §2.2) with a fake `aws_signing_helper`: the hardened daemon runs the `credential_process` with the certificate and the key as systemd credentials; `nixda-aws` runs it as root. |
| `aws-worker` | A cloud worker gets its boot data from a fake metadata service (IMDSv2): host key, key of the coordinator, `max-jobs`, dead-man settings. A build runs on it. A spot notice of the metadata service drains the worker (09 §2.2). |

The isolation test uses `runuser -u nixbld1 curl`, not a fixed-output derivation: the nftables rule matches the group
`nixbld`, the same for both.

A test node has `/dev/kvm` only with nested virtualization on the test host. Thus, the tests do not need the feature
`kvm` on the workers.

## Level C: tests on a real AWS account (not in `check`)

- They cost money. The operator runs them (devshell command `aws-e2e`, Phase 2), or permits an agent to run them with
  a budget.
- Each test ends with a check that no instance with the tag of the test coordinator runs. The test fails if one runs.
- The exit test of Phase 2 (05) is a level C test. The harness: 09 §3.1. The check `aws-e2e` (level A) tests the
  script and the config of the development coordinator without AWS.
