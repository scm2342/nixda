#!/usr/bin/env bash
# aws-e2e: the level C tests of Phase 2 (plans/09 §3) with a local coordinator VM (nix/e2e/coordinator.nix).
#   aws-e2e prepare   make the keys; build the VM, the worker image and nixda (local, free)
#   aws-e2e selftest  the VM without AWS: the setup, the daemon, the access of the client (local, free)
#   aws-e2e run       the test on AWS. It costs money (estimate: below 1 USD). Only with the agreement of the user.
#   aws-e2e check     the end check (read only)
#   aws-e2e cleanup   stop the VM; terminate the workers; delete the security groups, the FIS templates and the
#                     launch templates of the test (not the AMIs: they stay for the next run)
#   aws-e2e ssh ...   a root shell in the running VM (for example: aws-e2e ssh nixda status)
#   aws-e2e ec2-plan  the exit test with an EC2 coordinator (plans/09 §3.3): print the commands of the operator for
#                     the OpenTofu example (an administrator role applies it)
#   aws-e2e ec2-run   the test with the EC2 coordinator of the example: copy the system, switch, steps 4 to 7.
#                     It costs money. Only with the agreement of the user. Then the operator runs tofu destroy.
#   aws-e2e ec2-ssh ... a root shell on the EC2 coordinator
# Profiles: nixda-coordinator (the daemon, the upload; the permission set NixdaCoordinator), nixda (the security
# group, FIS, the cleanup of the launch templates; NixdaSpikes). Set NIXDA_E2E_USER to check the user of both.
# State: .state/aws-e2e (ignored by git). The directory vm/ is shared with the VM (/mnt/e2e).
set -euo pipefail
root=$(git rev-parse --show-toplevel)
state=$root/.state/aws-e2e
vm=$state/vm
coord=nixda-dev
e2etag=nixda-e2e
port=${NIXDA_E2E_PORT:-2222}
export AWS_REGION=eu-central-1 AWS_PAGER=""
e2e=$root#legacyPackages.x86_64-linux.e2e
fis_role=nixda-fis-spike-ec2
# The official NixOS AMI for the EC2 coordinator (S-3 option B; legacy BIOS).
ec2_ami=ami-0f6fd54ad89f65c5d # nixos/26.05.15642.64ac961a07ff-x86_64-linux

now() { date -u +%T; }
log() { echo "[$(now)] $*" | tee -a "$state/run.log"; }
die() { log "FAIL: $*"; exit 1; }
ec2c() { aws --profile nixda-coordinator ec2 "$@"; }
ec2s() { aws --profile nixda ec2 "$@"; }
# The coordinator: the local VM (port forwarding), or the EC2 instance (use_host).
host=127.0.0.1
ssh_base=()
use_host() {
  host=$1 port=$2
  ssh_base=(-F /dev/null -p "$port" -o IdentitiesOnly=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null
    -o LogLevel=ERROR -o ConnectTimeout=5)
  export NIX_SSHOPTS="${ssh_base[*]} -i $state/client_ed25519"
  store=ssh-ng://nixda@$host
}
use_host 127.0.0.1 "$port"
adm() { ssh "${ssh_base[@]}" -i "$state/admin_ed25519" "root@$host" "$@"; }
coord_filter="Name=tag:nixda:coordinator,Values=$coord"
e2e_filter="Name=tag:nixda:coordinator,Values=$e2etag"
live="Name=instance-state-name,Values=pending,running,stopping,stopped,shutting-down"

# wait_for SECONDS DESCRIPTION COMMAND...: run COMMAND every 5 s until it succeeds.
wait_for() {
  local t=$1 what=$2 end=$((SECONDS + $1))
  shift 2
  until "$@"; do
    [ $SECONDS -lt $end ] || die "timeout after ${t}s: $what"
    sleep 5
  done
}

