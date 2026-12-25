# nixda – planning documents

nixda is a Nix remote builder and remote store. It runs the builds on virtual machines at a cloud provider. It
starts the machines when builds come in, and it stops them when they are done.

| Document | Subject |
|----------|---------|
| [01-concept.md](01-concept.md) | Problem, goals, non-goals, terms, the view of the user |
| [02-architecture.md](02-architecture.md) | Components, the path of a build, the worker lifecycle, the scheduler, security |
| [03-aws.md](03-aws.md) | The AWS provider: instance types, nested virtualization, spot, network, IAM, cost guards |
| [04-worker-image.md](04-worker-image.md) | The NixOS system of a worker: the image, nixos-anywhere, the boot data |
| [05-roadmap.md](05-roadmap.md) | Phases and milestones |
| [06-open-questions.md](06-open-questions.md) | Decisions that are not yet made |
| [07-testing.md](07-testing.md) | Test levels: unit tests, VM tests without a cloud, tests on a real AWS account |
| [08-phase-1.md](08-phase-1.md) | Phase 1: the steps, the technical defaults, the API between the hook and the daemon, the dead-man check |
| [09-phase-2.md](09-phase-2.md) | Phase 2: the steps, the technical defaults (launch, worker on AWS, images, cost guards, metrics, MCP, IAM), the exit test |
| [10-home-coordinator.md](10-home-coordinator.md) | Phase 2b: a coordinator outside AWS (hybrid host, IAM Roles Anywhere, dynamic address) |
| [11-small-ec2-coordinator.md](11-small-ec2-coordinator.md) | Phase 2c: a small EC2 coordinator that the operator stops and starts (`nixda-coordinator`) |
| [12-local-first.md](12-local-first.md) | Phase 2d: a hybrid coordinator that builds on the host first, with an overflow to EC2 |
| [13-region-cache-and-coordinator-on-demand.md](13-region-cache-and-coordinator-on-demand.md) | Phase 2e: an S3 cache in the region of the workers, and a coordinator in AWS that starts on demand |

Decisions are in [`../adr/`](../adr/README.md). Ideas for a later time are in [`../ideas/`](../ideas/README.md).
Rules for agents are in [`../AGENTS.md`](../AGENTS.md).

Status: **draft** (2026-12-10).

## Writing rules

All documents in this directory use **ASD-STE100 Simplified Technical English**:

- Write one topic in each sentence.
- Use a maximum of 20 words in a procedural sentence and 25 words in a descriptive sentence.
- Use the active voice.
- Use the imperative in instructions.
- Use the approved STE words with their approved meanings.
- Technical names (for example, "derivation", "substituter", "spot instance") and code are permitted.
