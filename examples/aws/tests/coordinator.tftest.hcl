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
  mock_resource "aws_s3_bucket" {
    defaults = { id = "nixda-box-cache-123456789012", arn = "arn:aws:s3:::nixda-box-cache-123456789012" }
  }
  mock_resource "aws_vpc_endpoint" {
    defaults = { id = "vpce-1" }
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
  assert {
    condition     = length(aws_instance.coordinator[0].credit_specification) == 0
    error_message = "no CPU credits for a type that is not burstable"
  }
}
run "small" {
  command = apply
  variables {
    ssh_rule                  = false
    roles_anywhere_ca         = ""
    coordinator_ami           = "ami-1"
    coordinator_instance_type = "t3a.small"
    coordinator_volume_size   = 40
  }
  assert {
    condition     = !contains(keys(aws_instance.coordinator[0].tags), "nixda:coordinator")
    error_message = "the coordinator instance must not have the tag of the workers (plans/11 2.3)"
  }
  assert {
    condition     = aws_instance.coordinator[0].tags["nixda:coordinator-instance"] == "box"
    error_message = "the tag of the operator role"
  }
  assert {
    condition     = aws_instance.coordinator[0].credit_specification[0].cpu_credits == "standard"
    error_message = "standard CPU credits"
  }
  assert {
    condition     = aws_instance.coordinator[0].root_block_device[0].volume_size == 40
    error_message = "the volume size"
  }
  assert {
    condition = jsondecode(output.operator_policy).Statement[1].Condition.StringEquals[
    "aws:ResourceTag/nixda:coordinator-instance"] == "box"
    error_message = "the operator policy: only the coordinator instance"
  }
  assert {
    condition     = length(flatten([for st in jsondecode(output.operator_policy).Statement : st.Action])) == 3
    error_message = "the operator policy: only describe, start, stop"
  }
}
run "cache" {
  command = apply
  variables {
    cache_bucket = true
  }
  assert {
    condition     = output.cache.writeUrl == "s3://nixda-box-cache-123456789012?region=eu-central-1"
    error_message = "writeUrl"
  }
  assert {
    condition     = output.cache.readUrl == "https://nixda-box-cache-123456789012.s3.eu-central-1.amazonaws.com"
    error_message = "readUrl"
  }
  assert {
    condition     = jsondecode(aws_s3_bucket_policy.cache[0].policy).Statement[0].Condition.StringEquals["aws:SourceVpce"] == "vpce-1"
    error_message = "the workers read only through the endpoint"
  }
  assert {
    condition     = !contains(jsondecode(aws_s3_bucket_policy.cache[0].policy).Statement[0].Action, "s3:PutObject")
    error_message = "the workers do not write"
  }
  assert {
    condition     = length([for s in jsondecode(aws_iam_role_policy.coordinator.policy).Statement : s if s.Sid == "CopyToTheCache" && contains(s.Action, "s3:PutObject")]) == 1
    error_message = "the coordinator writes to the cache"
  }
  assert {
    condition     = aws_vpc_endpoint.s3[0].route_table_ids == toset([aws_route_table.public.id])
    error_message = "the endpoint is on the route table of the workers"
  }
  assert {
    condition     = aws_s3_bucket_public_access_block.cache[0].restrict_public_buckets
    error_message = "no public access"
  }
  assert {
    condition     = length(aws_s3_object.cache_info[0].content) < 128
    error_message = "the lifecycle rule must keep nix-cache-info"
  }
}
run "no-cache" {
  command = apply
  assert {
    condition     = output.cache == null && length(aws_s3_bucket.cache) == 0
    error_message = "no cache without cache_bucket"
  }
  assert {
    condition     = length([for s in jsondecode(aws_iam_role_policy.coordinator.policy).Statement : s if s.Sid == "CopyToTheCache"]) == 0
    error_message = "no statement for the cache"
  }
}
