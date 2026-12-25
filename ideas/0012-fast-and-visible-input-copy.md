# IDEA-0012: Make the copy of the inputs to the workers fast and visible

- Status: Promoted to Phase 2e (changes 1 and 3, plans/13)
- Date: 2026-12-24
- Related ADRs: ADR-0009 (the workers are disposable: a new worker has an empty store)

## Idea

A coordinator outside AWS copies the inputs of each EC2 build through its own connection. It does this for each
input that is not on the substituter of the worker (`cache.nixos.org`). Each new worker starts with an empty store.
Thus the host copies the same inputs again for each worker. Possible changes, from small to large:

1. **Show the copy.** The hook passes the messages of `nix __build-remote` to nix-daemon. The hook can find the
   start of the build on the worker in these messages. Then it tells the daemon. Then `nixda status` shows "copy" or
   "build" for each lease, and a metric gives the time of the copy.
2. **Keep the inputs near the worker.** For example, prefer the worker that already has the inputs of an earlier
   build (the same source). Or keep a worker longer when it has large inputs.
3. **A cache in the region of the workers.** The coordinator copies each input path one time to an S3 bucket in the
   region (a binary cache). The workers substitute from it at the speed of the AWS network. The bucket policy can
   permit the VPC of the workers, so that the workers need no AWS role.
4. **Keep builds with large inputs on the host.** The client marks them with a feature that only the pool `local`
   has. This needs no change in nixda, only a rule for the client.

## Reason

Seen on 2026-12-24 (12 §5): the copy took 10 to 34 minutes for each EC2 build. For two builds with large inputs
(Android) it took about 100 minutes. During the copy the worker costs money and does no work. The client sees only
the start of the remote build and then nothing. Thus the client cannot see why the build is slow.

## Notes

- Question 26 asks the user for the order.
- Change 3 adds an AWS resource (a bucket) and data in it that costs money. It needs the agreement of the user and
  a test on AWS.
- Change 3 does not help for the first copy of a path: the home connection is still the limit. It helps when more
  than one worker needs the same path (here: 4 workers).
- A coordinator in AWS (11) has the same problem for the copy from the client, but not for the copy to the workers.
