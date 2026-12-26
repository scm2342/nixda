# The main VM test of Phase 1 (plans/07 level B, plans/08): remote store mode, the signature, the HTTP binary cache,
# remote builder mode, a build failure, a declined system, the isolation of the build users, the idle timeout.
{ pkgs, self }:
let
  t = import ./lib.nix { inherit pkgs self; };
in
{
  name = "nixda-basic";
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
    coordinator.wait_for_open_port(5000)
    for w in (worker1, worker2):
        w.wait_for_unit("sshd.service")
        w.wait_for_unit("nixda-worker.service")
    client.wait_for_unit("multi-user.target")
    ${t.setupClient}

    with subtest("the build users of a worker cannot reach private networks"):
        for w in (worker1, worker2):
            for ip in ("-4", "-6"):
                w.succeed(f"curl {ip} --max-time 5 -sf http://coordinator:5000/nix-cache-info")
                w.fail(f"runuser -u nixbld1 -- curl {ip} --max-time 5 -sf http://coordinator:5000/nix-cache-info")

    with subtest("the build users of a worker reach DNS on private addresses (the resolver of the VPC)"):
        # Fixed-output derivations resolve names with the resolver of the host: on AWS 10.x.0.2 or 169.254.169.253.
        for w in (worker1, worker2):
            for port in (53, 5353):
                w.succeed(f"systemd-run --unit probe-{port} ${pkgs.socat}/bin/socat TCP-LISTEN:{port},fork,reuseaddr SYSTEM:true")
                w.wait_for_open_port(port)
            own = w.succeed("ip -4 -o addr show dev eth1 | awk '{print $4}' | cut -d/ -f1").strip()
            for host in ("127.0.0.1", own):
                w.succeed(f"runuser -u nixbld1 -- timeout 5 bash -c '</dev/tcp/{host}/53'")
                w.fail(f"runuser -u nixbld1 -- timeout 5 bash -c '</dev/tcp/{host}/5353'")

    with subtest("no worker without builds"):
        assert status()["workers"] == [], status()

    with subtest("remote store mode, as a user that is not trusted"):
        out = client.succeed(alice(f"nix build {STORE} --no-link --print-out-paths -f /etc/test/drvs.nix a --argstr salt s1 2>&1"))
        print(out)
        p = out.strip().splitlines()[-1]
        assert coordinator.succeed(f"cat {p}").strip() == "hello"
        sigs = coordinator.succeed(f"nix path-info --sigs {p}")
        assert "nixda-test-1:" in sigs, sigs
        s = status()
        print(coordinator.succeed("nixda status"))
        assert len(s["workers"]) == 1 and s["workers"][0]["state"] == "ready", s

    with subtest("a feature of the pool (kvm)"):
        client.succeed(alice(f"nix build {STORE} --no-link -f /etc/test/drvs.nix kvm --argstr salt s1"))

    with subtest("nixda mcp: the MCP server for agents"):
        def mcp(flags, *reqs):
            lines = "\n".join(json.dumps({"jsonrpc": "2.0", **r}) for r in reqs)
            out = coordinator.succeed(f"printf '%s\\n' '{lines}' | nixda mcp {flags}")
            return {str(m.get("id")): m for m in map(json.loads, out.strip().splitlines())}
        r = mcp("",
                {"id": 1, "method": "initialize", "params": {"protocolVersion": "2025-06-18", "capabilities": {},
                                                             "clientInfo": {"name": "vm-test", "version": "1"}}},
                {"method": "notifications/initialized"},
                {"id": 2, "method": "tools/list"},
                {"id": 3, "method": "tools/call", "params": {"name": "workers", "arguments": {}}},
                {"id": 4, "method": "tools/call", "params": {"name": "drain_worker", "arguments": {"workerId": "w-x"}}})
        assert r["1"]["result"]["serverInfo"]["name"] == "nixda", r["1"]
        names = [x["name"] for x in r["2"]["result"]["tools"]]
        assert "why_waiting" in names and "drain_worker" not in names, names
        ws = r["3"]["result"]["structuredContent"]["workers"]
        assert len(ws) == 1 and ws[0]["state"] == "ready", ws
        assert "--allow-changes" in r["4"]["error"]["message"], r["4"]
        r = mcp("--allow-changes", {"id": 1, "method": "tools/list"},
                {"id": 2, "method": "tools/call", "params": {"name": "drain_worker", "arguments": {"workerId": "w-unknown"}}})
        assert "drain_worker" in [x["name"] for x in r["1"]["result"]["tools"]], r["1"]
        assert r["2"]["result"]["isError"], r["2"]

    with subtest("the metrics (Prometheus)"):
        m = coordinator.succeed("curl -sf http://127.0.0.1:9469/metrics")
        assert 'nixda_launches_total{pool="test",result="ok"}' in m, m
        assert 'nixda_builds_total{pool="test",outcome="success"}' in m, m

    with subtest("the HTTP binary cache"):
        client.succeed(f"nix copy --from http://coordinator:5000 --option trusted-public-keys '${t.pub "signing.pub"}' {p}")
        assert client.succeed(f"cat {p}").strip() == "hello"

    with subtest("nixda workers list, drain, terminate"):
        # A build first: under load the subtest before can take longer than the idle timeout (20 s).
        client.succeed(alice(f"nix build {STORE} --no-link -f /etc/test/drvs.nix a --argstr salt list"))
        print(coordinator.succeed("nixda workers list"))
        ws = json.loads(coordinator.succeed("nixda workers list --json"))
        assert len(ws) == 1, ws
        coordinator.succeed(f"nixda workers drain {ws[0]['id']}")
        # A draining worker without builds goes away; the next build starts a new worker.
        coordinator.wait_until_succeeds("test \"$(nixda workers list --json | ${pkgs.jq}/bin/jq length)\" = 0", timeout=30)
        client.succeed(alice(f"nix build {STORE} --no-link -f /etc/test/drvs.nix a --argstr salt s4"))
        ws = json.loads(coordinator.succeed("nixda workers list --json"))
        assert len(ws) == 1 and ws[0]["state"] == "ready", ws
        coordinator.succeed(f"nixda workers terminate {ws[0]['id']}")
        coordinator.wait_until_succeeds("test \"$(nixda workers list --json | ${pkgs.jq}/bin/jq length)\" = 0", timeout=30)
        coordinator.fail("nixda workers drain w-unknown")

    with subtest("a build failure is not repeated"):
        out = client.fail(alice(f"nix build {STORE} --no-link -f /etc/test/drvs.nix fail --argstr salt s1 2>&1"))
        print(out)
        assert "this build fails on purpose" in out, out
        assert "again on another worker" not in out, out

    with subtest("a system without a pool"):
        out = client.fail(alice(f"nix build {STORE} --no-link -f /etc/test/drvs.nix arm --argstr salt s1 2>&1"))
        print(out)
        assert "Required system: 'aarch64-linux'" in out, out
        assert "no pool of nixda builds aarch64-linux" in out, out

    with subtest("remote builder mode: the chain through nixda"):
        client.succeed("mkdir -p /run/test && echo 'builders = ssh-ng://nixda@coordinator x86_64-linux /root/.ssh/id_ed25519 4 1 kvm,nixos-test,big-parallel,benchmark - -' > /run/test/nix.conf"
                       " && echo 'max-jobs = 0' >> /run/test/nix.conf && systemctl restart nix-daemon")
        out = client.succeed(alice("nix build --no-link --print-out-paths -f /etc/test/drvs.nix b --argstr salt s2 2>&1"))
        print(out)
        assert "b sees dep" in client.succeed(f"cat {out.strip().splitlines()[-1]}")

    with subtest("remote builder mode: an unsigned input of the client is refused"):
        client.succeed("rm /run/test/nix.conf && systemctl restart nix-daemon")
        client.succeed("nix build --no-link -f /etc/test/drvs.nix dep --argstr salt s3")
        client.succeed("echo 'builders = ssh-ng://nixda@coordinator x86_64-linux /root/.ssh/id_ed25519 4 1 - - -' > /run/test/nix.conf"
                       " && echo 'max-jobs = 0' >> /run/test/nix.conf && systemctl restart nix-daemon")
        out = client.fail(alice("nix build --no-link -f /etc/test/drvs.nix b --argstr salt s3 2>&1"))
        assert "lacks a signature by a trusted key" in out, out

    with subtest("the idle timeout frees the workers"):
        assert len(status()["workers"]) > 0, status()
        coordinator.wait_until_succeeds("test \"$(nixda status --json | ${pkgs.jq}/bin/jq '.workers | length')\" = 0", timeout=90)

    print(coordinator.succeed("journalctl -u nixda --no-pager | tail -60"))
  '';
}
