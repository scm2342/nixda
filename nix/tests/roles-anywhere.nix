# IAM Roles Anywhere (plans/10 §2.2), without AWS: a fake aws_signing_helper. The hardened service of the daemon runs
# the credential_process of the AWS config with the certificate and the key as systemd credentials, and nixda-aws
# (root) runs it with the files.
{ pkgs, self }:
let
  t = import ./lib.nix { inherit pkgs self; };
  # Records its arguments and the certificate that it can read, and returns credentials in the format of 1.
  fakeHelper = pkgs.writeShellScriptBin "aws_signing_helper" ''
    dir=/run/nixda
    [ "$(id -u)" = 0 ] && dir=/root
    printf '%s\n' "$*" > $dir/helper-args
    cat "$3" > $dir/helper-cert
    head -c 20 "$5" > $dir/helper-key
    echo '{"Version":1,"AccessKeyId":"AKIAFAKE","SecretAccessKey":"fake","SessionToken":"fake","Expiration":"2099-01-01T00:00:00Z"}'
  '';
in
{
  name = "nixda-roles-anywhere";
  nodes.coordinator =
    { ... }:
    {
      imports = [ (t.coordinator { workers = [ ]; }) ];
      environment.etc."nixda/ra.crt" = {
        text = "the certificate";
        mode = "0400";
      };
      environment.etc."nixda/ra.key" = {
        text = "the private key of the certificate";
        mode = "0400";
      };
      services.nixda = {
        sshPublicKey = t.pub "coordinator-ssh.pub";
        providers.aws = {
          region = "eu-central-1";
          subnetIds = [ "subnet-a" ];
          securityGroupIds = [ "sg-1" ];
          connect = "public";
          rolesAnywhere = {
            certificateFile = "/etc/nixda/ra.crt";
            privateKeyFile = "/etc/nixda/ra.key";
            trustAnchorArn = "arn:aws:rolesanywhere:eu-central-1:123456789012:trust-anchor/ta";
            profileArn = "arn:aws:rolesanywhere:eu-central-1:123456789012:profile/p";
            roleArn = "arn:aws:iam::123456789012:role/nixda-box-coordinator";
            helper = fakeHelper;
          };
        };
        pools = pkgs.lib.mkForce [
          {
            name = "kvm";
            provider = "aws";
            features = [ "kvm" ];
            instanceTypes = [ "m8i.large" ];
            imageTag = "worker";
          }
        ];
      };
    };
  testScript = ''
    coordinator.wait_for_unit("nixda.service")

    with subtest("the daemon runs the credential process with the systemd credentials"):
        coordinator.wait_for_file("/run/nixda/helper-args", timeout=60)
        args = coordinator.succeed("cat /run/nixda/helper-args")
        print(args)
        assert "--certificate /run/credentials/nixda.service/ra-cert" in args, args
        assert "--role-arn arn:aws:iam::123456789012:role/nixda-box-coordinator" in args, args
        assert coordinator.succeed("cat /run/nixda/helper-cert") == "the certificate"
        assert coordinator.succeed("cat /run/nixda/helper-key") == "the private key of t"

    with subtest("nixda-aws runs the credential process as root with the files"):
        coordinator.execute("nixda-aws images list >&2")
        args = coordinator.succeed("cat /root/helper-args")
        assert "--certificate /etc/nixda/ra.crt" in args, args
        assert coordinator.succeed("cat /root/helper-cert") == "the certificate"
  '';
}
