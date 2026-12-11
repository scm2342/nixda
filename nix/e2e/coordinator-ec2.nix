# The coordinator of the exit test of Phase 2 on EC2 (plans/09 §3.3): the instance of the OpenTofu example
# (examples/aws) with the official NixOS AMI; aws-e2e copies this system to it and switches (S-3 option B). The
# credentials come from the instance profile; the workers are in the VPC of the example (connect = private).
# aws-e2e copies the values of the run to /var/lib/nixda-e2e (root only).
{ lib, modulesPath, ... }:
{
  imports = [
    "${modulesPath}/virtualisation/amazon-image.nix"
    ./coordinator-common.nix
  ];

  networking.hostName = "nixda-dev";
  nixda-e2e.source = "/var/lib/nixda-e2e";
  services.nixda.providers.aws.connect = "private";
  # Nothing executes user data.
  virtualisation.amazon-init.enable = false;
  # root: also the key pair of the instance (the EC2 module writes it to /root/.ssh/authorized_keys). Thus, a fault in
  # e2e-setup does not lock out the operator.
  services.openssh.authorizedKeysFiles = lib.mkForce [
    "/run/e2e/authorized_keys/%u"
    "%h/.ssh/authorized_keys"
  ];
}
