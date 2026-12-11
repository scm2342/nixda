# The nixda binary (ADR-0004): static, without cgo. The only Go dependency is the AWS SDK (plans/09 §2.1).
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
      ../go.sum
      ../cmd
      ../internal
    ];
  };
  vendorHash = "sha256-NAG87h6CIYwyiXqfMYeuKV/+e0OjvZmOn45IcJU9a1s=";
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
