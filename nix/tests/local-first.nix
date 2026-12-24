# The host builds first (plans/12 §2.2): the pool local (the host, one slot) comes before the static pool. nixda
# counts the builds on the host with local leases; a lease ends when nix-daemon releases the output locks.
{ pkgs, self }:
let
  t = import ./lib.nix { inherit pkgs self; };
in
{
  name = "nixda-local-first";
  nodes = {
    client = t.client;
    coordinator =
      { lib, ... }:
      {
        imports = [
          (t.coordinator {
            workers = [ "worker1" ];
            pool.maxWorkers = 1;
          })
        ];
        services.nixda.localBuilds.maxJobs = 1;
        environment.systemPackages = [ pkgs.jq ];
        services.nixda.pools = lib.mkBefore [
          {
            name = "local";
            provider = "local";
            features = [
              "kvm"
              "nixos-test"
              "big-parallel"
              "benchmark"
            ];
            maxJobs = 1;
          }
        ];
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

    def local_worker():
        ws = [w for w in status()["workers"] if w["pool"] == "local"]
        assert len(ws) == 1, ws
        return ws[0]

    def build(attr, salt):
        return alice(f"nix build {STORE} --no-link --print-out-paths -f /etc/test/drvs.nix {attr} --argstr salt {salt}")

    with subtest("the pool local has one ready worker: the host"):
        w = local_worker()
        assert w["state"] == "ready", w
        assert w["leases"] == [], w

    with subtest("a build goes to the pool local: it runs on the host, with a lease, and gets the signature"):
        client.succeed(build("slow", "l1") + " > /tmp/l1.out 2>&1 &")
        coordinator.wait_until_succeeds(
            "nixda status --json | jq -e '.workers[] | select(.pool == \"local\") | .leases | length == 1'", timeout=60)
        # Longer than the grace time of a local lease (10 s): only the output locks of the build keep the lease.
        coordinator.sleep(15)
        assert len(local_worker()["leases"]) == 1, status()
        client.wait_until_succeeds("grep -q '^/nix/store/' /tmp/l1.out", timeout=120)
        p = client.succeed("grep '^/nix/store/' /tmp/l1.out").strip()
        assert coordinator.succeed(f"cat {p}").strip() == "slow"
        worker1.fail(f"test -e {p}")
        assert "nixda-test-1:" in coordinator.succeed(f"nix path-info --sigs {p}")
        assert [w["pool"] for w in status()["workers"]] == ["local"], status()

    with subtest("the local lease ends after the build"):
        coordinator.wait_until_succeeds(
            "nixda status --json | jq -e '.workers[] | select(.pool == \"local\") | .leases == []'", timeout=30)

    with subtest("the local lease ends also after a failed build"):
        client.fail(build("fail", "l2"))
        coordinator.wait_until_succeeds(
            "nixda status --json | jq -e '.workers[] | select(.pool == \"local\") | .leases == []'", timeout=30)
        assert [w["pool"] for w in status()["workers"]] == ["local"], status()
  
    with subtest("two connections, one local slot: the second build goes to the worker"):
        client.succeed(build("slow", "o1") + " > /tmp/o1.out 2>&1 &")
        client.succeed(build("slow", "o2") + " > /tmp/o2.out 2>&1 &")
        client.wait_until_succeeds("grep -q '^/nix/store/' /tmp/o1.out && grep -q '^/nix/store/' /tmp/o2.out", timeout=180)
        p1 = client.succeed("grep '^/nix/store/' /tmp/o1.out").strip()
        p2 = client.succeed("grep '^/nix/store/' /tmp/o2.out").strip()
        on_worker = [p for p in (p1, p2) if worker1.execute(f"test -e {p}")[0] == 0]
        assert len(on_worker) == 1, (p1, p2, on_worker)
        for p in (p1, p2):
            assert "nixda-test-1:" in coordinator.succeed(f"nix path-info --sigs {p}")
        assert sorted(w["pool"] for w in status()["workers"]) == ["local", "test"], status()
  '';
}
