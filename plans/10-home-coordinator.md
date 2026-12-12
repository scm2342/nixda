# 10 – Phase 2b: a coordinator outside AWS (box1)

The coordinator on EC2 (09) stays the main path. This plan adds a second path: the coordinator runs on a NixOS host
of the operator outside AWS, for example the home server box1 (configuration in `~/nixos`). The workers stay
on EC2. Questions 18 to 21 (06) are decided.

## 1. Steps

| Step | Content | Test |
|------|---------|------|
| a | The hybrid host: `requireAnyFeature` of a pool, `services.nixda.localBuilds`, a quiet decline (§2.1) | unit tests; the VM test `hybrid` |
| b | The SSH rule of the worker security group follows the public address of the coordinator (§2.3) | unit tests with the fake EC2 API |
| c | IAM Roles Anywhere: the module option, the OpenTofu example, the policy (§2.2) | the checks `module-aws`, `aws-example` |
| d | The documents: a tutorial for a coordinator at home; the README (§2.5) | the check of the tutorial |
| e | The configuration of box1 in `~/nixos` (§2.4) | the evaluation in `~/nixos`, offline |
| f | The first build through box1 (level C) | on AWS, with the agreement of the user |

The user does these actions: the change of the SCP `nixda-services`, the CA, `tofu apply`, the push of nixda to
git.example.org, the lock of the input in `~/nixos`, the deploy of box1.

Status: step a done (2026-12-12): `requireAnyFeature`, `localBuilds.maxJobs`, the VM test `hybrid`.
Step b done (2026-12-12): `providers.aws.sshRule`, the variable `ssh_rule` of the OpenTofu example, a test of the
example with a mock of the AWS provider (`tofu test` in the check `aws-example`).
Step c done (2026-12-12): `providers.aws.rolesAnywhere`, the wrapper `nixda-aws`, the variables `roles_anywhere_ca`
and `roles_anywhere_cn` of the OpenTofu example, the VM test `roles-anywhere` (a fake `aws_signing_helper`).
Step d done (2026-12-12): `docs/tutorial-home.md`, `examples/home/coordinator.nix`, the check `tutorial-home`.
Step e prepared (2026-12-12), not committed in `~/nixos`: the input `nixda`, `hosts/box1/nixda.nix` (sops
secrets, values TODO from the output of OpenTofu). box1 evaluates offline with the local nixda
(`--override-input`); the package builds with nixpkgs 26.11. The first evaluation found a fault of the module
(`max-jobs` of the base module of the user; fixed). The user removed this change (2026-12-12): Phase 2c (11) is
first. A copy is in `examples/home/coordinator.nix` (without the values of the user). Steps e and f wait.

## 2. Technical defaults (decided by the agent, 2026-12-12)

### 2.1 The hybrid host (question 18)

- A pool gets the option `requireAnyFeature` (a list; default empty). When the list is not empty, the pool takes a
  build only if the build requires one or more features of the list. The old rule stays: the pool must have all
  the features of the build.
- Example: `requireAnyFeature = [ "kvm" "nixos-test" "big-parallel" "cloud" ]`. A NixOS VM test and a large package
  of nixpkgs (`big-parallel`) go to EC2. A small build stays on the host.
- `cloud` is a new feature of the operator. The module adds the features of all pools to `system-features` of the
  host. A derivation with `requiredSystemFeatures = [ "cloud" ]` goes to EC2.
- `services.nixda.localBuilds.maxJobs` (default 0, or `auto`) sets `max-jobs` of the host, with a higher priority than a
  plain definition of the host (`mkOverride 90`): many base configurations set `max-jobs = "auto"`. With 0, the
  coordinator builds nothing itself (the behavior of 08). With more than 0, the Nix daemon builds a declined build on
  the host. Thus, aarch64 builds (binfmt) and small builds stay on the host.
- The hook writes the reason of a decline as an error only when `localBuilds.maxJobs` is 0. Else, the hook writes
  it at the level "talkative": a local build is normal, not a fault.
