# Spike S-4 (plans/05): nix-daemon on a coordinator with a Go build hook (spikes/s4-build-hook) in front of
# `nix __build-remote`; one worker. The client uses the coordinator as a user that is not trusted:
#   1. remote store mode (--store ssh-ng:// --eval-store auto);
#   2. remote builder mode (the client daemon has the coordinator in `builders`):
#      a. an input that is a source (content-addressed): expected to pass;
#      b. an input that the client built itself (unsigned): expected to fail ("lacks a signature");
#      c. the same with the client key in trusted-public-keys of the coordinator: expected to pass.
# Each step prints its result; the test fails only on unexpected results.
{ pkgs, s4hook }:
let
  keys = pkgs.runCommand "s4-keys" { nativeBuildInputs = [ pkgs.openssh pkgs.nix ]; } ''
    mkdir -p $out
    ssh-keygen -q -t ed25519 -N "" -f $out/client-ssh
    ssh-keygen -q -t ed25519 -N "" -f $out/coordinator-ssh
    export HOME=$TMPDIR NIX_STATE_DIR=$TMPDIR/state NIX_CONF_DIR=$TMPDIR
    nix-store --generate-binary-cache-key coordinator-1 $out/coordinator.sec $out/coordinator.pub
    nix-store --generate-binary-cache-key client-1 $out/client.sec $out/client.pub
  '';
  sshNoCheck = ''
    Host *
      StrictHostKeyChecking no
      UserKnownHostsFile /dev/null
      LogLevel ERROR
  '';
  # Derivations without nixpkgs: the sandbox has /bin/sh (busybox).
  drvs = pkgs.writeText "drvs.nix" ''
    { salt ? "0" }:
    let
      mk = name: script: deps: derivation {
        inherit name;
        system = "x86_64-linux";
        builder = "/bin/sh";
        args = [ "-c" script ];
        inherit deps;
      };
    in rec {
      # a: only a source input (content-addressed text path).
      a = mk "s4-a-''${salt}" "read x < ''${builtins.toFile "src" "hello"}; echo \"$x from $(cat /proc/sys/kernel/hostname)\" > $out" "";
      # dep and b: b depends on the output of dep.
      dep = mk "s4-dep-''${salt}" "echo dep > $out" "";
      b = mk "s4-b-''${salt}" "read x < ''${dep}; echo \"b sees $x on $(cat /proc/sys/kernel/hostname)\" > $out" "''${dep}";
    }
  '';
  common = {
    virtualisation.memorySize = 1536;
    nix.settings.experimental-features = [ "nix-command" ];
    nix.settings.substituters = pkgs.lib.mkForce [ ];
    programs.ssh.extraConfig = sshNoCheck;
    # Settings that the test changes at run time (a missing file is ignored).
    nix.extraOptions = "!include /run/s4/nix.conf";
  };
