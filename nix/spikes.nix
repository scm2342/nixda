# Spikes of Phase 0 (plans/05): not part of check. vm-test does not see them; build them with
# nix build .#legacyPackages.<system>.spikes.<name>
{ ... }:
{
  perSystem =
    { pkgs, ... }:
    let
      s4hook = (pkgs.buildGoModule.override { go = pkgs.go_1_27; }) {
        pname = "s4-hook";
        version = "0";
        src = ../spikes/s4-build-hook;
        vendorHash = null;
        env.CGO_ENABLED = 0;
      };
    in
    {
      legacyPackages.spikes = {
        # S-4: the build hook as a decision proxy in front of `nix __build-remote` (plans/05).
        s4-build-hook = pkgs.testers.runNixOSTest (import ./tests/spike-s4-build-hook.nix { inherit pkgs s4hook; });
        # The source of the pinned Nix, to read the build hook protocol (S-4).
        nix-src = pkgs.nix.src;
        nix-version = pkgs.writeText "nix-version" pkgs.nix.version;
      };
    };
}
