#!/usr/bin/env bash
# Spike S-3: the time to ready of option B (official NixOS AMI + nix copy + switch) and option C (nixos-anywhere on
# Debian), refer to 04 §2. Needs SSH from this host: a key pair and a security group with port 22 only from the
# public IPv4 address of this host.
#   ./run.sh            build the systems, make the SSH key (free, local)
#   ./run.sh --b        one m8i.large spot instance, option B
#   ./run.sh --c        one m8i.large spot instance, option C
#   ./run.sh --cleanup  terminate the instances; delete the launch templates, the security group, the key pair
# Profile nixda (the agent). Each resource has the tag nixda:coordinator=spike-s3.
set -euo pipefail
export AWS_PROFILE=${AWS_PROFILE:-nixda} AWS_REGION=${AWS_REGION:-eu-central-1} AWS_PAGER=""
cd "$(dirname "$0")"
root=$(git rev-parse --show-toplevel)
type=${TYPE:-m8i.large}
tagv=spike-s3
name=nixda-spike-s3
state=$PWD/.state && mkdir -p "$state"
filter="Name=tag:nixda:coordinator,Values=$tagv"
ms() { date +%s.%N | cut -c1-14; }
bc() { awk "BEGIN { printf \"%.1f\\n\", $(cat) }"; } # bc is not in every shell
key=$state/id_ed25519
ssh_opts=(-i "$key" -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR -o ConnectTimeout=3)
log() { echo "[$(date -u +%T)] $*"; }

cleanup() {
  ids=$(aws ec2 describe-instances --filters "$filter" \
    Name=instance-state-name,Values=pending,running,stopping,stopped,shutting-down --query 'Reservations[].Instances[].InstanceId' --output text)
  if [ -n "$ids" ]; then
    # shellcheck disable=SC2086
    aws ec2 terminate-instances --instance-ids $ids --query 'TerminatingInstances[].[InstanceId,CurrentState.Name]' --output text
    # shellcheck disable=SC2086
    aws ec2 wait instance-terminated --instance-ids $ids
  fi
  for lt in $name-b $name-c; do
    aws ec2 delete-launch-template --launch-template-name "$lt" --query 'LaunchTemplate.LaunchTemplateName' --output text 2>/dev/null || true
  done
  for sg in $(aws ec2 describe-security-groups --filters "$filter" --query 'SecurityGroups[].GroupId' --output text); do
    aws ec2 delete-security-group --group-id "$sg" >/dev/null && echo "deleted $sg"
  done
  aws ec2 describe-key-pairs --filters "$filter" --query 'KeyPairs[].KeyName' --output text | grep -q . &&
    aws ec2 delete-key-pair --key-name "$name" >/dev/null && echo "deleted key pair $name"
  true
}

case ${1:-} in
--cleanup) cleanup; exit ;;
'')
  for o in s3-system-b s3-system-c s3-disko-c; do
    nix build "$root#legacyPackages.x86_64-linux.spikes.$o" -o "$state/$o"
    echo "$o: $(readlink "$state/$o") ($(nix path-info -Sh "$state/$o" | awk '{print $2, $3}'))"
  done
  [ -f "$key" ] || ssh-keygen -q -t ed25519 -N "" -C "$name" -f "$key"
  echo "public IPv4 of this host: $(curl -s https://checkip.amazonaws.com)"
  exit ;;
--b) opt=b ami=ami-0f6fd54ad89f65c5d user=root ;; # nixos/26.05.15642.64ac961a07ff-x86_64-linux (legacy BIOS)
--c) opt=c ami=$(aws ssm get-parameter --name /aws/service/debian/release/13/latest/amd64 --query Parameter.Value --output text) user=admin ;;
*) echo "unknown option $1"; exit 2 ;;
esac

# The key pair and the security group (free); they stay until --cleanup.
if ! aws ec2 describe-key-pairs --key-names "$name" >/dev/null 2>&1; then
  aws ec2 import-key-pair --key-name "$name" --public-key-material "fileb://$key.pub" \
    --tag-specifications "ResourceType=key-pair,Tags=[{Key=nixda:coordinator,Value=$tagv}]" --query KeyPairId --output text
