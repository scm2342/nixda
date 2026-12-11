{ ... }:
{
  perSystem =
    { pkgs, ... }:
    {
      devshells.default = {
        # Not "nixda": devshell puts an entry point with this name into PATH, and it would hide the nixda binary.
        name = "nixda-dev";
        packages = with pkgs; [
          go_1_27
          gopls
          gotools
          golangci-lint
          (govulncheck.override { buildGoLatestModule = buildGoModule.override { go = go_1_27; }; })
          awscli2
          nixos-anywhere
          opentofu
        ];
        # Go caches in the project (.cache/, ignored by git). Thus, Go also operates in a sandbox (for example,
        # nono) that does not permit writes to ~/.cache or reads from /tmp.
        env = [
          {
            name = "CGO_ENABLED";
            value = "0";
          }
          {
            name = "GOTOOLCHAIN";
            value = "local";
          }
          {
            name = "GOCACHE";
            eval = "$PRJ_ROOT/.cache/go-build";
          }
          {
            name = "GOPATH";
            eval = "$PRJ_ROOT/.cache/go";
          }
          {
            name = "GOMODCACHE";
            eval = "$PRJ_ROOT/.cache/go-mod";
          }
          {
            name = "GOTMPDIR";
            eval = "$PRJ_ROOT/.cache/go-tmp";
          }
          {
            name = "GOLANGCI_LINT_CACHE";
            eval = "$PRJ_ROOT/.cache/golangci-lint";
          }
          {
            name = "TMPDIR";
            eval = "$PRJ_ROOT/.cache/tmp";
          }
        ];
        devshell.startup.go-cache-dirs.text = ''
          mkdir -p "$PRJ_ROOT/.cache/go-build" "$PRJ_ROOT/.cache/go-mod" "$PRJ_ROOT/.cache/go-tmp" "$PRJ_ROOT/.cache/tmp"
        '';
        commands = [
          {
            name = "check";
            help = "run all checks (nix flake check); at most $NIXDA_CHECK_JOBS (6) builds at once";
            command = ''
              nix flake check -L --max-jobs "''${NIXDA_CHECK_JOBS:-6}" "$@"
            '';
          }
          {
            name = "vm-test";
            help = "run one VM test: vm-test <name>";
            command = ''
              test="$1"; shift
              sys=$(nix config show system)
              nix build -L ".#checks.$sys.$test" "$@"
            '';
          }
          {
            name = "aws-e2e";
            help = "the level C tests on AWS (plans/09 §3): aws-e2e prepare|selftest|run|check|cleanup|ssh";
            command = ''exec "$PRJ_ROOT/nix/e2e/aws-e2e.sh" "$@"'';
          }
        ];
      };
    };
}
