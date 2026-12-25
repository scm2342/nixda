# An example of the AWS resources of a nixda coordinator (plans/03 §5, §6; plans/09 step h): a VPC with one public
# subnet in each zone, the security groups of the coordinator and of the workers, the IAM role of the coordinator
# with the policy coordinator-policy.json.tftpl, (optional) the coordinator as an EC2 instance, and (optional) a binary
# cache in an S3 bucket for the workers (plans/13 §2.1).
#
#   tofu init && tofu apply -var coordinator_id=nixda-1 -var 'client_cidrs=["203.0.113.0/24"]'
#
# The resources of this example have the tag nixda:infra, not nixda:coordinator: the policy of the coordinator
# cannot change them. The workers and the images have nixda:coordinator; nixda makes and deletes them.

terraform {
  required_version = ">= 1.8"
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = ">= 5.0"
    }
  }
}

variable "region" {
  type    = string
  default = "eu-central-1"
}

variable "coordinator_id" {
  type        = string
  description = "services.nixda.coordinatorId: the value of the tag nixda:coordinator."
}

variable "vpc_cidr" {
  type    = string
  default = "10.42.0.0/16"
}

variable "zones" {
  type        = number
  default     = 3
  description = "The number of availability zones (one public subnet in each)."
}

variable "client_cidrs" {
  type        = list(string)
  default     = []
  description = "The networks of the Nix clients (SSH to the coordinator, and the binary cache on port 5000)."
}

variable "external_coordinator_cidrs" {
  type        = list(string)
  default     = []
  description = "A coordinator outside AWS (connect = public): its addresses may connect to the workers with SSH."
}

variable "ssh_rule" {
  type        = bool
  default     = false
  description = <<-EOT
    A coordinator outside AWS with a dynamic address (plans/10 §2.3): nixda keeps the SSH rule of the worker security
    group at its public address. The policy then allows only this security group.
  EOT
}

variable "roles_anywhere_ca" {
  type        = string
  default     = ""
  description = <<-EOT
    A coordinator outside AWS with IAM Roles Anywhere (plans/10 §2.2): the CA certificate of the operator (PEM). The
    example then makes a trust anchor and a profile, and the coordinator role trusts the certificates of this CA with
    the common name roles_anywhere_cn.
  EOT
}

variable "roles_anywhere_cn" {
  type        = string
  default     = ""
  description = "The common name of the certificate of the coordinator (default: nixda-<coordinator_id>)."
}

variable "coordinator_ami" {
  type        = string
  default     = ""
  description = "A NixOS AMI for the coordinator. Empty: no coordinator instance (it runs elsewhere)."
}

variable "coordinator_ssh_key" {
  type        = string
  default     = ""
  description = "A public SSH key for root on the coordinator instance (an EC2 key pair). Empty: no key pair."
}

variable "coordinator_instance_type" {
  type    = string
  default = "m8i.large"
}

variable "coordinator_volume_size" {
  type        = number
  default     = 100
  description = "The size of the disk of the coordinator instance (GB): the Nix store with the results."
}

variable "coordinator_cpu_credits" {
  type        = string
  default     = "standard"
  description = <<-EOT
    The CPU credits of a burstable coordinator type (t3a, t4g; plans/11 §2.1): standard (slow when the credits are
    empty, no extra cost) or unlimited. Not used for other types.
  EOT
}

variable "cache_bucket" {
  type        = bool
  default     = false
  description = <<-EOT
    A binary cache in an S3 bucket in the region (plans/13 §2.1): the coordinator copies the inputs and the results
    to it, the workers substitute from it through a gateway endpoint of the VPC. The account must permit s3:*.
  EOT
}

variable "cache_expiry_days" {
  type        = number
  default     = 30
  description = "The bucket deletes each path (narinfo and NAR) this number of days after its copy."
}

provider "aws" {
  region = var.region
  default_tags {
    tags = { "nixda:infra" = var.coordinator_id }
  }
}

data "aws_availability_zones" "available" {
  state = "available"
}

data "aws_caller_identity" "current" {}

resource "aws_vpc" "nixda" {
  cidr_block           = var.vpc_cidr
  enable_dns_hostnames = true
  tags                 = { Name = "nixda-${var.coordinator_id}" }
}

resource "aws_internet_gateway" "nixda" {
  vpc_id = aws_vpc.nixda.id
}

