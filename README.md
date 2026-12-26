<p align="center">
  <img src="docs/logo/nixda-logo.svg" alt="nixda!" width="420">
</p>

> [!CAUTION]
> nixda is work in progress. It is in a "works on my machine" state.
>
> - One person tests it, on one AWS account, with one project.
> - The configuration, the commands and the documents can change without a notice.
> - A mistake in the setup can cost money. Use an AWS account where a mistake is cheap, and set the cost limits.
> - There is no license yet.

nixda is a Nix remote builder and a Nix remote store. It runs your builds on cloud machines in your own AWS account.
The machines start when builds arrive. They stop when no builds wait. The users keep the normal Nix client.
They need no plugin and no additional program.

## The name and the logo

"nix da" is German for "nothing there". With no builds, nixda runs no machines.

- **The blue ring** is the empty set (∅): nothing is there. No machine runs, and no machine costs money.
- **The orange lambda** (λ) is Nix. Its long leg is the slash of the empty set. The lambda breaks through the ring.
  When a build arrives, nixda starts a machine "there" ("da"), in the cloud.
- **The exclamation mark:** in German, "nixda!" also means "nope!".

## Motivation

nixda started with the needs of [magrathea](https://github.com/scm2342/magrathea), a different project of the
author. magrathea manages Nebula networks. Its checks are large:

- **85 checks, and 59 of them are NixOS VM tests.** Each VM test starts one or more virtual machines with QEMU. Thus
  each test needs `/dev/kvm`. Without KVM, QEMU emulates the CPU, and the tests are too slow.
- **The tests need CPU.** The VM test of the web GUI (a real browser in the VM) failed with a timeout
  when it got too little CPU.
- **A full run blocks a laptop for a long time.** During the run, the laptop is slow, and the developer waits.
- **A build server that runs all the time costs money when nobody builds.** The checks do not run all the time.
- **A hosted remote builder** (for example nixbuild.net) works. But the bill depends on the CPU time, and the
  machines are not in your own account.

nixda gives the checks of magrathea large machines with KVM (AWS `m8i` spot instances with nested virtualization)
only for the time of a run. After the run, nixda stops the machines. Between the runs, no worker costs money.

## What nixda does

- **Builds on demand.** A build arrives at the coordinator. nixda starts a worker (an AWS EC2 spot instance) and runs
  the build on it. After an idle time, nixda stops the worker. With no builds, no worker runs.
- **NixOS VM tests in the cloud.** The workers are `m8i` instances with nested virtualization. Thus `/dev/kvm` is
  available, and builds with the features `kvm` and `nixos-test` run.
- **Remote store and remote builder.** Use nixda as the store of a build (`nix build --store ssh-ng://…`). Or use it
  as an entry in `builders` of your local Nix daemon.
- **A shared cache with signatures.** The results stay on the coordinator. The coordinator signs them with its key.
  The users get them through `ssh-ng://` or through HTTP (a binary cache on port 5000).
- **Spot interruptions are not failures.** AWS can stop a spot worker at any time. Then nixda runs the build again on
  a different worker. The client sees a message, not an error.
- **A coordinator on EC2 or at home.** The coordinator is an EC2 instance or one of your NixOS hosts. A host at home
  builds the small things itself and sends only the selected builds to EC2. It uses IAM Roles Anywhere, not AWS keys
  that are valid for a long time.
- **A small coordinator that you stop.** `nixda-coordinator up` starts a small EC2 coordinator.
  `nixda-coordinator down` stops it.
- **A cache in the region (optional).** The coordinator copies each input of a build one time to an S3 bucket in the
  region of the workers. Each new worker substitutes it from there, without credentials, through a gateway endpoint.
  This helps most for a coordinator at home: the inputs go through the home connection one time, not for each worker.
- **Cost limits.** nixda limits the number of workers, the vCPUs and the instance hours per day. Each worker has a
  dead-man check: a worker without its coordinator stops itself. `nixda status` shows the instance hours and an
  estimate of the cost.

```
 Nix client ──ssh-ng──▶ coordinator (NixOS, services.nixda) ──SSH──▶ workers (EC2 spot, started on demand)
                        nix-daemon + nixda, the store, the cache       NixOS, nixda worker, /dev/kvm
```

## Who it is for

- **Persons and teams with large Nix builds:** NixOS VM tests, large closures, compilers. A laptop is too slow for
  them. A build server that runs all the time costs too much.
- **CI pipelines** that need a shared Nix cache, and builders that cost nothing when the pipeline does not run.
- **Operators who want control** of the cost, the region and the data. nixda runs on your AWS account. It is similar
  to nixbuild.net, but you operate it.

nixda is not for these uses:

- A public service for many tenants. The users of one coordinator must trust each other to a degree.
- `aarch64-linux` or `darwin` builds.
- Clouds other than AWS (not yet).

## Documents

| Document | For whom |
|----------|----------|
| [Tutorial: run nixda on AWS](docs/tutorial-aws.md) | The operator: from an empty AWS account to the first build. §8: a small coordinator that you stop and start. §9: a cache in the region. |
| [Tutorial: a coordinator at home](docs/tutorial-home.md) | The operator: a NixOS host outside AWS that sends only the large builds to EC2. |
| [Use nixda](docs/using.md) | The users: the Nix settings for the remote store, the remote builder and the cache. |
| [Presentation](docs/nixda.pdf) | An overview in slides: the architecture, the security, the roadmap. |
| [The design](plans/README.md) | The contributors: the concept, the architecture, the decisions (`adr/`). |
| [The logo](docs/logo/README.md) | The logo files and the colours. |

## Development

1. Run `nix develop` to get the development shell.
2. Run `check` to run all checks: the Go tests, the lints and the NixOS VM tests.

[`AGENTS.md`](AGENTS.md) has the rules of the repository. [`plans/07-testing.md`](plans/07-testing.md) has the test
plan.
