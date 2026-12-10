# Spike S-4: the build hook of nix-daemon

- Date: 2026-12-10
- Nix: 2.34.9 (nixpkgs `nixos-26.05` of `flake.lock`)
- Code: `spikes/s4-build-hook/` (Go, only the standard library), test `nix/tests/spike-s4-build-hook.nix`
- Run: `nix build -L .#legacyPackages.x86_64-linux.spikes.s4-build-hook` (not part of `check`)
- Result: **the concept of ADR-0007 works**, with two changes (ADR-0010, §5).

## 1. Questions

1. Can a hook in Go answer `postpone` and `accept`, and does `nix-daemon` then use the worker?
2. Does the remote store mode work for a user that is not trusted?
3. Does the remote builder mode reach the hook (plan 02 §3.3)?

## 2. The protocol (from the source of Nix 2.34.9)

Files: `src/libstore/build/derivation-building-goal.cc` (`tryBuildHook`, `buildWithHook`),
`src/libstore/build/hook-instance.cc`, `src/nix/build-remote/build-remote.cc`.

- The setting `build-hook` is the command. `nix-daemon` adds the verbosity as the last argument.
- File descriptors of the hook: stdin = messages from the daemon; stderr = replies and log messages to the daemon;
  fd 4 = the log of the builder; fd 5 = the read side of fd 4.
- The daemon writes in the Nix wire format (u64 little endian; strings with a length and padding to 8 bytes):
  1. the settings: `(1, name, value)*`, then `0`;
  2. for each derivation: `"try"`, `amWilling` (u64: can the daemon build it locally), `system`, `drvPath`,
     `requiredFeatures` (a list of strings).
- The hook replies with one line on stderr: `# accept`, `# postpone`, `# decline` or `# decline-permanently`.
  Other lines go to the log of the user. JSON log lines (`@nix {…}`) are permitted.
- After `# accept`, the hook writes the store URI of the machine as one line. Then the daemon writes the input paths
  and the wanted outputs (two lists of strings) and closes stdin. The hook is then for this build only. For the
  next build, the daemon starts a new hook process.
- The build is successful when the hook exits with status 0 and all outputs are valid in the store.
- After `# postpone`, the daemon asks again when another build ends, or after `build-poll-interval` (default 5 s).
- `# decline-permanently` stops the hook for all builds of this daemon process.

Important conditions in the source:

- The daemon asks the hook only when the `.drv` file is valid in its store
  (`!worker.store.isValidPath(drvPath)` → decline). A build that comes through `BuildDerivation` (the `.drv` is not
  in the store) is never sent to the hook. With `max-jobs = 0`, it then fails.
- `build-remote` on the client uses `BuildDerivation` only when it is a trusted user on the remote store, or for a
  content-addressed derivation. Else it copies the closure of the `.drv` and uses `BuildPaths`.
- While the hook runs, the daemon holds the locks of the output paths. A hook that adds the outputs to the store
  itself (for example with `nix copy`) waits for these locks for all time. `build-remote` avoids this with an
  internal exception (`locksHeld`).

## 3. Test setup

A client, a coordinator, a worker (NixOS VM test). The coordinator: `max-jobs = 0`, the Go hook, a signing key; the
Unix user `nixda` is not in `trusted-users`. The hook answers `postpone` to the first try of each derivation (it
simulates a worker that starts), then `accept`. For an accept, it starts `nix __build-remote` with only the worker in
`builders`, replays the settings and the `try` message, and connects stdin, stderr, fd 4 and fd 5. After success,
it signs the outputs (`nix store sign`).

## 4. Results

| Step | Content | Result |
|------|---------|--------|
| 0 | `nix store info` as the user `nixda` | `"trusted": false` |
| 1 | Remote store mode (`--store ssh-ng://nixda@coordinator --eval-store auto`) | Passed. Postpone, then accept; the build ran on the worker; 6 s in total (5 s of it is the postpone interval). |
| 1 | Signatures of the output on the coordinator | **None without the hook.** `build-remote` copies the outputs without a signature; `secret-key-files` signs only local builds. With `nix store sign` in the hook: signed. |
| 2a | Remote builder mode, the input is a source (content-addressed) | Passed: client → coordinator (hook) → worker. |
| 2b | Remote builder mode, an input that the client built itself (no signature) | Failed as expected: `cannot add path … because it lacks a signature by a trusted key`. |
| 2c | As 2b, the client signed the input, and the coordinator trusts the client key | Passed. |
| 2d | Remote builder mode, the input is also built through nixda (signed by nixda) | Passed. |

Not tested (from the source only): a trusted user in the remote builder mode uses `BuildDerivation`, and the build
then fails on the coordinator (§2). Thus, the users must **not** be trusted users.

## 5. Consequences

1. The build hook of nixda is a **decision proxy** in front of `nix __build-remote` (ADR-0010). nixda decides; Nix
   does the transfers, the trust rules, the CA outputs and the output locks. nixda does not implement the store
   protocol for the hook.
2. The hook signs the outputs after a successful build (plan 02 §2.3).
3. The users of the coordinator must not be `trusted-users` (plan 02 §7.1). This was already the plan; now it is
   also a technical requirement.
4. The remote builder mode works. Its limit: each input must be signed by a key that the coordinator trusts, or be
   content-addressed. An input that the client built itself (without nixda) fails (question 11).
5. A `postpone` costs up to `build-poll-interval` (5 s). This is small compared with the start of a worker.
6. To move a build after a spot interruption (plan 02 §3.2), the proxy keeps the bytes of the settings, the `try`
   message, the inputs and the outputs. It replays them to a new `build-remote` for another worker, and does not
   send the second `# accept` line to the daemon. This is not part of the spike; the VM test `worker-lost` of Phase 1
   tests it.
7. The protocol is internal to Nix. The VM tests of nixda run with the pinned Nix of the coordinator, so that a
   change of Nix shows as a failed test.
