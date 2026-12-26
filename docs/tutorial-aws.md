# Tutorial: run nixda on AWS

This tutorial takes you from an empty AWS account to the first build through nixda. You set up the network with
the OpenTofu example, install the coordinator on an EC2 instance with NixOS, upload the worker image, and send a NixOS
VM test to nixda. At the end, you see the worker stop after the idle timeout.

Time: about one hour. Cost: well below 1 USD if you destroy everything at the end. The coordinator instance
(`m8i.large`, on demand) costs about 0.12 USD per hour; a spot worker `m8i.large` about 0.05 USD per hour.

## What you need

- An AWS account and an administrator role for the setup (the OpenTofu example creates an IAM role).
- An `x86_64-linux` machine with Nix (flakes enabled). It builds the coordinator system and the worker image.
- OpenTofu (or Terraform) and the AWS CLI. `nix shell nixpkgs#opentofu nixpkgs#awscli2` gives both.
- Spot capacity for `m8i` in your region (the example uses `eu-central-1`). In a new account, check the service quota
  "All Standard (A, C, D, H, I, M, R, T, Z) Spot Instance Requests".

In this tutorial, `NIXDA` stands for the flake reference of nixda (for example a path to your clone:
`git+file:///home/you/src/nixda`).

## 1. The network, the IAM role and the coordinator instance

The OpenTofu example in [`examples/aws/`](../examples/aws/) creates:

- a VPC with one public subnet in each availability zone;
- a security group for the coordinator (SSH and the binary cache from your networks) and one for the workers (SSH only
  from the coordinator);
- an IAM role with the policy of the coordinator
  ([`coordinator-policy.json.tftpl`](../examples/aws/coordinator-policy.json.tftpl)): the coordinator can only start,
  tag and terminate instances with its own tag `nixda:coordinator=<ID>`;
- optionally, the coordinator instance with this role.

