# IDEA-0001: Other providers (Hetzner Cloud, GCP, own hosts through nixos-anywhere)

- Status: New
- Date: 2026-12-10
- Related ADRs: ADR-0006 (AWS first; the provider interface permits more), ADR-0008 (nixos-anywhere as the generic path)

## Idea

Add providers for Hetzner Cloud (cheap, but no nested virtualization on cloud servers; dedicated servers have KVM),
GCP (nested virtualization on Intel types), and bare-metal hosts that nixos-anywhere installs.

## Reason

Lower cost, other regions, and `kvm` on hosts without nested virtualization limits.

## Notes

Pools of different providers can serve the same system. The scheduler then needs a cost order.