prepare() {
  mkdir -p "$vm" "$state/tmp"
  chmod 700 "$state" "$vm"
  for k in admin client; do
    [ -f "$state/${k}_ed25519" ] || ssh-keygen -q -t ed25519 -N "" -C "nixda-e2e-$k" -f "$state/${k}_ed25519"
    cp "$state/${k}_ed25519.pub" "$vm/"
  done
  [ -f "$vm/worker_ed25519" ] || ssh-keygen -q -t ed25519 -N "" -C "nixda-e2e-worker" -f "$vm/worker_ed25519"
  if [ ! -f "$vm/signing.key" ]; then
    nix key generate-secret --key-name nixda-dev-e2e-1 > "$vm/signing.key"
    chmod 600 "$vm/signing.key"
  fi
  nix key convert-secret-to-public < "$vm/signing.key" > "$state/signing.pub"
  nix build -o "$state/coordinator-vm" "$e2e.coordinator-vm"
  nix build -o "$state/coordinator-config" "$e2e.coordinator-config"
  nix build -o "$state/coordinator-ec2" "$e2e.coordinator-ec2"
  nix build -o "$state/coordinator-ec2-config" "$e2e.coordinator-ec2-config"
  nix build -o "$state/worker-image" "$root#worker-image-aws"
  nix build -o "$state/nixda" "$root#nixda"
  # Only the evaluation: the builds run on the workers.
  nix eval --raw "$e2e.quick.drvPath" > /dev/null
  nix eval --raw "$e2e.long.drvPath" > /dev/null
  echo "prepared: $state"
}

# The identities: the permission sets, and (with NIXDA_E2E_USER) the user. Never the administrator user.
preflight() {
  local p want arn
  for p in nixda:NixdaSpikes nixda-coordinator:NixdaCoordinator; do
    want=${p#*:} p=${p%%:*}
    arn=$(aws --profile "$p" sts get-caller-identity --query Arn --output text) ||
      die "profile $p: no credentials (aws sso login --sso-session nixda-agent)"
    case $arn in *"/AWSReservedSSO_${want}_"*) ;; *) die "profile $p: $arn is not the permission set $want" ;; esac
    if [ -n "${NIXDA_E2E_USER:-}" ] && [ "${arn##*/}" != "$NIXDA_E2E_USER" ]; then
      die "profile $p: the user is ${arn##*/}, not $NIXDA_E2E_USER"
    fi
  done
  # The CLI above can use cached role credentials, but the Go SDK of nixda refreshes the SSO token and must write
  # ~/.aws/sso/cache (read-only in an agent sandbox). So the token of the session must last for the run. A new
  # token lasts 60 min; a run takes about 30 min.
  local token exp
  token=~/.aws/sso/cache/$(printf nixda-agent | sha1sum | cut -d' ' -f1).json
  exp=$(jq -r .expiresAt "$token" 2> /dev/null) || exp=""
  [ -n "$exp" ] && [ "$(date -d "$exp" +%s)" -gt $(($(date +%s) + 2700)) ] ||
    die "the SSO token of nixda-agent expires at ${exp:-?} (less than 45 min): aws sso login --sso-session nixda-agent"
}

vm_running() { [ -f "$state/vm.pid" ] && kill -0 "$(cat "$state/vm.pid")" 2> /dev/null; }

stop_vm() {
  vm_running || return 0
  adm systemctl poweroff 2> /dev/null || true
  local pid end=$((SECONDS + 60))
  pid=$(cat "$state/vm.pid")
  while kill -0 "$pid" 2> /dev/null && [ $SECONDS -lt $end ]; do sleep 2; done
  kill "$pid" 2> /dev/null || true
  rm -f "$state/vm.pid"
  echo "VM stopped"
}

terminate_workers() {
  local ids
  ids=$(ec2c describe-instances --filters "$coord_filter" "$live" --query 'Reservations[].Instances[].InstanceId' \
    --output text)
  [ -n "$ids" ] || return 0
  echo "terminate: $ids"
  # shellcheck disable=SC2086
  ec2c terminate-instances --instance-ids $ids > /dev/null
  # shellcheck disable=SC2086
  ec2c wait instance-terminated --instance-ids $ids
}

delete_security_groups() {
  local sg
  for sg in $(ec2s describe-security-groups --filters "$e2e_filter" --query 'SecurityGroups[].GroupId' --output text); do
    # The network interfaces of terminated instances go away a short time later.
    for _ in $(seq 1 30); do
      ec2s delete-security-group --group-id "$sg" 2> /dev/null && { echo "deleted $sg"; break; }
      sleep 5
    done
  done
}

delete_fis_templates() {
  local t
  for t in $(aws --profile nixda fis list-experiment-templates \
    --query "experimentTemplates[?tags.\"nixda:coordinator\"=='$e2etag'].id" --output text); do
    aws --profile nixda fis delete-experiment-template --id "$t" > /dev/null && echo "deleted FIS template $t"
  done
}

