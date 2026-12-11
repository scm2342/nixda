#!/usr/bin/env bash
# Spike S-5: a spot interruption with AWS FIS (03 §4). One m8i.large spot instance (official NixOS AMI), a remote
# build from this host in remote store mode, then the FIS action aws:ec2:send-spot-instance-interruptions.
# It logs: the rebalance recommendation and the notice in the metadata service, the shutdown, the termination, and
# what the Nix client sees.
#   ./run.sh            build the slow derivation, make the SSH key (free, local)
#   ./run.sh --go       the experiment (FIS costs 0.10 USD per action-minute)
#   ./run.sh --cleanup  terminate the instances; delete the FIS templates, launch template, security group, key pair
# Needs the role nixda-fis-spike-ec2 (made by the user). Profile nixda; each resource has the tag nixda:coordinator=spike-s5.
set -euo pipefail
export AWS_PROFILE=${AWS_PROFILE:-nixda} AWS_REGION=${AWS_REGION:-eu-central-1} AWS_PAGER=""
cd "$(dirname "$0")"
root=$(git rev-parse --show-toplevel)
type=${TYPE:-m8i.large}
ami="ami-0f6fd54ad89f65c5d" # nixos/26.05.15642.64ac961a07ff-x86_64-linux
tagv=spike-s5
name=nixda-spike-s5
state=$PWD/.state && mkdir -p "$state"
filter="Name=tag:nixda:coordinator,Values=$tagv"
key=$state/id_ed25519
ssh_opts=(-i "$key" -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR -o ConnectTimeout=3
  -o ServerAliveInterval=5 -o ServerAliveCountMax=3)
now() { date -u +%T.%3N; }
log() { echo "[$(now)] $*" | tee -a "$state/run.log"; }
slow=$root#legacyPackages.x86_64-linux.spikes.s5-slow

cleanup() {
  for t in $(aws fis list-experiment-templates --query "experimentTemplates[?tags.\"nixda:coordinator\"=='$tagv'].id" --output text); do
    aws fis delete-experiment-template --id "$t" >/dev/null && echo "deleted FIS template $t"
  done
  ids=$(aws ec2 describe-instances --filters "$filter" Name=instance-state-name,Values=pending,running,stopping,stopped,shutting-down \
    --query 'Reservations[].Instances[].InstanceId' --output text)
  if [ -n "$ids" ]; then
    # shellcheck disable=SC2086
    aws ec2 terminate-instances --instance-ids $ids --output text >/dev/null
    # shellcheck disable=SC2086
    aws ec2 wait instance-terminated --instance-ids $ids
  fi
  aws ec2 delete-launch-template --launch-template-name "$name" --output text >/dev/null 2>&1 && echo "deleted launch template" || true
  for sg in $(aws ec2 describe-security-groups --filters "$filter" --query 'SecurityGroups[].GroupId' --output text); do
    aws ec2 delete-security-group --group-id "$sg" && echo "deleted $sg"
  done
  aws ec2 describe-key-pairs --filters "$filter" --query 'KeyPairs[].KeyName' --output text | grep -q . &&
    aws ec2 delete-key-pair --key-name "$name" >/dev/null && echo "deleted key pair $name"
  true
}

case ${1:-} in
--cleanup) cleanup; exit ;;
'')
  nix build "$slow" --dry-run 2>&1 | tail -3
  [ -f "$key" ] || ssh-keygen -q -t ed25519 -N "" -C "$name" -f "$key"
  echo "public IPv4 of this host: $(curl -s https://checkip.amazonaws.com)"
  exit ;;
--go) ;;
*) echo "unknown option $1"; exit 2 ;;
esac

account=$(aws sts get-caller-identity --query Account --output text)
role=arn:aws:iam::$account:role/nixda-fis-spike-ec2
aws iam get-role --role-name nixda-fis-spike-ec2 >/dev/null 2>&1 || log "note: cannot read the role (no iam:GetRole); FIS will tell"
: > "$state/run.log"