Find a NixOS AMI for your region on the [NixOS download page](https://nixos.org/download/#nixos-amazon) (`x86_64`).
Then:

```sh
cp -r examples/aws ~/nixda-aws && cd ~/nixda-aws
tofu init
tofu apply \
  -var coordinator_id=nixda \
  -var coordinator_ami=ami-0123456789abcdef0 \
  -var coordinator_ssh_key="$(cat ~/.ssh/id_ed25519.pub)" \
  -var 'client_cidrs=["203.0.113.7/32"]'
```

- `coordinator_id`: the ID of your coordinator. nixda tags all its resources with it.
- `client_cidrs`: the networks of your Nix clients. Only they can connect to the coordinator.
- `coordinator_ssh_key`: your key for `root` on the coordinator.

The outputs are the public address of the coordinator and the options of `services.nixda` for this network:

```
coordinator_public_ip = "198.51.100.20"
nixos_module = {
  coordinatorId = "nixda"
  providers = { aws = { connect = "private", region = "eu-central-1",
                        securityGroupIds = ["sg-…"], subnetIds = ["subnet-…", "subnet-…", "subnet-…"] } }
}
```

Without `coordinator_ami`, the example makes no instance: then the coordinator runs elsewhere (for example on a server
at home, with `connect = "public"` and the variable `external_coordinator_cidrs`), and it needs AWS credentials in
`services.nixda.providers.aws.environmentFile`.

## 2. The keys

The coordinator needs two keys. Make them on your machine and copy them to the coordinator. They are not in the Nix
store.

```sh
nix key generate-secret --key-name nixda.example.org-1 > signing.sec   # signs the results
nix key convert-secret-to-public < signing.sec > signing.pub          # give this one to your users
ssh-keygen -t ed25519 -N "" -C nixda-workers -f worker-key            # the coordinator logs in to the workers

ssh root@198.51.100.20 install -d -m 0700 /var/lib/nixda-secrets
scp signing.sec worker-key root@198.51.100.20:/var/lib/nixda-secrets/
ssh root@198.51.100.20 chmod 0400 /var/lib/nixda-secrets/signing.sec /var/lib/nixda-secrets/worker-key
```

## 3. The coordinator system

Make a flake for the coordinator. `coordinator.nix` is also in
[`examples/aws/coordinator.nix`](../examples/aws/coordinator.nix): copy it, and replace the values with `…` by the
values of the `nixos_module` output and of `worker-key.pub`.

```nix
# flake.nix
{
  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
  inputs.nixda.url = "NIXDA";
  inputs.nixda.inputs.nixpkgs.follows = "nixpkgs";

  outputs = { nixpkgs, nixda, ... }: {
    nixosConfigurations.nixda = nixpkgs.lib.nixosSystem {
      modules = [
        { nixpkgs.hostPlatform = "x86_64-linux"; }
        "${nixpkgs}/nixos/modules/virtualisation/amazon-image.nix"
        nixda.nixosModules.nixda
        ./coordinator.nix
      ];
    };
  };
}
```

```nix
# coordinator.nix
{
  system.stateVersion = "26.05";
  networking.hostName = "nixda";
  networking.firewall.allowedTCPPorts = [ 5000 ]; # the binary cache (SSH is open already)

  services.nixda = {
    enable = true;
    coordinatorId = "nixda";
    signingKeyFile = "/var/lib/nixda-secrets/signing.sec";
    sshKeyFile = "/var/lib/nixda-secrets/worker-key";
    sshPublicKey = "ssh-ed25519 AAAA… nixda-workers"; # the content of worker-key.pub

    providers.aws = {
      region = "eu-central-1";
      subnetIds = [ "subnet-…" "subnet-…" "subnet-…" ];
      securityGroupIds = [ "sg-…" ];
      connect = "private"; # the coordinator is in the VPC; credentials come from the instance profile
    };

    pools = [
      {
        name = "kvm";
        provider = "aws";
        features = [ "kvm" "nixos-test" "big-parallel" "benchmark" ];
        instanceTypes = [ "m8i.large" "m8i.xlarge" ]; # spot; AWS selects the best price and capacity
        imageTag = "worker"; # the newest uploaded image with this label (step 4)
        maxWorkers = 2;
        maxJobs = 2; # builds at the same time on one worker
        idleTimeout = "10m";
      }
    ];

    # The cost guards. A launch counts with the largest instance type of its pool.
    limits = {
      maxVcpus = 16;
      maxInstanceHoursPerDay = 10;
    };

    # The users. They connect as the Unix user nixda; they can only speak the Nix protocol.
    users.alice.sshKeys = [ "ssh-ed25519 AAAA… alice@laptop" ];
  };
}
```

Deploy it and check it:

```sh
nixos-rebuild switch --flake .#nixda --target-host root@198.51.100.20
ssh root@198.51.100.20 nixda config check
ssh root@198.51.100.20 nixda status
```

`nixda status` shows the pool `kvm` with zero workers. Do not send builds before step 4: there is no image with the
label `worker` yet, so no worker can start.

## 4. The worker image

The workers boot from an AMI that nixda prepares: NixOS with the worker service, the dead-man check and nested
virtualization. Build it on your machine (about 2.5 GB), copy it to the coordinator, and upload it from there with the
role of the coordinator:

```sh
nix build NIXDA#worker-image-aws
nix copy --to ssh://root@198.51.100.20 ./result
ssh root@198.51.100.20 nixda aws upload-image --label worker "$(readlink -f result)"
ssh root@198.51.100.20 nixda aws images list
```

The first upload takes about 10 minutes. It is idempotent: the same image again takes one second. To change the
workers later, build and upload a new image with the same label; new workers use the newest one. `nixda aws images
prune` deletes the images that no pool uses.

## 5. The first build

On a client whose key is in `services.nixda.users`, build a NixOS VM test in the store of nixda. The test of the
nixda repository is a good first build: two VMs and nginx, and it is in no public cache (a test of nixpkgs comes from
`cache.nixos.org`, and no worker starts):

```sh
nix build --store ssh-ng://nixda@198.51.100.20 --eval-store auto \
  NIXDA#legacyPackages.x86_64-linux.e2e.quick
```

It takes about three minutes, with the start of the workers.

On the coordinator, watch what happens:

```sh
watch nixda status
```

A worker starts (state `booting`, then `ready` after about 35 s), runs the build, and the result is signed with your
key. [Use nixda](using.md) shows the other ways to use it: the remote builder mode and the binary cache.

## 6. Scale to zero

After the idle timeout (`idleTimeout`, 10 minutes here), nixda terminates the worker. `nixda status` then shows zero
workers, the instance hours of the day and a cost estimate:

```
instance hours today (UTC): 0.21 (m8i.large 0.21); cost estimate 0.01 USD (spot prices)
```

If the coordinator itself fails, the workers do not run forever: each worker powers itself off when the heartbeats of
the coordinator stop (the dead-man check).

## 7. Operation

| Task | Command (on the coordinator) |
|------|------------------------------|
| Pools, workers, waiting builds, cost | `nixda status` (`--json` for scripts) |
| Stop a worker after its builds | `nixda workers drain <worker ID>` |
| Stop a worker now (its builds move to another worker) | `nixda workers terminate <worker ID>` |
| Prometheus metrics | `curl http://127.0.0.1:9469/metrics` |
| The log of the daemon | `journalctl -u nixda` |
| Debugging with an AI agent | `nixda mcp` (an MCP server on stdio; read only without `--allow-changes`) |

When AWS reclaims a spot worker, nixda gets the notice about two minutes in advance. It stops sending builds to that
worker and runs its builds again on another worker. The client sees a message like `worker … failed (the worker is
draining (spot interruption notice …)); building … again on another worker`.

## 8. A small coordinator that runs only when you need it

The coordinator above runs all the time (about 90 USD per month for `m8i.large`). For one person who runs checks some
times a day, a small instance that you start before a run and stop after it is enough. A stopped instance costs only
its disk.

The coordinator does not build: it receives the derivations, copies the inputs and outputs, and controls the
workers. `t3a.small` (2 vCPU, 2 GiB) is enough for one user, with swap. Apply the example with:

```sh
tofu apply … -var coordinator_instance_type=t3a.small -var coordinator_volume_size=80
```

- The store of the coordinator keeps the results and the inputs of the builds. A large project (many NixOS VM tests)
  fills 40 GB in its first run; 80 GB is a good start.
- A first run sends many builds at the same time, and 2 GiB of memory is not enough. Add swap to `coordinator.nix`:
  `swapDevices = [ { device = "/var/lib/swapfile"; size = 4096; } ];`.

- `coordinator_cpu_credits` is `standard` by default: when the CPU credits are empty, the instance is slow, but it
  does not cost more. Set `unlimited` if many copies at the same time make it too slow.
- Let the Nix daemon delete old results when the disk is full. Add to `coordinator.nix`:
  `nix.settings.min-free = 5 * 1024 * 1024 * 1024;` and `nix.settings.max-free = 15 * 1024 * 1024 * 1024;`.

Start and stop it with `nixda-coordinator` from your machine:

```sh
nix run NIXDA#nixda-coordinator -- up       # start; wait until nixda answers through SSH
nix build --store ssh-ng://nixda --eval-store auto .#checks.x86_64-linux.my-vm-test
nix run NIXDA#nixda-coordinator -- down     # refuses while builds run (--force); terminates the workers; stops
nix run NIXDA#nixda-coordinator -- status
```

- It finds the instance by the tag `nixda:coordinator-instance=<ID>` of the example. The environment selects
  the instance: `NIXDA_COORDINATOR_ID` (default `nixda`), `AWS_REGION` (default `eu-central-1`).
- It needs only a small AWS policy: the output `operator_policy` of the example (describe, start and stop of this
  instance). Make a role or a permission set with it; `AWS_PROFILE` selects it (default `nixda-operator`).
- It connects to the coordinator as root with `ssh nixda-root` (`NIXDA_COORDINATOR_SSH`): add a `Host nixda-root`
  with `User root` to `~/.ssh/config`, next to `Host nixda`.

The public address changes at each start. Two ways:

- **An overlay network (Nebula, WireGuard, Tailscale):** the coordinator joins your network and has a fixed address
  there. Your SSH config uses this address, and the security group of the coordinator needs no rule for SSH. Use
  `client_cidrs` only for the first deploy (then apply again with `client_cidrs=[]`), and as a fallback.
- **Without an overlay network:** after `up`, `nixda-coordinator status` shows the new address; put it into the
  `HostName` of `nixda` and `nixda-root` (with `HostKeyAlias`, the host key stays known). `client_cidrs` must
  contain your address.

## 9. A cache in the region

A new worker starts with an empty store. The worker substitutes from `cache.nixos.org`, but the coordinator copies
each other input (your sources, your own packages) again to each new worker. With a cache, the coordinator copies
each input one time to an S3 bucket in the region, and the workers substitute it from there.

1. Upload the worker image of this nixda version first (section 4): an older image refuses the boot data with a
   cache, and its workers never become ready.
2. The account must permit S3. An SCP that lists the permitted services needs `s3:*`.
3. Apply the example with `-var cache_bucket=true`. It makes the bucket, a gateway endpoint of S3 for the VPC (no
   cost) and the policies: the coordinator writes, the workers read only through the endpoint, without credentials.
   `tofu output cache` shows the two URLs.
4. Add the cache to `coordinator.nix` and deploy:

```nix
services.nixda.cache = {
  # tofu output cache
  writeUrl = "s3://nixda-nixda-cache-123456789012?region=eu-central-1";
  readUrl = "https://nixda-nixda-cache-123456789012.s3.eu-central-1.amazonaws.com";
  # The public key of the signing key (section 2): nix key convert-secret-to-public < signing.key
  publicKey = "nixda-1:…";
};
```

- The client sees the copy: `nixda: 12 paths of the inputs of … copied to the cache in 40s`. `nixda status` shows
  the phase of each build (`cache`, then `build`); the metrics `nixda_cache_*` count the copies.
- A copy that fails does not stop the build: the coordinator then copies the inputs to the worker as before.
- Cost: about 0.025 USD per GB and month. The bucket deletes each path 30 days after its copy
  (`cache_expiry_days`); a later build copies it again.
- `tofu destroy` deletes the bucket with its content.

## 10. Remove everything

```sh
ssh root@198.51.100.20 systemctl stop nixda        # no new workers
ssh root@198.51.100.20 nixda aws images list       # note the AMIs
cd ~/nixda-aws && tofu destroy -var coordinator_id=nixda -var coordinator_ami=… -var coordinator_ssh_key=… \
  -var 'client_cidrs=[…]'
```

Running workers power off when the daemon stops (the dead-man check), and AWS then terminates them. The launch
templates, the AMIs and their snapshots of the coordinator stay until you delete them (EC2 console, filter by the tag
`nixda:coordinator=nixda`). The snapshots of the AMIs cost a little per month.