in
{
  name = "spike-s4-build-hook";
  nodes = {
    client = {
      imports = [ common ];
      users.users.alice.isNormalUser = true;
      environment.etc."s4/drvs.nix".source = drvs;
      nix.settings.secret-key-files = [ ];
    };
    coordinator = {
      imports = [ common ];
      services.openssh.enable = true;
      users.users.nixda = {
        isNormalUser = true;
        openssh.authorizedKeys.keyFiles = [ "${keys}/client-ssh.pub" ];
      };
      nix.settings = {
        max-jobs = 0;
        build-hook = "${s4hook}/bin/s4-build-hook ${pkgs.nix}/bin/nix ssh-ng://worker /var/log/s4-hook.log /etc/nix/coordinator.sec";
        secret-key-files = [ "/etc/nix/coordinator.sec" ];
        # trusted-users: only root (the default). The user nixda is not trusted.
      };
      environment.etc."nix/coordinator.sec" = {
        source = "${keys}/coordinator.sec";
        mode = "0400";
      };
      environment.etc."s4/root-ssh-key" = {
        source = "${keys}/coordinator-ssh";
        mode = "0400";
      };
      programs.ssh.extraConfig = pkgs.lib.mkAfter "  IdentityFile /etc/s4/root-ssh-key\n";
    };
    worker = {
      imports = [ common ];
      services.openssh.enable = true;
      users.users.root.openssh.authorizedKeys.keyFiles = [ "${keys}/coordinator-ssh.pub" ];
      networking.hostName = "worker";
    };
  };
  testScript = ''
    import shlex, time
    start_all()
    for m in (coordinator, worker):
        m.wait_for_unit("sshd.service")
    client.wait_for_unit("multi-user.target")

    client.succeed("install -D -m 0400 -o alice ${keys}/client-ssh /home/alice/.ssh/id_ed25519")
    client.succeed("install -D -m 0400 ${keys}/client-ssh /root/.ssh/id_ed25519")
    for u in ("alice", "root"):
        client.succeed(f"install -D -m 0644 ${pkgs.writeText "ssh-config" sshNoCheck} ~{u}/.ssh/config && chown -R {u} ~{u}/.ssh")

    results = []
    def step(name, cmd, expect_ok, must_contain=None):
        status, out = client.execute(f"su - alice -c {shlex.quote(cmd)} 2>&1")
        ok = (status == 0)
        print(f"=== S-4 {name}: exit {status}\n{out}")
        good = ok == expect_ok and (must_contain is None or must_contain in out)
        results.append((name, status, good))
        return out

    def hook_log():
        print("=== hook log:\n" + coordinator.succeed("cat /var/log/s4-hook.log || true"))

    # 0. The user nixda is not trusted.
    step("0-trust", "nix store info --store ssh-ng://nixda@coordinator --json", True, '"trusted":false')

    # 1. Remote store mode.
    t = time.time()
    out = step("1-remote-store",
        "nix build --store ssh-ng://nixda@coordinator --eval-store auto --no-link --print-out-paths"
        " -f /etc/s4/drvs.nix a --argstr salt r1", True)
    print(f"=== S-4 1: {time.time() - t:.1f}s")
    p = out.strip().splitlines()[-1]
    if p.startswith("/nix/store/"):
        print("=== S-4 1: on the worker: " + worker.succeed(f"cat {p}"))
        sigs = coordinator.succeed(f"nix path-info --sigs {p}")
        print("=== S-4 1: signatures on the coordinator: " + sigs)
        results.append(("1-signed-by-the-hook", 0, "coordinator-1:" in sigs))
    print("=== daemon journal:\n" + coordinator.succeed("journalctl -u nix-daemon --no-pager | tail -40"))
    hook_log()

    # 2. Remote builder mode: the daemon of the client sends the builds to the coordinator.
    client.succeed("mkdir -p /run/s4 && echo 'builders = ssh-ng://nixda@coordinator x86_64-linux /root/.ssh/id_ed25519 4 1 - - -' >> /run/s4/nix.conf"
                   " && echo 'max-jobs = 0' >> /run/s4/nix.conf && systemctl restart nix-daemon")
    step("2a-builder-source-input",
        "nix build --no-link --print-out-paths -f /etc/s4/drvs.nix a --argstr salt r2", True)
    # b with dep built on the client (unsigned): build dep locally first.
    client.succeed("nix build --no-link --max-jobs 1 --builders ''' -f /etc/s4/drvs.nix dep --argstr salt r3")
    step("2b-builder-unsigned-input",
        "nix build --no-link --print-out-paths -f /etc/s4/drvs.nix b --argstr salt r3", False,
        "lacks a signature")
    # c: the client signs its paths; the coordinator trusts the client key.
    client.succeed("nix store sign --key-file ${keys}/client.sec -r $(nix eval --raw -f /etc/s4/drvs.nix dep --argstr salt r3)")
    coordinator.succeed("mkdir -p /run/s4 && echo \"extra-trusted-public-keys = $(cat ${keys}/client.pub)\" > /run/s4/nix.conf && systemctl restart nix-daemon")
    step("2c-builder-signed-input",
        "nix build --no-link --print-out-paths -f /etc/s4/drvs.nix b --argstr salt r3", True, None)
    # d: dep and b both built through nixda (dep signed by the coordinator key): no client key needed.
    coordinator.succeed("rm /run/s4/nix.conf && systemctl restart nix-daemon")
    step("2d-builder-chain-through-nixda",
        "nix build --no-link --print-out-paths -f /etc/s4/drvs.nix b --argstr salt r4", True)
    hook_log()

    print("=== S-4 summary")
    for name, status, good in results:
        print(f"  {name}: exit {status}: {'as expected' if good else 'UNEXPECTED'}")
    assert all(g for _, _, g in results), "unexpected results"
  '';
}
