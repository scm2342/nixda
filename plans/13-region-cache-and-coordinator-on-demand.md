# 13 – Phase 2e: a cache in the region, and a coordinator in AWS that starts on demand

A coordinator outside AWS copies the inputs of each EC2 build through the connection of its home. It copies them
again for each new worker, because a new worker has an empty store (ADR-0009). On 2026-12-24 the copy took 10 to
100 minutes for each build (12 §5). The user decided questions 26 to 28 (06):

- Question 26: an S3 binary cache in the region of the workers comes first (IDEA-0012 change 3).
- Question 27: a client builds locally only with its own `max-jobs`. nixda builds the rest on EC2.
- Question 28: a client starts the coordinator with IAM Roles Anywhere, one certificate for each host (as 10).

The phase has two parts. Part 1 (the cache) helps the coordinator outside AWS (10, 12) and the EC2 coordinator
(11). Part 2 (IDEA-0013) moves the coordinator to AWS, and the clients start it. This document gives the design of
part 1. Part 2 is an outline (§3): its design follows after part 1.

## 1. Steps

| Step | Content | Test |
|------|---------|------|
| a | The OpenTofu example: the bucket, the gateway endpoint of S3, the bucket policy (§2.1) | the check `aws-example` (`tofu test`) |
| b | The worker: the substituters and keys from the boot data (§2.2) | unit tests and a VM test |
| c | The coordinator: the copy of the inputs and the results to the cache (§2.3) | unit tests and the VM test `cache` (§2.5) |
| d | `nixda status` and the metrics of the copy (§2.4, IDEA-0012 change 1) | unit tests and the VM test `cache` |
| e | The documents: `docs/tutorial-aws.md`, `docs/tutorial-home.md` | the checks `tutorial-aws`, `tutorial-home` |
| f | The user: `tofu apply`, the upload of the worker image, the deploy, a run of the magrathea checks, a comparison with 12 §5 | on AWS (only with the agreement of the user) |

Status 2026-12-26: step a done. The test runs `cache` and `no-cache` of the OpenTofu example pass. The SCP
`nixda-services` of the account of the user permits no S3 actions: the user adds `s3:*` before `tofu apply`.

## 2. Part 1: the cache in the region (technical defaults, decided by the agent, 2026-12-25)

### 2.1 The bucket

- One S3 bucket in the region of the workers. The OpenTofu example makes it when `cache_bucket = true`.
- The bucket blocks all public access. It uses the encryption SSE-S3.
- A lifecycle rule deletes each object after 30 days (variable `cache_expiry_days`). A later copy puts a deleted
  path into the bucket again.
- A gateway endpoint of S3 in the VPC of the workers, on the route table of the subnet. A gateway endpoint costs
  nothing, and the traffic between the workers and the bucket costs nothing.
- The bucket policy permits `s3:GetObject` for requests through this endpoint (`aws:SourceVpce`). Thus the workers
  read the bucket with no AWS role and no credentials.
- The policy of the coordinator permits `s3:PutObject`, `s3:GetObject` and `s3:ListBucket` on the bucket.
- The outputs `cache_write_url` (`s3://<bucket>?region=<region>`) and `cache_read_url`
  (`https://<bucket>.s3.<region>.amazonaws.com`).
- Cost: about 0.025 USD for each GB and month in `eu-central-1`. Requests cost nearly nothing.

### 2.2 The worker

- The boot data gets two optional fields: `substituters` and `trustedPublicKeys`. The coordinator sends them only
  with a cache. Thus the format stays at version 1.
- A worker image older than the fields refuses boot data with them (unknown fields are an error). Thus the operator
  uploads the new worker image first, and then sets the cache.
- `nixda worker boot` writes the fields to `/run/nixda-worker/nix.conf` as `extra-substituters` and
  `extra-trusted-public-keys`. This file has `max-jobs` and `cores` already, and the `nix.conf` of the worker
  includes it. `nixda worker boot` runs before nix-daemon. Thus nix-daemon needs no restart.
