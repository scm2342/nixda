# Spike S-2: a small NixOS Amazon image (raw, UEFI), as the prepared worker image of 04 §3 (option A).
# It writes the boot times to the serial console when sshd is active, then it switches itself off
# (InstanceInitiatedShutdownBehavior=terminate). No SSH key, no open port: the console is the only output.
# nix build .#legacyPackages.x86_64-linux.spikes.s2-image
{ modulesPath, pkgs, ... }:
{
  imports = [ "${modulesPath}/../maintainers/scripts/ec2/amazon-image.nix" ];

  ec2.efi = true;
  amazonImage.format = "raw";
  system.stateVersion = "26.05";

  # The second limit: off after 20 minutes in any case.
  systemd.services.s2-deadline = {
    wantedBy = [ "multi-user.target" ];
    serviceConfig.Type = "oneshot";
    script = "${pkgs.systemd}/bin/shutdown -h +20 'S-2 deadline'";
  };

  systemd.services.s2-ready = {
    wantedBy = [ "multi-user.target" ];
    after = [ "sshd.service" "network-online.target" ];
    wants = [ "network-online.target" ];
    path = [ pkgs.coreutils pkgs.systemd pkgs.gnused ];
    serviceConfig.Type = "oneshot";
    script = ''
      out() { sed -u 's/^/S2 /' > /dev/ttyS0; }
      echo "READY date=$(date -u +%FT%T.%3NZ) uptime=$(cut -d' ' -f1 /proc/uptime) sshd=$(systemctl is-active sshd)" | out
      # systemd-analyze works only when the boot is complete.
      for _ in $(seq 1 30); do systemd-analyze 2>/dev/null | out && break; sleep 2; done
      systemd-analyze blame 2>/dev/null | head -n 12 | out
      ls -l /dev/kvm 2>&1 | out
      echo "S2-DONE" | out
      sleep 15
      systemctl poweroff
    '';
  };
}
