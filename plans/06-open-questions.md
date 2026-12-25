# 06 – Open questions

Each question has the document with the context and a recommendation. Decided questions are struck through, with
the decision. Do not renumber the questions.

## Phase 0

1. ~~**What does "remote substitutor" mean?** (01 §3) Recommendation: nixda is a remote builder **and** a remote store.
   The results stay on the coordinator, and the users can substitute them (`ssh-ng://` and an HTTP binary cache).
   Alternative: only a remote builder; the results go back to the client and nixda keeps nothing.~~
   Decided 2026-12-10: a remote builder and a remote store; the users substitute the results (01 G3).
2. ~~**What does "static scaling" mean?** (01 G4, G5; 02 §4) Recommendation: start on demand, from 0 up to a fixed
   maximum for each pool, and stop after an idle time. Alternative: a fixed number of workers that runs while the pool
   is on (the operator turns it on and off).~~
   Decided 2026-12-10: on demand from 0 up to a fixed maximum for each pool, stop after the idle time (01 G4, G5).
3. ~~**Who are the users?** (01 §4; 02 §7.1) Recommendation: the operator and a team that trusts each other; one shared
   store and shared workers; no accounts and no billing. Alternative: a multi-tenant service with isolation between
   users (needs the own protocol frontend, IDEA-0002, from the start).~~
   Decided 2026-12-10: a team that trusts each other; one shared store (02 §7.1). Multi-tenancy stays IDEA-0002.
4. ~~**Where does the coordinator run?** (02 §2.1; 03 §5) Recommendation: on an EC2 on-demand instance in the region of
   the workers (no transfer cost between coordinator and workers in one zone; low latency). Alternative: on a host of
   the operator outside AWS (transfer cost for each input and output; the workers then need a public SSH port that
   permits only the address of the coordinator).~~
   Decided 2026-12-10: an EC2 on-demand instance in the region of the workers. Later possibly on Kubernetes (IDEA-0006).
5. ~~**"m8" means `m8i`?** (03 §1) Only `c8i`, `m8i`, `r8i` have nested virtualization. Recommendation: `m8i` by
   default, with `c8i` and `r8i` as fallback types for spot capacity.~~
   Decided by the agent 2026-12-10 (small default): `m8i`, with `c8i` and `r8i` as fallback types (ADR-0006).
6. ~~**How does the NixOS system come onto a worker?** (04 §2; ADR-0008) Recommendation: a prepared AMI (option A, about
   1 minute to ready), and nixos-anywhere (option C, some minutes) only for providers without an image upload.
   Alternative: nixos-anywhere for each worker on AWS too.~~
   Decided 2026-12-10: the prepared AMI (option A); nixos-anywhere for other providers (ADR-0008 accepted).
7. ~~**Fallback to on-demand instances?** (03 §4) When no spot capacity is available for all types and zones.
   Recommendation: an option for each pool, default off (the builds wait).~~
   Decided by the agent 2026-12-10 (small default): an option `fallbackOnDemand` for each pool, default off (03 §4).
8. ~~**Priorities** (ADR-0002, proposed): 1. cost safety and the integrity of the results; 2. ease of use; 3. speed
   (start time, throughput); 4. all other properties. Agree?~~
   Decided 2026-12-10: agreed (ADR-0002 accepted).
9. ~~**The dispatch architecture** (02 §1; ADR-0007, proposed): a normal `nix-daemon` on the coordinator, and nixda as
   its build hook. Recommendation: yes for Phases 1 and 2; the own protocol frontend only if spike S-4 shows that it is
   necessary, or for multi-tenancy. Alternative: the own frontend (the server side of the Nix protocol in Go) from the
   start.~~
   Decided 2026-12-10: `nix-daemon` with nixda as the build hook (ADR-0007 accepted). Spike S-4 checks the open points.
10. ~~**The AWS account for the spikes** (05 Phase 0 step c): which account and region, and which budget may the spikes
    use? The spikes S-1, S-2, S-3 and S-5 need some instance hours of `m8i` (an action of the user: credentials in the
    devshell, for example through `AWS_PROFILE`).~~
   Decided 2026-12-10: later. Spike S-4 (no AWS) runs first; the AWS spikes wait for a new decision of the user.

## Phase 1

11. ~~**Inputs that a client built itself, in the remote builder mode** (02 §3.3; spike S-4). The coordinator refuses an
    input without a trusted signature. Recommendation: by default, nixda trusts only `cache.nixos.org` and its own key;
    users who need their own inputs use the remote store mode (then everything builds in nixda). As an option for each
    user, default off: the operator adds the public key of the user to the trusted keys of the coordinator. Risk of the
    option: this user can add any content to the shared store (ADR-0002: integrity), so only for a trusted user.~~
    Decided 2026-12-10: strict by default; a trusted signing key for each user only as an option of the operator,
    default off (02 §3.3).

