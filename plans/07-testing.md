# 07 – Testing

## Level A: unit tests (`check`, no cloud)

- Scheduler and pool manager with a fake provider and a fake clock: start on demand, the maximum, idle timeout,
  maximum lifetime, back-off, fallback types, the comparison with the cloud after a restart (orphans).
- The build hook protocol (parser and answers), with a fuzz target.
- Boot data: encoding, limits.
- The AWS provider against a fake EC2 endpoint (the SDK permits an own endpoint): the parameters of `RunInstances`
  (03 §2), the tags, the errors for capacity.

## Level B: NixOS VM tests (`check`, no cloud)

The provider `static` uses test nodes as workers. The tests:

| Test | Content |
|------|---------|
| `remote-store` | A client builds with `--store ssh-ng://` as a user that is not trusted. The result is on the coordinator and signed. The client substitutes it through HTTP. |
| `worker-lost` | A worker stops during a build. The build completes on the other worker; the client sees no failure. |
| `build-failure` | A build that fails is not repeated. |
| `dead-man` | The coordinator stops. The worker shuts itself down after the heartbeat age. |
| `isolation` | A fixed-output derivation on a worker cannot reach the metadata address and the private network. |
| `remote-builder` | The remote builder mode (after spike S-4). |

A test node has `/dev/kvm` only with nested virtualization on the test host. Thus, the tests do not need the feature
`kvm` on the workers.

## Level C: tests on a real AWS account (not in `check`)

- They cost money. The operator runs them (devshell command `aws-e2e`, Phase 2), or permits an agent to run them with
  a budget.
- Each test ends with a check that no instance with the tag of the test coordinator runs. The test fails if one runs.
- The exit test of Phase 2 (05) is a level C test.
