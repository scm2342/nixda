# The level C tests on AWS (plans/09 §3): the development coordinator and the test builds. Not part of check:
# aws-e2e (devshell) builds them with nix build .#legacyPackages.x86_64-linux.e2e.<name>.
{ self, inputs, ... }:
{
  flake.nixosConfigurations.dev-coordinator = inputs.nixpkgs.lib.nixosSystem {
    modules = [
      { nixpkgs.hostPlatform = "x86_64-linux"; }
      self.nixosModules.nixda
      ./e2e/coordinator.nix
    ];
  };
  # The coordinator of the exit test on EC2 (plans/09 §3.3).
  flake.nixosConfigurations.ec2-coordinator = inputs.nixpkgs.lib.nixosSystem {
    modules = [
      { nixpkgs.hostPlatform = "x86_64-linux"; }
      self.nixosModules.nixda
      ./e2e/coordinator-ec2.nix
    ];
  };
  perSystem =
    { system, pkgs, lib, ... }:
    {
      legacyPackages.e2e = lib.optionalAttrs (system == "x86_64-linux") (
        let
          coord = self.nixosConfigurations.dev-coordinator.config;
        in
        {
          coordinator-vm = coord.system.build.vm;
          # The config of the VM without the values of the run (aws-e2e merges runtime.json for the host commands).
          coordinator-config = coord.environment.etc."nixda/config.json".source;
          coordinator-ec2 = self.nixosConfigurations.ec2-coordinator.config.system.build.toplevel;
          coordinator-ec2-config = self.nixosConfigurations.ec2-coordinator.config.environment.etc."nixda/config.json".source;
          quick = import ./e2e/test.nix {
            inherit pkgs;
            sleep = 0;
          };
          long = import ./e2e/test.nix {
            inherit pkgs;
            sleep = 300;
          };
        }
      );
    };
}