- Each value must be one word (an HTTP URL, or `<name>:<key>`): the boot data goes into `nix.conf`.
- The worker reads the cache with `cache_read_url`, as a normal HTTP binary cache. It does not need the S3 support
  of Nix.
- `cache.nixos.org` stays the first substituter.
- The worker image must be built and uploaded again.

### 2.3 The coordinator

- A new option of the module: `services.nixda.cache` with `writeUrl` and `readUrl`. Without it, nixda operates as
  today.
- The coordinator gives `readUrl` and its public signing key to each new worker in the boot data.
- `builders-use-substitutes = true` is already set (`nix/module.nix`). Thus a worker substitutes each input that it
  can find in its substituters, before build-remote copies the rest.
- After an accept and before build-remote, the hook copies the closure of the inputs to the cache:
  1. It finds the closure of the inputs of the derivation.
  2. It does not keep the paths that `cache.nixos.org` has.
  3. It copies the rest to `writeUrl` with `nix copy`, signed with the key of the coordinator.
  4. `nix copy` does not copy the paths that the cache has already.
- After a successful build, the hook copies the outputs to the cache. Then a later build on another worker can
  substitute them.
- A failed copy to the cache does not stop the build. The hook writes a log line. Then build-remote copies the
  inputs as today.
- The hook runs as root in nix-daemon. On an EC2 coordinator it uses the instance profile. Outside AWS it uses the
  AWS configuration of IAM Roles Anywhere (10 §2.2): the module gives it to nix-daemon too.
- The daemon keeps a set of the paths that are in the cache (memory only). The hook asks the daemon, so that it
  does not ask S3 again for each build.

### 2.4 The view of the copy

- The hook tells the daemon the phases of a lease: `push` (the copy to the cache), `copy` (build-remote copies the
  rest), `build`.
- `nixda status` shows the phase of each lease.
- New metrics: `nixda_cache_push_seconds`, `nixda_cache_push_bytes_total`, `nixda_cache_push_failures_total`.

### 2.5 The VM test `cache`

- The coordinator VM copies to a directory (`file://`). An HTTP server on the coordinator VM gives this directory
  to the workers as the read URL. Thus the test needs no S3.
- Two workers, one build on each, with the same large input that is not on a substituter.
- Expected: the first build copies the input to the cache. The second worker substitutes the input from the cache.
  The coordinator copies 0 bytes of it to the second worker.

### 2.6 Rejected alternatives

- **The worker copies its inputs to the bucket.** A worker has no signing key. Each build with a fixed output has
  network access on the worker. Thus a worker that can write to the bucket is a risk.
- **The S3 store of Nix on the worker.** It needs AWS credentials on the worker. The HTTP read through the gateway
  endpoint needs none.

## 3. Part 2: the coordinator in AWS that starts on demand (outline, IDEA-0013)

- The coordinator is the fixed instance of 11. Its disk keeps the store between the runs.
- `nixda-coordinator proxy %h %p` is the `ProxyCommand` of the clients. It starts the instance when it does not run,
  waits for sshd, and connects stdin and stdout to it.
- The coordinator stops itself after 30 minutes with no lease, no worker and no SSH session of a client. The
  instance stops on a power-off of the system. Thus it needs no AWS permission for the stop.
- Each client host gets a certificate of IAM Roles Anywhere (question 28). Its role can start and find the
  coordinator instance, and read the bucket.
- The clients substitute the results from the bucket with the S3 store of Nix (`s3://…?profile=…`), not from the
  coordinator.
- A client does not build first for nixda (question 27). The pool `local` (12) stays in nixda for a coordinator at
  home.

## 4. Risks

- The copy of the inputs to the cache takes the same time as the copy to the first worker. The cache helps from the
  second worker of the same inputs on.
- The query of `cache.nixos.org` for a large closure takes time. The set of known paths in the daemon (§2.3) makes
  it short for each later build.
- A path that the coordinator copies from a client must have a valid signature for the worker. The coordinator
  signs each path that it copies to the cache.
