# Spikes of Phase 0 (plans/05): not part of check. vm-test does not see them; build them with
# nix build .#legacyPackages.<system>.spikes.<name>
{ inputs, ... }:
{
  perSystem =
    { pkgs, config, ... }:
    let
      s4hook = (pkgs.buildGoModule.override { go = pkgs.go_1_27; }) {
        pname = "s4-hook";
        version = "0";
        src = ../spikes/s4-build-hook;
        vendorHash = null;
        env.CGO_ENABLED = 0;
      };
      s3c = inputs.nixpkgs.lib.nixosSystem {
        inherit (pkgs.stdenv.hostPlatform) system;
        modules = [
          "${pkgs.disko.src}/module.nix"
          ../spikes/s3-install/system.nix
          ../spikes/s3-install/disko.nix
        ];
      };
    in
    {
      legacyPackages.spikes = {
        # S-4: the build hook as a decision proxy in front of `nix __build-remote` (plans/05).
        s4-build-hook = pkgs.testers.runNixOSTest (import ./tests/spike-s4-build-hook.nix { inherit pkgs s4hook; });
        # The source of the pinned Nix, to read the build hook protocol (S-4).
        nix-src = pkgs.nix.src;
        nix-version = pkgs.writeText "nix-version" pkgs.nix.version;
        # S-2: the prepared image (plans/04 option A), raw with UEFI. Only x86_64.
        s2-image =
          (inputs.nixpkgs.lib.nixosSystem {
            inherit (pkgs.stdenv.hostPlatform) system;
            modules = [ ../spikes/s2-image/image.nix ];
          }).config.system.build.amazonImage;
        # S-2: the same image with legacy BIOS (the console of the UEFI image stays empty on EC2).
        s2-image-bios =
          (inputs.nixpkgs.lib.nixosSystem {
            inherit (pkgs.stdenv.hostPlatform) system;
            modules = [
              ../spikes/s2-image/image.nix
              { ec2.efi = pkgs.lib.mkForce false; }
            ];
          }).config.system.build.amazonImage;
        # S-3: option B (official NixOS AMI, legacy BIOS, then switch) and option C (nixos-anywhere on Debian).
        s3-system-b =
          (inputs.nixpkgs.lib.nixosSystem {
            inherit (pkgs.stdenv.hostPlatform) system;
            modules = [ ../spikes/s3-install/system.nix ];
          }).config.system.build.toplevel;
        s3-system-c = s3c.config.system.build.toplevel;
        s3-disko-c = s3c.config.system.build.diskoScript;
        # S-5: a build of 15 minutes, interrupted by FIS; it prints a tick each second.
        s5-slow = pkgs.runCommand "s5-slow" { } ''
          for i in $(seq 1 900); do echo "tick $i $(date -u +%T)"; sleep 1; done
          touch $out
        '';
        # S-2: boot the image locally with UEFI (OVMF) and an NVMe disk, as on Nitro; $out/serial.log is ttyS0.
        s2-boot =
          pkgs.runCommand "s2-boot"
            {
              nativeBuildInputs = [ pkgs.qemu_kvm ];
              requiredSystemFeatures = [ "kvm" ];
            }
            ''
              mkdir $out
              img=$(echo ${config.legacyPackages.spikes.s2-image}/*.img)
              qemu-img create -q -f qcow2 -F raw -b "$img" disk.qcow2
              timeout 300 qemu-system-x86_64 -machine q35,accel=kvm -cpu host -smp 2 -m 2048 \
                -drive if=pflash,format=raw,readonly=on,file=${pkgs.OVMF.fd}/FV/OVMF.fd \
                -drive file=disk.qcow2,if=none,id=d -device nvme,drive=d,serial=nixda \
                -nic user,model=virtio-net-pci -display none -serial file:$out/serial.log -no-reboot \
                || echo "qemu exit $?" >> $out/serial.log
            '';
      };
    };
}
