# Tutorial: a coordinator at home (hybrid host)

This tutorial makes a NixOS host outside AWS a nixda coordinator, for example a desktop computer or a home server.
The workers still run on EC2, but only when they are needed: the host builds first, and only the builds for which
it has no free slot go to spot instances.

Compared with a coordinator on EC2 ([the AWS tutorial](tutorial-aws.md)):

- No coordinator instance: no cost when nothing builds.
- The host builds first (the pool `local`). nixda counts these builds for all clients together. Builds for other
  systems (binfmt) stay local too.
- AWS credentials come from **IAM Roles Anywhere**: a certificate on the host, no long-lived AWS access key.
- The host has a dynamic public address: nixda keeps the SSH rule of the workers at the current address.

What you need: everything from [the AWS tutorial](tutorial-aws.md#what-you-need), a NixOS host with a flake, and
`openssl`. If your AWS organization restricts services with an SCP, it must allow `rolesanywhere:*`.

## 1. A CA and a certificate

IAM Roles Anywhere trusts the certificates of a CA that you register. A self-made CA is enough and costs nothing.
Keep the CA key offline; only the certificate of the coordinator and its key go to the host.

```sh
openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out ca.key
openssl req -x509 -new -key ca.key -sha256 -days 3650 -subj "/CN=nixda CA" -out ca.crt \
  -addext "basicConstraints=critical,CA:TRUE" -addext "keyUsage=critical,keyCertSign,cRLSign"

openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out coordinator.key
openssl req -new -key coordinator.key -subj "/CN=nixda-home" -out coordinator.csr
openssl x509 -req -in coordinator.csr -CA ca.crt -CAkey ca.key -CAcreateserial -days 365 -sha256 \
  -out coordinator.crt -extfile <(printf 'basicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature\n')
```

The common name `nixda-home` must be `nixda-<coordinator ID>` (or set `roles_anywhere_cn`): the role trusts only
certificates with this name. Renew the certificate before it expires (here: one year).

## 2. The network, the role and the trust anchor

Apply the OpenTofu example without a coordinator instance:

```sh
cp -r examples/aws ~/nixda-aws && cd ~/nixda-aws
tofu init
tofu apply \
  -var coordinator_id=home \
  -var ssh_rule=true \
  -var roles_anywhere_ca="$(cat ca.crt)" \
  -var 'client_cidrs=[]'
```

- Without `coordinator_ami`, the example makes no coordinator instance, and the workers get public addresses
  (`connect = "public"`).
- `ssh_rule=true` allows the coordinator to change one thing: the SSH rule of the worker security group.
- `roles_anywhere_ca` makes a trust anchor and a profile, and lets the role trust your certificate.

The output `nixos_module` has the values for step 4: the subnets, the security group, `sshRule` and the three ARNs
of `rolesAnywhere`.

## 3. The files on the host

The host needs four secret files. Use your secret management (sops-nix, agenix) or copy them by hand; they must not
go into the Nix store.

| File | What | Make it with |
|------|------|--------------|
| `signing.sec` | signs the results | `nix key generate-secret --key-name nixda-home-1` |
| `worker-key` | SSH from the coordinator to the workers | `ssh-keygen -t ed25519 -N "" -f worker-key` |
| `coordinator.crt`, `coordinator.key` | IAM Roles Anywhere | step 1 |

Owner root, mode 0400. The tutorial uses `/var/lib/nixda-secrets/`.

## 4. The coordinator

Add nixda as a flake input of your host configuration (`inputs.nixda.url = "NIXDA"`, with
`inputs.nixda.inputs.nixpkgs.follows = "nixpkgs"`), import `nixda.nixosModules.nixda`, and add a module like
[`examples/home/coordinator.nix`](../examples/home/coordinator.nix):

```nix
# nixda.nix
{
  networking.firewall.allowedTCPPorts = [ 5000 ]; # the binary cache (SSH is open already)

  services.nixda = {
    enable = true;
    coordinatorId = "home";
    signingKeyFile = "/var/lib/nixda-secrets/signing.sec";
    sshKeyFile = "/var/lib/nixda-secrets/worker-key";
    sshPublicKey = "ssh-ed25519 AAAA… nixda-workers"; # the content of worker-key.pub

    # The build slots of the host: the pool local below has the same number. The host also builds everything when
    # nixda stops, and the builds for other systems (binfmt).
    localBuilds.maxJobs = 4;

    providers.aws = {
      region = "eu-central-1";
      subnetIds = [ "subnet-…" "subnet-…" "subnet-…" ];
      securityGroupIds = [ "sg-…" ];
      connect = "public"; # the coordinator is outside the VPC: the workers get public addresses
      sshRule.securityGroupId = "sg-…"; # the SSH rule of the workers follows the address of your home connection
      rolesAnywhere = {
        certificateFile = "/var/lib/nixda-secrets/coordinator.crt";
        privateKeyFile = "/var/lib/nixda-secrets/coordinator.key";
        trustAnchorArn = "arn:aws:rolesanywhere:eu-central-1:…:trust-anchor/…";
        profileArn = "arn:aws:rolesanywhere:eu-central-1:…:profile/…";
        roleArn = "arn:aws:iam::…:role/nixda-home-coordinator";
      };
    };

    pools = [
      {
        # The host builds first. nixda counts its builds for all clients; when its slots are full, the next pool
        # takes the build.
        name = "local";
        provider = "local";
        features = [ "kvm" "nixos-test" "big-parallel" "benchmark" ]; # only the features that the host has
        maxJobs = 4;
      }
      {
        name = "kvm";
        provider = "aws";
        # "cloud" is not a feature of the host: a derivation that requires it always goes to EC2.
        features = [ "kvm" "nixos-test" "big-parallel" "benchmark" "cloud" ];
        instanceTypes = [ "m8i.large" "m8i.xlarge" ];
        imageTag = "worker";
        maxWorkers = 2;
        maxJobs = 2;
        idleTimeout = "10m";
      }
    ];

    limits = {
      maxVcpus = 16;
      maxInstanceHoursPerDay = 10;
    };

    users.alice.sshKeys = [ "ssh-ed25519 AAAA… alice@laptop" ];
  };
}
```

The pools have an order: a build goes to the first pool that takes it and has a free slot. Here the host takes
up to four builds at the same time, from all clients together; the fifth build goes to EC2, and nixda starts a
worker for it. A build that needs a feature that the host does not have (`cloud`, see step 6) always goes to EC2.

nixda cannot count every build on the host. The builds with `preferLocalBuild`, the builds when the nixda daemon
does not run, and the builds of the host itself are extra. `localBuilds.maxJobs` must be at least `maxJobs` of the
pool `local`: it is the limit of each client connection, not of the host.

**A slow host** (for example a small home server) should not build NixOS VM tests itself. Then leave out the pool
`local`, and let EC2 take only the heavy builds with `requireAnyFeature` in the pool `kvm`:

```nix
requireAnyFeature = [ "kvm" "nixos-test" "big-parallel" "cloud" ];
```

A build goes to that pool only if it requires one of these features (NixOS VM tests require `nixos-test`, large
nixpkgs packages require `big-parallel`). Everything else stays on the host (`localBuilds.maxJobs`).

Deploy the host. Then, on the host:

```sh
nixda config check
nixda status
```

## 5. The worker image

Upload the image with the credentials of the daemon. `nixda-aws` is `nixda aws …` with the same Roles Anywhere
setup as the service:

```sh
nix build NIXDA#worker-image-aws
nixda-aws upload-image --label worker "$(readlink -f result)"
nixda-aws images list
```

The upload goes through your home connection: 2.5 GB, about 10 minutes or more.

## 6. Use it

The users connect as described in [Use nixda](using.md). On the host itself, and for its other users, nothing
changes: the Nix daemon asks nixda for each build. `nixda status` shows the builds on the host as leases of the
worker `local`, and the EC2 workers when the host is full.

To send one of your own derivations to EC2, require the feature `cloud`:

```nix
myBigBuild.overrideAttrs (old: {
  requiredSystemFeatures = (old.requiredSystemFeatures or [ ]) ++ [ "cloud" ];
})
```

The feature changes the derivation, so its output path changes too. There is no switch for one command: the Nix
daemon does not tell nixda which client asked for a build.

On the host, `journalctl -u nixda` shows the launches and the SSH rule (`the SSH rule of the workers follows the
public address`). When the nixda daemon does not run, the host builds everything itself; the journal of
`nix-daemon` shows `the builds run on this host`.

## 7. A cache in the region

A coordinator at home copies each input that is not on `cache.nixos.org` through your home connection, and again
for each new worker: a new worker has an empty store. With a cache, the host copies each input one time to an S3
bucket in the region, and the workers substitute it from there. This is the largest gain for a coordinator at home.

Do the steps of section 9 of the [AWS tutorial](tutorial-aws.md): the new worker image first, then `tofu apply` with
`-var cache_bucket=true`, then `services.nixda.cache` in `nixda.nix` with the URLs of `tofu output cache`
(bucket `nixda-home-cache-<account>`). The role of the host (section 2) gets the permission to write to the bucket;
the hook copies with the certificate of IAM Roles Anywhere. Only this copy gets the AWS credentials, not the Nix
daemon of the host: your other S3 caches keep their own credentials.

The first copy of a path still goes through your home connection. The cache helps from the second worker on that
needs the same inputs.

## 8. Remove it

Set `services.nixda.enable = false` and deploy, then `tofu destroy` with the same variables. As in the AWS tutorial,
the AMIs and their snapshots stay until you delete them (tag `nixda:coordinator=home`).