# Public subnets: the workers get public IPv4 addresses for the binary caches (no NAT gateway; 03 §5).
resource "aws_subnet" "public" {
  count                   = var.zones
  vpc_id                  = aws_vpc.nixda.id
  availability_zone       = data.aws_availability_zones.available.names[count.index]
  cidr_block              = cidrsubnet(var.vpc_cidr, 4, count.index)
  map_public_ip_on_launch = true
  tags                    = { Name = "nixda-${var.coordinator_id}-${data.aws_availability_zones.available.names[count.index]}" }
}

resource "aws_route_table" "public" {
  vpc_id = aws_vpc.nixda.id
  route {
    cidr_block = "0.0.0.0/0"
    gateway_id = aws_internet_gateway.nixda.id
  }
}

resource "aws_route_table_association" "public" {
  count          = var.zones
  subnet_id      = aws_subnet.public[count.index].id
  route_table_id = aws_route_table.public.id
}

resource "aws_security_group" "coordinator" {
  name        = "nixda-${var.coordinator_id}-coordinator"
  description = "nixda coordinator: SSH and the binary cache from the clients"
  vpc_id      = aws_vpc.nixda.id
}

resource "aws_vpc_security_group_ingress_rule" "coordinator_ssh" {
  for_each          = toset(var.client_cidrs)
  security_group_id = aws_security_group.coordinator.id
  cidr_ipv4         = each.value
  ip_protocol       = "tcp"
  from_port         = 22
  to_port           = 22
}

resource "aws_vpc_security_group_ingress_rule" "coordinator_cache" {
  for_each          = toset(var.client_cidrs)
  security_group_id = aws_security_group.coordinator.id
  cidr_ipv4         = each.value
  ip_protocol       = "tcp"
  from_port         = 5000
  to_port           = 5000
}

resource "aws_vpc_security_group_egress_rule" "coordinator_all" {
  security_group_id = aws_security_group.coordinator.id
  cidr_ipv4         = "0.0.0.0/0"
  ip_protocol       = "-1"
}

# The workers: SSH only from the coordinator; out: all (a security group has no deny rules; the nftables rules of
# the worker isolate the builds, 02 §7.2).
resource "aws_security_group" "worker" {
  name        = "nixda-${var.coordinator_id}-worker"
  description = "nixda workers: SSH only from the coordinator"
  vpc_id      = aws_vpc.nixda.id
}

resource "aws_vpc_security_group_ingress_rule" "worker_ssh" {
  security_group_id            = aws_security_group.worker.id
  referenced_security_group_id = aws_security_group.coordinator.id
  ip_protocol                  = "tcp"
  from_port                    = 22
  to_port                      = 22
}

resource "aws_vpc_security_group_ingress_rule" "worker_ssh_external" {
  for_each          = toset(var.external_coordinator_cidrs)
  security_group_id = aws_security_group.worker.id
  cidr_ipv4         = each.value
  ip_protocol       = "tcp"
  from_port         = 22
  to_port           = 22
}

resource "aws_vpc_security_group_egress_rule" "worker_all" {
  security_group_id = aws_security_group.worker.id
  cidr_ipv4         = "0.0.0.0/0"
  ip_protocol       = "-1"
}

resource "aws_iam_role" "coordinator" {
  name = "nixda-${var.coordinator_id}-coordinator"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = concat(
      [{ Effect = "Allow", Action = "sts:AssumeRole", Principal = { Service = "ec2.amazonaws.com" } }],
      [for a in aws_rolesanywhere_trust_anchor.coordinator : {
        Effect    = "Allow"
        Action    = ["sts:AssumeRole", "sts:TagSession", "sts:SetSourceIdentity"]
        Principal = { Service = "rolesanywhere.amazonaws.com" }
        Condition = {
          ArnEquals    = { "aws:SourceArn" = a.arn }
          StringEquals = { "aws:PrincipalTag/x509Subject/CN" = local.roles_anywhere_cn }
        }
      }]
    )
  })
}

# IAM Roles Anywhere (plans/10 §2.2): only with roles_anywhere_ca.
locals {
  roles_anywhere_cn = var.roles_anywhere_cn != "" ? var.roles_anywhere_cn : "nixda-${var.coordinator_id}"
}

