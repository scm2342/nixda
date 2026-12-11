# 04 – The worker system

## 1. Content

A worker is a NixOS system from this flake (`nixosConfigurations.worker-aws`; a module `nixda.worker` for each
provider). It has:

- `nix-daemon` with `sandbox = true`. The user `nixda` of the coordinator is a `trusted-user` on the worker (the
  coordinator copies inputs and uses `BuildDerivation`). Substituter: `cache.nixos.org`.
- `max-jobs` and `cores` from the boot data (the pool sets them).
- `system-features`: `kvm` and `nixos-test` only when `/dev/kvm` is present (KVM module `kvm-intel`, nested). Also
  `big-parallel` and `benchmark`.
- `sshd`: only public keys, only the user `nixda`, only the key of the coordinator.
- `nixda worker`: a service of the `nixda` binary (§4). It reads the boot data, does the dead-man check (02 §6), and
  reads the spot notices (03 §4).
- `nftables`: the build users cannot reach private networks and the metadata service (02 §7.2).
- No other services. No password. No cloud credentials.

## 2. How the system comes onto the VM

There are three options:

| Option | How | Time to ready (estimate) | Provider needs |
|--------|-----|--------------------------|----------------|
| A. Prepared image | Nix builds a disk image of the worker system. nixda uploads it once as an AMI. Each worker boots from it. | about 1 minute | Upload of an own image |
| B. NixOS image + switch | The VM boots a public NixOS image. The coordinator copies the closure of the worker system (`nix copy`) and activates it (`switch-to-configuration`). | about 2 to 3 minutes | A NixOS image |
| C. nixos-anywhere | The VM boots a normal Linux image (for example Debian). nixos-anywhere starts the NixOS installer with kexec, partitions the disk with disko, installs the system and reboots. | about 4 to 8 minutes | Only SSH as root |

Decision (ADR-0008, question 6): **A** is the default for AWS. A start on demand needs a short boot time (03 §3).
**C** is the generic option for providers without an image upload, and for tests of a new provider. nixda calls
nixos-anywhere in this case. The `nixda.worker` module is the same for all options; disko is only in option C.

The spikes S-2 and S-3 measure the times. S-2 (`plans/spikes/s2-image.md`): option A gives 33 to 35 s from the
request to an active `sshd`. S-3 (`plans/spikes/s3-install.md`): option B 52 s, option C 111 s.

## 3. The image (option A)

- Build: `nix build .#worker-image-aws` (the Amazon image module of nixpkgs, format raw, UEFI boot).
- Upload: `nixda aws upload-image`. It uses the EBS direct API (as `coldsnap`) to make a snapshot without an S3
  bucket. Then it registers an AMI (`x86_64`, ENA, UEFI) with the tags `nixda:image` and the store path of the
  system. It prints the AMI ID. S-2 showed that these calls work with the tags of nixda (`coldsnap` cannot set the
  tags).
- Check before the upload: the image boots in QEMU with OVMF and an NVMe disk (as `spikes.s2-boot` in S-2).
- The image is generic: it has no keys and no configuration of a coordinator. All of this comes in the boot data.
  Thus, one image can serve more coordinators.
- A pool names its image by the AMI ID, or by "the newest image with the tag `nixda:image`".
- A new image does not change running workers. New workers use it. Old workers go away with the maximum lifetime.

## 4. Boot data and host key

The coordinator makes this data for each worker and gives it to the provider (on AWS: `UserData`):

```json
{
  "version": 1,
  "workerId": "w-01JF…",
  "hostKey": "-----BEGIN OPENSSH PRIVATE KEY----- …",
  "authorizedKey": "ssh-ed25519 AAAA… nixda-coordinator",
  "maxJobs": 4,
  "cores": 4,
  "heartbeatMaxAge": "15m",
  "hardDeadline": "2026-12-10T14:00:00Z"
}
```

- The coordinator makes a new SSH host key for each worker. Thus, it knows the host key before the first connection
  and does not need "trust on first use".
- At boot, `nixda worker` reads the data from the metadata service, writes the host key, and starts `sshd`.
- Only root on the worker can read the metadata service (nftables, §1). The build users cannot read the host key.
- `hardDeadline` is the maximum lifetime plus one hour. At this time, the worker shuts itself down, also with a
  valid heartbeat.

## 5. Disk

- The root volume has the system and `/nix/store` (gp3, default 200 GiB; the pool sets the size, the IOPS and the
  throughput).
- The store of a worker is a cache only. The volume goes away with the worker.
- Build directories are on the root volume (not tmpfs), because large builds need more space than memory.
