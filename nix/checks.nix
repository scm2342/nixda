{ self, inputs, ... }:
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
      tutorialCheck =
        name: doc: marker: file: modules:
        let
          c =
            (inputs.nixpkgs.lib.nixosSystem {
              modules = [
                { nixpkgs.hostPlatform = "x86_64-linux"; }
                self.nixosModules.nixda
                file
              ]
              ++ modules;
            }).config;
        in
        assert c.services.nixda.pools != [ ];
        assert builtins.elem 5000 c.networking.firewall.allowedTCPPorts;
        assert c.nix.settings.max-jobs == c.services.nixda.localBuilds.maxJobs;
        pkgs.runCommand name
          {
            nativeBuildInputs = [
              pkgs.jq
              pkgs.openssh
            ];
          }
          ''
            awk '/^# ${marker}/,/^```$/' ${doc} | sed '1d;$d' > block.nix
            grep -v '^#' ${file} > file.nix
            diff -u file.nix block.nix
            echo ${builtins.unsafeDiscardStringContext c.system.build.toplevel.drvPath}
            ssh-keygen -q -t ed25519 -N "" -f key
            jq --arg key "$(cat key.pub)" '.sshPublicKey = $key' \
              ${c.environment.etc."nixda/config.json".source} > config.json
            ${config.packages.nixda}/bin/nixda config check --config config.json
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
        hybrid = pkgs.testers.runNixOSTest (import ./tests/hybrid.nix { inherit pkgs self; });
        local-first = pkgs.testers.runNixOSTest (import ./tests/local-first.nix { inherit pkgs self; });
        roles-anywhere = pkgs.testers.runNixOSTest (import ./tests/roles-anywhere.nix { inherit pkgs self; });
        aws-worker = pkgs.testers.runNixOSTest (import ./tests/aws-worker.nix { inherit pkgs self; });
        cache = pkgs.testers.runNixOSTest (import ./tests/cache.nix { inherit pkgs self; });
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
        # The image of the worker builds (nixos-26.11: the 4 GiB root file system had too few inodes).
        worker-image-aws = self.packages.x86_64-linux.worker-image-aws;
        # The module of the coordinator with a pool of the provider aws: nixda checks the generated config.json.
        module-aws =
          let
            sys = inputs.nixpkgs.lib.nixosSystem {
              modules = [
                self.nixosModules.nixda
                {
                  nixpkgs.hostPlatform = pkgs.stdenv.hostPlatform.system;
                  boot.loader.grub.enable = false;
                  fileSystems."/" = {
                    device = "none";
                    fsType = "tmpfs";
                  };
                  system.stateVersion = "26.05";
                  services.nixda = {
                    enable = true;
                    coordinatorId = "check";
                    signingKeyFile = "/run/secrets/signing";
                    sshKeyFile = "/run/secrets/worker-key";
                    sshPublicKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIF0000000000000000000000000000000000000000000 nixda";
                    limits = {
                      maxVcpus = 64;
                      maxInstanceHoursPerDay = 50;
                    };
                    providers.aws = {
                      region = "eu-central-1";
                      subnetIds = [ "subnet-a" ];
                      securityGroupIds = [ "sg-1" ];
                      connect = "public";
                      sshRule.securityGroupId = "sg-1";
                      environmentFile = "/run/secrets/aws";
                    };
                    pools = [
                      {
                        name = "x86-kvm";
                        provider = "aws";
                        features = [ "kvm" ];
                        instanceTypes = [
                          "m8i.2xlarge"
                          "c8i.2xlarge"
                        ];
                        imageTag = "worker";
                        maxWorkers = 2;
                        maxJobs = 4;
                      }
                    ];
                  };
                }
              ];
            };
            c = sys.config;
          in
          assert c.systemd.services.nixda.serviceConfig.EnvironmentFile == "/run/secrets/aws";
          pkgs.runCommand "module-aws" { nativeBuildInputs = [ pkgs.jq ]; } ''
            cfg=${c.environment.etc."nixda/config.json".source}
            jq -e '.providers.aws.sshRule == {securityGroupId: "sg-1"}' $cfg
            ${config.packages.nixda}/bin/nixda config check --config $cfg > $out
          '';
        # The OpenTofu example and the IAM policy of the coordinator (examples/aws/).
        aws-example =
          pkgs.runCommand "aws-example"
            {
              nativeBuildInputs = [
                (pkgs.opentofu.withPlugins (p: [ p.hashicorp_aws ]))
                pkgs.jq
              ];
            }
            ''
              cp -r ${../examples/aws} aws && chmod -R u+w aws && cd aws
              export HOME=$TMPDIR TF_IN_AUTOMATION=1
              tofu init -backend=false -input=false
              tofu validate
              tofu test
              sed -e 's/''${region}/eu-central-1/g' -e 's/''${account}/123456789012/g' -e 's/''${coordinator}/c/g' \
                coordinator-policy.json.tftpl | jq -e '.Statement | length > 10'
              touch $out
            '';
        # The coordinators of the tutorials: the code block of the tutorial is the file in examples/, the system
        # evaluates, and nixda accepts its config.json (with a real public key).
        tutorial-aws = tutorialCheck "tutorial-aws" ../docs/tutorial-aws.md "coordinator.nix"
          ../examples/aws/coordinator.nix
          [ "${inputs.nixpkgs}/nixos/modules/virtualisation/amazon-image.nix" ];
        tutorial-home = tutorialCheck "tutorial-home" ../docs/tutorial-home.md "nixda.nix" ../examples/home/coordinator.nix [
          {
            # A host configuration that sets max-jobs itself (as the base modules of many configurations do).
            nix.settings.max-jobs = "auto";
            system.stateVersion = "26.05";
            boot.loader.grub.enable = false;
            fileSystems."/" = {
              device = "none";
              fsType = "tmpfs";
            };
          }
        ];
        # The level C harness (plans/09 §3): shellcheck, and the config of the development coordinator with
        # placeholder values of a run.
        aws-e2e =
          pkgs.runCommand "aws-e2e"
            {
              nativeBuildInputs = [
                pkgs.shellcheck
                pkgs.jq
                pkgs.openssh
              ];
            }
            ''
              shellcheck ${./e2e/aws-e2e.sh}
              ssh-keygen -q -t ed25519 -N "" -f key
              jq -n --arg key "$(cat key.pub)" \
                '{sshPublicKey: $key, providers: {aws: {subnetIds: ["subnet-0"], securityGroupIds: ["sg-0"]}}}' > rt.json
              jq -s '.[0] * .[1]' ${
                self.nixosConfigurations.dev-coordinator.config.environment.etc."nixda/config.json".source
              } rt.json > config.json
              ${config.packages.nixda}/bin/nixda config check --config config.json
              jq -s '.[0] * .[1]' ${
                self.nixosConfigurations.ec2-coordinator.config.environment.etc."nixda/config.json".source
              } rt.json > config-ec2.json
              ${config.packages.nixda}/bin/nixda config check --config config-ec2.json
              touch $out
            '';
        # nixda-coordinator (plans/11 §2.2) with a fake aws and a fake ssh.
        nixda-coordinator =
          pkgs.runCommand "nixda-coordinator"
            {
              nativeBuildInputs = [
                pkgs.shellcheck
                pkgs.jq
              ];
            }
            ''
              shellcheck ${./coordinator/nixda-coordinator.sh} ${./coordinator/test.sh}
              bash ${./coordinator/test.sh} ${./coordinator/nixda-coordinator.sh}
              touch $out
            '';
        gofmt = goCheck "gofmt" [ ] ''
          bad=$(gofmt -l cmd internal)
          if [ -n "$bad" ]; then echo "not formatted: $bad"; exit 1; fi
        '';
      };
    };
}
