# The coordinator of docs/tutorial-aws.md (step 3). Replace the values with "…" by the outputs of the OpenTofu
# example and your keys. The check tutorial-aws evaluates this file and compares it with the tutorial.
{
  system.stateVersion = "26.05";
  networking.hostName = "nixda";
  networking.firewall.allowedTCPPorts = [ 5000 ]; # the binary cache (SSH is open already)

  services.nixda = {
    enable = true;
    coordinatorId = "nixda";
    signingKeyFile = "/var/lib/nixda-secrets/signing.sec";
    sshKeyFile = "/var/lib/nixda-secrets/worker-key";
    sshPublicKey = "ssh-ed25519 AAAA… nixda-workers"; # the content of worker-key.pub

    providers.aws = {
      region = "eu-central-1";
      subnetIds = [ "subnet-…" "subnet-…" "subnet-…" ];
      securityGroupIds = [ "sg-…" ];
      connect = "private"; # the coordinator is in the VPC; credentials come from the instance profile
    };

    pools = [
      {
        name = "kvm";
        provider = "aws";
        features = [ "kvm" "nixos-test" "big-parallel" "benchmark" ];
        instanceTypes = [ "m8i.large" "m8i.xlarge" ]; # spot; AWS selects the best price and capacity
        imageTag = "worker"; # the newest uploaded image with this label (step 4)
        maxWorkers = 2;
        maxJobs = 2; # builds at the same time on one worker
        idleTimeout = "10m";
      }
    ];

    # The cost guards. A launch counts with the largest instance type of its pool.
    limits = {
      maxVcpus = 16;
      maxInstanceHoursPerDay = 10;
    };

    # The users. They connect as the Unix user nixda; they can only speak the Nix protocol.
    users.alice.sshKeys = [ "ssh-ed25519 AAAA… alice@laptop" ];
  };
}