resource "aws_rolesanywhere_trust_anchor" "coordinator" {
  count   = var.roles_anywhere_ca == "" ? 0 : 1
  name    = "nixda-${var.coordinator_id}"
  enabled = true
  source {
    source_type = "CERTIFICATE_BUNDLE"
    source_data {
      x509_certificate_data = var.roles_anywhere_ca
    }
  }
}

resource "aws_rolesanywhere_profile" "coordinator" {
  count            = var.roles_anywhere_ca == "" ? 0 : 1
  name             = "nixda-${var.coordinator_id}"
  enabled          = true
  role_arns        = [aws_iam_role.coordinator.arn]
  duration_seconds = 3600
}

resource "aws_iam_role_policy" "coordinator" {
  name = "nixda-coordinator"
  role = aws_iam_role.coordinator.id
  policy = jsonencode(merge(local.policy, {
    Statement = concat(local.policy.Statement, [for s in [{
      Sid      = "SshRuleOfTheWorkersFromTheAddressOfTheCoordinator"
      Effect   = "Allow"
      Action   = ["ec2:AuthorizeSecurityGroupIngress", "ec2:RevokeSecurityGroupIngress"]
      Resource = aws_security_group.worker.arn
      }] : s if var.ssh_rule], [for b in aws_s3_bucket.cache : {
      Sid    = "CopyToTheCache"
      Effect = "Allow"
      Action = ["s3:PutObject", "s3:GetObject", "s3:ListBucket", "s3:GetBucketLocation", "s3:AbortMultipartUpload",
      "s3:ListMultipartUploadParts"]
      Resource = [b.arn, "${b.arn}/*"]
    }])
  }))
}

locals {
  policy = jsondecode(templatefile("${path.module}/coordinator-policy.json.tftpl", {
    region      = var.region
    account     = data.aws_caller_identity.current.account_id
    coordinator = var.coordinator_id
  }))
}

# The binary cache in the region (plans/13 §2.1): only with cache_bucket.
resource "aws_s3_bucket" "cache" {
  count  = var.cache_bucket ? 1 : 0
  bucket = "nixda-${var.coordinator_id}-cache-${data.aws_caller_identity.current.account_id}"
  # A cache: tofu destroy deletes it with its objects.
  force_destroy = true
}

resource "aws_s3_bucket_public_access_block" "cache" {
  count                   = var.cache_bucket ? 1 : 0
  bucket                  = aws_s3_bucket.cache[0].id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}

resource "aws_s3_bucket_server_side_encryption_configuration" "cache" {
  count  = var.cache_bucket ? 1 : 0
  bucket = aws_s3_bucket.cache[0].id
  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm = "AES256"
    }
  }
}

# The rule deletes the narinfo files and the NARs. It keeps nix-cache-info (about 50 bytes): each narinfo has more than
# 128 bytes. A lifecycle rule cannot select by name, except by prefix.
resource "aws_s3_bucket_lifecycle_configuration" "cache" {
  count  = var.cache_bucket ? 1 : 0
  bucket = aws_s3_bucket.cache[0].id
  rule {
    id     = "expire-paths"
    status = "Enabled"
    filter {
      object_size_greater_than = 128
    }
    expiration {
      days = var.cache_expiry_days
    }
  }
  rule {
    id     = "abort-incomplete-uploads"
    status = "Enabled"
    filter {}
    abort_incomplete_multipart_upload {
      days_after_initiation = 1
    }
  }
}

# Priority 50: the workers ask cache.nixos.org (40) first.
resource "aws_s3_object" "cache_info" {
  count        = var.cache_bucket ? 1 : 0
  bucket       = aws_s3_bucket.cache[0].id
  key          = "nix-cache-info"
  content      = "StoreDir: /nix/store\nWantMassQuery: 1\nPriority: 50\n"
  content_type = "text/x-nix-cache-info"
}

# The workers reach S3 through the gateway endpoint: no cost for the endpoint and for the traffic in the region.
resource "aws_vpc_endpoint" "s3" {
  count             = var.cache_bucket ? 1 : 0
  vpc_id            = aws_vpc.nixda.id
  service_name      = "com.amazonaws.${var.region}.s3"
  vpc_endpoint_type = "Gateway"
  route_table_ids   = [aws_route_table.public.id]
}

