# IDEA-0013: A coordinator in AWS that starts on demand and stops when idle

- Status: Promoted to Phase 2e (plans/13)
- Date: 2026-12-25
- Related ADRs: None

## Idea

The coordinator is a fixed EC2 instance (11). It does not run when nobody builds. Each client host can start it, and
the coordinator stops itself. No host at home is special.

1. **Start on the first connection.** The client uses the builder `ssh-ng://nixda@…` as before. An ssh
   `ProxyCommand` on the client starts the instance when it does not run. Then the command waits for sshd and
   connects stdin and stdout to it. Example: `ProxyCommand nixda-coordinator proxy %h %p`. The command
   `nixda-coordinator up` (11 §2.2) does most of this work already.
2. **Stop when idle.** The coordinator stops its instance when it had no lease, no worker and no SSH session for a
   time (default: 30 minutes). This is the same rule as the dead-man check of the workers (ADR-0009), for the
   coordinator.
3. **One coordinator for each group.** AWS is the only source of the state. `StartInstances` on a running instance
   does nothing. Thus many clients can start the coordinator at the same time, and only one coordinator runs. A
   consensus protocol between the clients (for example Raft) is not necessary. If a later version creates a new
   instance each time, an S3 object with a conditional write (`If-None-Match`) is the lock.
4. **An S3 binary cache in the region.** The coordinator copies the results (and the inputs) to an S3 bucket in
   the region of the workers. The clients substitute the results from the bucket, not from the coordinator. The
   workers substitute the inputs from the bucket (IDEA-0012, change 3).

## Reason

Seen on 2026-12-24 (12 §5): a coordinator at home copies the inputs again for each new worker, through the
connection of the home. The copy took 10 to 100 minutes for each EC2 build. With this idea:

- Each input goes through the connection of the client one time. Then it stays in AWS: on the disk of the
  coordinator and in the bucket.
- The copy from the coordinator to a worker uses the AWS network.
- No host must run all the time for nixda. A stopped instance costs only its disk (about 2 to 4 USD for each month
  for 30 to 50 GB).

## Notes

- **The first build after an idle time waits** about 30 to 50 seconds for the start of the coordinator.
- **The substituter.** A client that has the coordinator in `substituters` tries to connect for each `nix` command.
  When the coordinator does not run, this connection is slow, or it starts the coordinator with no reason. Thus the
  clients must substitute from the S3 bucket, not from the coordinator.
- **Credentials of the client.** The `ProxyCommand` runs in nix-daemon, as root, with no user. It needs AWS
  credentials that operate without a login: `ec2:StartInstances` for the one instance and `ec2:DescribeInstances`.
  Question 28.
- **Local first (12) stops.** The coordinator in AWS cannot use the CPUs of a host at home. Question 27.
- **The address.** The public address changes at each start. The command finds it with `DescribeInstances`, or the
  client uses the Nebula address (11 §2.6). An Elastic IP is not necessary.
- **Order.** The bucket (change 4) also helps the coordinator at home (IDEA-0012, change 3). Thus it can come first.
  Question 26.
- The bucket and the instance cost money. Each step on AWS needs the agreement of the user.