# The key pair, the security group (port 22 only from this host), the launch template.
aws ec2 describe-key-pairs --key-names "$name" >/dev/null 2>&1 || aws ec2 import-key-pair --key-name "$name" \
  --public-key-material "fileb://$key.pub" --tag-specifications "ResourceType=key-pair,Tags=[{Key=nixda:coordinator,Value=$tagv}]" >/dev/null
vpc=$(aws ec2 describe-vpcs --filters Name=isDefault,Values=true --query 'Vpcs[0].VpcId' --output text)
sg=$(aws ec2 describe-security-groups --filters "$filter" --query 'SecurityGroups[0].GroupId' --output text)
[ "$sg" != None ] || sg=$(aws ec2 create-security-group --group-name "$name" --description "nixda spike S-5: SSH from one address" \
  --vpc-id "$vpc" --tag-specifications "ResourceType=security-group,Tags=[{Key=nixda:coordinator,Value=$tagv}]" --query GroupId --output text)
myip=$(curl -s https://checkip.amazonaws.com)
aws ec2 authorize-security-group-ingress --group-id "$sg" --protocol tcp --port 22 --cidr "$myip/32" >/dev/null 2>&1 || true
ud=$(printf '#!/bin/sh\nPATH=/run/current-system/sw/bin:$PATH shutdown -h +40 "S-5 deadline"\n' | base64 -w0)
aws ec2 delete-launch-template --launch-template-name "$name" >/dev/null 2>&1 || true
aws ec2 create-launch-template --launch-template-name "$name" \
  --tag-specifications "ResourceType=launch-template,Tags=[{Key=nixda:coordinator,Value=$tagv}]" \
  --launch-template-data "$(jq -n --arg ami "$ami" --arg type "$type" --arg tagv "$tagv" --arg key "$name" --arg sg "$sg" \
    --arg ud "$ud" --arg n "$name" '{
      ImageId: $ami, InstanceType: $type, KeyName: $key, SecurityGroupIds: [$sg], UserData: $ud,
      InstanceInitiatedShutdownBehavior: "terminate",
      MetadataOptions: {HttpTokens: "required", HttpPutResponseHopLimit: 1},
      BlockDeviceMappings: [{DeviceName: "/dev/xvda", Ebs: {VolumeSize: 20, VolumeType: "gp3", DeleteOnTermination: true}}],
      TagSpecifications: [
        {ResourceType: "instance", Tags: [{Key: "nixda:coordinator", Value: $tagv}, {Key: "Name", Value: $n}]},
        {ResourceType: "volume", Tags: [{Key: "nixda:coordinator", Value: $tagv}]}]}')" >/dev/null
overrides=$(aws ec2 describe-subnets --filters "Name=vpc-id,Values=$vpc" --query 'Subnets[].SubnetId' --output json | jq -c 'map({SubnetId: .})')

log "CreateFleet (instant, spot, $type)"
aws ec2 create-fleet --type instant \
  --target-capacity-specification TotalTargetCapacity=1,DefaultTargetCapacityType=spot \
  --spot-options AllocationStrategy=price-capacity-optimized \
  --launch-template-configs "[{\"LaunchTemplateSpecification\":{\"LaunchTemplateName\":\"$name\",\"Version\":\"\$Latest\"},\"Overrides\":$overrides}]" \
  --tag-specifications "ResourceType=fleet,Tags=[{Key=nixda:coordinator,Value=$tagv}]" > "$state/fleet.json"