cleanup() {
  if vm_running || [ "$host" != 127.0.0.1 ]; then
    adm journalctl -u nixda --no-pager > "$state/nixda.journal" 2> /dev/null || true
  fi
  # The EC2 coordinator stays (tofu destroy); its daemon stops, so that it starts no worker.
  if [ "$host" != 127.0.0.1 ]; then adm systemctl stop nixda 2> /dev/null || true; fi
  stop_vm
  terminate_workers
  delete_fis_templates
  delete_security_groups
  local t
  for t in $(ec2s describe-launch-templates --filters "$coord_filter" --query 'LaunchTemplates[].LaunchTemplateName' \
    --output text); do
    ec2s delete-launch-template --launch-template-name "$t" > /dev/null && echo "deleted launch template $t"
  done
}

# The end check (07 level C): no instance, no launch template version of a worker, no volume of the coordinator.
check() {
  local bad=0 n t
  n=$(ec2c describe-instances --filters "$coord_filter" "$live" --query 'length(Reservations[].Instances[])')
  [ "$n" = 0 ] || { log "end check: $n instances remain"; bad=1; }
  n=$(ec2s describe-volumes --filters "$coord_filter" --query 'length(Volumes)')
  [ "$n" = 0 ] || { log "end check: $n volumes remain"; bad=1; }
  for t in $(ec2s describe-launch-templates --filters "$coord_filter" --query 'LaunchTemplates[].LaunchTemplateId' \
    --output text); do
    # Version 1 is the base of the template; each worker version is deleted after the launch (09 §2.1).
    # shellcheck disable=SC2016 # a JMESPath literal, not a shell expression
    n=$(ec2s describe-launch-template-versions --launch-template-id "$t" \
      --query 'length(LaunchTemplateVersions[?VersionNumber > `1`])')
    [ "$n" = 0 ] || { log "end check: $t has $n worker versions"; bad=1; }
  done
  [ $bad = 0 ] && log "end check: nothing of the coordinator $coord remains"
  return $bad
}

status_json() { adm nixda status --json; }
no_workers() { [ "$(status_json | jq '.workers | length')" = 0 ]; }
# The instance of the worker with a lease (the build of the test), or nothing.
busy_instance() { status_json | jq -r '[.workers[] | select((.leases | length) > 0)][0].instance // empty'; }

