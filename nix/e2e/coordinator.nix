# The development coordinator of the level C tests (plans/09 §3): a local QEMU VM with services.nixda and the
# provider aws (connect = public). The values of one run (security group, subnets, keys, AWS credentials) are not in
# the Nix store: aws-e2e writes them into a host directory ($NIXDA_E2E_DIR, shared as /mnt/e2e), and the unit
# e2e-setup copies them to /run/e2e before nixda starts.
{
  config,
  lib,
  pkgs,
  modulesPath,
  ...
}:
let
  cfg = config.services.nixda;
in
{
  imports = [ "${modulesPath}/virtualisation/qemu-vm.nix" ];

  networking.hostName = "nixda-dev";
  system.stateVersion = "26.05";

  virtualisation = {
    memorySize = 4096;
    cores = 2;
    diskSize = 30 * 1024;
    graphics = false;
    # The results stay on the disk image, not in the memory.
    writableStoreUseTmpfs = false;
    # aws-e2e sets the port forwarding in QEMU_NET_OPTS (hostfwd).
    sharedDirectories.e2e = {
      source = "$NIXDA_E2E_DIR";
      target = "/mnt/e2e";
    };
  };

  services.nixda = {
    enable = true;
    coordinatorId = "nixda-dev";
    signingKeyFile = "/run/e2e/signing.key";
    sshKeyFile = "/run/e2e/worker_ed25519";
    # Replaced by runtime.json (e2e-setup).
    sshPublicKey = "e2e-setup";
    providers.aws = {
      region = "eu-central-1";
      subnetIds = [ "e2e-setup" ];
      securityGroupIds = [ "e2e-setup" ];
      connect = "public";
      environmentFile = "/run/e2e/aws.env";
    };
    pools = [
      {
        name = "kvm";
        provider = "aws";
        features = [
          "kvm"
          "nixos-test"
          "big-parallel"
          "benchmark"
        ];
        instanceTypes = [
          "m8i.large"
          "m8i.xlarge"
        ];
        maxWorkers = 2;
        maxJobs = 2;
        idleTimeout = "5m";
        maxLifetime = "2h";
        imageTag = "worker";
        volumeSize = 30;
      }
    ];
    # Low limits: a fault in a test must not cost much (question 15: 10 USD for all level C tests).
    limits = {
      maxWorkers = 2;
      maxVcpus = 8;
      maxInstanceHoursPerDay = 4;
    };
    binaryCache.enable = false;
  };

  systemd.services.e2e-setup = {
    description = "nixda e2e: the values of the run";
    wantedBy = [ "multi-user.target" ];
    requiredBy = [ "nixda.service" ];
    before = [
      "nixda.service"
      "sshd.service"
    ];
    unitConfig.RequiresMountsFor = "/mnt/e2e";
    serviceConfig = {
      Type = "oneshot";
      RemainAfterExit = true;
    };
    path = [
      pkgs.jq
      pkgs.coreutils
    ];
    script = ''
      src=/mnt/e2e
      install -d -m 0755 /run/e2e /run/e2e/authorized_keys
      install -m 0400 "$src/worker_ed25519" /run/e2e/worker_ed25519
      install -m 0400 "$src/signing.key" /run/e2e/signing.key
      install -m 0400 "$src/aws.env" /run/e2e/aws.env
      jq -s '.[0] * .[1]' /etc/nixda/config.json "$src/runtime.json" > /run/e2e/config.json
      chmod 0444 /run/e2e/config.json
      # The Nix client (only nix-daemon, as in module.nix) and the test script (root).
      printf 'command="%s --stdio",restrict %s\n' ${config.nix.package}/bin/nix-daemon \
        "$(cat "$src/client_ed25519.pub")" > /run/e2e/authorized_keys/nixda
      install -m 0444 "$src/admin_ed25519.pub" /run/e2e/authorized_keys/root
    '';
  };
  systemd.services.nixda.serviceConfig.ExecStart =
    lib.mkForce "${cfg.package}/bin/nixda serve --config /run/e2e/config.json";
  services.openssh.authorizedKeysFiles = lib.mkForce [ "/run/e2e/authorized_keys/%u" ];
  environment.systemPackages = [
    pkgs.jq
    pkgs.curl
  ];
}
