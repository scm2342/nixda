# 01 – Concept

## 1. Problem

Nix builds can need much CPU, memory and time. Examples are a full system closure, a compiler, or a set of NixOS VM
tests. A laptop or a small server is too slow for them. A large build machine that runs all the time costs much
money, and it does nothing most of the time.

nixbuild.net solves this as a service. nixda does the same on the cloud account of its operator:

- The operator controls the cost, the region and the data.
- The machines run only while there are builds.
- Spot instances make the machines cheaper.
- Nested virtualization gives `/dev/kvm` to the builds. Thus NixOS VM tests (`nixos-test`, `kvm`) can run.

## 2. Terms

| Term | Meaning |
|------|---------|
| User | A person (or a CI job) that sends builds to nixda with the normal Nix client. |
| Operator | The person who installs nixda and owns the cloud account. |
| Coordinator | The one host that the users connect to. It has the Nix store of nixda and the nixda daemon. |
| Worker | A cloud VM that nixda starts. It runs builds and nothing else. Workers are disposable. |
| Pool | A set of workers of one type (one system, one set of features, one instance type). |
| Provider | The driver for a cloud (first: AWS EC2). |
| Slot | The capacity of a worker for one build at a time. A worker has `max-jobs` slots. |
| Build hook | The program that the `nix-daemon` of the coordinator asks for each build (refer to 02). |

## 3. Goals

- G1. A user needs only standard Nix settings. No plugin and no nixda binary on the client.
- G2. Two modes of use, as with nixbuild.net:
  - **Remote store**: `nix build --store ssh-ng://nixda --eval-store auto …` (also `nix copy`).
  - **Remote builder**: the coordinator is in `builders` of the client.
- G3. The results stay in the store of the coordinator. Users can use the coordinator as a substituter (`ssh-ng://`,
  and an HTTP binary cache). nixda signs the results with its own key.
- G4. nixda starts workers when builds come in. It stops the workers after an idle time. With no builds, no
  worker runs ("scale to zero").
- G5. The number of workers has a fixed maximum for each pool (static scaling, question 2). No automatic sizing.
- G6. The first provider is AWS EC2, `m8i` instances (ADR-0006):
  - spot instances by default;
  - nested virtualization on, so that the system features `kvm` and `nixos-test` are available.
- G7. A worker is a NixOS system that nixda controls completely (refer to 04).
- G8. Cost safety: no worker runs without control. This is also true when the coordinator fails (refer to 02 §6).
- G9. When the cloud stops a spot instance, nixda runs its builds again on another worker.

## 4. Non-goals (for the first releases)

- A public, multi-tenant service with accounts, billing and isolation between users that do not trust each other
  (question 3, IDEA-0002).
- Automatic scaling from metrics or forecasts. The maximum of a pool is static.
- Other providers than AWS (IDEA-0001). The provider interface must permit them (refer to 02 §8).
- `aarch64-linux` workers (IDEA-0003). Graviton instances have no nested virtualization.
- `darwin` builds.
- A web GUI.

## 5. The view of the user

The operator gives each user an SSH key entry. The user then has two options.

Remote store (the build runs completely in nixda; the result stays there):

```
nix build --store ssh-ng://nixda@nixda.example.org --eval-store auto .#checks.x86_64-linux.my-vm-test
```

Remote builder (the local daemon sends the builds to nixda; the results come back):

```
# /etc/nix/nix.conf of the client
builders = ssh-ng://nixda@nixda.example.org x86_64-linux - 64 1 kvm,nixos-test,big-parallel,benchmark
builders-use-substitutes = true
```

Substituter (the results of earlier builds, also of other users):

```
extra-substituters = https://cache.nixda.example.org
extra-trusted-public-keys = nixda.example.org-1:…
```

In the remote builder mode, each input of a build must be signed by a key that nixda trusts (for example
`cache.nixos.org`, or nixda itself), or be content-addressed. An input that the client built itself is refused
(02 §3.3, question 11).

## 6. The view of the operator

The operator:

1. Prepares the AWS account: a VPC with a subnet, a security group, an IAM role for the coordinator (refer to 03).
   The repository gives an example for this.
2. Builds the worker image and uploads it to AWS (`nix build .#worker-image`, `nixda aws upload-image`; refer to 04).
3. Installs the coordinator with the NixOS module `services.nixda` (pools, limits, users).
4. Watches nixda with `nixda status` and the Prometheus metrics.
