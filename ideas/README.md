# Ideas

This directory keeps ideas that we possibly examine at a later time. An idea is not a plan and not a decision.

| Idea | Title | Status | Related ADRs |
|------|-------|--------|--------------|
| [IDEA-0001](0001-other-providers.md) | Other providers (Hetzner Cloud, GCP, own hosts through nixos-anywhere) | New | ADR-0006, ADR-0008 |
| [IDEA-0002](0002-own-protocol-frontend-and-multi-tenancy.md) | An own Nix protocol frontend, with accounts and isolation between users | New | ADR-0007, ADR-0004, ADR-0010 |
| [IDEA-0003](0003-aarch64-workers.md) | aarch64-linux workers on Graviton | New | ADR-0006 |
| [IDEA-0004](0004-ready-workers-that-are-stopped.md) | Ready workers that are stopped, not terminated | New | ADR-0009 |
| [IDEA-0005](0005-s3-binary-cache-for-the-results.md) | An S3 binary cache for the results | New | ADR-0007 |
| [IDEA-0006](0006-coordinator-on-kubernetes.md) | The coordinator on Kubernetes | New | ADR-0007, ADR-0009 |
| [IDEA-0007](0007-mcp-server.md) | An MCP server for debugging and development | Promoted (Phase 2) | ADR-0002, ADR-0004 |
| [IDEA-0008](0008-coordinator-stops-itself.md) | The coordinator stops itself when it is idle | New | ADR-0002 |
| [IDEA-0009](0009-small-downloads-on-the-coordinator.md) | The coordinator does small downloads itself | New | ADR-0002 |
| [IDEA-0010](0010-pool-with-more-systems.md) | A pool with more than one system | New | None |
| [IDEA-0011](0011-adopt-again-after-a-failed-list.md) | Adopt the workers again after a failed list | New | ADR-0009 |
| [IDEA-0012](0012-fast-and-visible-input-copy.md) | Make the copy of the inputs to the workers fast and visible | Promoted (Phase 2e) | ADR-0009 |
| [IDEA-0013](0013-coordinator-that-starts-on-demand.md) | A coordinator in AWS that starts on demand and stops when idle | Promoted (Phase 2e) | None |

## Rules

- Use `template.md`. Give each idea a number with four digits. Do not use a number again.
- Status values: `New`, `Parked`, `Promoted` (to an ADR or to the roadmap), `Rejected`.
- An idea must not change an ADR or a plan implicitly. Each ADR names its related ideas; each idea names its related
  ADRs. Keep the two lists the same.
- To start work on an idea, promote it: write an ADR or add it to `plans/05-roadmap.md`.
