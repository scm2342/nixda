# The common part of the development coordinators of the level C tests (plans/09 §3.1): services.nixda with the
# provider aws, and the unit e2e-setup. The values of one run (security group, subnets, keys, AWS credentials) are
# not in the Nix store: aws-e2e puts them into the directory nixda-e2e.source, and e2e-setup copies them to /run/e2e
# before nixda starts.
{
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.services.nixda;
  src = config.nixda-e2e.source;
in
{
  options.nixda-e2e.source = lib.mkOption {
    type = lib.types.str;
    description = "The directory with the values of the run.";
  };

  config = {
    system.stateVersion = "26.05";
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
      unitConfig.RequiresMountsFor = src;
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
      };
      path = [
        pkgs.jq
        pkgs.coreutils
      ];
      script = ''
        src=${src}
        install -d -m 0755 /run/e2e /run/e2e/authorized_keys
        install -m 0400 "$src/worker_ed25519" /run/e2e/worker_ed25519
        install -m 0400 "$src/signing.key" /run/e2e/signing.key
        # Only without an instance profile (the VM on the host of the operator).
        if [ -f "$src/aws.env" ]; then install -m 0400 "$src/aws.env" /run/e2e/aws.env; fi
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
    environment.systemPackages = [
      pkgs.jq
      pkgs.curl
    ];
  };
}
