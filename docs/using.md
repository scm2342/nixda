# Use nixda

This guide is for the users of a nixda coordinator. You need only the normal Nix client (with the experimental
feature `nix-command`). No plugin, no nixda binary.

From the operator of the coordinator you get:

- the host name of the coordinator (here `nixda.example.org`);
- the public key that signs the results (here `nixda.example.org-1:AbC…=`);
- access: the operator adds your SSH public key to `services.nixda.users`.

## SSH

nixda uses SSH with the user `nixda`. An entry in `~/.ssh/config` keeps the commands short:

```
Host nixda
  HostName nixda.example.org
  User nixda
  IdentityFile ~/.ssh/id_ed25519
```

Test it: `nix store info --store ssh-ng://nixda` prints the version of the remote store. The key gives access only to
the Nix protocol: no shell.

## Remote store: build in nixda

The whole build runs in nixda, and the result stays there. This is the best mode for NixOS VM tests and CI checks:
only the derivations go over the network, not the inputs.

```sh
nix build --store ssh-ng://nixda --eval-store auto .#checks.x86_64-linux.my-vm-test
```

- `--eval-store auto`: your machine evaluates the flake; nixda builds.
- The inputs come from `cache.nixos.org` (and from the earlier results in nixda), not from your machine.
- To get the result on your machine: `nix copy --from ssh-ng://nixda /nix/store/…-result`, or use nixda as a
  substituter (below).

## Remote builder: your daemon sends builds to nixda

Your local Nix daemon sends the builds that it cannot do (or should not do) to nixda, and gets the results back.
Add to `/etc/nix/nix.conf` (on NixOS: `nix.settings` and `nix.buildMachines`):

```
builders = ssh-ng://nixda@nixda.example.org x86_64-linux /root/.ssh/nixda 64 1 kvm,nixos-test,big-parallel,benchmark - -
builders-use-substitutes = true
```

- The daemon runs as root: the key (`/root/.ssh/nixda`) and the host key of the coordinator must be known to root.
- The features must be the features of a pool of the coordinator. Ask the operator.
- **A limit of this mode:** nixda accepts only inputs that a key it trusts has signed (for example `cache.nixos.org`
  or nixda itself), or inputs that are content-addressed. An input that your machine built itself is refused, because
  it would go into the store that all users share. Use the remote store mode for such builds, or ask the operator to
  trust your signing key (`services.nixda.users.<name>.trustedPublicKey`).

## Substitute results from nixda

The results of all users stay in nixda, signed by its key. Use them as a cache:

```
# nix.conf
extra-substituters = http://nixda.example.org:5000
extra-trusted-public-keys = nixda.example.org-1:AbC…=
```

Or over SSH, without the HTTP port: `extra-substituters = ssh-ng://nixda@nixda.example.org`. The HTTP cache has no
TLS; use it in a network that you trust, or ask the operator for a TLS proxy.

## What you see during a build

When no worker runs, the first build waits for one: about 35 s to one minute. Nix shows these messages from nixda:

| Message | Meaning |
|---------|---------|
| `nixda: the build waits: …` | No free slot yet: a worker is starting, or a limit of the operator (workers, vCPUs, instance hours per day) stops new workers. The build continues when a slot is free. |
| `nixda: worker … failed (…); building … again on another worker` | The worker failed or AWS reclaimed the spot instance. nixda runs the build again; you do not need to do anything. |
| `nixda: …: infrastructure failure after 3 attempts (…)` | The build failed on three workers for reasons of the infrastructure. Tell the operator. |
| `nixda: the nixda daemon is not available (…); the builds wait` | The daemon of the coordinator does not run. Tell the operator. |
| `a 'x86_64-linux' with features {…} is required to build …` (from Nix) | No pool of the coordinator has these features. |
| `nixda: …` and the build fails at once | nixda declined the build, for example a system that no pool has (`aarch64-linux`). |

A failure of the build itself (a test that fails) is a normal Nix build failure, with the log of the build.

## CI

A CI job uses the remote store mode with a key that the operator added for the CI system:

```sh
nix build --store ssh-ng://nixda --eval-store auto .#checks.x86_64-linux.all -L
```

The results stay in nixda: the next job, and the developers, substitute them.
