# IDEA-0010: A pool with more than one system

- Status: New
- Date: 2026-12-17
- Related ADRs: None

## Idea

A pool has a list of systems, for example `x86_64-linux` and `i686-linux`. A worker of the pool takes builds of
each of these systems. The Nix of an `x86_64-linux` worker builds `i686-linux` without emulation (`extra-platforms`).

## Reason

The Android SDK of magrathea needs some `i686-linux` builds (11 step f). Now a second pool (`i686`) is necessary,
with its own worker. That worker waits when the first pool uses all vCPUs of the limit, and it costs an extra
instance for a few small builds.

## Notes

- The hook gives the system in the machine line to Nix: it must give the system of the derivation.
- `nixda status` shows the systems of a pool.
