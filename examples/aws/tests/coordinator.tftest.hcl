# The outputs and the policy of the example, with a mock of the AWS provider (no account; the check aws-example).
mock_provider "aws" {
  mock_data "aws_availability_zones" {
    defaults = { names = ["eu-central-1a", "eu-central-1b", "eu-central-1c"] }
  }
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
}
variables {
  coordinator_id = "box"
  ssh_rule       = true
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
}
run "ec2" {
  command = apply
  variables {
    ssh_rule        = false
    coordinator_ami = "ami-1"
  }
  assert {
    condition     = output.nixos_module.providers.aws.sshRule == null
    error_message = "no sshRule"
  }
}
