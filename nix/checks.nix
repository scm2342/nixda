{ ... }:
{
  perSystem =
    { pkgs, config, ... }:
    let
      go = pkgs.go_1_27;
      src = pkgs.lib.fileset.toSource {
        root = ../.;
        fileset = pkgs.lib.fileset.unions [
          ../go.mod
          ../cmd
          ../internal
          ../.golangci.yml
        ];
      };
      # A check that runs a command on the Go source, with the Go caches in the build directory.
      goCheck =
        name: inputs: script:
        pkgs.runCommand name { nativeBuildInputs = [ go ] ++ inputs; } ''
          export HOME=$TMPDIR GOCACHE=$TMPDIR/go-build GOPATH=$TMPDIR/go GOLANGCI_LINT_CACHE=$TMPDIR/lint
          export CGO_ENABLED=0 GOFLAGS=-mod=mod GOTOOLCHAIN=local
          cp -r ${src} src && chmod -R u+w src && cd src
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
        gofmt = goCheck "gofmt" [ ] ''
          bad=$(gofmt -l .)
          if [ -n "$bad" ]; then echo "not formatted: $bad"; exit 1; fi
        '';
      };
    };
}
