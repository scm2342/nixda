# Spike S-5: a spot interruption with AWS FIS

- Date: 2026-12-11
- Account: the member account `nixda`, region `eu-central-1` (Frankfurt)
- Code: `spikes/s5-spot-interruption/` (`run.sh`, `monitor.sh`); `nix/spikes.nix` (`s5-slow`)
- Cost: two FIS experiments (the action takes less than one second each) and five short `m8i.large` spot instances
  (three stopped before FIS because of missing permissions), less than 0.25 USD in total
- Result: **the notice comes about 2 minutes before the stop, as documented.** The metadata service shows the
  rebalance recommendation after 1 s and the interruption notice after 2 s. The stop is a normal shutdown of the OS.
  A Nix client in remote store mode gets an error at once.

## 1. Questions

1. When do the rebalance recommendation and the interruption notice (`spot/instance-action`) appear in the metadata
   service, and how long before the stop?
2. How does the instance stop (a shutdown of the OS, or a hard stop)?
3. What does a Nix client see when the worker of a running build goes away?
4. What does an experiment need (permissions, roles), and what does it cost?

## 2. The method

- One `m8i.large` spot instance (`CreateFleet`, the official NixOS AMI), SSH only from the host of the operator (as
  S-3).
- On the instance: `monitor.sh` (a transient systemd unit) reads `spot/instance-action` and
  `events/recommendations/rebalance` from the metadata service (IMDSv2) each second and logs each change.
- From the host: `nix build --store ssh-ng://root@<ip> --eval-store auto` of a derivation that runs for 15 minutes
  and prints a tick each second (remote store mode, as the clients of nixda use it). Each line gets the local time.
- After 10 ticks: an FIS experiment with the action `aws:ec2:send-spot-instance-interruptions`,
  `durationBeforeInterruption = PT2M` (the minimum), the instance as the target.

## 3. Results

| Time (UTC) | Seconds after the action | Event |
|---|---|---|
| 20:50:33.1 | – | `StartExperiment` |
| 20:50:44.8 | 0 | The FIS action starts (and ends after 0.4 s) |
| 20:50:45.9 | 1.2 | Metadata: `rebalance` `{"noticeTime":"2026-12-11T20:50:45Z"}` |
| 20:50:47.0 | 2.2 | Metadata: `instance-action` `{"action":"terminate","time":"2026-12-11T20:52:45Z"}` |
| 20:52:48.1 | 123.3 | The last tick of the build |
| 20:52:48.3 | 123.5 | Client: `Connection to … closed by remote host.` and `error: Nix daemon disconnected unexpectedly (maybe it crashed?)` |
| 20:52:51.8 | 127 | Instance `shutting-down` (`Client.UserInitiatedShutdown`) |
| 20:53:09.8 | 145 | Instance `terminated` |

The first experiment (20:41) gave the same times: the shutdown came 2 min 4 s after the action, the client saw the
error 0.9 s after the last tick.

- **The notice**: about **118 s** from the notice in the metadata service to the stop (the time in `instance-action`
  is correct to some seconds). With FIS, the rebalance recommendation comes only 1 s before the notice; in a real
  interruption it can come earlier (or not at all).
- **The stop**: a normal shutdown of the OS (systemd stops the units, then power off). The instance is `terminated`
  about 20 s later. Thus, a worker can also react to the shutdown (for example, report its state).
- **The client**: the Nix client in remote store mode gets the error at once (the SSH connection closes with the
  shutdown of `sshd`). Nix does not retry; the build fails for the client.
- **The cost**: FIS bills from the start to the end of the action, rounded to the nearest minute. The action ends
  after the notice (0.4 s), not after the interruption. Thus, one experiment costs 0 to 0.10 USD (not 0.20 to
  0.40 USD as estimated).

## 4. Permissions and roles

An experiment needs (all in the account; the user made the changes):

- The service `fis` in the SCP `nixda-services`; `fis:StartExperiment` in the SCP `nixda-stop` (the budget stop).
- A role for FIS (trust `fis.amazonaws.com` with `aws:SourceAccount`; `ec2:SendSpotInstanceInterruptions` on
  instances with the tag `nixda:coordinator`, `ec2:DescribeInstances`). In the account it has the name
  `nixda-fis-spike-ec2`.
- For the caller: `fis:CreateExperimentTemplate` on the template (with the tag) **and** on the action
  (`arn:aws:fis:<region>:<account>:action/aws:ec2:send-spot-instance-interruptions`, with the account ID);
  `fis:StartExperiment` on the template and the experiment; `iam:PassRole` for the role; and once
  `iam:CreateServiceLinkedRole` for `fis.amazonaws.com` (`AWSServiceRoleForFIS`).

## 5. Consequences

- 03 §4 is confirmed: the worker reads `spot/instance-action` (each 5 s), the coordinator sets the worker to
  `draining` and moves its builds. About 2 minutes are enough for this, but not to finish a long build.
- The client must not see the interruption. In the design of nixda the client is connected to the coordinator (02),
  not to the worker. The coordinator must catch the lost connection to the worker and start the build again on
  another worker (02 §3.2; the VM test `worker-lost` covers this with the provider `static`). The error of this
  spike is what a client sees without nixda.
- Phase 2: an end-to-end test with FIS (a build through nixda, an interruption of its worker, the build succeeds) is
  cheap (0 to 0.10 USD for each experiment). The permissions of this spike are enough.
- Transient units of `systemd-run` on NixOS have a short `PATH` (without `/run/current-system/sw/bin`).
