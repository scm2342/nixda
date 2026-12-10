# IDEA-0003: aarch64-linux workers on Graviton

- Status: New
- Date: 2026-12-10
- Related ADRs: ADR-0006 (Graviton has no nested virtualization)

## Idea

A pool of `m8g` (or `c8g`) spot instances for `aarch64-linux` builds, without the feature `kvm`. For VM tests,
a pool of Graviton bare-metal instances.

## Reason

Native aarch64 builds are much faster than emulation.

## Notes

The worker image must exist for each architecture.
