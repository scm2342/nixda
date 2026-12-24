# The hybrid host (plans/10 §2.1): the coordinator builds for itself (localBuilds.maxJobs), and only the builds with a
# feature of requireAnyFeature go to a worker. When the nixda daemon does not run, the host builds everything.
{ pkgs, self }:
let
  t = import ./lib.nix { inherit pkgs self; };
in
{
  name = "nixda-hybrid";
  nodes = {
    client = t.client;
    coordinator = {
      imports = [
        (t.coordinator {
          workers = [ "worker1" ];
          pool.maxWorkers = 1;
          pool.requireAnyFeature = [ "kvm" ];
        })
      ];
      services.nixda.localBuilds.maxJobs = 1;
    };
    worker1 = t.worker "worker1";
  };
  testScript = ''
    start_all()
    coordinator.wait_for_unit("nixda.service")
    # The client connects with ssh-ng: sshd can start after nixda.
    coordinator.wait_for_open_port(22)
    worker1.wait_for_unit("sshd.service")
    client.wait_for_unit("multi-user.target")
    ${t.setupClient}

    with subtest("a build without a feature of requireAnyFeature stays on the host"):
        out = client.succeed(alice(f"nix build {STORE} --no-link --print-out-paths -f /etc/test/drvs.nix a --argstr salt h1 2>&1"))
        print(out)
        p = out.strip().splitlines()[-1]
        assert coordinator.succeed(f"cat {p}").strip() == "hello"
        assert "nixda:" not in out, "a local build shows no message of nixda at the default verbosity"
        assert status()["workers"] == [], status()
        worker1.fail(f"test -e {p}")

    with subtest("a build with the feature kvm goes to the worker"):
        out = client.succeed(alice(f"nix build {STORE} --no-link --print-out-paths -f /etc/test/drvs.nix kvm --argstr salt h1 2>&1"))
        p = out.strip().splitlines()[-1]
        worker1.succeed(f"test -e {p}")
        assert "nixda-test-1:" in coordinator.succeed(f"nix path-info --sigs {p}")
        s = status()
        assert len(s["workers"]) == 1, s

    with subtest("without the nixda daemon, the host builds also the kvm builds"):
        coordinator.succeed("systemctl stop nixda.service")
        out = client.succeed(alice(f"nix build {STORE} --no-link --print-out-paths -f /etc/test/drvs.nix kvm --argstr salt h2 2>&1"))
        print(out)
        p = out.strip().splitlines()[-1]
        # The message is for the operator (the journal of nix-daemon), not for the client.
        coordinator.succeed("journalctl -u nix-daemon | grep -q 'the builds run on this host'")
        worker1.fail(f"test -e {p}")
        coordinator.succeed(f"test -e {p}")
  '';
}
