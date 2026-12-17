# nixda

<img src="docs/logo/nixda-logo.svg" alt="nixda!" width="360">

nixda is a Nix remote builder and remote store that runs your builds on cloud VMs in your own account. Machines start
when builds come in and stop when the builds are done. Users keep the normal Nix client: no plugin, no extra binary.

"nix da" is German for "nothing there": with no builds, nixda runs no machines.

**Status:** the work of release 0.1 (the core) and release 0.2 (AWS on demand) is done. The end-to-end test on AWS
passes (start from zero, a forced spot interruption, scale to zero). nixda is young software: use it on an account
where a mistake is cheap, and set the cost limits.

## What nixda does

- **Builds on demand.** A build arrives at the coordinator. nixda starts a worker VM (AWS EC2, spot by default) and
  runs the build there. After an idle timeout the worker stops. With no builds, no worker runs.
- **NixOS VM tests in the cloud.** The workers are `m8i` instances with nested virtualization, so `/dev/kvm` is
  available: builds with the features `kvm` and `nixos-test` run.
- **Remote store and remote builder.** Use nixda as the store of a build (`nix build --store ssh-ng://…`), or as an
  entry in `builders` of your local Nix daemon.
- **A shared, signed cache.** The results stay on the coordinator, signed with its key. Users substitute them over
  `ssh-ng://` or over HTTP (a binary cache on port 5000).
- **Spot interruptions are not failures.** When AWS reclaims a spot worker, nixda runs the build again on another
  worker. The client sees a message, not an error.
- **A coordinator on EC2 or at home.** The coordinator can be an EC2 instance or a NixOS host of yours (a hybrid
  host: it builds the small things itself and sends only the selected builds to EC2; IAM Roles Anywhere instead of
  long-lived AWS keys). A small EC2 coordinator can also run only when you need it: `nixda-coordinator up` and
  `down` start and stop it.
- **Cost guards.** Limits on workers, vCPUs and instance hours per day. A dead-man check on each worker: a worker that
  loses its coordinator powers itself off. `nixda status` shows the instance hours and a cost estimate.

```
 Nix client ──ssh-ng──▶ coordinator (NixOS, services.nixda) ──SSH──▶ workers (EC2 spot, started on demand)
                        nix-daemon + nixda, the store, the cache       NixOS, nixda worker, /dev/kvm
```

## Who it is for

- **Teams and individuals with heavy Nix builds**: NixOS VM tests, large closures, compilers. A laptop is too slow
  for them, and a build server that runs all the time costs too much.
- **CI pipelines** that want a fast, shared Nix cache and builders that cost nothing when the pipeline is idle.
- **Operators who want control** over cost, region and data: nixda runs on your AWS account, similar to nixbuild.net
  but self-hosted.

Not for: a public multi-tenant service (users of one coordinator must trust each other to a degree), `aarch64-linux`
or `darwin` builds, other clouds than AWS (not yet).

## Documentation

| Document | For whom |
|----------|----------|
| [Tutorial: run nixda on AWS](docs/tutorial-aws.md) | The operator: from an empty AWS account to the first build; a small coordinator that you stop and start (§8) |
| [Tutorial: a coordinator at home](docs/tutorial-home.md) | The operator: a NixOS host outside AWS that sends only the heavy builds to EC2 |
| [Use nixda](docs/using.md) | The users: the Nix settings for the remote store, the remote builder and the cache |
| [Presentation](docs/nixda.pdf) | An overview in slides (architecture, security, roadmap) |
| [The design](plans/README.md) | Contributors: the concept, the architecture, the decisions (`adr/`) |

## Development

`nix develop` gives the development shell; `check` runs all checks (Go tests, lints, the NixOS VM tests). Read
[`AGENTS.md`](AGENTS.md) for the rules of the repository and [`plans/07-testing.md`](plans/07-testing.md) for the
tests.
