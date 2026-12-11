# ADR-0006: AWS EC2 m8i spot instances with nested virtualization as the first provider

- Status: Accepted (2026-12-11, by the user, after spike S-1: spot and nested virtualization work together,
  plans/spikes/s1-nested-kvm.md)
- Date: 2026-12-10

## Context

The user wants AWS first, "m8" instances, nested KVM and spot instances. On EC2, only the 8th generation of Intel
instances (`c8i`, `m8i`, `r8i`) have nested virtualization without bare metal (03 §1). The documentation does
not say if it works with spot instances.

## Decision

- The first provider is AWS EC2. The default pool uses `m8i` spot instances with `CpuOptions.NestedVirtualization =
  enabled`. `c8i` and `r8i` are fallback types for spot capacity.
- No fallback to on-demand instances by default.
- The provider interface (02 §8) stays independent of AWS.

## Consequences

- Only `x86_64-linux` workers with KVM in Phase 2.
- If spike S-1 shows that spot and nested virtualization do not work together, the default becomes on-demand `m8i`
  (a new ADR).

## Related ideas

IDEA-0001 (other providers: the interface permits them), IDEA-0003 (aarch64: not with nested virtualization on EC2).
