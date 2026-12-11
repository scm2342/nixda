# The NixOS module of the coordinator (plans/02 §2.1, plans/08 §2): sshd for the Nix users, nix-daemon with the
# build hook of nixda, the daemon nixda serve, and the HTTP binary cache (harmonia).
{
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.services.nixda;
  inherit (lib) mkOption mkEnableOption types;
  json = pkgs.formats.json { };

  poolType = types.submodule {
    options = {
      name = mkOption { type = types.str; };
      provider = mkOption {
        type = types.enum [ "static" ];
        default = "static";
      };
      system = mkOption {
        type = types.str;
        default = "x86_64-linux";
      };
      features = mkOption {
        type = types.listOf types.str;
        default = [ ];
        description = "The system features of the workers (for example kvm, nixos-test, big-parallel).";
      };
      maxWorkers = mkOption {
        type = types.ints.positive;
        default = 1;
      };
      minWorkers = mkOption {
        type = types.ints.unsigned;
        default = 0;
      };
      maxJobs = mkOption {
        type = types.ints.positive;
        default = 1;
        description = "The slots of a worker: builds at the same time.";
      };
      idleTimeout = mkOption {
        type = types.str;
        default = "10m";
      };
      maxLifetime = mkOption {
        type = types.str;
        default = "12h";
      };
      bootTimeout = mkOption {
        type = types.str;
        default = "5m";
      };
    };
  };

  daemonConfig = lib.recursiveUpdate {
    inherit (cfg) coordinatorId;
    socket = "/run/nixda/nixda.sock";
    stateDir = "/var/lib/nixda";
    # A copy of the key that only the daemon user reads (LoadCredential below).
    sshKeyFile = "/run/credentials/nixda.service/worker-key";
    ssh = "${config.programs.ssh.package}/bin/ssh";
    workerUser = "nixda";
    limits = {
      inherit (cfg.limits) maxWorkers maxVcpus maxInstanceHoursPerDay;
    };
    providers = lib.optionalAttrs (cfg.providers.static.hosts != [ ]) {
      static.hosts = cfg.providers.static.hosts;
    };
    pools = cfg.pools;
  } cfg.settings;

  hookConfig = {
    socket = "/run/nixda/nixda.sock";
    nix = "${config.nix.package}/bin/nix";
    sshKeyFile = cfg.sshKeyFile;
    signingKeyFile = cfg.signingKeyFile;
    inherit (cfg.hook) maxAttempts;
  }
  // lib.optionalAttrs (cfg.hook.renewInterval != null) { inherit (cfg.hook) renewInterval; };

  userKeys = lib.concatMap (u: u.sshKeys) (lib.attrValues cfg.users);
  trustedUserKeys = lib.filter (k: k != null) (map (u: u.trustedPublicKey) (lib.attrValues cfg.users));
in
{
  options.services.nixda = {
    enable = mkEnableOption "the nixda coordinator";
    package = mkOption {
      type = types.package;
      description = "The nixda package.";
    };
    coordinatorId = mkOption {
      type = types.str;
      default = config.networking.hostName;
      description = "The ID of this coordinator (the tags of the VMs).";
    };
    signingKeyFile = mkOption {
      type = types.str;
      description = "The Nix signing key of the results (nix key generate-secret). Only root reads it (the build hook).";
    };
    sshKeyFile = mkOption {
      type = types.str;
      description = ''
        The private SSH key for the connections to the workers. Owner root, mode 0400 (OpenSSH refuses a key that
        others can read). The build hook reads it as root; the daemon gets a copy as a systemd credential.
      '';
    };
    users = mkOption {
      default = { };
      description = "The users of nixda. They connect as the Unix user nixda; they are not trusted users of Nix.";
      type = types.attrsOf (
        types.submodule {
          options = {
            sshKeys = mkOption {
              type = types.listOf types.str;
              default = [ ];
            };
            trustedPublicKey = mkOption {
              type = types.nullOr types.str;
              default = null;
              description = ''
                A Nix public key of this user that the coordinator trusts: then the remote builder mode accepts the
                inputs that this user signed. This user can then add any content to the shared store (question 11).
              '';
            };
          };
        }
      );
    };
    pools = mkOption {
      type = types.listOf poolType;
      default = [ ];
      description = "The pools. A build goes to the first pool that matches (order: small to large).";
    };
    providers.static.hosts = mkOption {
      default = [ ];
      type = types.listOf (
        types.submodule {
          options = {
            name = mkOption { type = types.str; };
            address = mkOption { type = types.str; };
            hostKey = mkOption {
              type = types.str;
              description = "The public SSH host key of the host.";
            };
            pools = mkOption {
              type = types.listOf types.str;
              default = [ ];
            };
          };
        }
      );
    };
    limits = {
      maxWorkers = mkOption {
        type = types.ints.unsigned;
        default = 0;
        description = "The maximum of workers of all pools (0: only the limits of the pools).";
      };
      maxVcpus = mkOption {
        type = types.ints.unsigned;
        default = 0;
        description = ''
          The maximum of vCPUs of all cloud workers (0: no limit). A launch counts with the largest instance type of
          its pool (plans/09 §2.4).
        '';
      };
      maxInstanceHoursPerDay = mkOption {
        type = types.numbers.nonnegative;
        default = 0;
        description = ''
          The maximum of instance hours of the cloud workers in one day (UTC; 0: no limit). At the limit, no new
          workers start; the waiting builds get a message.
        '';
      };
    };
    hook = {
      maxAttempts = mkOption {
        type = types.ints.positive;
        default = 3;
      };
      renewInterval = mkOption {
        type = types.nullOr types.str;
        default = null;
      };
    };
    settings = mkOption {
      type = json.type;
      default = { };
      description = "More settings for config.json of nixda serve (for example intervals).";
    };
    binaryCache = {
      enable = mkOption {
        type = types.bool;
        default = true;
        description = "The HTTP binary cache of the results (harmonia).";
      };
      bind = mkOption {
        type = types.str;
        default = "[::]:5000";
      };
    };
  };

  config = lib.mkIf cfg.enable {
    environment.systemPackages = [ cfg.package ];
    environment.etc."nixda/config.json".source = json.generate "nixda-config.json" daemonConfig;
    environment.etc."nixda/hook.json".source = json.generate "nixda-hook.json" hookConfig;

    users.groups.nixda = { };
    users.users.nixda = {
      isSystemUser = true;
      group = "nixda";
      useDefaultShell = true;
      home = "/var/empty";
      # Only the Nix protocol; not a trusted user of nix-daemon (plans/02 §7.1).
      openssh.authorizedKeys.keys = map (
        k: ''command="${config.nix.package}/bin/nix-daemon --stdio",restrict ${k}''
      ) userKeys;
    };
    users.groups.nixda-serve = { };
    users.users.nixda-serve = {
      isSystemUser = true;
      group = "nixda-serve";
    };

    services.openssh.enable = true;

    nix.settings = {
      max-jobs = 0;
      build-hook = "${cfg.package}/bin/nixda build-hook --config /etc/nixda/hook.json";
      builders-use-substitutes = true;
      system-features = lib.unique (
        [
          "nixos-test"
          "benchmark"
          "big-parallel"
          "kvm"
        ]
        ++ lib.concatMap (p: p.features) cfg.pools
      );
      trusted-public-keys = trustedUserKeys;
    };

    systemd.services.nixda = {
      description = "nixda daemon";
      wantedBy = [ "multi-user.target" ];
      after = [ "network-online.target" ];
      wants = [ "network-online.target" ];
      restartTriggers = [ config.environment.etc."nixda/config.json".source ];
      serviceConfig = {
        ExecStart = "${cfg.package}/bin/nixda serve --config /etc/nixda/config.json";
        LoadCredential = [ "worker-key:${cfg.sshKeyFile}" ];
        User = "nixda-serve";
        Group = "nixda-serve";
        RuntimeDirectory = "nixda";
        RuntimeDirectoryMode = "0750";
        RuntimeDirectoryPreserve = "yes";
        StateDirectory = "nixda";
        StateDirectoryMode = "0700";
        Restart = "always";
        RestartSec = 2;
        NoNewPrivileges = true;
        ProtectSystem = "strict";
        ProtectHome = true;
        PrivateTmp = true;
        PrivateDevices = true;
        ProtectKernelTunables = true;
        ProtectKernelModules = true;
        ProtectControlGroups = true;
        RestrictAddressFamilies = [
          "AF_UNIX"
          "AF_INET"
          "AF_INET6"
        ];
        LockPersonality = true;
        MemoryDenyWriteExecute = true;
        SystemCallArchitectures = "native";
      };
    };

    services.harmonia.cache = lib.mkIf cfg.binaryCache.enable {
      enable = true;
      signKeyPaths = [ cfg.signingKeyFile ];
      settings.bind = cfg.binaryCache.bind;
    };
  };
}
