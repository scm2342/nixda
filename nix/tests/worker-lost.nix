# A worker stops during a build (plans/07 level B, goal G9): the build moves to the other worker, and the client sees
# no failure.
{ pkgs, self }:
let
  t = import ./lib.nix { inherit pkgs self; };
in
{
  name = "nixda-worker-lost";
  nodes = {
    client = t.client;
    coordinator = t.coordinator { };
    worker1 = t.worker "worker1";
    worker2 = t.worker "worker2";
  };
  testScript = ''
    start_all()
    coordinator.wait_for_unit("nixda.service")
    # The client connects with ssh-ng: sshd can start after nixda.
    coordinator.wait_for_open_port(22)
    for w in (worker1, worker2):
        w.wait_for_unit("sshd.service")
    client.wait_for_unit("multi-user.target")
    ${t.setupClient}
    import time

    client.succeed(alice(f"nix build {STORE} --no-link -f /etc/test/drvs.nix slow --argstr salt s1 > /tmp/slow.log 2>&1; echo $? > /tmp/slow.rc") + " >/dev/null 2>&1 &")

    def busy_worker():
        for w in status()["workers"]:
            if w["leases"]:
                return w
        return None

    with subtest("the build runs on a worker"):
        coordinator.wait_until_succeeds("nixda status --json | ${pkgs.jq}/bin/jq -e '[.workers[].leases // [] | length] | add > 0'", timeout=120)
        w = busy_worker()
        print("the build runs on", w)
        victim = {"worker1": worker1, "worker2": worker2}[w["instance"]]
        victim.wait_until_succeeds("pgrep -f 'sleep 45'", timeout=60)

    with subtest("the worker stops"):
        start = time.time()
        victim.crash()

    with subtest("the build completes on the other worker"):
        client.wait_until_succeeds("test -f /tmp/slow.rc", timeout=400)
        slow_log = client.succeed("cat /tmp/slow.log")
        print(slow_log)
        elapsed = time.time() - start
        print(f"the build completed {elapsed:.0f} s after the stop of the worker")
        print(coordinator.succeed("journalctl -u nixda -u nix-daemon --no-pager | tail -40"))
        assert client.succeed("cat /tmp/slow.rc").strip() == "0", slow_log
        assert "again on another worker" in slow_log, slow_log
        # Detection (2 heartbeats) and the 45 s build; not the 60 s of the SSH keepalive.
        assert elapsed < 110, elapsed
        s = status()
        print(coordinator.succeed("nixda status"))
        assert all(x["instance"] != w["instance"] for x in s["workers"]), s

    print(coordinator.succeed("journalctl -u nixda --no-pager | tail -60"))
  '';
}
