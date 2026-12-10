# ADR-0005: Nix flakes as the build tool

- Status: Accepted
- Date: 2026-12-10

## Context

nixda builds Nix things: a Go binary, NixOS modules, a NixOS worker image and NixOS VM tests. The user selected a
flake with flake-parts and devshell, as in the other projects of the user.

## Decision

- A flake with `flake-parts` and `numtide/devshell`. Modules in `nix/`.
- The devshell has Go, gopls, golangci-lint, govulncheck, awscli2 and nixos-anywhere. The Go caches are in
  `.cache/`.
- `check` runs `nix flake check` (unit tests, lint, VM tests).

## Consequences

- Nix sees only the files that git tracks.

## Related ideas

None.
