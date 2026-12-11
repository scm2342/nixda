# ADR-0004: Go as the implementation language

- Status: Accepted
- Date: 2026-12-10

## Context

nixda is a daemon with network clients (the cloud APIs, SSH, the Nix protocol), a CLI and a build hook. The user
selected Go.

## Decision

- Go, one module, one binary `nixda` with subcommands (`serve`, `build-hook`, `worker`, `status`, …).
- No cgo. A static binary, also on the workers.
- AWS through `aws-sdk-go-v2` (nested virtualization from `service/ec2` v1.288.0).

## Consequences

- One binary for the coordinator and the workers; the worker image has the same version as the coordinator.
- The Nix protocol (for a later own frontend) has a partial Go implementation (`go-nix`); the rest is our work.

## Related ideas

IDEA-0002 (the own protocol frontend: in Go too). IDEA-0007 (an MCP server: a command of the `nixda` binary).