## Phase 2

12. ~~**Where does the coordinator run for the development and the level C tests?** (09 §3; 02 §2, question 4) The
    production setup is an EC2 on-demand instance in the region of the workers. Recommendation: during the
    development, the coordinator runs on the host of the operator (`nixda serve` in a local NixOS VM or in the
    devshell), and the workers in AWS. The security group permits SSH only from the public address of this host
    (as in the spikes S-3 and S-5). The exit test runs one time with the production setup (an EC2 coordinator from
    the OpenTofu example). Alternative: always an EC2 coordinator (more realistic, but each test needs a deployment
    and costs some cents more).~~
    Decided 2026-12-11: the coordinator runs on the host of the operator during the development; the exit test
    runs one time with an EC2 coordinator from the OpenTofu example (09 §3).
13. ~~**Which AWS permissions do the agent and the level C tests use?** (09 §2.6; 03 §6) Recommendation: a new
    permission set `NixdaCoordinator` with exactly the IAM policy of the coordinator
    (`examples/aws/coordinator-policy.json`), plus the read permissions of the agent. Thus, the tests check the real
    policy. The user makes it in Identity Center (an action of the user). Alternative: extend `NixdaSpikes` (less
    work, but the tests do not check the policy of the coordinator).~~
    Decided 2026-12-11: a new permission set `NixdaCoordinator` with the policy of the coordinator plus read
    permissions (an action of the user; 09 §2.6).
14. ~~**How does `CreateFleet` select the instance type?** (09 §2.1; 03 §4) 03 §4 says: the types of the pool in their
    order. Recommendation: `price-capacity-optimized` over all types of the pool (the cheapest type with good
    capacity; fewer interruptions). The order of the list then has no effect. Alternative:
    `capacity-optimized-prioritized` (the order of the list is a priority, as in 03 §4).~~
    Decided 2026-12-11: `price-capacity-optimized` over all types of the pool; the order of the list has no effect
    (03 §4, 09 §2.1).
15. ~~**Which budget may the level C tests of Phase 2 use?** (09 §3; 07 level C) Recommendation: 10 USD in total for
    Phase 2. Each run reports its cost; the agent asks before a run that costs more than 1 USD. Alternative: the
    agent asks before each run (as in Phase 0).~~
    Decided 2026-12-11: 10 USD in total for the level C tests of Phase 2; each run reports its cost; the agent asks
    before a run that costs more than 1 USD (09 §3).
16. ~~**Which network do the level C tests of the development use?** (09 §3, §2.7; 03 §5) Recommendation: the
    default VPC of the account (a public subnet in each zone, as in the spikes S-1 to S-5) and one security group
    for each test run (SSH only from the public address of the host of the operator); the test script makes it with
    the profile `nixda` and deletes it at the end. Thus, no new permissions for VPCs. The OpenTofu example then runs
    only for the exit test. Alternative: the network of the OpenTofu example from the start (closer to production,
    but someone must apply it first, with permissions for VPCs and IAM).~~
    Decided 2026-12-11: the default VPC and one security group for each run (made and deleted by the test script
    with the profile `nixda`); the OpenTofu example only for the exit test (09 §3).
17. ~~**Who applies the OpenTofu example for the exit test with an EC2 coordinator?** (09 §3, §2.7; question 12) It
    makes a VPC, security groups, an IAM role and an instance profile. Recommendation: the user, with an
    administrator role of the account `nixda` (`tofu apply`; the agent prepares the variables and the command, and
    `tofu destroy` after the test). An IAM role for the agent that can make IAM roles is a path to more permissions
    (ADR-0002). Alternative: extend the permission set of the agent with VPC and IAM permissions.~~
    Decided 2026-12-11: the user applies and destroys it with an administrator role; the agent prepares the
    variables and the commands (09 §3).

## Phase 2b (a coordinator at home, 10)

18. ~~**How does nixda run on a host that also builds for itself?** (10 §2.1; ADR-0007) The module sets `max-jobs = 0`
    and sends each build to nixda. On box1, this stops the local builds (also the aarch64 builds of a laptop).
    Recommendation: a hybrid host.~~
    Decided 2026-12-12: a hybrid host. The filter is configurable: a pool takes only the builds that require one of
    its features (`requireAnyFeature`). The operator can add new features (for example `cloud`). A client selects
    EC2 for one derivation with `requiredSystemFeatures`; there is no selection for each command, because the hook
    does not know the client (10 §2.1).
