{
  description = "nixda – a Nix remote builder that runs the builds on cloud VMs";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-26.05";
    flake-parts.url = "github:hercules-ci/flake-parts";
    devshell.url = "github:numtide/devshell";
    devshell.inputs.nixpkgs.follows = "nixpkgs";
  };

  outputs =
    inputs@{ flake-parts, ... }:
    flake-parts.lib.mkFlake { inherit inputs; } {
      systems = [
        "x86_64-linux"
        "aarch64-linux"
      ];
      imports = [
        inputs.devshell.flakeModule
        ./nix/devshells.nix
        ./nix/packages.nix
        ./nix/checks.nix
        ./nix/nixos.nix
        ./nix/e2e.nix
        ./nix/spikes.nix
        ./nix/docs.nix
      ];
    };
}
