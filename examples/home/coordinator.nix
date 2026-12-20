# The coordinator of docs/tutorial-home.md (step 4): a hybrid host outside AWS. Import it into the configuration of
# your host, and replace the values with "…" by the outputs of the OpenTofu example and your keys. The check
# tutorial-home evaluates this file and compares it with the tutorial.
{
  networking.firewall.allowedTCPPorts = [ 5000 ]; # the binary cache (SSH is open already)

  services.nixda = {
    enable = true;
    coordinatorId = "home";
    signingKeyFile = "/var/lib/nixda-secrets/signing.sec";
    sshKeyFile = "/var/lib/nixda-secrets/worker-key";
    sshPublicKey = "ssh-ed25519 AAAA… nixda-workers"; # the content of worker-key.pub

    # The build slots of the host: the pool local below has the same number. The host also builds everything when
    # nixda stops, and the builds for other systems (binfmt).
    localBuilds.maxJobs = 4;

    providers.aws = {
      region = "eu-central-1";
      subnetIds = [ "subnet-…" "subnet-…" "subnet-…" ];
      securityGroupIds = [ "sg-…" ];
      connect = "public"; # the coordinator is outside the VPC: the workers get public addresses
      sshRule.securityGroupId = "sg-…"; # the SSH rule of the workers follows the address of your home connection
      rolesAnywhere = {
        certificateFile = "/var/lib/nixda-secrets/coordinator.crt";
        privateKeyFile = "/var/lib/nixda-secrets/coordinator.key";
        trustAnchorArn = "arn:aws:rolesanywhere:eu-central-1:…:trust-anchor/…";
        profileArn = "arn:aws:rolesanywhere:eu-central-1:…:profile/…";
        roleArn = "arn:aws:iam::…:role/nixda-home-coordinator";
      };
    };

    pools = [
      {
        # The host builds first. nixda counts its builds for all clients; when its slots are full, the next pool
        # takes the build.
        name = "local";
        provider = "local";
        features = [ "kvm" "nixos-test" "big-parallel" "benchmark" ]; # only the features that the host has
        maxJobs = 4;
      }
      {
        name = "kvm";
        provider = "aws";
        # "cloud" is not a feature of the host: a derivation that requires it always goes to EC2.
        features = [ "kvm" "nixos-test" "big-parallel" "benchmark" "cloud" ];
        instanceTypes = [ "m8i.large" "m8i.xlarge" ];
        imageTag = "worker";
        maxWorkers = 2;
        maxJobs = 2;
        idleTimeout = "10m";
      }
    ];

    limits = {
      maxVcpus = 16;
      maxInstanceHoursPerDay = 10;
    };

    users.alice.sshKeys = [ "ssh-ed25519 AAAA… alice@laptop" ];
  };
}
