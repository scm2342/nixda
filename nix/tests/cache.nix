# The binary cache in the region (plans/13 §2.3, §2.5), without S3: the hook copies the inputs to a directory
# (file://), and an HTTP server on the coordinator gives it to the workers. The workers have the cache as a
# substituter (on AWS it comes from the boot data; the test aws-worker checks that part). Expected: the hook copies the
# input of the build to the cache, signed, and the worker substitutes it from there (builders-use-substitutes).
{ pkgs, self }:
let
  t = import ./lib.nix { inherit pkgs self; };
  cacheWorker =
    name:
    { ... }:
    {
      imports = [ (t.worker name) ];
      nix.settings.extra-substituters = [ "http://coordinator:8080" ];
      nix.settings.extra-trusted-public-keys = [ (t.pub "signing.pub") ];
    };
in
{
  name = "nixda-cache";
  nodes = {
    coordinator =
      { ... }:
      {
        imports = [ (t.coordinator { workers = [ "worker1" ]; }) ];
        services.nixda.cache = {
          writeUrl = "file:///var/lib/nixda-cache";
          readUrl = "http://coordinator:8080";
          publicKey = t.pub "signing.pub";
          # No internet in the test: no path is upstream.
          upstream = [ ];
        };
        systemd.tmpfiles.rules = [ "d /var/lib/nixda-cache 0755 root root -" ];
        networking.firewall.allowedTCPPorts = [ 8080 ];
        systemd.services.cache-http = {
          wantedBy = [ "multi-user.target" ];
          serviceConfig.ExecStart = "${pkgs.python3}/bin/python3 -m http.server 8080 --directory /var/lib/nixda-cache";
        };
      };
    worker1 = cacheWorker "worker1";
    client = t.client;
  };
  testScript = ''
    ${t.setupClient}
    start_all()
    coordinator.wait_for_unit("nixda.service")
    coordinator.wait_for_unit("cache-http.service")
    coordinator.wait_for_open_port(22)
    coordinator.wait_for_open_port(8080)

    with subtest("the hook copies the input to the cache, and the worker substitutes it"):
        out = client.succeed(alice(f"nix build {STORE} --no-link --print-out-paths -f /etc/test/drvs.nix a --argstr salt cache 2>&1"))
        print(out)
        assert coordinator.succeed(f"cat {out.strip().splitlines()[-1]}").strip() == "hello"
        assert "copied to the cache" in out, out
        # The input of a: the file src ("hello").
        src = coordinator.succeed("nix-store -q --references $(nix-store -q --deriver " + out.strip().splitlines()[-1] + ") | grep -- '-src$'").strip()
        h = src.split("/")[-1].split("-")[0]
        info = coordinator.succeed(f"cat /var/lib/nixda-cache/{h}.narinfo")
        assert "Sig: nixda-test-1:" in info, info
        # The worker got the NAR of the input from the cache (the HTTP log), not from the coordinator over SSH.
        coordinator.succeed("journalctl -u cache-http | grep -q 'GET /nar/'")
        worker1.succeed(f"test -e {src}")

    with subtest("a second build with the same input copies nothing"):
        out = client.succeed(alice(f"nix build {STORE} --no-link --print-out-paths -f /etc/test/drvs.nix a --argstr salt cache2 2>&1"))
        assert "copied to the cache" not in out, out

    with subtest("nixda status shows the phase; the daemon logs each build; the metrics count the copies"):
        client.succeed(alice(f"nix build {STORE} --no-link -f /etc/test/drvs.nix slow --argstr salt phase >/dev/null 2>&1 &"))
        coordinator.wait_until_succeeds("nixda status --json | ${pkgs.jq}/bin/jq -e '.builds[0].phase == \"build\"'", timeout=90)
        print(coordinator.succeed("nixda status"))
        assert "build" in coordinator.succeed("nixda status | grep slow-phase")
        coordinator.succeed("journalctl -u nixda | grep 'build done' | grep 'outcome=success' | grep -q 'cachePaths=1'")
        m = coordinator.succeed("curl -s 127.0.0.1:9469/metrics")
        assert 'nixda_cache_pushes_total{pool="test",result="ok"} 2' in m, m
        assert 'nixda_cache_push_paths_total{pool="test"} 1' in m, m
  '';
}
