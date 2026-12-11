# Spike S-3: a small NixOS system for EC2, as a stand-in for the worker system (04 §1).
# Option B: the official NixOS AMI (legacy BIOS) gets this system with `nix copy` and switch-to-configuration.
# Option C: nixos-anywhere installs it on Debian (with disko.nix and ec2.efi = true).
# root gets the SSH key of the key pair from the metadata service (the EC2 module of nixpkgs).
{ modulesPath, pkgs, ... }:
{
  imports = [ "${modulesPath}/virtualisation/amazon-image.nix" ];
  system.stateVersion = "26.05";
  networking.hostName = "nixda-s3";
  nix.settings.experimental-features = [ "nix-command" "flakes" ];

  # The second limit: off after 40 minutes in any case (InstanceInitiatedShutdownBehavior = terminate).
  systemd.services.s3-deadline = {
    wantedBy = [ "multi-user.target" ];
    serviceConfig.Type = "oneshot";
    serviceConfig.RemainAfterExit = true;
    script = "${pkgs.systemd}/bin/shutdown -h +40 'S-3 deadline'";
  };
}
