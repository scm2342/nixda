{ self, ... }:
{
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