19. ~~**Which AWS credentials does a coordinator outside AWS use?** (10 §2.2; 09 §2.6) The SCP `nixda-guardrails`
    refuses IAM users and access keys; the SCP `nixda-services` refuses IAM Roles Anywhere. Recommendation: IAM
    Roles Anywhere.~~
    Decided 2026-12-12: IAM Roles Anywhere with a CA of the operator. The user adds `rolesanywhere:*` to the SCP
    `nixda-services` (10 §2.2).
20. ~~**How do the workers accept SSH from a coordinator with a dynamic public address?** (10 §2.3; 03 §5)
    Recommendation: nixda updates the SSH rule of the worker security group.~~
    Decided 2026-12-12: nixda updates the rule before each launch (10 §2.3).
21. ~~**Where does the NixOS configuration of the user get the nixda flake?** (10 §2.4) The deploy evaluates on the
    host. Recommendation: a private repository on git.example.org.~~
    Decided 2026-12-12: git.example.org; the user pushes (10 §2.4).

## Phase 2c (a small EC2 coordinator, 11)

22. ~~**Which AWS role starts and stops the coordinator?** (11 §2.3) Recommendation: a new permission set
    `NixdaOperator` with only these permissions.~~
    Decided 2026-12-12: the permission set `NixdaOperator` (the output `operator_policy` of the OpenTofu example),
    profile `nixda-operator` (11 §2.3).
23. ~~**How does the coordinator accept SSH from a client with a dynamic address?** (11 §2.2; question 20)
    Recommendation: `nixda-coordinator up` sets the SSH rule of the coordinator security group.~~
    Decided 2026-12-12: the coordinator joins the Nebula network of the user (magrathea) with the address
    `10.20.0.251`; the policy allows SSH from the groups `home` and `work`; no incoming rule in the security group
    (11 §2.6).
24. ~~**Where is the NixOS configuration of the small coordinator?** (11 §1 step e) Recommendation: a small flake
    next to the OpenTofu state.~~
    Decided 2026-12-12: a small flake next to the OpenTofu state, with the keys as files on the instance (11 §1).

## Phase 2d (a hybrid host that builds first, 12)

25. ~~**Which builds does a fast hybrid host send to EC2?** (12 §2.1; question 18) The filter of question 18 sends
    each build with a feature of `requireAnyFeature` to EC2, also when the host has no load. Recommendation: the
    host builds first; EC2 takes the builds for which the host has no free slot.~~
    Decided 2026-12-20: local first, with an overflow to EC2. The host is a worker of its own pool, and nixda counts
    its builds (12 §2); a rule with `amWilling` of the hook protocol is not sufficient (12 §1).

26. **What does nixda do first about the slow copy of the inputs to EC2 workers?** (12 §5; IDEA-0012) A coordinator
    outside AWS copies each input that is not on `cache.nixos.org` through its own connection. It copies the inputs
    again for each new worker. Options:
    1. Show the copy in `nixda status`, and a metric.
    2. Prefer the worker that already has the inputs.
    3. A binary cache in an S3 bucket in the region of the workers (an AWS resource that costs money).
    4. A rule for the client: builds with large inputs get a feature that only the pool `local` has.

    Recommendation (changed 2026-12-25, IDEA-0013): option 3 first. It is also the first step to a coordinator in
    AWS that starts on demand (IDEA-0013). Option 1 next, to measure the copy. Option 4 at once for the Android
    builds of Magrathea.

## IDEA-0013 (a coordinator in AWS that starts on demand)

27. **Does a host at home still build first when the coordinator is in AWS?** (IDEA-0013; 12) The coordinator in
    AWS cannot use the CPUs of a host at home. Options:
    1. No. Each client builds locally only with its own `max-jobs`. nixda builds the rest on EC2.
    2. The client also lists the host at home as a normal remote builder of Nix (no nixda).
    3. The host at home keeps its own coordinator for its own builds (12), and it uses the coordinator in AWS for
       the overflow.

    Recommendation: option 1. It is the simplest. The scheduler of Nix for more than one builder is weak, and
    option 3 keeps a special host.

28. **Which AWS credentials does a client use to start the coordinator?** (IDEA-0013) The `ProxyCommand` runs in
    nix-daemon as root, with no login of a user. Options:
    1. IAM Roles Anywhere with one certificate for each client host (as 10), with a role that can only start and
       find the one instance.
    2. A small HTTPS endpoint (for example an AWS Lambda function URL) that starts the instance. The client needs
       only a token.
    3. The profile `nixda-operator` of the user (Identity Center). The login expires, and nix-daemon cannot do the
       login.

    Recommendation: option 1. It operates already on the home coordinator (10), and it needs no new AWS service.
