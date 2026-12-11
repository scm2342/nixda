# Shared parts of the VM tests of nixda (plans/07 level B): keys, test derivations, node configurations.
{ pkgs, self }:
rec {
  keys = pkgs.runCommand "nixda-test-keys" { nativeBuildInputs = [ pkgs.openssh pkgs.nix ]; } ''
    mkdir -p $out
    ssh-keygen -q -t ed25519 -N "" -C alice -f $out/client-ssh
    ssh-keygen -q -t ed25519 -N "" -C coordinator -f $out/coordinator-ssh
    for w in worker1 worker2; do ssh-keygen -q -t ed25519 -N "" -C $w -f $out/$w-host; done
    export HOME=$TMPDIR NIX_STATE_DIR=$TMPDIR/state NIX_CONF_DIR=$TMPDIR
    nix-store --generate-binary-cache-key nixda-test-1 $out/signing.sec $out/signing.pub
  '';
  pub = name: pkgs.lib.removeSuffix "\n" (builtins.readFile "${keys}/${name}");

  # Test derivations without nixpkgs: the sandbox has /bin/sh (busybox). sleep comes from coreutils, which is in the
  # store of all nodes (builtins.storePath: an input that is valid everywhere, no signature necessary).
  drvs = pkgs.writeText "drvs.nix" ''
    { salt ? "0" }:
    let
      coreutils = builtins.storePath "${pkgs.coreutils}";
      mk = name: script: extra: derivation ({
        inherit name;
        system = "x86_64-linux";
        builder = "/bin/sh";
        args = [ "-c" script ];
      } // extra);
    in rec {
      a = mk "a-''${salt}" "read x < ''${builtins.toFile "src" "hello"}; echo \"$x\" > $out" { };
      dep = mk "dep-''${salt}" "echo dep > $out" { };
      b = mk "b-''${salt}" "read x < ''${dep}; echo \"b sees $x\" > $out" { };
      fail = mk "fail-''${salt}" "echo this build fails on purpose; exit 3" { };
      slow = mk "slow-''${salt}" "''${coreutils}/bin/sleep 45; echo slow > $out" { };
      kvm = mk "kvm-''${salt}" "echo kvm > $out" { requiredSystemFeatures = [ "kvm" ]; };
      arm = derivation { name = "arm-''${salt}"; system = "aarch64-linux"; builder = "/bin/sh"; args = [ "-c" "true" ]; };
    }
  '';

  sshNoCheck = pkgs.writeText "ssh-config" ''
    Host *
      StrictHostKeyChecking no
      UserKnownHostsFile /dev/null
      LogLevel ERROR
  '';

  common = {
    virtualisation.memorySize = 1536;
    nix.settings.experimental-features = [ "nix-command" ];
    nix.settings.substituters = pkgs.lib.mkForce [ ];
    environment.systemPackages = [ pkgs.coreutils pkgs.curl ];
    # Settings that a test changes at run time (a missing file is ignored).
    nix.extraOptions = "!include /run/test/nix.conf";
  };

  worker =
    name:
    { ... }:
    {
      imports = [
        self.nixosModules.nixda-worker
        common
      ];
      networking.hostName = name;
      services.nixda-worker = {
        enable = true;
        coordinatorKeys = [ (pub "coordinator-ssh.pub") ];
      };
      services.openssh.hostKeys = [
        {
          path = "/etc/ssh/ssh_host_ed25519_key";
          type = "ed25519";
        }
      ];
      environment.etc."ssh/ssh_host_ed25519_key" = {
        source = "${keys}/${name}-host";
        mode = "0600";
      };
      environment.etc."ssh/ssh_host_ed25519_key.pub".source = "${keys}/${name}-host.pub";
    };

  coordinator =
    {
      workers ? [
        "worker1"
        "worker2"
      ],
      pool ? { },
    }:
    { ... }:
    {
      imports = [
        self.nixosModules.nixda
        common
      ];
      networking.firewall.allowedTCPPorts = [ 5000 ];
      environment.etc."nixda/signing.sec" = {
        source = "${keys}/signing.sec";
        mode = "0400";
      };
      environment.etc."nixda/worker-key" = {
        source = "${keys}/coordinator-ssh";
        mode = "0400";
      };
      services.nixda = {
        enable = true;
        coordinatorId = "test";
        signingKeyFile = "/etc/nixda/signing.sec";
        sshKeyFile = "/etc/nixda/worker-key";
        users.alice.sshKeys = [ (pub "client-ssh.pub") ];
        pools = [
          (
            {
              name = "test";
              features = [
                "kvm"
                "nixos-test"
                "big-parallel"
                "benchmark"
              ];
              maxWorkers = 2;
              maxJobs = 1;
              idleTimeout = "20s";
              bootTimeout = "40s";
            }
            // pool
          )
        ];
        providers.static.hosts = map (w: {
          name = w;
          address = w;
          hostKey = pub "${w}-host.pub";
        }) workers;
        settings.intervals = {
          tick = "1s";
          monitor = "3s";
          bootProbe = "1s";
          monitorFailures = 2;
        };
        hook.renewInterval = "2s";
      };
    };

  client =
    { ... }:
    {
      imports = [ common ];
      users.users.alice.isNormalUser = true;
      environment.etc."test/drvs.nix".source = drvs;
    };

  # Python helpers for the test scripts.
  setupClient = ''
    import json, shlex

    client.succeed("install -D -m 0400 -o alice ${keys}/client-ssh /home/alice/.ssh/id_ed25519")
    client.succeed("install -D -m 0400 ${keys}/client-ssh /root/.ssh/id_ed25519")
    for u in ("alice", "root"):
        client.succeed(f"install -D -m 0644 ${sshNoCheck} ~{u}/.ssh/config && chown -R {u} ~{u}/.ssh")

    def alice(cmd):
        return f"su - alice -c {shlex.quote(cmd)}"

    STORE = "--store ssh-ng://nixda@coordinator --eval-store auto"

    def status():
        return json.loads(coordinator.succeed("nixda status --json"))
  '';
}
