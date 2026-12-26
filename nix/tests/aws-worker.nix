# A cloud worker (plans/09 §2.2) without AWS: a fake metadata service (IMDSv2) gives the boot data and a spot
# notice. The worker has no keys in its configuration: the host key and the key of the coordinator come from the boot
# data. The coordinator uses the static provider with the host key of the boot data.
{ pkgs, self }:
let
  t = import ./lib.nix { inherit pkgs self; };
  bootData = pkgs.writeText "user-data" (
    builtins.toJSON {
      version = 1;
      workerId = "w-aws-test";
      hostKey = builtins.readFile "${t.keys}/worker1-host";
      authorizedKey = t.pub "coordinator-ssh.pub";
      maxJobs = 3;
      cores = 1;
      heartbeatMaxAge = "7m";
      hardDeadline = "2099-01-01T00:00:00Z";
      # The cache in the region (plans/13 §2.2): nobody serves it here; a missing substituter only costs a warning.
      substituters = [ "http://cache.invalid" ];
      trustedPublicKeys = [ (t.pub "signing.pub") ];
    }
  );
  # The metadata service of EC2 with IMDSv2: PUT /latest/api/token, then GET with the token. The items are files in
  # /srv/imds (for example /srv/imds/latest/user-data); a missing file is 404.
  fakeImds = pkgs.writeText "fake-imds.py" ''
    import http.server, os
    TOKEN = "test-token"
    class H(http.server.BaseHTTPRequestHandler):
        def do_PUT(self):
            if self.path != "/latest/api/token" or not self.headers.get("X-aws-ec2-metadata-token-ttl-seconds"):
                return self.send_error(400)
            self.reply(TOKEN.encode())
        def do_GET(self):
            if self.headers.get("X-aws-ec2-metadata-token") != TOKEN:
                return self.send_error(401)
            p = os.path.normpath("/srv/imds" + self.path)
            if not p.startswith("/srv/imds/") or not os.path.isfile(p):
                return self.send_error(404)
            with open(p, "rb") as f:
                self.reply(f.read())
        def reply(self, b):
            self.send_response(200)
            self.send_header("Content-Length", str(len(b)))
            self.end_headers()
            self.wfile.write(b)
    http.server.ThreadingHTTPServer(("", 80), H).serve_forever()
  '';
in
{
  name = "nixda-aws-worker";
  nodes = {
    imds =
      { ... }:
      {
        networking.firewall.allowedTCPPorts = [ 80 ];
        systemd.tmpfiles.rules = [ "L+ /srv/imds/latest/user-data - - - - ${bootData}" ];
        systemd.services.fake-imds = {
          wantedBy = [ "multi-user.target" ];
          serviceConfig.ExecStart = "${pkgs.python3}/bin/python3 ${fakeImds}";
        };
      };
    coordinator = t.coordinator {
      workers = [ "worker1" ];
      pool.minWorkers = 1;
    };
    worker1 =
      { ... }:
      {
        imports = [
          self.nixosModules.nixda-worker
          t.common
        ];
        networking.hostName = "worker1";
        services.nixda-worker = {
          enable = true;
          cloud = {
            enable = true;
            metadataEndpoint = "http://imds";
          };
        };
      };
    client = t.client;
  };
  testScript = ''
    ${t.setupClient}
    start_all()
    imds.wait_for_unit("fake-imds.service")
    worker1.wait_for_unit("nixda-worker-boot.service")
    coordinator.wait_for_unit("nixda.service")
    # The client connects with ssh-ng: sshd can start after nixda.
    coordinator.wait_for_open_port(22)

    with subtest("the boot data: host key, key of the coordinator, nix.conf, dead-man settings"):
        assert worker1.succeed("cat /etc/ssh/ssh_host_ed25519_key.pub").split()[1] == "${t.pub "worker1-host.pub"}".split()[1]
        worker1.succeed("test $(stat -c %a /etc/ssh/ssh_host_ed25519_key) = 600")
        assert "coordinator" in worker1.succeed("cat /run/nixda-worker/authorized_keys")
        assert worker1.succeed("nix config show max-jobs").strip() == "3"
        assert "http://cache.invalid" in worker1.succeed("nix config show substituters")
        assert "nixda-test-1:" in worker1.succeed("nix config show trusted-public-keys")
        worker1.wait_for_unit("nixda-worker.service")
        worker1.wait_until_succeeds("journalctl -u nixda-worker | grep -q 'heartbeatMaxAge=7m0s'", timeout=30)
        worker1.wait_for_unit("nixda-worker-spot.service")

    with subtest("the coordinator trusts the host key of the boot data"):
        coordinator.wait_until_succeeds("nixda status --json | grep -q '\"state\": \"ready\"'", timeout=60)
        out = client.succeed(alice(f"nix build {STORE} --no-link --print-out-paths -f /etc/test/drvs.nix a --argstr salt aws 2>&1"))
        assert coordinator.succeed(f"cat {out.strip().splitlines()[-1]}").strip() == "hello"

    with subtest("nixda mcp: the journal of the worker through SSH"):
        wid = json.loads(coordinator.succeed("nixda status --json"))["workers"][0]["id"]
        req = json.dumps({"jsonrpc": "2.0", "id": 1, "method": "tools/call",
                          "params": {"name": "worker_journal", "arguments": {"workerId": wid, "lines": 50}}})
        out = json.loads(coordinator.succeed(f"echo '{req}' | nixda mcp"))
        j = out["result"]["structuredContent"]["journal"]
        assert "boot data written" in j, j

    with subtest("a spot notice drains the worker"):
        imds.succeed("mkdir -p /srv/imds/latest/meta-data/spot && echo '{\"action\": \"terminate\", \"time\": \"2099-01-01T00:02:00Z\"}' > /srv/imds/latest/meta-data/spot/instance-action")
        worker1.wait_until_succeeds("grep -q terminate /run/nixda-worker/spot.json", timeout=30)
        coordinator.wait_until_succeeds("journalctl -u nixda | grep 'to=draining' | grep -q spot", timeout=30)
        print(coordinator.succeed("journalctl -u nixda --no-pager | grep -i spot"))
  '';
}
