# Spikes

Results of the spikes of Phase 0 (plans/05). The code is in `spikes/` (throwaway, not part of nixda).

| Spike | Result | Date |
|-------|--------|------|
| [S-1](s1-nested-kvm.md) | Nested virtualization works on `m8i` spot instances; `CreateFleet` accepts the CPU option; a NixOS VM test runs about 1.4 times slower than on a local KVM host | 2026-12-11 |
| [S-2](s2-image.md) | The prepared NixOS image (UEFI) builds, uploads with the EBS direct API and tags, and boots on `m8i.large` spot: 33 to 35 s from the request to an active `sshd` | 2026-12-11 |
| [S-3](s3-install.md) | Option B (official NixOS AMI + `nix copy` + switch) is ready after 52 s, option C (nixos-anywhere on Debian) after 111 s; option A stays the default | 2026-12-11 |
| [S-5](s5-spot-interruption.md) | With FIS, the interruption notice is in the metadata service about 118 s before the stop (a normal shutdown); a Nix client connected to the worker gets an error at once; one experiment costs 0 to 0.10 USD | 2026-12-11 |
| [S-4](s4-build-hook.md) | The build hook works as a decision proxy in front of `nix __build-remote` (Nix 2.34.9); remote store and remote builder mode work for users that are not trusted; the hook must sign the outputs | 2026-12-10 |

Pinned versions: Nix 2.34.9, nixpkgs `nixos-26.05` (`flake.lock`), Go 1.27.4.