fi
vpc=$(aws ec2 describe-vpcs --filters Name=isDefault,Values=true --query 'Vpcs[0].VpcId' --output text)
sg=$(aws ec2 describe-security-groups --filters "$filter" --query 'SecurityGroups[0].GroupId' --output text)
if [ "$sg" = None ]; then
  sg=$(aws ec2 create-security-group --group-name "$name" --description "nixda spike S-3: SSH from one address" \
    --vpc-id "$vpc" --tag-specifications "ResourceType=security-group,Tags=[{Key=nixda:coordinator,Value=$tagv}]" \
    --query GroupId --output text)
fi
myip=$(curl -s https://checkip.amazonaws.com)
aws ec2 authorize-security-group-ingress --group-id "$sg" --protocol tcp --port 22 --cidr "$myip/32" >/dev/null 2>&1 || true
log "security group $sg: port 22 from $myip/32"

# The launch template. The user data is the second limit: off after 40 minutes (also before the new system).
lt=$name-$opt
ud=$(printf '#!/bin/sh\nPATH=/run/current-system/sw/bin:/usr/sbin:/sbin:$PATH shutdown -h +40 "S-3 deadline"\n' | base64 -w0)
aws ec2 delete-launch-template --launch-template-name "$lt" >/dev/null 2>&1 || true
aws ec2 create-launch-template --launch-template-name "$lt" \
  --tag-specifications "ResourceType=launch-template,Tags=[{Key=nixda:coordinator,Value=$tagv}]" \
  --launch-template-data "$(jq -n --arg ami "$ami" --arg type "$type" --arg tagv "$tagv" --arg key "$name" \
    --arg sg "$sg" --arg ud "$ud" --arg n "$lt" '{
      ImageId: $ami, InstanceType: $type, KeyName: $key, SecurityGroupIds: [$sg], UserData: $ud,
      CpuOptions: {NestedVirtualization: "enabled"},
      InstanceInitiatedShutdownBehavior: "terminate",
      MetadataOptions: {HttpTokens: "required", HttpPutResponseHopLimit: 1},
      BlockDeviceMappings: [{DeviceName: "/dev/xvda", Ebs: {VolumeSize: 20, VolumeType: "gp3", DeleteOnTermination: true}}],
      TagSpecifications: [
        {ResourceType: "instance", Tags: [{Key: "nixda:coordinator", Value: $tagv}, {Key: "Name", Value: $n}]},
        {ResourceType: "volume", Tags: [{Key: "nixda:coordinator", Value: $tagv}]}]}')" \
  --query 'LaunchTemplate.LaunchTemplateId' --output text >/dev/null
overrides=$(aws ec2 describe-subnets --filters "Name=vpc-id,Values=$vpc" --query 'Subnets[].SubnetId' --output json |
  jq -c 'map({SubnetId: .})')

log "== option $opt: CreateFleet (instant, spot, $type, $ami)"
t0=$(ms)
aws ec2 create-fleet --type instant \
  --target-capacity-specification TotalTargetCapacity=1,DefaultTargetCapacityType=spot \
  --spot-options AllocationStrategy=price-capacity-optimized \
  --launch-template-configs "[{\"LaunchTemplateSpecification\":{\"LaunchTemplateName\":\"$lt\",\"Version\":\"\$Latest\"},\"Overrides\":$overrides}]" \
  --tag-specifications "ResourceType=fleet,Tags=[{Key=nixda:coordinator,Value=$tagv}]" > "$state/fleet-$opt.json"
