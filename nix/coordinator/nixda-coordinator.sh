#!/usr/bin/env bash
# nixda-coordinator: start and stop a coordinator on EC2 that runs only when it is needed (plans/11 §2.2).
#
#   nixda-coordinator up              start the instance; wait until nixda answers through SSH
#   nixda-coordinator down [--force]  stop the instance; refuse when builds run or wait (--force: stop anyway)
#   nixda-coordinator status          the state of the instance, and nixda status when it runs
#
# The instance has the tag nixda:coordinator-instance=<ID> (the OpenTofu example). The AWS role needs only the policy
# of the output operator_policy. SSH goes to the root user of the coordinator (default: the host nixda-root of the SSH
# config; plans/11 §2.6: the address in the Nebula network).
set -euo pipefail

: "${AWS_PROFILE:=nixda-operator}"
: "${AWS_REGION:=eu-central-1}"
export AWS_PROFILE AWS_REGION
id=${NIXDA_COORDINATOR_ID:-nixda}
ssh_host=${NIXDA_COORDINATOR_SSH:-nixda-root}
timeout=${NIXDA_COORDINATOR_TIMEOUT:-300}
poll=${NIXDA_COORDINATOR_POLL:-5}

usage() {
  echo "usage: nixda-coordinator up | down [--force] | status" >&2
  exit 2
}

log() { echo "nixda-coordinator: $*" >&2; }
die() {
  log "$*"
  exit 1
}

# instance prints "<instance ID> <state> <public IPv4 or None> <type>" of the coordinator instance.
instance() {
  local out
  out=$(aws ec2 describe-instances --output text \
    --filters "Name=tag:nixda:coordinator-instance,Values=$id" \
    "Name=instance-state-name,Values=pending,running,stopping,stopped" \
    --query 'Reservations[].Instances[].[InstanceId,State.Name,PublicIpAddress,InstanceType]')
  [ -n "$out" ] || die "no instance with the tag nixda:coordinator-instance=$id (region $AWS_REGION)"
  [ "$(wc -l <<<"$out")" -eq 1 ] || die "more than one instance with the tag nixda:coordinator-instance=$id"
  echo "$out"
}

remote() {
  ssh -o BatchMode=yes -o ConnectTimeout=10 "$ssh_host" "$@"
}

cmd_up() {
  local iid state rest
  read -r iid state rest <<<"$(instance)"
  case $state in
  running) log "$iid runs already" ;;
  stopping)
    log "$iid stops; waiting"
    aws ec2 wait instance-stopped --instance-ids "$iid"
    aws ec2 start-instances --instance-ids "$iid" >/dev/null
    ;;
  stopped)
    log "starting $iid"
    aws ec2 start-instances --instance-ids "$iid" >/dev/null
    ;;
  pending) ;;
  *) die "$iid is $state" ;;
  esac
  aws ec2 wait instance-running --instance-ids "$iid"
  log "$iid runs; waiting for nixda through SSH ($ssh_host, at most ${timeout} s)"
  local start=$SECONDS
  until remote nixda status >/dev/null 2>&1; do
    [ $((SECONDS - start)) -lt "$timeout" ] || die "no answer of nixda through SSH ($ssh_host) after ${timeout} s"
    sleep "$poll"
  done
  remote nixda status
}

cmd_down() {
  local force=0
  case ${1:-} in
  --force) force=1 ;;
  "") ;;
  *) usage ;;
  esac
  local iid state rest
  read -r iid state rest <<<"$(instance)"
  case $state in
  stopped)
    log "$iid is stopped already"
    return
    ;;
  stopping) ;;
  *)
    local st
    if st=$(remote nixda status --json); then
      local busy workers
      busy=$(jq '([.workers[]? | .leases // [] | length] | add // 0) + (.queue // [] | length)' <<<"$st")
      if [ "$busy" -gt 0 ] && [ "$force" -eq 0 ]; then
        remote nixda status >&2 || true
        die "$busy builds run or wait; stop anyway with: nixda-coordinator down --force"
      fi
      # Terminate the workers now: else they run until the dead-man check stops them.
      workers=$(jq -r '.workers[]?.id' <<<"$st")
      for w in $workers; do
        log "terminating the worker $w"
        remote nixda workers terminate "$w" || [ "$force" -eq 1 ] || die "cannot terminate the worker $w"
      done
    elif [ "$force" -eq 0 ]; then
      die "cannot read nixda status through SSH ($ssh_host); stop anyway with: nixda-coordinator down --force"
    fi
    log "stopping $iid"
    aws ec2 stop-instances --instance-ids "$iid" >/dev/null
    ;;
  esac
  aws ec2 wait instance-stopped --instance-ids "$iid"
  log "$iid is stopped"
}

cmd_status() {
  local iid state ip type
  read -r iid state ip type <<<"$(instance)"
  echo "instance $iid ($type): $state, public address $ip"
  if [ "$state" = running ]; then
    remote nixda status || log "no answer of nixda through SSH ($ssh_host)"
  fi
}

case ${1:-} in
up) cmd_up ;;
down)
  shift
  cmd_down "$@"
  ;;
status) cmd_status ;;
*) usage ;;
esac