- When the nixda daemon does not run, a hybrid host builds all builds itself (the hook declines). The message goes
  to the journal of `nix-daemon`, not to the client. With `localBuilds.maxJobs = 0`, the builds wait (08 §3).
- A client cannot select EC2 for one command: the Nix daemon does not give the identity of the client to the hook.
  The client must change the derivation (a new feature), and thus its output path.

### 2.2 IAM Roles Anywhere (question 19)

- The operator makes a CA (a key and a self-signed certificate, `openssl`), and a certificate for the coordinator.
  The CA key stays offline. The certificate and its key go to the host (sops in `~/nixos`).
- The OpenTofu example gets the variable `roles_anywhere_ca` (the CA certificate, PEM). With the variable, it makes
  a trust anchor, a profile and a trust policy of the coordinator role for `rolesanywhere.amazonaws.com`. The trust
  policy requires the trust anchor (`aws:SourceArn`) and the common name of the certificate
  (`aws:PrincipalTag/x509Subject/CN`, default `nixda-<coordinator ID>`).
- `services.nixda.providers.aws.rolesAnywhere` (certificate file, key file, ARNs of the trust anchor, the profile
  and the role) makes an AWS config file with `credential_process` (`aws_signing_helper`, nixpkgs). The daemon gets
  the certificate and the key as systemd credentials. The session duration is 1 hour; the SDK renews it. The SDK
  runs `credential_process` with `sh -c`: the variables `NIXDA_RA_CERT` and `NIXDA_RA_KEY` give the paths.
- A wrapper `nixda-aws` runs `nixda aws …` with the same AWS config (for `upload-image`). It does not use
  `/root/.aws/credentials`: on the hosts of the user, that file has the B2 key of the binary cache.
- The user adds `rolesanywhere:*` to the SCP `nixda-services`. The SCP against IAM users stays.

### 2.3 The SSH rule of the worker security group (question 20)

- `services.nixda.providers.aws.sshRule.securityGroupId` (optional): before a launch, nixda gets its public IPv4
  address (`https://checkip.amazonaws.com`, at most one time in 5 minutes). If the security group has no rule for
  port 22 from this address, nixda adds it (description `nixda <coordinator ID>`) and removes the old rules with
  this description.
- The policy of the coordinator allows `ec2:AuthorizeSecurityGroupIngress` and `ec2:RevokeSecurityGroupIngress`
  only on this security group. The OpenTofu example adds this statement with the variable `ssh_rule`; the template
  of the policy stays the same for all coordinators. `ec2:DescribeSecurityGroupRules` is in the statement `Read`.
- A failure of this step is a failure of the launch (back-off, the reason in `nixda status`).

### 2.4 The flake input (question 21)

- The user pushes nixda to a private repository on git.example.org. `~/nixos` gets the input
  `git+ssh://gitea@git.example.org/scm/nixda.git` with `follows` for nixpkgs, flake-parts and devshell.
- Correction: the deploy of box1 evaluates on the machine of the user (lollypops `local-evaluation`), not on
  the host. The input from gitea stays the decision: it is the same for all hosts.
- The agent prepares the change of `~/nixos` (box1), offline. The lock needs the network and the confirmation
  of the user (the rules of `~/nixos`).
- The coordinator ID is `box`. It needs its own upload of the worker image (the tag `nixda:coordinator`).

### 2.5 Relation to the binary cache of the user

- The hosts of the user sign each new path with `cache.example.org-1` and upload it to B2 (post-build-hook). The hook
  also runs for the builds that nixda sends to EC2. Thus, the results of nixda go to B2 and to all hosts of the user.
- nixda also signs with its own key. The HTTP cache of nixda (harmonia) is not necessary on box1
  (`binaryCache.enable = false`).

## 3. Risks

- The upload of the worker image from home: 2.5 GB, about 10 minutes (S-2).
- box1 is slow (Pentium J4205): the Nix daemon of the host copies the inputs and outputs of each EC2 build.
- The home connection: each EC2 build copies its inputs from box1 or from the substituters of the worker.
