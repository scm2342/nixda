# IDEA-0009: The coordinator does small downloads itself

- Status: New
- Date: 2026-12-17
- Related ADRs: ADR-0002 (cost and speed; security: the isolation of the build users)

## Idea

The coordinator builds small fixed-output derivations itself (for example `fetchurl` of a Maven artifact), and
derivations with `preferLocalBuild` (for example `writeText`). It sends only the other builds to the workers.

## Reason

The first run of the magrathea checks (11 step f) had more than 500 waiting derivations, most of them small
downloads of the Android build (`.pom`, `.aar`). For each one, the coordinator starts a build hook and an SSH
connection, copies the inputs to a worker and copies the result back. This is slow, it keeps the slots of the large
workers busy, and the memory of a small coordinator (2 GiB) was not sufficient without swap.

## Notes

- The build hook knows only the system and the features of a derivation, not "fixed-output" or `preferLocalBuild`.
  Nix sends `preferLocalBuild` derivations to the hook only when `max-jobs` is 0; a small `max-jobs` on the
  coordinator with a rule "the hook declines these" can be sufficient.
- On the coordinator, the downloads need the same isolation as on a worker (plans/02 §7.2): the build users must
  not reach the metadata service and the VPC, except DNS.
- A download that is large (a source archive of many GB) must still go to a worker: the disk of the coordinator is
  small.
