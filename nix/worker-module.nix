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
  // lib.optionalAttrs (cfg.deadMan.hardDeadline != null) { inherit (cfg.deadMan) hardDeadline; };
in
{
  options.services.nixda-worker = {
    enable = mkEnableOption "a nixda worker";
    package = mkOption { type = types.package; };
    coordinatorKeys = mkOption {
      type = types.listOf types.str;
      description = "The public SSH keys of the coordinators.";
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
          networks: not the metadata service, not the VPC (plans/02 §7.2).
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

  config = lib.mkIf cfg.enable {
    environment.systemPackages = [ cfg.package ];
    environment.etc."nixda/worker.json".text = builtins.toJSON workerConfig;

    users.groups.nixda = { };
    users.users.nixda = {
      isSystemUser = true;
      group = "nixda";
      useDefaultShell = true;
      home = "/var/lib/nixda-worker";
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
          meta skgid nixbld ip daddr { ${lib.concatStringsSep ", " cfg.isolation.blockedIPv4} } counter drop
          meta skgid nixbld ip6 daddr { ${lib.concatStringsSep ", " cfg.isolation.blockedIPv6} } counter drop
        }
      '';
    };
  };
}
