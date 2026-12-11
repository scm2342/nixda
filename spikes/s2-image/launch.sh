#!/usr/bin/env bash
# Spike S-2: the prepared NixOS image (plans/04 option A): build, upload (EBS direct API), register, boot, measure.
#   ./launch.sh            build the image and the uploader, count the blocks to upload (free, local)
#   ./launch.sh --upload   upload the snapshot, register the AMI (costs: some cents per month while it exists)
#   ./launch.sh --go       one m8i.large spot instance from the AMI; measure request → running → sshd ready
#   ./launch.sh --cleanup  terminate the instances, delete the launch template, deregister the AMI, delete the snapshot
# Profile nixda (the agent). Each resource has the tag nixda:coordinator=spike-s2.
set -euo pipefail
export AWS_PROFILE=${AWS_PROFILE:-nixda} AWS_REGION=${AWS_REGION:-eu-central-1} AWS_PAGER=""
cd "$(dirname "$0")"
type=${TYPE:-m8i.large}
image=${IMAGE:-s2-image} # or s2-image-bios
lt=nixda-spike-s2
tagv=spike-s2
state=$PWD/.state && mkdir -p "$state"
filter="Name=tag:nixda:coordinator,Values=$tagv"
ms() { date +%s.%N | cut -c1-14; }
bc() { awk "BEGIN { printf \"%.2f\\n\", $(cat) }"; } # bc is not in every shell

cleanup() {
  ids=$(aws ec2 describe-instances --filters "$filter" \
    Name=instance-state-name,Values=pending,running,stopping,stopped --query 'Reservations[].Instances[].InstanceId' --output text)
  # shellcheck disable=SC2086
  [ -n "$ids" ] && aws ec2 terminate-instances --instance-ids $ids --query 'TerminatingInstances[].[InstanceId,CurrentState.Name]' --output text
  aws ec2 delete-launch-template --launch-template-name "$lt" --query 'LaunchTemplate.LaunchTemplateName' --output text 2>/dev/null || true
  for ami in $(aws ec2 describe-images --owners self --filters "$filter" --query 'Images[].ImageId' --output text); do
    aws ec2 deregister-image --image-id "$ami" && echo "deregistered $ami"
  done
  for snap in $(aws ec2 describe-snapshots --owner-ids self --filters "$filter" --query 'Snapshots[].SnapshotId' --output text); do
    aws ec2 delete-snapshot --snapshot-id "$snap" && echo "deleted $snap"
  done
}