id=$(jq -r '.Instances[0].InstanceIds[0] // empty' "$state/fleet-$opt.json")
[ -n "$id" ] || { jq .Errors "$state/fleet-$opt.json"; exit 1; }
log "instance $id"
# On an error: terminate the instance at once (the cleanup deletes the rest).
trap 'echo "error: terminate $id"; aws ec2 terminate-instances --instance-ids "$id" --output text >/dev/null' ERR
aws ec2 wait instance-running --instance-ids "$id"
t1=$(ms)
ip=$(aws ec2 describe-instances --instance-ids "$id" --query 'Reservations[0].Instances[0].PublicIpAddress' --output text)
log "running after $(bc <<<"$t1-$t0") s, $ip"

wait_ssh() { # user; prints nothing; returns when SSH answers (maximum 10 minutes)
  for _ in $(seq 1 300); do ssh "${ssh_opts[@]}" "$1@$ip" true 2>/dev/null && return 0; sleep 2; done
  return 1
}
wait_ssh "$user"
t2=$(ms)
log "SSH ($user) ready after $(bc <<<"$t2-$t0") s"

if [ "$opt" = b ]; then
  sys=$(readlink "$state/s3-system-b")
  NIX_SSHOPTS="${ssh_opts[*]}" nix copy --no-check-sigs --substitute-on-destination --to "ssh-ng://root@$ip" "$sys"
  t3=$(ms)
  log "nix copy done after $(bc <<<"$t3-$t0") s (copy: $(bc <<<"$t3-$t2") s)"
  ssh "${ssh_opts[@]}" "root@$ip" "nix-env -p /nix/var/nix/profiles/system --set $sys && $sys/bin/switch-to-configuration switch" 2>&1 | tail -5 || true
  t4=$(ms)
  wait_ssh root
  t5=$(ms)
  got=$(ssh "${ssh_opts[@]}" "root@$ip" readlink /run/current-system)
  log "switch done after $(bc <<<"$t4-$t0") s; SSH ready after $(bc <<<"$t5-$t0") s; current system ok: $([ "$got" = "$sys" ] && echo yes || echo "no ($got)")"
  echo "RESULT b running=$(bc <<<"$t1-$t0") ssh=$(bc <<<"$t2-$t0") copied=$(bc <<<"$t3-$t0") switched=$(bc <<<"$t4-$t0") ready=$(bc <<<"$t5-$t0")" | tee -a "$state/results"
else
  sys=$(readlink "$state/s3-system-c") disko=$(readlink "$state/s3-disko-c")
  ssh "${ssh_opts[@]}" "admin@$ip" 'cat /sys/firmware/efi/fw_platform_size 2>/dev/null || echo bios; nproc; free -m | head -2' || true
  # An own HOME: nixos-anywhere (ssh-copy-id) writes to ~/.ssh, and this spike must not use the SSH files of the user.
  mkdir -p "$state/home"
  HOME=$state/home timeout 900 nixos-anywhere -i "$key" --ssh-option StrictHostKeyChecking=no --ssh-option UserKnownHostsFile=/dev/null \
    --store-paths "$disko" "$sys" --target-host "admin@$ip" 2>&1 | tee "$state/nixos-anywhere.log" |
    grep -E '^### |Installation finished|error' || true
  t3=$(ms)
  log "nixos-anywhere done after $(bc <<<"$t3-$t0") s (install: $(bc <<<"$t3-$t2") s)"
  sleep 5
  wait_ssh root
  t4=$(ms)
  got=$(ssh "${ssh_opts[@]}" "root@$ip" readlink /run/current-system)
  log "NixOS SSH ready after $(bc <<<"$t4-$t0") s; current system ok: $([ "$got" = "$sys" ] && echo yes || echo "no ($got)")"
  echo "RESULT c running=$(bc <<<"$t1-$t0") ssh-debian=$(bc <<<"$t2-$t0") installed=$(bc <<<"$t3-$t0") ready=$(bc <<<"$t4-$t0")" | tee -a "$state/results"
fi
ssh "${ssh_opts[@]}" "root@$ip" 'ls -l /dev/kvm; systemd-analyze 2>/dev/null | head -1' || true
log "terminate $id"
aws ec2 terminate-instances --instance-ids "$id" --query 'TerminatingInstances[0].CurrentState.Name' --output text
