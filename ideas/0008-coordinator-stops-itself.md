# IDEA-0008: The coordinator stops itself when it is idle

- Status: New
- Date: 2026-12-12
- Related ADRs: ADR-0002 (cost safety: a forgotten coordinator costs money)

## Idea

An EC2 coordinator stops its own instance after a time with no builds, no workers and no SSH sessions (for example
2 hours). The operator starts it again with `nixda-coordinator up` (11 §2.2).

## Reason

The operator of a small coordinator (11) can forget `nixda-coordinator down`. Then the coordinator runs for days.

## Notes

- The instance needs `ec2:StopInstances` on itself, or `shutdown` with the instance attribute
  `InstanceInitiatedShutdownBehavior = stop` (no IAM permission).
- A client that connects to a stopped coordinator gets an SSH timeout, not a clear message.
