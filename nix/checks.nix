{ self, ... }:
{
  perSystem =
    { pkgs, config, ... }:
    let
      go = pkgs.go_1_27;
      src = pkgs.lib.fileset.toSource {
        root = ../.;
        fileset = pkgs.lib.fileset.unions [
          ../go.mod
          ../go.sum
          ../cmd
          ../internal
          ../.golangci.yml
        ];
      };
      # The Go dependencies (the AWS SDK) of the package, for the checks without network.
      vendor = config.packages.nixda.goModules;
      # A check that runs a command on the Go source, with the Go caches in the build directory.
      goCheck =
        name: inputs: script:
        pkgs.runCommand name { nativeBuildInputs = [ go ] ++ inputs; } ''
          export HOME=$TMPDIR GOCACHE=$TMPDIR/go-build GOPATH=$TMPDIR/go GOLANGCI_LINT_CACHE=$TMPDIR/lint
          export CGO_ENABLED=0 GOFLAGS=-mod=vendor GOTOOLCHAIN=local
          cp -r ${src} src && chmod -R u+w src && cd src
          cp -r ${vendor} vendor && chmod -R u+w vendor
          ${script}
          touch $out
        '';
    in
    {
      checks = {
        nixda = config.packages.nixda;
        go-test = goCheck "go-test" [ ] ''
          go vet ./...
          go test ./...
          # A short run of each fuzz target (the corpus in testdata/fuzz runs in go test).
          go test -run XXX -fuzz '^FuzzReader$' -fuzztime 10s ./internal/nixwire
          go test -run XXX -fuzz '^FuzzHookInput$' -fuzztime 10s ./internal/hook
        '';
        golangci-lint = goCheck "golangci-lint" [ pkgs.golangci-lint ] ''
          golangci-lint run ./...
        '';
        # The VM tests of plans/07 level B (ADR-0005: the Nix daemon runs them).
        basic = pkgs.testers.runNixOSTest (import ./tests/basic.nix { inherit pkgs self; });
        worker-lost = pkgs.testers.runNixOSTest (import ./tests/worker-lost.nix { inherit pkgs self; });
        dead-man = pkgs.testers.runNixOSTest (import ./tests/dead-man.nix { inherit pkgs self; });
        aws-worker = pkgs.testers.runNixOSTest (import ./tests/aws-worker.nix { inherit pkgs self; });
        # The worker system on AWS: an evaluation check (the image has 2.5 GB; S-2 checked its boot).
        worker-aws =
          let
            c = self.nixosConfigurations.worker-aws.config;
          in
          assert !c.virtualisation.amazon-init.enable;
          assert !c.services.amazon-ssm-agent.enable;
          assert c.services.nixda-worker.cloud.enable && c.services.nixda-worker.deadMan.enable;
          assert c.services.openssh.settings.AllowUsers == [ "nixda" ];
          pkgs.runCommand "worker-aws-eval" { } "echo ${
            builtins.unsafeDiscardStringContext c.system.build.toplevel.drvPath
          } > $out";
        gofmt = goCheck "gofmt" [ ] ''
          bad=$(gofmt -l cmd internal)
          if [ -n "$bad" ]; then echo "not formatted: $bad"; exit 1; fi
        '';
      };
    };
}
