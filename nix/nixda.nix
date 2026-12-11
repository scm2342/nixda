# The nixda binary (ADR-0004): static, without cgo. No Go dependencies outside the standard library (vendorHash null).
{
  lib,
  buildGoModule,
  version ? "dev",
}:
buildGoModule {
  pname = "nixda";
  inherit version;
  src = lib.fileset.toSource {
    root = ../.;
    fileset = lib.fileset.unions [
      ../go.mod
      ../cmd
      ../internal
    ];
  };
  vendorHash = null;
  subPackages = [ "cmd/nixda" ];
  env.CGO_ENABLED = 0;
  ldflags = [
    "-s"
    "-w"
    "-X main.Version=${version}"
  ];
  # The unit tests run in the check go-test (all packages), not here.
  doCheck = false;
  meta = {
    description = "Nix remote builder and store that runs the builds on cloud VMs";
    mainProgram = "nixda";
  };
}