run() {
  [ -x "$state/coordinator-vm/bin/run-nixda-dev-vm" ] || prepare
  preflight
  vm_running && die "a VM runs already (aws-e2e cleanup)"
  : > "$state/run.log"
  local run_id t0
  run_id=$(date -u +%Y%m%dT%H%M%S)
  log "run $run_id"
  trap 'log "exit: cleanup"; cleanup 2>&1 | tee -a "$state/run.log"' EXIT

  # 1. The network: the default VPC, a security group for this run (SSH only from this host).
  local vpc subnets myip sg
  vpc=$(ec2s describe-vpcs --filters Name=isDefault,Values=true --query 'Vpcs[0].VpcId' --output text)
  [ "$vpc" != None ] || die "no default VPC in $AWS_REGION"
  subnets=$(ec2s describe-subnets --filters "Name=vpc-id,Values=$vpc" Name=default-for-az,Values=true \
    --query 'Subnets[].SubnetId' --output json)
  myip=$(curl -sf https://checkip.amazonaws.com)
  sg=$(ec2s create-security-group --group-name "nixda-e2e-$run_id" --vpc-id "$vpc" \
    --description "nixda aws-e2e $run_id: SSH from the coordinator" \
    --tag-specifications "ResourceType=security-group,Tags=[{Key=nixda:coordinator,Value=$e2etag},{Key=nixda:e2e,Value=$run_id}]" \
    --query GroupId --output text)
  ec2s authorize-security-group-ingress --group-id "$sg" --protocol tcp --port 22 --cidr "$myip/32" > /dev/null
  log "network: $vpc, subnets $(jq -c . <<< "$subnets"), $sg (SSH from $myip)"
  jq -n --arg key "$(cat "$vm/worker_ed25519.pub")" --arg sg "$sg" --argjson subnets "$subnets" \
    '{sshPublicKey: $key, providers: {aws: {subnetIds: $subnets, securityGroupIds: [$sg]}}}' > "$vm/runtime.json"
  jq -s '.[0] * .[1]' "$state/coordinator-config" "$vm/runtime.json" > "$state/host-config.json"
  "$state/nixda/bin/nixda" config check --config "$state/host-config.json"

  # 2. The image (step e). The upload is idempotent (the tag nixda:source).
  t0=$SECONDS
  log "upload-image $(readlink -f "$state/worker-image")"
  AWS_PROFILE=nixda-coordinator "$state/nixda/bin/nixda" aws upload-image --config "$state/host-config.json" \
    --label worker "$(readlink -f "$state/worker-image")" 2>&1 | tee -a "$state/run.log"
  log "upload-image: $((SECONDS - t0)) s"
  AWS_PROFILE=nixda-coordinator "$state/nixda/bin/nixda" aws images list --config "$state/host-config.json" |
    tee -a "$state/run.log"

  # 3. The coordinator: a new disk for each run, so that the builds are not in its store. Zero workers at the start.
  local exp_at
  aws configure export-credentials --profile nixda-coordinator --format env-no-export > "$vm/aws.env"
  chmod 600 "$vm/aws.env"
  exp_at=$(sed -n 's/^AWS_CREDENTIAL_EXPIRATION=//p' "$vm/aws.env")
  if [ -n "$exp_at" ] && [ $(($(date -d "$exp_at" +%s) - $(date +%s))) -lt 5400 ]; then
    die "the credentials expire at $exp_at (less than 90 minutes): remove ~/.aws/cli/cache and log in again"
  fi
  start_vm
  no_workers || die "workers at the start"
  log "coordinator ready (0 workers)"
  exercise
}

# The steps 4 to 7 of 09 §3 on the coordinator of use_host.
exercise() {
  local t0
  # 4. The first build: a worker starts on demand; the result is signed on the coordinator.
  local out
  t0=$SECONDS
  log "build quick"
  out=$(nix build --store "$store" --eval-store auto --no-link --print-out-paths -L "$e2e.quick" \
    2> "$state/client-quick.log") || { tail -30 "$state/client-quick.log"; die "build quick"; }
  log "build quick: $((SECONDS - t0)) s, $out"
  nix path-info --store "$store" --sigs "$out" | grep -q "nixda-dev-e2e-1:" || die "the result has no signature"
  log "the result is signed by nixda-dev-e2e-1"

  # 5. The second build; FIS interrupts its worker (S-5). The build moves to another worker and succeeds.
  local client inst account tpl exp_id rc
  t0=$SECONDS
  log "build long (in the background)"
  nix build --store "$store" --eval-store auto --no-link -L "$e2e.long" > "$state/client-long.log" 2>&1 &
  client=$!
  wait_for 900 "the test driver of long" grep -q 'starting vm' "$state/client-long.log"
  inst=$(busy_instance)
  [ -n "$inst" ] || die "no worker with a lease"
  sleep 20
  account=$(aws --profile nixda sts get-caller-identity --query Account --output text)
  tpl=$(aws --profile nixda fis create-experiment-template --cli-input-json "$(jq -n \
    --arg role "arn:aws:iam::$account:role/$fis_role" --arg tag "$e2etag" \
    --arg arn "arn:aws:ec2:$AWS_REGION:$account:instance/$inst" '{
      description: "nixda aws-e2e: spot interruption", roleArn: $role, stopConditions: [{source: "none"}],
      targets: {spot: {resourceType: "aws:ec2:spot-instance", resourceArns: [$arn], selectionMode: "ALL"}},
      actions: {interrupt: {actionId: "aws:ec2:send-spot-instance-interruptions",
        parameters: {durationBeforeInterruption: "PT2M"}, targets: {SpotInstances: "spot"}}},
      tags: {"nixda:coordinator": $tag}}')" --query experimentTemplate.id --output text)
  exp_id=$(aws --profile nixda fis start-experiment --experiment-template-id "$tpl" --tags "nixda:coordinator=$e2etag" \
    --query experiment.id --output text)
  log "FIS: interrupt $inst (experiment $exp_id)"
  rc=0
  wait "$client" || rc=$?
  log "build long: exit $rc after $((SECONDS - t0)) s"
  grep -E '^nixda:|again on another worker' "$state/client-long.log" | tee -a "$state/run.log" || true
  [ $rc = 0 ] || { tail -30 "$state/client-long.log"; die "build long"; }
  grep -q 'again on another worker' "$state/client-long.log" || die "the client got no message about the move"
  adm nixda workers | tee -a "$state/run.log"

  # 6. After the idle timeout (5 minutes), no worker runs.
  t0=$SECONDS
  wait_for 900 "zero workers after the idle timeout" no_workers
  log "zero workers after $((SECONDS - t0)) s"
  adm nixda status | tee -a "$state/run.log"
  adm curl -sf http://127.0.0.1:9469/metrics > "$state/metrics.txt" || true
  adm journalctl -u nixda --no-pager > "$state/nixda.journal" || true

  # 7. The end check (after the stop of the coordinator and the cleanup of the test resources).
  trap - EXIT
  cleanup 2>&1 | tee -a "$state/run.log"
  check
  log "PASS"
}

# The coordinator of the OpenTofu example (09 §3.3): the instance with the tag Name, the subnets of the example, the
# security group of the workers.
ec2_discover() {
  local filter="Name=tag:nixda:infra,Values=$coord"
  ec2_ip=$(ec2s describe-instances --filters "$filter" "Name=tag:Name,Values=nixda-$coord-coordinator" \
    Name=instance-state-name,Values=running --query 'Reservations[0].Instances[0].PublicIpAddress' --output text)
  [ "$ec2_ip" != None ] || die "no running coordinator instance (tag nixda:infra=$coord): aws-e2e ec2-plan"
  ec2_subnets=$(ec2s describe-subnets --filters "$filter" --query 'Subnets[].SubnetId' --output json)
  ec2_sg=$(ec2s describe-security-groups --filters "$filter" "Name=group-name,Values=nixda-$coord-worker" \
    --query 'SecurityGroups[0].GroupId' --output text)
  [ "$ec2_sg" != None ] || die "no security group nixda-$coord-worker"
}

ec2_plan() {
  [ -f "$state/admin_ed25519.pub" ] || prepare
  local myip
  myip=$(curl -sf https://checkip.amazonaws.com)
  cat << EOT
# The operator, with an administrator role (question 17). Profile: nixda-admin. In the devshell (tofu).
mkdir -p $state/tofu && cp $root/examples/aws/*.tf $root/examples/aws/*.tftpl $state/tofu/
cd $state/tofu
export AWS_PROFILE=nixda-admin
tofu init
tofu apply -var coordinator_id=$coord -var coordinator_ami=$ec2_ami \
  -var coordinator_ssh_key="\$(cat $state/admin_ed25519.pub)" \
  -var 'client_cidrs=["$myip/32"]'
# After the test (aws-e2e ec2-run):
tofu destroy -var coordinator_id=$coord -var coordinator_ami=$ec2_ami \
  -var coordinator_ssh_key="\$(cat $state/admin_ed25519.pub)" \
  -var 'client_cidrs=["$myip/32"]'
EOT
}

ec2_run() {
  [ -f "$state/coordinator-ec2-config" ] || prepare
  preflight
  : > "$state/run.log"
  local run_id t0 sys
  run_id=$(date -u +%Y%m%dT%H%M%S)
  log "run $run_id (EC2 coordinator)"
  ec2_discover
  use_host "$ec2_ip" 22
  log "coordinator $ec2_ip, subnets $(jq -c . <<< "$ec2_subnets"), workers $ec2_sg"
  trap 'log "exit: cleanup"; cleanup 2>&1 | tee -a "$state/run.log"' EXIT
  jq -n --arg key "$(cat "$vm/worker_ed25519.pub")" --arg sg "$ec2_sg" --argjson subnets "$ec2_subnets" \
    '{sshPublicKey: $key, providers: {aws: {subnetIds: $subnets, securityGroupIds: [$sg]}}}' > "$vm/runtime.json"
  jq -s '.[0] * .[1]' "$state/coordinator-ec2-config" "$vm/runtime.json" > "$state/host-config.json"
  "$state/nixda/bin/nixda" config check --config "$state/host-config.json"

  # 0. The image: already uploaded for the coordinator ID (idempotent).
  AWS_PROFILE=nixda-coordinator "$state/nixda/bin/nixda" aws upload-image --config "$state/host-config.json" \
    --label worker "$(readlink -f "$state/worker-image")" 2>&1 | tee -a "$state/run.log"

  # 1. The system of the coordinator (S-3 option B): the values of the run, nix copy, switch.
  wait_for 300 "SSH to the coordinator" adm true
  t0=$SECONDS
  # shellcheck disable=SC2029 # the paths expand on this host
  tar -C "$vm" -c worker_ed25519 signing.key client_ed25519.pub admin_ed25519.pub runtime.json |
    adm "install -d -m 0700 /var/lib/nixda-e2e && tar -C /var/lib/nixda-e2e -x"
  sys=$(readlink -f "$state/coordinator-ec2")
  # root is trusted, but the remote daemon rejected a path with a signature of a key that it does not trust.
  NIX_SSHOPTS="${ssh_base[*]} -i $state/admin_ed25519" nix copy --no-check-sigs --substitute-on-destination \
    --to "ssh-ng://root@$host" "$sys"
  # shellcheck disable=SC2029
  adm "nix-env -p /nix/var/nix/profiles/system --set $sys && $sys/bin/switch-to-configuration switch" 2>&1 |
    tail -5 | tee -a "$state/run.log" || true
  wait_for 120 "SSH after the switch" adm true
  # shellcheck disable=SC2029
  [ "$(adm readlink /run/current-system)" = "$sys" ] || die "the switch failed"
  wait_for 120 "nixda.service" adm systemctl is-active --quiet nixda
  wait_for 60 "the daemon" adm nixda status > /dev/null
  log "coordinator ready after $((SECONDS - t0)) s"
  # The results of an earlier run are in the store of the instance: delete them, so that the workers build again.
  # shellcheck disable=SC2046,SC2029
  adm nix-store --delete $(nix eval --raw "$e2e.quick.outPath") $(nix eval --raw "$e2e.long.outPath") \
    > /dev/null 2>&1 || true
  no_workers || die "workers at the start"
  exercise
  log "the coordinator instance stays: tofu destroy (aws-e2e ec2-plan)"
}

# start_vm: a new disk for each run, so that the builds of the tests are not in the store of the coordinator.
# LD_LIBRARY_PATH of the host shell can hold libraries of another glibc (QEMU then fails).
start_vm() {
  rm -f "$state/disk.qcow2"
  NIXDA_E2E_DIR=$vm NIX_DISK_IMAGE=$state/disk.qcow2 QEMU_NET_OPTS="hostfwd=tcp:127.0.0.1:$port-:22" \
    TMPDIR=$state/tmp LD_LIBRARY_PATH='' setsid "$state/coordinator-vm/bin/run-nixda-dev-vm" < /dev/null > "$state/vm.log" 2>&1 &
  echo $! > "$state/vm.pid"
  wait_for 300 "SSH to the VM" adm true
  wait_for 120 "nixda.service" adm systemctl is-active --quiet nixda
  wait_for 60 "the daemon" adm nixda status > /dev/null
}

# The VM without AWS: placeholder values and no credentials. It checks the setup, the daemon and the client access.
selftest() {
  [ -x "$state/coordinator-vm/bin/run-nixda-dev-vm" ] || prepare
  vm_running && die "a VM runs already (aws-e2e cleanup)"
  : > "$state/run.log"
  printf 'AWS_ACCESS_KEY_ID=none\nAWS_SECRET_ACCESS_KEY=none\n' > "$vm/aws.env"
  jq -n --arg key "$(cat "$vm/worker_ed25519.pub")" \
    '{sshPublicKey: $key, providers: {aws: {subnetIds: ["subnet-0"], securityGroupIds: ["sg-0"]}}}' > "$vm/runtime.json"
  trap 'stop_vm; rm -f "$vm/aws.env"' EXIT
  start_vm
  adm nixda status
  no_workers || die "workers at the start"
  nix store info --store "$store" || die "the client cannot use the store of the coordinator"
  log "selftest: PASS"
}

mkdir -p "$state"
case ${1:-} in
prepare) prepare ;;
selftest) selftest ;;
run) run ;;
check) check ;;
cleanup) cleanup ;;
ssh) shift; adm "$@" ;;
ec2-plan) ec2_plan ;;
ec2-run) ec2_run ;;
ec2-ssh) shift; ec2_discover; use_host "$ec2_ip" 22; adm "$@" ;;
*) sed -n '2,17p' "$0" | sed 's/^# \{0,1\}//'; exit 2 ;;
esac
