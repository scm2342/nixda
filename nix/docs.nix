{ ... }:
{
  perSystem =
    { pkgs, ... }:
    {
      # The presentation (docs/presentation/build.sh): not a package of the flake, so that `check` does not build it.
      legacyPackages.presentation = pkgs.callPackage ./presentation.nix { };
      # The logo (docs/logo/build.sh).
      legacyPackages.logo = pkgs.callPackage ./logo.nix { };
    };
}
