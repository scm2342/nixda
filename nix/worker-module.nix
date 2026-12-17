# The NixOS module of a worker (plans/04 §1, plans/08 §2): the user nixda for the coordinator (a trusted user of the
# nix-daemon of the worker), the checks of nixda worker, and the network isolation of the builds.
{
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.services.nixda-worker;
  inherit (lib) mkOption mkEnableOption types;
  workerConfig = {
    heartbeatFile = "/var/lib/nixda-worker/heartbeat";
    inherit (cfg.deadMan) heartbeatMaxAge;
    deadMan = cfg.deadMan.enable;
  }
  // lib.optionalAttrs (cfg.deadMan.hardDeadline != null) { inherit (cfg.deadMan) hardDeadline; }
  // lib.optionalAttrs cfg.cloud.enable {
    cloud = {
      inherit (cfg.cloud) metadataEndpoint;
      authorizedKeysFile = "/run/nixda-worker/authorized_keys";
      nixConfFile = "/run/nixda-worker/nix.conf";
    };
  };
in
{
  options.services.nixda-worker = {
    enable = mkEnableOption "a nixda worker";
    package = mkOption { type = types.package; };
    coordinatorKeys = mkOption {
      type = types.listOf types.str;
      default = [ ];
      description = "The public SSH keys of the coordinators (a cloud worker gets the key in the boot data).";
    };
    cloud = {
      enable = mkEnableOption ''
        a cloud worker (plans/09 §2.2): nixda worker boot reads the boot data from the metadata service (the host
        key, the key of the coordinator, max-jobs, cores, the dead-man settings), and nixda worker spot-watch gives
        the spot events to the heartbeat'';
      metadataEndpoint = mkOption {
        type = types.str;
        default = "http://169.254.169.254";
        description = "The metadata service (IMDSv2). The VM tests use a fake service.";
      };
    };
    deadMan = {
      enable = mkOption {
        type = types.bool;
        default = false;
        description = ''
          Shut down without a heartbeat of the coordinator. On for cloud workers; off for static hosts, because a free
          static host gets no heartbeat (plans/08 §4).
        '';
      };
      heartbeatMaxAge = mkOption {
        type = types.str;
        default = "15m";
      };
      hardDeadline = mkOption {
        type = types.nullOr types.str;
        default = null;
        description = "A time (RFC 3339): the worker shuts down at this time.";
      };
    };
    isolation = {
      enable = mkOption {
        type = types.bool;
        default = true;
        description = ''
          The build users (fixed-output derivations have the network) cannot reach private, link-local and loopback
          networks: not the metadata service, not the VPC (plans/02 §7.2). Port 53 (DNS) is open: the resolver of the
          host is often on such an address.
        '';
      };
      blockedIPv4 = mkOption {
        type = types.listOf types.str;
        default = [
          "10.0.0.0/8"
          "172.16.0.0/12"
          "192.168.0.0/16"
          "100.64.0.0/10"
          "169.254.0.0/16"
          "127.0.0.0/8"
        ];
      };
      blockedIPv6 = mkOption {
        type = types.listOf types.str;
        default = [
          "fc00::/7"
          "fe80::/10"
          "::1/128"
          "fd00:ec2::254/128"
          # The documentation prefix (RFC 3849): no route on the internet, the network of the VM tests.
          "2001:db8::/32"
        ];
        description = ''
          IPv6 networks that the build users cannot reach. A VPC with IPv6 has global addresses: add the IPv6 CIDR
          of the VPC here (plans/03 §5).
        '';
      };
    };
  };

  config = lib.mkIf cfg.enable (
    lib.mkMerge [
      {
        environment.systemPackages = [ cfg.package ];
        environment.etc."nixda/worker.json".text = builtins.toJSON workerConfig;

        users.groups.nixda = { };
        users.users.nixda = {
          isSystemUser = true;
          group = "nixda";
          useDefaultShell = true;
          home = "/var/lib/nixda-worker";
      # nixda worker journal (the MCP server of the coordinator reads the journal through SSH; IDEA-0007).
      extraGroups = [ "systemd-journal" ];
          openssh.authorizedKeys.keys = cfg.coordinatorKeys;
        };
        systemd.tmpfiles.rules = [ "d /var/lib/nixda-worker 0755 nixda nixda -" ];

        services.openssh = {
          enable = true;
          settings = {
            PasswordAuthentication = false;
            KbdInteractiveAuthentication = false;
            AllowUsers = [ "nixda" ];
          };
        };

        nix.settings = {
          trusted-users = [ "nixda" ];
          sandbox = true;
        };

        systemd.services.nixda-worker = {
          description = "nixda worker checks (dead-man)";
          wantedBy = [ "multi-user.target" ];
          after = lib.optional cfg.cloud.enable "nixda-worker-boot.service";
          restartTriggers = [ config.environment.etc."nixda/worker.json".source ];
          path = [ config.systemd.package ];
          serviceConfig = {
            ExecStart = "${cfg.package}/bin/nixda worker run --config /etc/nixda/worker.json";
            Restart = "always";
            RestartSec = 5;
          };
        };

        networking.nftables.enable = lib.mkIf cfg.isolation.enable true;
        networking.nftables.tables.nixda-isolation = lib.mkIf cfg.isolation.enable {
          family = "inet";
          content = ''
            chain output {
              type filter hook output priority 0; policy accept;
              # DNS: fixed-output derivations use the resolver of the host (on AWS 10.x.0.2 or 169.254.169.253).
              meta skgid nixbld meta l4proto { tcp, udp } th dport 53 accept
              meta skgid nixbld ip daddr { ${lib.concatStringsSep ", " cfg.isolation.blockedIPv4} } counter drop
              meta skgid nixbld ip6 daddr { ${lib.concatStringsSep ", " cfg.isolation.blockedIPv6} } counter drop
            }
          '';
        };
      }
      (lib.mkIf cfg.cloud.enable {
        # Without boot data the worker cannot be used: the dead-man check shuts it down (no heartbeat). The boot data
        # sets the values of the coordinator.
        services.nixda-worker.deadMan = {
          enable = lib.mkDefault true;
          heartbeatMaxAge = lib.mkDefault "10m";
        };
        services.openssh.hostKeys = [
          {
            path = "/etc/ssh/ssh_host_ed25519_key";
            type = "ed25519";
          }
        ];
        services.openssh.authorizedKeysFiles = [ "/run/nixda-worker/authorized_keys" ];
        nix.extraOptions = "!include /run/nixda-worker/nix.conf";

        systemd.services.nixda-worker-boot = {
          description = "nixda worker: the boot data from the metadata service";
          wantedBy = [ "multi-user.target" ];
          requiredBy = [ "sshd.service" ];
          before = [
            "sshd.service"
            "sshd-keygen.service"
            "nix-daemon.service"
          ];
          after = [ "network-online.target" ];
          wants = [ "network-online.target" ];
          serviceConfig = {
            Type = "oneshot";
            RemainAfterExit = true;
            ExecStart = "${cfg.package}/bin/nixda worker boot --config /etc/nixda/worker.json";
          };
        };
        systemd.services.nixda-worker-spot = {
          description = "nixda worker: the spot events of the metadata service";
          wantedBy = [ "multi-user.target" ];
          after = [ "nixda-worker-boot.service" ];
          serviceConfig = {
            ExecStart = "${cfg.package}/bin/nixda worker spot-watch --config /etc/nixda/worker.json";
            Restart = "always";
            RestartSec = 5;
          };
        };
      })
    ]
  );
}
