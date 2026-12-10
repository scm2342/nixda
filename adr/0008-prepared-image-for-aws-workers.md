# ADR-0008: A prepared NixOS image for the AWS workers; nixos-anywhere as the generic path

- Status: Accepted (question 6; spikes S-2, S-3 measure the times)
- Date: 2026-12-10

## Context

A worker starts on demand. Its start time is part of the wait of the user. nixos-anywhere can install NixOS on each
Linux VM, but the install (kexec, disk, copy, reboot) takes some minutes. AWS permits own images (AMIs).

## Decision

- On AWS, each worker boots from a prepared AMI of the generic worker system (04 §3). The boot data gives the keys
  and the limits (04 §4).
- nixos-anywhere (04 option C) is the path for providers without an image upload.
- The NixOS module `nixda.worker` is the same for both paths.

## Consequences

- About 1 minute to ready instead of some minutes.
- The operator must upload a new image after a change of the worker system (`nixda aws upload-image`).

## Related ideas

IDEA-0001 (other providers: nixos-anywhere makes the start easier).
