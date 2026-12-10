# IDEA-0006: The coordinator on Kubernetes

- Status: New
- Date: 2026-12-10
- Related ADRs: ADR-0007 (the coordinator is a nix-daemon with a store), ADR-0009 (no database: the cloud tags are the
  source of truth)

## Idea

Run the coordinator as a pod (a StatefulSet with one replica): `sshd`, `nix-daemon` with the build hook, `harmonia`
and `nixda serve`, with the Nix store on a persistent volume. The cloud credentials come from IRSA or EKS Pod
Identity. A Helm chart or a NixOS-built image delivers it.

## Reason

The user possibly wants to run the coordinator on Kubernetes later (question 4).

## Notes

- `nix-daemon` in a container needs its build users and the store on a volume. It builds nothing locally
  (`max-jobs = 0`), so it needs no sandbox privileges.
- The SSH entry point needs a `LoadBalancer` service. The workers must reach no service of the cluster.
- ADR-0009 makes this easier: the pod keeps no state except the store, which is a cache.
