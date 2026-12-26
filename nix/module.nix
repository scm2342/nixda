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
        type = types.enum [
          "static"
          "aws"
          "local"
        ];
        default = "static";
        description = ''
          The provider of the workers. local: the one worker is this host (plans/12 §2.2); put the pool first, so
          that the host builds first and the next pools take the rest. It needs localBuilds.maxJobs.
        '';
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
      requireAnyFeature = mkOption {
        type = types.listOf types.str;
        default = [ ];
        example = [
          "kvm"
          "big-parallel"
          "cloud"
        ];
        description = ''
          When not empty, the pool takes only the builds that require one or more of these features; the other
          builds stay on the host (localBuilds.maxJobs, plans/10 §2.1). Each one must also be in features. A new
          feature (for example cloud) lets a derivation select the pool with requiredSystemFeatures.
        '';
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
      cores = mkOption {
        type = types.ints.unsigned;
        default = 0;
        description = "The setting cores of nix-daemon on a cloud worker (0: all cores).";
      };
      # Only the provider aws (plans/03 §2, plans/09 §2.1).
      instanceTypes = mkOption {
        type = types.listOf types.str;
        default = [ ];
        description = "The instance types; CreateFleet selects one (price-capacity-optimized).";
      };
      market = mkOption {
        type = types.enum [
          "spot"
          "on-demand"
        ];
        default = "spot";
      };
      imageId = mkOption {
        type = types.nullOr types.str;
        default = null;
        description = "The AMI of the workers. Or imageTag.";
      };
      imageTag = mkOption {
        type = types.nullOr types.str;
        default = null;
        example = "worker";
        description = "The newest AMI of this coordinator with this label (nixda aws upload-image --label).";
      };
      volumeSize = mkOption {
        type = types.ints.positive;
        default = 200;
        description = "GiB of the root volume of a worker.";
      };
    };
  };

  daemonConfig = lib.recursiveUpdate {
    inherit (cfg) coordinatorId;
    socket = "/run/nixda/nixda.sock";
    stateDir = "/var/lib/nixda";
    # A copy of the key that only the daemon user reads (LoadCredential below).
    sshKeyFile = "/run/credentials/nixda.service/worker-key";
    sshPublicKey = if cfg.sshPublicKey == null then "" else cfg.sshPublicKey;
    ssh = "${config.programs.ssh.package}/bin/ssh";
    workerUser = "nixda";
    limits = {
      inherit (cfg.limits) maxWorkers maxVcpus maxInstanceHoursPerDay;
    };
    # The workers read the cache and trust the key of the coordinator (plans/13 §2.3).
    ${if cfg.cache == null then null else "cache"} = {
      inherit (cfg.cache) readUrl publicKey;
    };
    providers =
      lib.optionalAttrs (cfg.providers.static.hosts != [ ]) {
        static.hosts = cfg.providers.static.hosts;
      }
      // lib.optionalAttrs (cfg.providers.aws != null) {
        aws = lib.filterAttrsRecursive (n: v: v != null) (
          removeAttrs cfg.providers.aws [
            "environmentFile"
            "rolesAnywhere"
          ]
        );
      };
    # Without the options of other providers (for example market for a static pool) and without nulls.
    pools = map (
      p:
      lib.filterAttrs (n: v: v != null) (
        if p.provider == "aws" then
          p
        else
          removeAttrs p [
            "instanceTypes"
            "market"
            "imageId"
            "imageTag"
            "volumeSize"
          ]
      )
    ) cfg.pools;
  } cfg.settings;

  hookConfig = {
    socket = "/run/nixda/nixda.sock";
    nix = "${config.nix.package}/bin/nix";
    sshKeyFile = cfg.sshKeyFile;
    signingKeyFile = cfg.signingKeyFile;
    inherit (cfg.hook) maxAttempts;
    localBuilds = cfg.localBuilds.maxJobs != 0;
  }
  // lib.optionalAttrs (cfg.hook.renewInterval != null) { inherit (cfg.hook) renewInterval; }
  # The hook copies the inputs to the cache (plans/13 §2.3). Only nix copy of the hook gets the AWS credentials, not
  # nix-daemon: other S3 caches of the host keep their own credentials.
  // lib.optionalAttrs (cfg.cache != null) {
    cache = {
      inherit (cfg.cache) writeUrl upstream;
      env =
        awsEnv
        // lib.optionalAttrs (ra != null) {
          NIXDA_RA_CERT = ra.certificateFile;
          NIXDA_RA_KEY = ra.privateKeyFile;
        };
    };
  };

  # IAM Roles Anywhere (plans/10 §2.2): an AWS config with credential_process. The SDK runs it with sh -c and the
  # environment of the process: NIXDA_RA_CERT and NIXDA_RA_KEY are the systemd credentials in the service, and the
  # files in nixda-aws (root).
  ra = if cfg.providers.aws == null then null else cfg.providers.aws.rolesAnywhere;
  awsConfigFile = pkgs.writeText "nixda-aws-config" ''
    [profile nixda]
    region = ${cfg.providers.aws.region}
    credential_process = ${lib.getExe' ra.helper "aws_signing_helper"} credential-process --certificate "$NIXDA_RA_CERT" --private-key "$NIXDA_RA_KEY" --trust-anchor-arn ${ra.trustAnchorArn} --profile-arn ${ra.profileArn} --role-arn ${ra.roleArn}
  '';
  awsEnv = lib.optionalAttrs (ra != null) {
    AWS_CONFIG_FILE = "${awsConfigFile}";
    AWS_PROFILE = "nixda";
    # Not /root/.aws/credentials: on a host of the operator it can have other keys (for example of a binary cache).
    AWS_SHARED_CREDENTIALS_FILE = "/dev/null";
  };
  # nixda aws … (upload-image, images) with the credentials of the daemon, as root.
  nixdaAws = pkgs.writeShellApplication {
    name = "nixda-aws";
    text = ''
      ${lib.optionalString (cfg.providers.aws != null && cfg.providers.aws.environmentFile != null) ''
        set -a
        # shellcheck disable=SC1091
        . ${cfg.providers.aws.environmentFile}
        set +a
      ''}
      ${lib.concatStrings (lib.mapAttrsToList (n: v: "export ${n}=${lib.escapeShellArg v}\n") awsEnv)}
      ${lib.optionalString (ra != null) ''
        export NIXDA_RA_CERT=${lib.escapeShellArg ra.certificateFile} NIXDA_RA_KEY=${lib.escapeShellArg ra.privateKeyFile}
      ''}
      exec ${cfg.package}/bin/nixda aws "$@"
    '';
  };

  localPools = lib.filter (p: p.provider == "local") cfg.pools;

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
    sshPublicKey = mkOption {
      type = types.nullOr types.str;
      default = null;
      description = ''
        The public key of sshKeyFile. Cloud workers get it in the boot data (plans/04 §4); a pool of the provider aws
        needs it.
      '';
    };
    providers.aws = mkOption {
      default = null;
      description = "The provider aws: EC2 instances (plans/03, plans/09 §2.1).";
      type = types.nullOr (
        types.submodule {
          options = {
            region = mkOption {
              type = types.str;
              example = "eu-central-1";
            };
            subnetIds = mkOption {
              type = types.listOf types.str;
              description = "The subnets of the workers (one for each availability zone).";
            };
            securityGroupIds = mkOption {
              type = types.listOf types.str;
              description = "The security groups of the workers (in: SSH from the coordinator).";
            };
            connect = mkOption {
              type = types.enum [
                "private"
                "public"
              ];
              default = "private";
              description = ''
                The address of a worker for the coordinator: private (the coordinator is in the VPC) or public (the
                coordinator is outside AWS; the subnets must give public addresses).
              '';
            };
            sshRule = mkOption {
              default = null;
              description = ''
                A coordinator outside AWS with a dynamic public address (plans/10 §2.3): before a launch, nixda keeps
                one rule for SSH from its address in this security group of the workers.
              '';
              type = types.nullOr (
                types.submodule {
                  options = {
                    securityGroupId = mkOption { type = types.str; };
                    addressUrl = mkOption {
                      type = types.nullOr types.str;
                      default = null;
                      description = "A URL that returns the public IPv4 address (default https://checkip.amazonaws.com).";
                    };
                  };
                }
              );
            };
            rolesAnywhere = mkOption {
              default = null;
              description = ''
                IAM Roles Anywhere for a coordinator outside AWS (plans/10 §2.2): aws_signing_helper gets short-term
                credentials of the coordinator role with a certificate of the operator. Not in the Nix store: the
                daemon reads the certificate and the key as systemd credentials.
              '';
              type = types.nullOr (
                types.submodule {
                  options = {
                    certificateFile = mkOption { type = types.str; };
                    privateKeyFile = mkOption { type = types.str; };
                    trustAnchorArn = mkOption { type = types.str; };
                    profileArn = mkOption { type = types.str; };
                    roleArn = mkOption { type = types.str; };
                    helper = mkOption {
                      type = types.package;
                      default = pkgs.aws-signing-helper;
                      defaultText = lib.literalExpression "pkgs.aws-signing-helper";
                      description = "The package with bin/aws_signing_helper.";
                    };
                  };
                }
              );
            };
            environmentFile = mkOption {
              type = types.nullOr types.str;
              default = null;
              description = ''
                A file with the credentials for the daemon (AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY), when the
                coordinator has no instance profile. Not in the Nix store. The IAM policy: examples/aws/.
              '';
            };
          };
        }
      );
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
    localBuilds.maxJobs = mkOption {
      type = types.either types.ints.unsigned (types.enum [ "auto" ]);
      default = 0;
      description = ''
        max-jobs of the Nix daemon of this host. 0: every build goes to nixda. More than 0: a hybrid host (plans/10
        §2.1); the host builds what no pool takes (for example the builds of other systems with binfmt, or the
        builds without a feature of requireAnyFeature), and also all builds when the nixda daemon does not run.
        "auto": one job for each CPU. The module sets nix.settings.max-jobs with a higher priority than a plain
        definition of the host (mkOverride 90).
      '';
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
    cache = mkOption {
      default = null;
      description = ''
        A binary cache in the region of the workers (plans/13 §2): the hook copies the inputs of each build to it,
        and the workers substitute from it. Upload the worker image of this version first: an older worker image
        refuses the boot data with a cache. The example examples/aws makes the bucket (output cache).
      '';
      type = types.nullOr (
        types.submodule {
          options = {
            writeUrl = mkOption {
              type = types.str;
              example = "s3://nixda-c-cache-123456789012?region=eu-central-1";
              description = "The store URL for nix copy of the hook (as root, with the AWS credentials of nixda).";
            };
            readUrl = mkOption {
              type = types.str;
              example = "https://nixda-c-cache-123456789012.s3.eu-central-1.amazonaws.com";
              description = "The URL of the workers (HTTP, without credentials).";
            };
            publicKey = mkOption {
              type = types.str;
              description = "The public key of signingKeyFile (nix key convert-secret-to-public).";
            };
            upstream = mkOption {
              type = types.listOf types.str;
              default = [ "https://cache.nixos.org" ];
              description = "The hook does not copy the paths that these caches have (the workers substitute them).";
            };
          };
        }
      );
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
    assertions = [
      {
        assertion = ra == null || cfg.providers.aws.environmentFile == null;
        message = "services.nixda.providers.aws: set rolesAnywhere or environmentFile, not both.";
      }
      {
        assertion = lib.all (p: p.provider != "aws") cfg.pools || (cfg.providers.aws != null && cfg.sshPublicKey != null);
        message = "services.nixda: a pool of the provider aws needs providers.aws and sshPublicKey.";
      }
      {
        assertion = lib.all (p: p.provider != "aws" || (p.imageId == null) != (p.imageTag == null)) cfg.pools;
        message = "services.nixda: set exactly one of imageId and imageTag in each pool of the provider aws.";
      }
      {
        assertion =
          localPools == [ ]
          || cfg.localBuilds.maxJobs == "auto"
          || cfg.localBuilds.maxJobs >= (lib.head localPools).maxJobs;
        message = ''
          services.nixda: a pool of the provider local needs localBuilds.maxJobs (the slots of one connection to
          nix-daemon) of at least its maxJobs (plans/12 §2.2).
        '';
      }
    ];
    environment.systemPackages = [ cfg.package ] ++ lib.optional (cfg.providers.aws != null) nixdaAws;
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
      # Before a plain max-jobs of the host (many base configurations set "auto"): this one decides the mode.
      max-jobs = lib.mkOverride 90 cfg.localBuilds.maxJobs;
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
    }
    # The builds of the pool local are builds of nix-daemon, not of the hook: nix-daemon signs them (plans/12 §2.2).
    // lib.optionalAttrs (localPools != [ ]) { secret-key-files = [ cfg.signingKeyFile ]; };

    systemd.services.nixda = {
      description = "nixda daemon";
      wantedBy = [ "multi-user.target" ];
      after = [ "network-online.target" ];
      wants = [ "network-online.target" ];
      restartTriggers = [ config.environment.etc."nixda/config.json".source ];
      # sh: the AWS SDK runs credential_process with sh -c.
      path = lib.optional (ra != null) pkgs.bash;
      environment = awsEnv // lib.optionalAttrs (ra != null) {
        NIXDA_RA_CERT = "%d/ra-cert";
        NIXDA_RA_KEY = "%d/ra-key";
      };
      serviceConfig = {
        ExecStart = "${cfg.package}/bin/nixda serve --config /etc/nixda/config.json";
        LoadCredential = [
          "worker-key:${cfg.sshKeyFile}"
        ]
        ++ lib.optionals (ra != null) [
          "ra-cert:${ra.certificateFile}"
          "ra-key:${ra.privateKeyFile}"
        ];
        EnvironmentFile = lib.mkIf (
          cfg.providers.aws != null && cfg.providers.aws.environmentFile != null
        ) cfg.providers.aws.environmentFile;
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
