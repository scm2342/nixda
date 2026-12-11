# Spike S-3, option C: the disk of the worker on Nitro (NVMe). BIOS and UEFI (the boot mode of the Debian AMI is
# not set; the instance type decides). The labels are the labels of the EC2 module (nixos, ESP), so the file
# systems come from that module and not from disko.
{ lib, ... }:
{
  ec2.efi = true;
  disko.enableConfig = false;
  boot.loader.grub.device = lib.mkForce "/dev/nvme0n1";
  disko.devices.disk.main = {
    type = "disk";
    device = "/dev/nvme0n1";
    content = {
      type = "gpt";
      partitions = {
        bios = { size = "1M"; type = "EF02"; };
        esp = {
          size = "512M";
          type = "EF00";
          content = { type = "filesystem"; format = "vfat"; extraArgs = [ "-n" "ESP" ]; mountpoint = "/boot"; };
        };
        root = {
          size = "100%";
          content = { type = "filesystem"; format = "ext4"; extraArgs = [ "-L" "nixos" ]; mountpoint = "/"; };
        };
      };
    };
  };
}