# The workers read without credentials, only through the endpoint (aws:SourceVpce: not a public policy). Without
# s3:ListBucket, a missing path gives 403, not 404.
resource "aws_s3_bucket_policy" "cache" {
  count  = var.cache_bucket ? 1 : 0
  bucket = aws_s3_bucket.cache[0].id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid       = "ReadFromTheWorkers"
      Effect    = "Allow"
      Principal = "*"
      Action    = ["s3:GetObject", "s3:ListBucket"]
      Resource  = [aws_s3_bucket.cache[0].arn, "${aws_s3_bucket.cache[0].arn}/*"]
      Condition = { StringEquals = { "aws:SourceVpce" = aws_vpc_endpoint.s3[0].id } }
    }]
  })
  depends_on = [aws_s3_bucket_public_access_block.cache]
}

resource "aws_iam_instance_profile" "coordinator" {
  name = "nixda-${var.coordinator_id}-coordinator"
  role = aws_iam_role.coordinator.name
}

resource "aws_key_pair" "coordinator" {
  count      = var.coordinator_ssh_key == "" ? 0 : 1
  key_name   = "nixda-${var.coordinator_id}-coordinator"
  public_key = var.coordinator_ssh_key
}

resource "aws_instance" "coordinator" {
  count                  = var.coordinator_ami == "" ? 0 : 1
  ami                    = var.coordinator_ami
  instance_type          = var.coordinator_instance_type
  key_name               = one(aws_key_pair.coordinator[*].key_name)
  subnet_id              = aws_subnet.public[0].id
  vpc_security_group_ids = [aws_security_group.coordinator.id]
  iam_instance_profile   = aws_iam_instance_profile.coordinator.name
  metadata_options {
    http_tokens                 = "required"
    http_put_response_hop_limit = 1
  }
  root_block_device {
    volume_type = "gp3"
    volume_size = var.coordinator_volume_size
  }
  dynamic "credit_specification" {
    for_each = startswith(var.coordinator_instance_type, "t") ? [var.coordinator_cpu_credits] : []
    content {
      cpu_credits = credit_specification.value
    }
  }
  # Not the tag nixda:coordinator: nixda lists its workers by that tag, and its policy permits to terminate them
  # (plans/11 §2.3). The operator role starts and stops instances with nixda:coordinator-instance.
  tags = {
    Name                         = "nixda-${var.coordinator_id}-coordinator"
    "nixda:coordinator-instance" = var.coordinator_id
  }
}

output "nixos_module" {
  description = "The options of services.nixda for this network."
  value = {
    coordinatorId = var.coordinator_id
    providers = {
      aws = {
        region           = var.region
        subnetIds        = aws_subnet.public[*].id
        securityGroupIds = [aws_security_group.worker.id]
        connect          = var.coordinator_ami == "" ? "public" : "private"
        sshRule          = var.ssh_rule ? { securityGroupId = aws_security_group.worker.id } : null
        # And certificateFile, privateKeyFile: the files of the host.
        rolesAnywhere = var.roles_anywhere_ca == "" ? null : {
          trustAnchorArn = aws_rolesanywhere_trust_anchor.coordinator[0].arn
          profileArn     = aws_rolesanywhere_profile.coordinator[0].arn
          roleArn        = aws_iam_role.coordinator.arn
        }
      }
    }
  }
}

# services.nixda.cache (plans/13 §2.3): the coordinator writes with writeUrl, the workers read with readUrl.
output "cache" {
  value = var.cache_bucket ? {
    writeUrl = "s3://${aws_s3_bucket.cache[0].id}?region=${var.region}"
    readUrl  = "https://${aws_s3_bucket.cache[0].id}.s3.${var.region}.amazonaws.com"
  } : null
}

output "coordinator_public_ip" {
  value = one(aws_instance.coordinator[*].public_ip)
}

output "coordinator_instance_id" {
  value = one(aws_instance.coordinator[*].id)
}

# The policy of the operator role (plans/11 §2.3): nixda-coordinator up, down and status. The operator makes a
# permission set (or a role) with it.
output "operator_policy" {
  value = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Sid      = "Read"
        Effect   = "Allow"
        Action   = ["ec2:DescribeInstances"]
        Resource = "*"
      },
      {
        Sid       = "StartAndStopTheCoordinator"
        Effect    = "Allow"
        Action    = ["ec2:StartInstances", "ec2:StopInstances"]
        Resource  = "arn:aws:ec2:${var.region}:${data.aws_caller_identity.current.account_id}:instance/*"
        Condition = { StringEquals = { "aws:ResourceTag/nixda:coordinator-instance" = var.coordinator_id } }
      },
    ]
  })
}
