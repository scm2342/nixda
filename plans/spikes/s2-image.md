# Spike S-2: the prepared NixOS image (04 option A)

- Date: 2026-12-11
- Account: the member account `nixda`, region `eu-central-1` (Frankfurt)
- Image: the Amazon image module of the pinned nixpkgs (`26.05.20261121.94c3211`), format raw, 4 GiB, UEFI (and one
  variant with legacy BIOS)
- Code: `spikes/s2-image/` (`image.nix`, `upload/` in Go, `launch.sh`); `nix/spikes.nix` (`s2-image`,
  `s2-image-bios`, `s2-boot`)
- Cost: two uploads (about 10200 `PutSnapshotBlock` calls), three `m8i.large` spot instances of about one minute,
  snapshots for less than one hour: less than 0.10 USD in total
- Result: **option A works and is fast.** From the `CreateFleet` request to an active `sshd`: 33 to 35 seconds.

## 1. Questions

1. Can nixda build the image with Nix, upload it with the EBS direct API (without S3) and register an AMI?
2. Does the image boot on `m8i` with UEFI?
3. How long is the time from the request to SSH ready (03 §3: `running` to SSH ready in less than 60 s)?

## 2. The method

- The image: `image.nix` imports the Amazon image module of nixpkgs (`ec2.efi = true`, format raw). It has no
  key and no open port. A service after `sshd.service` writes `S2 READY` with the time and the uptime to
  `/dev/ttyS0`, then `systemd-analyze blame`, then it switches the system off (`InstanceInitiatedShutdownBehavior =
  terminate`). A second service switches the system off after 20 minutes in any case.
- The upload: a small Go program (`aws-sdk-go-v2/service/ebs`): `StartSnapshot` with the tag `nixda:coordinator`,
  `PutSnapshotBlock` for each block of 512 KiB that is not zero (32 calls in parallel, SHA-256 checksum),
  `CompleteSnapshot`. `coldsnap` cannot set tags at `StartSnapshot`, so the IAM conditions of nixda block it.
- The AMI: `RegisterImage` (`x86_64`, ENA, boot mode from the image, IMDSv2 only) with the tags.
- The launch: `CreateFleet` (instant, spot, `m8i.large`, all subnets) as in S-1. The time of the request is local;
  the time of `S2 READY` is the clock of the instance (Amazon Time Sync). The difference of the clocks is less than
  one second.
- Before the upload, the same image booted locally in QEMU with OVMF (UEFI) and an NVMe disk (`s2-boot`). Free,
  and it finds most errors of the image before an upload.

## 3. Results

### 3.1 Build and upload

| Step | Value |
|------|-------|
| Image (raw) | 4 GiB; 2.5 GB of data (5161 of 8192 blocks; 5018 with legacy BIOS) |
| Upload (`PutSnapshotBlock`, from the local network of the user) | 9 min 48 s both times (about 35 Mbit/s; the upstream of the user is the limit) |
| `CompleteSnapshot` to the state `completed` | 16 s |
| `RegisterImage` to the state `available` | 2 s |

### 3.2 The boot time

| Run | Boot mode | Request to `running` | Request to `sshd` active | Uptime of the kernel at `sshd` active |
|-----|-----------|----------------------|--------------------------|---------------------------------------|
| 1 | UEFI | (not measured) | 32.8 s | 20.7 s |
| 2 | UEFI | 4.8 s | 32.6 s | 21.6 s |
| 3 | legacy BIOS | 4.6 s | 34.6 s | 20.8 s |

- Request to `running`: about 5 s (target 30 s). `CreateFleet` itself takes 2.6 to 2.8 s.
- `running` to `sshd` active: 28 to 30 s (target 60 s).
- Request to the start of the kernel: 11 to 14 s (allocation, firmware, GRUB with a timeout of 1 s).
- In the system (about 21 s): the NVMe devices of the root volume become ready only after 10 to 12 s (locally in
  QEMU: 3 s). A probable cause: EBS loads the blocks of a new volume from the snapshot when they are read for the
  first time. Each worker gets a new volume, so each boot has this cost. Fast Snapshot Restore is more expensive and
  the guardrails of the account do not permit it.
- UEFI and legacy BIOS have the same times. nixda keeps UEFI (04 §3).

### 3.3 The serial console

`GetConsoleOutput` gave no data while the instances ran (about 45 s), also with `--latest`. The output came 5 to 7
minutes after the termination. Thus, the serial console is a channel for diagnostics after the fact, not for the
time to ready. (S-1 ran for many minutes, so the console was up to date there.) A first test with the shutdown time
of the instance as a substitute measurement is in `launch.sh`.

### 3.4 IAM

`RegisterImage` is also authorized against the snapshot (`arn:aws:ec2:<region>::snapshot/*`), not only against the
new image. A condition on `aws:RequestTag` does not apply to the snapshot. The permission set `NixdaSpikes` got the
statement "`RegisterImage` on snapshots with the tag `nixda:coordinator`". The policy of `nixda aws upload-image`
needs the same.

## 4. Consequences

- Option A (ADR-0008) is confirmed. The targets of 03 §3 are met with a margin: about 35 s from the request to SSH.
  The first build can start in less than one minute after the request (with a warm coordinator).
- 04 §3: the upload with the EBS direct API and tags works; `nixda aws upload-image` can use the same calls. A test
  boot in QEMU with OVMF before the upload is a good check (Phase 2: a check in `nix flake check`).
- 03 §6: the IAM policy for the upload allows `ec2:RegisterImage` on the snapshots with the tag of nixda.
- Possible later improvements (Phase 2, not necessary for the targets): a smaller image (2.5 GB now; the worker needs
  no documentation, fewer packages), a faster boot (no wait for `fetch-ec2-metadata`, less in the initrd). An upload
  from a host in AWS is faster than from the network of the user.
- Open: the time with the real worker system (with `nixda worker`, the boot data and the host key), in Phase 2.
