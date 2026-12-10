# IDEA-0002: An own Nix protocol frontend, with accounts and isolation between users

- Status: New
- Date: 2026-12-10
- Related ADRs: ADR-0007 (delays this idea), ADR-0004 (Go), ADR-0010 (the proxy that the frontend would replace)

## Idea

nixda implements the server side of the Nix daemon protocol (`ssh-ng`) itself, as nixbuild.net does. Each account
gets its own view of the store, its own workers, quotas and an account of the instance hours.

## Reason

The remote builder mode without trusted users (02 §3.3), isolation between users that do not trust each other, and
accounting.

## Notes

Much work: the store operations, the signatures, the substitution, the garbage collection. `go-nix` has parts of
the wire format.
