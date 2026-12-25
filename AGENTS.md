# AGENTS.md

Instructions for AI agents (and humans) who work in this repository.

## Project

nixda is a Nix remote builder and remote store, similar to nixbuild.net. A user sends builds to nixda with the
normal Nix client. nixda starts virtual machines at a cloud provider, runs the builds on them, and keeps the results.
The users can then substitute the results from nixda. The first provider is AWS EC2: `m8i` spot instances with nested
virtualization (KVM in the VM, for NixOS VM tests).

"nix da" is German for "nothing there": with no builds, nixda runs no machines.

**Status: Phase 1 (the core without a cloud) is done: the provider `static`, the NixOS modules, the VM tests.** The
AWS account of the user is ready; spikes S-1 (nested virtualization works on `m8i` spot), S-2 (the prepared image
boots in about 35 s), S-3 (options B and C: 52 s and 111 s) and S-5 (spot notice about 2 minutes before the stop) are
done. **Phase 2 (AWS, `plans/09-phase-2.md`) is done**: the exit test (`aws-e2e`) passed with a local coordinator VM
and with an EC2 coordinator. **Phases 2b, 2c and 2d (release 0.3) are done**: a coordinator outside AWS
(`plans/10-home-coordinator.md`), a small EC2 coordinator that the user stops and starts
(`plans/11-small-ec2-coordinator.md`), a hybrid host that builds first (`plans/12-local-first.md`). **Phase 2e
(`plans/13-region-cache-and-coordinator-on-demand.md`, next)**: an S3 cache in the region of the workers, then a
coordinator in AWS that the clients start. The roadmap is `plans/05-roadmap.md`.

## Layout

| Path | Content |
|------|---------|
| `plans/` | The current design. `plans/README.md` lists the documents. |
| `plans/06-open-questions.md` | Questions without a decision. Decided questions are struck through, with the decision. |
| `adr/` | Architecture Decision Records (ADR-0001). |
| `ideas/` | Ideas for a later time. |
| `cmd/nixda/`, `internal/` | The Go code (one binary `nixda`). |
| `nix/` | Flake modules: devshell, packages, checks, the NixOS modules (`module.nix`, `worker-module.nix`), the VM tests (`tests/`). |
| `examples/aws/` | The IAM policy of the coordinator and an OpenTofu example (plans/09 §2.6, §2.7). |
| `docs/` | The presentation (`docs/README.md`): `docs/presentation/build.py` is its source. |
| `spikes/` | Throwaway code of the spikes (separate Go modules). Not part of nixda. Results: `plans/spikes/`. |

## Writing rules

- Write plans, ADRs and ideas in **ASD-STE100 Simplified Technical English** (ADR-0003). The rules are in
  `plans/README.md`. Technical names and code are permitted.
- Prose lines have a maximum of 120 characters (tables can be longer).
- Refer to other documents by number (for example, "refer to 02") or by ADR number.

## Design rules

- Priorities: refer to ADR-0002. Write each conflict between priorities down.
- Do not change core concepts or requirements without the agreement of the user.

## How we work

### Decisions

- A decision goes into the plans. An important decision also gets an ADR.
- Do not change the decision of an **Accepted** ADR. Write a new ADR, and set the old one to "Superseded by …".
  A **Proposed** ADR can change.
- Each new ADR has the section "Related ideas".
- When a question is decided, strike it through in `plans/06-open-questions.md` and add the decision and a
  reference. Do not renumber the questions.

### Open questions

- Put each unclear point into `plans/06-open-questions.md`, with the document that has the context.
- Ask the user in **batches, phase by phase**, in the order of the roadmap. Each question must stand alone and
  give a recommendation.
- Decide small technical defaults yourself, write them into the plans, and tell the user.
- Record the answers immediately, then commit the batch.

### Flow of the work

- When a step is done, start the next step of the current plan at once. Stop only for open questions whose answer
  changes the next step, or for actions that only the user can do (AWS accounts, credentials, keys, actions that cost
  money). A push, a tag or a release is not a reason to stop: the user does them later.
- Do not start, stop or change cloud resources that cost money without the agreement of the user. Each test on a
  real cloud account is an action of the user (refer to 07).
- Report the progress in short notes on the way; give a full summary at a real stop.

### Ideas

- Put possible later work into `ideas/` (template: `ideas/template.md`). Do not put it into the plans.
- Ideas must not change a decision implicitly. Flag the relation in the ADR and in the idea.

### Testing

- `nix develop` (or direnv with `.envrc`: `direnv allow`) gives the devshell (Go, gopls, golangci-lint, awscli2,
  nixos-anywhere). The Go caches are in `.cache/` (ignored by git), so that Go also operates in a sandbox.
  Commands: `check` (all checks), `vm-test <name>` (one VM test).
- Run the devshell commands through `nix develop -c <command>` in a shell that may be older than the flake (for
  example the shell of an agent session).
- Nix sees only the files that git tracks. Run `git add` on new files before `check`.
- The test plan is `plans/07-testing.md`. Tests without a cloud account run in NixOS VM tests.
- Write the tests that ran into the commit message (`Tested: …`). A bug fix includes a failing test first.

### Presentation

- Edit `docs/presentation/build.py`, then run `docs/presentation/build.sh` (needs only Nix; it also runs in an agent
  session). Check the layout in the pages (`pages/slide-NN.png`) or the contact sheets (`sheets/`) of the store path.
- Commit `build.py`, `nixda.odp` and `nixda.pdf` together.
- Keep the slides up to date with the decisions (architecture, roadmap, open questions, ADR list, current state).

### Git

- Commit on `main`. Agents do not push: the user pushes.
- One commit for each logical change. Commit messages follow Conventional Commits: `<type>(<scope>): <subject>`.
  Types: `feat`, `fix`, `docs` (also plans, ADRs, decisions), `test`, `refactor`, `perf`, `build` (Nix), `chore`.
  The body lists the question numbers or ADRs.

## Implementation

- Go, one module, one `nixda` binary, no cgo (ADR-0004).
- Nix flake with flake-parts and devshell (ADR-0005).
- Spike results go into `plans/spikes/`.