case ${1:-} in
--cleanup) cleanup; exit ;;
'')
  root=$(git rev-parse --show-toplevel)
  nix build "$root#legacyPackages.x86_64-linux.spikes.$image" -o "$state/$image"
  (cd "$root" && nix develop -c go -C spikes/s2-image/upload build -o "$state/upload" .)
  img=$(echo "$state/$image"/*.img)
  echo "image: $img ($(du -h --apparent-size "$img" | cut -f1), on disk $(du -h "$img" | cut -f1))"
  python3 - "$img" <<'PY' 2>/dev/null || echo "(python3 is missing: no block count)"
import sys
n = z = 0
with open(sys.argv[1], 'rb') as f:
    zero = bytes(524288)
    while b := f.read(524288):
        n += 1; z += b.ljust(524288, b'\0') == zero
print(f"blocks: {n} of 512 KiB, {n - z} with data ({(n - z) / 2:.0f} MiB to upload), {z} zero")
PY
  exit ;;
--upload)
  img=$(echo "$state/$image"/*.img)
  label=$(jq -r .label "$state/$image"/nix-support/image-info.json)-$(jq -r .boot_mode "$state/$image"/nix-support/image-info.json)
  t0=$(ms)
  snap=$("$state/upload" -tag "$tagv" "$img" | tail -n1)
  t1=$(ms)
  aws ec2 wait snapshot-completed --snapshot-ids "$snap"
  t2=$(ms)
  ami=$(aws ec2 register-image --name "nixda-spike-s2-$label-$(date +%s)" \
    --architecture x86_64 --boot-mode "$(jq -r .boot_mode "$state/$image"/nix-support/image-info.json)" --ena-support --virtualization-type hvm --imds-support v2.0 \
    --root-device-name /dev/xvda \
    --block-device-mappings "DeviceName=/dev/xvda,Ebs={SnapshotId=$snap,VolumeType=gp3,DeleteOnTermination=true}" \
    --tag-specifications "ResourceType=image,Tags=[{Key=nixda:coordinator,Value=$tagv},{Key=nixda:image,Value=$label}]" \
    --query ImageId --output text)
  aws ec2 wait image-available --image-ids "$ami"
  t3=$(ms)
  echo "$ami" > "$state/ami-$image"
  echo "RESULT upload=$(bc <<<"$t1-$t0")s snapshot-completed=$(bc <<<"$t2-$t1")s ami-available=$(bc <<<"$t3-$t2")s total=$(bc <<<"$t3-$t0")s"
  echo "snapshot $snap, AMI $ami"
  exit ;;
--go) ;;
*) echo "unknown option $1"; exit 2 ;;
esac

ami=$(cat "$state/ami-$image")
# The launch template (free). Spot is set in CreateFleet. No user data, no key, no open port.
aws ec2 delete-launch-template --launch-template-name "$lt" >/dev/null 2>&1 || true
tags="[{Key=nixda:coordinator,Value=$tagv},{Key=Name,Value=$lt}]"
aws ec2 create-launch-template --launch-template-name "$lt" \
  --tag-specifications "ResourceType=launch-template,Tags=$tags" \
  --launch-template-data "$(jq -n --arg ami "$ami" --arg type "$type" --arg tagv "$tagv" '{
      ImageId: $ami, InstanceType: $type,
      CpuOptions: {NestedVirtualization: "enabled"},
      InstanceInitiatedShutdownBehavior: "terminate",
      MetadataOptions: {HttpTokens: "required", HttpPutResponseHopLimit: 1},
      TagSpecifications: [
        {ResourceType: "instance", Tags: [{Key: "nixda:coordinator", Value: $tagv}, {Key: "Name", Value: "nixda-spike-s2"}]},
        {ResourceType: "volume", Tags: [{Key: "nixda:coordinator", Value: $tagv}]}]}')" \
  --query 'LaunchTemplate.[LaunchTemplateId,LaunchTemplateName]' --output text

vpc=$(aws ec2 describe-vpcs --filters Name=isDefault,Values=true --query 'Vpcs[0].VpcId' --output text)
overrides=$(aws ec2 describe-subnets --filters "Name=vpc-id,Values=$vpc" --query 'Subnets[].SubnetId' --output json |
  jq -c 'map({SubnetId: .})')

echo "== CreateFleet (instant, spot, $type)"
treq=$(ms)
aws ec2 create-fleet --type instant \
  --target-capacity-specification TotalTargetCapacity=1,DefaultTargetCapacityType=spot \
  --spot-options AllocationStrategy=price-capacity-optimized \
  --launch-template-configs "[{\"LaunchTemplateSpecification\":{\"LaunchTemplateName\":\"$lt\",\"Version\":\"\$Latest\"},\"Overrides\":$overrides}]" \
  --tag-specifications "ResourceType=fleet,Tags=[{Key=nixda:coordinator,Value=$tagv}]" > "$state/fleet.json"
tresp=$(ms)
jq '{Instances: [.Instances[]?.InstanceIds[]], Errors}' "$state/fleet.json"
id=$(jq -r '.Instances[0].InstanceIds[0] // empty' "$state/fleet.json")
[ -n "$id" ] || { echo "no instance (see the errors above)"; exit 1; }
echo "$id" > "$state/instance"
echo "request $(date -u -d @"$treq" +%T.%3N)Z, CreateFleet returned after $(bc <<<"$tresp-$treq")s: $id"

# Poll the state every second until running, then the console every 2 s until S2-DONE (maximum 10 minutes).
trun="" tready="" tdown=""
: > "$state/console.txt"
for _ in $(seq 1 400); do
  now=$(ms)
  if [ -z "$trun" ]; then
    st=$(aws ec2 describe-instances --instance-ids "$id" --query 'Reservations[0].Instances[0].State.Name' --output text 2>/dev/null || echo unknown)
    [ "$st" = running ] && { trun=$now; echo "running after $(bc <<<"$trun-$treq")s"; }
    sleep 1; continue
  fi
  out=$(aws ec2 get-console-output --instance-id "$id" --latest --output text --query Output 2>&1) || {
    echo "get-console-output failed: ${out:0:200}"; case $out in *Unauthorized*|*AccessDenied*) break ;; esac; }
  if [ -z "$tready" ] && grep -aq '^S2 READY' <<<"$out"; then
    tready=$now; echo "S2 READY seen on the console after $(bc <<<"$tready-$treq")s"
  fi
  grep -a '^S2 ' <<<"$out" | grep -vxFf "$state/console.txt" | tee -a "$state/console.txt" || true
  grep -q 'S2-DONE' "$state/console.txt" && break
  st=$(aws ec2 describe-instances --instance-ids "$id" --query 'Reservations[0].Instances[0].State.Name' --output text)
  case $st in shutting-down|terminated) tdown=$now; echo "instance $st after $(bc <<<"$tdown-$treq")s"; break ;; esac
  sleep 2
done
aws ec2 describe-instances --instance-ids "$id" \
  --query 'Reservations[0].Instances[0].[InstanceType,Placement.AvailabilityZone,InstanceLifecycle,LaunchTime]' --output text
echo "RESULT request=$(date -u -d @"$treq" +%T.%3N)Z running=+$(bc <<<"${trun:-0}-$treq")s console-ready=+$(bc <<<"${tready:-$treq}-$treq")s shutting-down=+$(bc <<<"${tdown:-$treq}-$treq")s"
grep -a 'READY' "$state/console.txt" || true
