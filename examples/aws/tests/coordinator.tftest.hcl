# The outputs and the policy of the example, with a mock of the AWS provider (no account; the check aws-example).
mock_provider "aws" {
  mock_data "aws_availability_zones" {
    defaults = { names = ["eu-central-1a", "eu-central-1b", "eu-central-1c"] }
  }
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
  # The provider checks the ARNs that other resources use.
  mock_resource "aws_iam_role" {
    defaults = { arn = "arn:aws:iam::123456789012:role/nixda-box-coordinator" }
  }
  mock_resource "aws_rolesanywhere_trust_anchor" {
    defaults = { arn = "arn:aws:rolesanywhere:eu-central-1:123456789012:trust-anchor/ta" }
  }
  mock_resource "aws_rolesanywhere_profile" {
    defaults = { arn = "arn:aws:rolesanywhere:eu-central-1:123456789012:profile/p" }
  }
}
variables {
  coordinator_id    = "box"
  ssh_rule          = true
  roles_anywhere_ca = "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"
}
run "external" {
  command = apply
  assert {
    condition     = output.nixos_module.providers.aws.sshRule.securityGroupId == aws_security_group.worker.id
    error_message = "sshRule"
  }
  assert {
    condition     = length([for s in jsondecode(aws_iam_role_policy.coordinator.policy).Statement : s if s.Sid == "SshRuleOfTheWorkersFromTheAddressOfTheCoordinator"]) == 1
    error_message = "statement"
  }
  assert {
    condition     = output.nixos_module.providers.aws.rolesAnywhere.profileArn == aws_rolesanywhere_profile.coordinator[0].arn
    error_message = "rolesAnywhere"
  }
  assert {
    condition = jsondecode(aws_iam_role.coordinator.assume_role_policy).Statement[1].Condition.StringEquals[
    "aws:PrincipalTag/x509Subject/CN"] == "nixda-box"
    error_message = "the trust of the role: the common name"
  }
}
run "ec2" {
  command = apply
  variables {
    ssh_rule          = false
    roles_anywhere_ca = ""
    coordinator_ami   = "ami-1"
  }
  assert {
    condition     = output.nixos_module.providers.aws.sshRule == null && output.nixos_module.providers.aws.rolesAnywhere == null
    error_message = "no sshRule, no rolesAnywhere"
  }
  assert {
    condition     = length(jsondecode(aws_iam_role.coordinator.assume_role_policy).Statement) == 1
    error_message = "the role trusts only EC2"
  }
}
