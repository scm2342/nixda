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
      # Start and stop a coordinator on EC2 that runs only when it is needed (plans/11 §2.2).
      packages.nixda-coordinator = pkgs.writeShellApplication {
        name = "nixda-coordinator";
        runtimeInputs = [
          pkgs.awscli2
          pkgs.openssh
          pkgs.jq
        ];
        text = builtins.readFile ./coordinator/nixda-coordinator.sh;
      };
    };
}
