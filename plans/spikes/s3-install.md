# Spike S-3: option B (NixOS image + switch) and option C (nixos-anywhere)

- Date: 2026-12-11
- Account: the member account `nixda`, region `eu-central-1` (Frankfurt)
- Code: `spikes/s3-install/` (`system.nix`, `disko.nix`, `run.sh`); `nix/spikes.nix` (`s3-system-b`, `s3-system-c`,
  `s3-disko-c`)
- Cost: four short runs of `m8i.large` spot (two of them stopped early), less than 0.05 USD in total
- Result: **both options work.** From the `CreateFleet` request to SSH on the new system: option B 52 s, option C
  111 s. Option A (S-2) stays the fastest with 33 to 35 s.

## 1. Questions

1. How long does option B take (04 §2): the official NixOS AMI, `nix copy` of the system, `switch-to-configuration`?
2. How long does option C take: nixos-anywhere on a Debian AMI (kexec, disko, install, reboot)?
3. What does each option need (permissions, network, tools)?

## 2. The method

- The system: a small NixOS system with the EC2 module of nixpkgs (`system.nix`, 1.4 to 1.5 GiB with all
  dependencies). It is a stand-in for the worker system. root gets the SSH key of the key pair from the metadata
  service.
- SSH from the host of the operator: a key pair (`ImportKeyPair` with the tag) and a security group with port 22 only
  from the public IPv4 address of this host. The launch: `CreateFleet` (instant, spot, `m8i.large`) as in S-1.
- The copy of the system: with `--substitute-on-destination`. The instance gets the paths from `cache.nixos.org`;
  only the paths that are not in the cache (the configuration of the system, 29 small paths) come from the host.
- Option C: `nixos-anywhere --store-paths <disko script> <system>` with `admin@` (Debian, sudo). `disko.nix`: GPT
  with a BIOS boot partition, an ESP and the root file system, with the labels of the EC2 module (`nixos`, `ESP`).
  Thus the system boots with BIOS and with UEFI.
- The time: the local clock. `running` comes from `aws ec2 wait instance-running`; it polls each 15 s, thus this
  value is too high by up to 15 s (S-2 measured 5 s).

## 3. Results

| Step (seconds after the request) | Option B (official NixOS AMI) | Option C (Debian 13 + nixos-anywhere) |
|---|---|---|
| `running` (coarse) | 19.2 | 19.4 |
| SSH on the first system | 24.3 (root) | 26.1 (admin) |
| `nix copy` done (13 s) | 37.3 | – |
| `switch-to-configuration switch` done | 51.8 | – |
| nixos-anywhere done (75 s: kexec, disko, copy, install, reboot) | – | 101.6 |
| **SSH on the new system** | **52.2** | **111.3** |
| `/dev/kvm` on the new system | yes | yes |
| Boot of the new system (`systemd-analyze`) | – (no reboot) | 12.7 s |

For comparison, option A (S-2): 33 to 35 s.

### 3.1 Option B

- `nix copy` to root over `ssh-ng` needs `--no-check-sigs`: the paths that only the host has (the system
  configuration) have no signature. root is a trusted user of the NixOS AMI, so this is permitted. The coordinator
  must sign these paths or be trusted on the worker (04 §1).
- `switch-to-configuration switch` takes 14 s and keeps SSH. The kernel stays the kernel of the AMI until a reboot.
  The worker system must thus work with the kernel of the official AMI (or reboot, about 15 s more).
- Option B depends on the official NixOS AMI (its version and its kernel) and on `cache.nixos.org` at each start.

### 3.2 Option C

- The Debian AMI has no boot mode; the instance started with legacy BIOS. The disko layout with a BIOS boot
  partition and an ESP works.
- nixos-anywhere downloads its kexec image from GitHub (`nixos-images`, release `nixos-25.05`) at each install. Thus
  option C depends on GitHub at each start, unless nixda gives an own kexec image (`--kexec`).
- nixos-anywhere calls `ssh-copy-id`, which writes to `~/.ssh` of the caller. nixda must run it with an own `HOME`
  (the spike does this; in a sandbox without `~/.ssh`, nixos-anywhere repeats the step without end).

## 4. Consequences

- ADR-0008 stays: option A is the default for AWS (the fastest; no dependency on GitHub, on the official AMI or on
  `cache.nixos.org` at the start of a worker).
- Option B is a good fallback for providers with an official NixOS image but without an image upload: only about
  20 s slower than A.
- Option C is the generic option (04 §2). It takes about 2 minutes, so it is acceptable for tests of a new provider
  and for `minWorkers > 0`, but not for each start on demand.
- For C in nixda: an own `HOME` for nixos-anywhere, a timeout, and possibly an own kexec image.
- Open: the times with the real worker system (larger closure) in Phase 2.
