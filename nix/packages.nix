{ ... }:
{
  perSystem =
    { pkgs, config, ... }:
    let
      buildGoModule = pkgs.buildGoModule.override { go = pkgs.go_1_27; };
    in
    {
      # VERSION is the next release; development builds are <VERSION>-dev.
      packages.nixda = pkgs.callPackage ./nixda.nix {
        inherit buildGoModule;
        version = "${pkgs.lib.fileContents ../VERSION}-dev";
      };
      packages.default = config.packages.nixda;
    };
}
