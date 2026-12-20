# The worker system on AWS (plans/04 §3 option A, plans/09 §2.2): the Amazon image of nixpkgs (raw, UEFI; S-2) with a
# cloud worker. The boot data (user data) has the private host key of the worker, so nothing may execute it.
# Image: nix build .#worker-image-aws
{ modulesPath, lib, ... }:
{
  imports = [ "${modulesPath}/../maintainers/scripts/ec2/amazon-image.nix" ];

  ec2.efi = true;
  amazonImage.format = "raw";
  # The 4 GiB root file system of nixos-26.11 has 245760 inodes; the worker system needs about 249000. An EC2 worker
  # gets its own volume size (pool option volumeSize); the upload does not send the blocks of zeros.
  virtualisation.diskSize = 8 * 1024;
  system.stateVersion = "26.05";

  # amazon-init executes the user data (a shell script, or a NixOS configuration with nixos-rebuild). The user data of
  # nixda is the boot data: nixda worker boot reads it.
  virtualisation.amazon-init.enable = false;
  # A worker has no AWS role (03 §2) and no agent of the operator.
  services.amazon-ssm-agent.enable = lib.mkForce false;

  services.nixda-worker = {
    enable = true;
    cloud.enable = true;
  };
  nix.settings.experimental-features = [ "nix-command" ];
}
