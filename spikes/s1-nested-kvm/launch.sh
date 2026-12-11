#!/usr/bin/env bash
# Spike S-1: one m8i.2xlarge spot instance with nested virtualization, NixOS AMI, the VM test of user-data.sh.
#   ./launch.sh            the launch template (free) and CreateFleet with --dry-run: starts nothing
#   ./launch.sh --go       the real launch (CreateFleet instant, spot), then it follows the serial console
#   ./launch.sh --go-run   the same with RunInstances (spot) instead of CreateFleet
#   ./launch.sh --cleanup  terminate the instances of the spike, delete the launch template
# Profile nixda (the agent). Each resource has the tag nixda:coordinator=spike-s1.
set -euo pipefail
export AWS_PROFILE=${AWS_PROFILE:-nixda} AWS_REGION=${AWS_REGION:-eu-central-1} AWS_PAGER=""
cd "$(dirname "$0")"
type=m8i.2xlarge
ami="ami-0f6fd54ad89f65c5d" # nixos/26.05.15642.64ac961a07ff-x86_64-linux, 2026-12-06
lt=nixda-spike-s1
tagv=spike-s1
state=.state && mkdir -p "$state"

cleanup() {
  ids=$(aws ec2 describe-instances --filters "Name=tag:nixda:coordinator,Values=$tagv" \
    Name=instance-state-name,Values=pending,running,stopping,stopped --query 'Reservations[].Instances[].InstanceId' --output text)
  # shellcheck disable=SC2086
  [ -n "$ids" ] && aws ec2 terminate-instances --instance-ids $ids --query 'TerminatingInstances[].[InstanceId,CurrentState.Name]' --output text
  aws ec2 delete-launch-template --launch-template-name "$lt" --query 'LaunchTemplate.LaunchTemplateName' --output text 2>/dev/null || true
}
[ "${1:-}" = --cleanup ] && { cleanup; exit; }

# The user data, with test.nix inside.
sed "s|@TEST_NIX_BASE64@|$(base64 -w0 test.nix)|" user-data.sh > "$state/user-data.sh"

# The launch template (free). Spot is set in CreateFleet, not here.
if ! aws ec2 describe-launch-templates --launch-template-names "$lt" >/dev/null 2>&1; then
  tags="[{Key=nixda:coordinator,Value=$tagv},{Key=Name,Value=$lt}]"
  aws ec2 create-launch-template --launch-template-name "$lt" \
    --tag-specifications "ResourceType=launch-template,Tags=$tags" \
    --launch-template-data "$(jq -n --arg ami "$ami" --arg type "$type" --arg tagv "$tagv" \
      --arg ud "$(base64 -w0 "$state/user-data.sh")" '{
        ImageId: $ami, InstanceType: $type,
        CpuOptions: {NestedVirtualization: "enabled"},
        InstanceInitiatedShutdownBehavior: "terminate",
        MetadataOptions: {HttpTokens: "required", HttpPutResponseHopLimit: 1},
        BlockDeviceMappings: [{DeviceName: "/dev/xvda",
          Ebs: {VolumeSize: 30, VolumeType: "gp3", DeleteOnTermination: true}}],
        UserData: $ud,
        TagSpecifications: [
          {ResourceType: "instance", Tags: [{Key: "nixda:coordinator", Value: $tagv}, {Key: "Name", Value: "nixda-spike-s1"}]},
          {ResourceType: "volume", Tags: [{Key: "nixda:coordinator", Value: $tagv}]}]}')" \
    --query 'LaunchTemplate.[LaunchTemplateId,LaunchTemplateName]' --output text
fi

# All subnets of the default VPC (one for each zone): the fleet picks the zone with spot capacity.
vpc=$(aws ec2 describe-vpcs --filters Name=isDefault,Values=true --query 'Vpcs[0].VpcId' --output text)
overrides=$(aws ec2 describe-subnets --filters "Name=vpc-id,Values=$vpc" --query 'Subnets[].SubnetId' --output json |
  jq -c 'map({SubnetId: .})')
fleet() {
  aws ec2 create-fleet "$@" --type instant \
    --target-capacity-specification TotalTargetCapacity=1,DefaultTargetCapacityType=spot \
    --spot-options AllocationStrategy=price-capacity-optimized \
    --launch-template-configs "[{\"LaunchTemplateSpecification\":{\"LaunchTemplateName\":\"$lt\",\"Version\":\"\$Latest\"},\"Overrides\":$overrides}]" \
    --tag-specifications "ResourceType=fleet,Tags=[{Key=nixda:coordinator,Value=$tagv}]"
}

if [ "${1:-}" != --go ] && [ "${1:-}" != --go-run ]; then
  echo "== CreateFleet --dry-run"
  fleet --dry-run 2>&1 | sed -n 's/.*An error occurred (\([A-Za-z.]*\)).*/\1/p;/Errors/,$p' | head -20
  exit
fi

if [ "$1" = --go ]; then
  echo "== CreateFleet (instant, spot)"
  fleet > "$state/fleet.json"
  jq '{Instances: [.Instances[]?.InstanceIds[]], Errors}' "$state/fleet.json"
  id=$(jq -r '.Instances[0].InstanceIds[0] // empty' "$state/fleet.json")
else
  echo "== RunInstances (spot)"
  id=$(aws ec2 run-instances --launch-template "LaunchTemplateName=$lt,Version=\$Latest" \
    --instance-market-options 'MarketType=spot,SpotOptions={SpotInstanceType=one-time,InstanceInterruptionBehavior=terminate}' \
    --query 'Instances[0].InstanceId' --output text)
fi
[ -n "$id" ] || { echo "no instance (see the errors above)"; exit 1; }
echo "$id" > "$state/instance"
aws ec2 describe-instances --instance-ids "$id" \
  --query 'Reservations[0].Instances[0].[InstanceType,Placement.AvailabilityZone,InstanceLifecycle,CpuOptions]' --output json

# Follow the serial console until S1-DONE, or until the instance is gone (maximum 55 minutes).
for _ in $(seq 1 110); do
  sleep 30
  st=$(aws ec2 describe-instances --instance-ids "$id" --query 'Reservations[0].Instances[0].State.Name' --output text)
  if ! out=$(aws ec2 get-console-output --instance-id "$id" --latest --output text --query Output 2>&1); then
    echo "get-console-output failed: ${out:0:300}"
    case $out in *UnauthorizedOperation*|*AccessDenied*) echo "no permission: stop following"; break ;; esac
  fi
  grep -a '^S1 ' <<<"$out" > "$state/console.new" || true
  if [ -s "$state/console.new" ]; then
    touch "$state/console.txt"
    comm -13 <(sort "$state/console.txt") <(sort "$state/console.new") | head -50
    sort -u "$state/console.txt" "$state/console.new" -o "$state/console.txt"
  fi
  grep -q 'S1-DONE' "$state/console.txt" 2>/dev/null && { echo "== done ($st)"; break; }
  case $st in
    shutting-down|terminated)
      # The last lines come with the shutdown: read the console one more time.
      sleep 20
      aws ec2 get-console-output --instance-id "$id" --latest --output text --query Output 2>/dev/null |
        grep -a 'RESULT\|S1-DONE\|test script finished' | sort -u
      echo "== instance $st"; break ;;
  esac
done