id=$(jq -r '.Instances[0].InstanceIds[0] // empty' "$state/fleet.json")
[ -n "$id" ] || { jq .Errors "$state/fleet.json"; exit 1; }
trap 'log "error: terminate $id"; aws ec2 terminate-instances --instance-ids "$id" --output text >/dev/null' ERR
aws ec2 wait instance-running --instance-ids "$id"
ip=$(aws ec2 describe-instances --instance-ids "$id" --query 'Reservations[0].Instances[0].PublicIpAddress' --output text)
log "instance $id running, $ip"
for _ in $(seq 1 150); do ssh "${ssh_opts[@]}" "root@$ip" true 2>/dev/null && break; sleep 2; done
ssh "${ssh_opts[@]}" "root@$ip" 'cat > /root/monitor.sh && chmod +x /root/monitor.sh && systemd-run --unit=s5-monitor /root/monitor.sh' < monitor.sh
sleep 3
ssh "${ssh_opts[@]}" "root@$ip" cat /root/s5.log | grep -q 'monitor started' || { log "the monitor does not write"; false; }
log "SSH ready, monitor started"

# The client: a build of 15 minutes in remote store mode. Each line gets the local time.
(NIX_SSHOPTS="${ssh_opts[*]}" nix build --store "ssh-ng://root@$ip" --eval-store auto --no-link -L "$slow" 2>&1
 echo "nix build exit $?") | while IFS= read -r l; do echo "$(now) $l"; done > "$state/client.log" &
client=$!
for _ in $(seq 1 90); do grep -q 'tick 10 ' "$state/client.log" && break; sleep 2; done
if ! grep -q 'tick 10 ' "$state/client.log"; then
  log "the build does not run (no FIS experiment):"; tail -20 "$state/client.log"; false
fi
log "the build runs: $(grep -c tick "$state/client.log") ticks"

# The FIS experiment: notice now, interruption after 2 minutes (the minimum).
tpl=$(aws fis create-experiment-template --cli-input-json "$(jq -n --arg role "$role" --arg tagv "$tagv" \
  --arg arn "arn:aws:ec2:$AWS_REGION:$account:instance/$id" '{
    description: "nixda spike S-5: spot interruption", roleArn: $role, stopConditions: [{source: "none"}],
    targets: {spot: {resourceType: "aws:ec2:spot-instance", resourceArns: [$arn], selectionMode: "ALL"}},
    actions: {interrupt: {actionId: "aws:ec2:send-spot-instance-interruptions",
      parameters: {durationBeforeInterruption: "PT2M"}, targets: {SpotInstances: "spot"}}},
    tags: {"nixda:coordinator": $tagv}}')" --query experimentTemplate.id --output text)
exp=$(aws fis start-experiment --experiment-template-id "$tpl" --tags "nixda:coordinator=$tagv" --query experiment.id --output text)
log "FIS experiment $exp started (template $tpl)"

# Follow: the experiment, the instance, the monitor log (as long as SSH works), the client.
le="" li="" lc=0
for _ in $(seq 1 240); do
  e=$(aws fis get-experiment --id "$exp" --query 'experiment.[state.status,actions.interrupt.state.status]' --output text | tr '\t' /)
  i=$(aws ec2 describe-instances --instance-ids "$id" --query 'Reservations[0].Instances[0].[State.Name,StateReason.Code]' --output text | tr '\t' /)
  [ "$e" != "$le" ] && log "experiment: $e"; le=$e
  [ "$i" != "$li" ] && log "instance: $i"; li=$i
  ssh "${ssh_opts[@]}" "root@$ip" cat /root/s5.log > "$state/monitor.new" 2>/dev/null && cp "$state/monitor.new" "$state/monitor.log"
  c=$(wc -l < "$state/client.log"); [ "$c" != "$lc" ] && tail -n +"$((lc + 1))" "$state/client.log" | grep -v ' tick ' || true; lc=$c
  case $i in terminated*) kill -0 "$client" 2>/dev/null || break ;; esac
  sleep 2
done
log "monitor log of the instance:"; cat "$state/monitor.log" 2>/dev/null || echo "(none: read the serial console later)"
log "client: last tick $(grep ' tick ' "$state/client.log" | tail -1)"; grep -v ' tick ' "$state/client.log" | tail -8
aws fis get-experiment --id "$exp" --query 'experiment.{start:startTime,end:endTime,state:state,action:actions.interrupt}' --output json
kill "$client" 2>/dev/null || true
