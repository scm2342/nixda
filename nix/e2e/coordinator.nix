# The development coordinator of the level C tests on the host of the operator (plans/09 §3.1): a QEMU VM. aws-e2e
# writes the values of the run into a host directory ($NIXDA_E2E_DIR, shared as /mnt/e2e).
{ lib, modulesPath, ... }:
{
  imports = [
    "${modulesPath}/virtualisation/qemu-vm.nix"
    ./coordinator-common.nix
  ];

  networking.hostName = "nixda-dev";
  nixda-e2e.source = "/mnt/e2e";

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

  # Outside AWS: the workers have public addresses; the credentials of the profile nixda-coordinator.
  services.nixda.providers.aws = {
    connect = "public";
    environmentFile = "/run/e2e/aws.env";
  };
  services.openssh.authorizedKeysFiles = lib.mkForce [ "/run/e2e/authorized_keys/%u" ];
}
