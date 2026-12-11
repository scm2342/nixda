{ self, inputs, ... }:
{
  # The worker system on AWS and its image (plans/09 step d).
  flake.nixosConfigurations.worker-aws = inputs.nixpkgs.lib.nixosSystem {
    modules = [
      { nixpkgs.hostPlatform = "x86_64-linux"; }
      self.nixosModules.nixda-worker
      ./worker-aws.nix
    ];
  };
  perSystem =
    { system, lib, ... }:
    {
      packages = lib.optionalAttrs (system == "x86_64-linux") {
        worker-image-aws = self.nixosConfigurations.worker-aws.config.system.build.amazonImage;
      };
    };
  flake.nixosModules = {
    # The coordinator (services.nixda) and the worker (services.nixda-worker). The default package is the one of
    # this flake.
    nixda =
      { pkgs, lib, ... }:
      {
        imports = [ ./module.nix ];
        services.nixda.package = lib.mkDefault self.packages.${pkgs.stdenv.hostPlatform.system}.nixda;
      };
    nixda-worker =
      { pkgs, lib, ... }:
      {
        imports = [ ./worker-module.nix ];
        services.nixda-worker.package = lib.mkDefault self.packages.${pkgs.stdenv.hostPlatform.system}.nixda;
      };
  };
}
