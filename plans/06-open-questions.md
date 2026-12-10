# 06 – Open questions

Each question has the document with the context and a recommendation. Decided questions are struck through, with
the decision. Do not renumber the questions.

## Phase 0

1. **What does "remote substitutor" mean?** (01 §3) Recommendation: nixda is a remote builder **and** a remote store.
   The results stay on the coordinator, and the users can substitute them (`ssh-ng://` and an HTTP binary cache).
   Alternative: only a remote builder; the results go back to the client and nixda keeps nothing.
2. **What does "static scaling" mean?** (01 G4, G5; 02 §4) Recommendation: start on demand, from 0 up to a fixed
   maximum for each pool, and stop after an idle time. Alternative: a fixed number of workers that runs while the pool
   is on (the operator turns it on and off).
3. **Who are the users?** (01 §4; 02 §7.1) Recommendation: the operator and a team that trusts each other; one shared
   store and shared workers; no accounts and no billing. Alternative: a multi-tenant service with isolation between
   users (needs the own protocol frontend, IDEA-0002, from the start).
4. **Where does the coordinator run?** (02 §2.1; 03 §5) Recommendation: on an EC2 on-demand instance in the region of
   the workers (no transfer cost between coordinator and workers in one zone; low latency). Alternative: on a host of
   the operator outside AWS (transfer cost for each input and output; the workers then need a public SSH port that
   permits only the address of the coordinator).
5. **"m8" means `m8i`?** (03 §1) Only `c8i`, `m8i`, `r8i` have nested virtualization. Recommendation: `m8i` by
   default, with `c8i` and `r8i` as fallback types for spot capacity.
6. **How does the NixOS system come onto a worker?** (04 §2; ADR-0008) Recommendation: a prepared AMI (option A,
   about 1 minute to ready), and nixos-anywhere (option C, some minutes) only for providers without an image upload.
   Alternative: nixos-anywhere for each worker on AWS too.
7. **Fallback to on-demand instances?** (03 §4) When no spot capacity is available for all types and zones.
   Recommendation: an option for each pool, default off (the builds wait).
8. **Priorities** (ADR-0002, proposed): 1. cost safety and the integrity of the results; 2. ease of use; 3. speed
   (start time, throughput); 4. all other properties. Agree?
9. **The dispatch architecture** (02 §1; ADR-0007, proposed): a normal `nix-daemon` on the coordinator, and nixda as
   its build hook. Recommendation: yes for Phases 1 and 2; the own protocol frontend only if spike S-4 shows that
   it is necessary, or for multi-tenancy. Alternative: the own frontend (the server side of the Nix protocol in Go)
   from the start.
10. **The AWS account for the spikes** (05 Phase 0 step c): which account and region, and which budget may the spikes
    use? The spikes S-1, S-2, S-3 and S-5 need some instance hours of `m8i` (an action of the user: credentials in the
    devshell, for example through `AWS_PROFILE`).
