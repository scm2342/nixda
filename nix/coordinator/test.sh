#!/usr/bin/env bash
# The test of nixda-coordinator (plans/11 step b): a fake aws and a fake ssh in PATH. Usage: test.sh <script>
set -euo pipefail
script=$1
t=$(mktemp -d)
mkdir "$t/bin"
export FAKE=$t NIXDA_COORDINATOR_POLL=0 NIXDA_COORDINATOR_TIMEOUT=2

# fake aws: the state of the instance is in $FAKE/state; each call goes to $FAKE/aws.log.
cat >"$t/bin/aws" <<'EOF'
#!/usr/bin/env bash
echo "$*" >>"$FAKE/aws.log"
case "$1 $2" in
"ec2 describe-instances") printf 'i-1\t%s\t%s\tt3a.small\n' "$(cat "$FAKE/state")" 198.51.100.7 ;;
"ec2 start-instances") echo running >"$FAKE/state" ;;
"ec2 stop-instances") echo stopped >"$FAKE/state" ;;
"ec2 wait") ;;
*) echo "fake aws: $*" >&2; exit 1 ;;
esac
EOF
# fake ssh: nixda status --json prints $FAKE/status.json; without it, ssh fails (no answer).
cat >"$t/bin/ssh" <<'EOF'
#!/usr/bin/env bash
while [ "${1#-}" != "$1" ]; do shift 2; done
host=$1; shift
echo "$host $*" >>"$FAKE/ssh.log"
[ -e "$FAKE/status.json" ] || exit 255
case "$*" in
"nixda status --json") cat "$FAKE/status.json" ;;
"nixda status") echo "pools: ..." ;;
"nixda workers terminate "*) ;;
*) exit 1 ;;
esac
EOF
# The Nix sandbox has no /usr/bin/env.
sed -i "1s|.*|#!$(command -v bash)|" "$t/bin/aws" "$t/bin/ssh"
chmod +x "$t/bin/aws" "$t/bin/ssh"
export PATH="$t/bin:$PATH"

reset() {
  echo "$1" >"$t/state"
  rm -f "$t/aws.log" "$t/ssh.log" "$t/status.json"
  touch "$t/aws.log" "$t/ssh.log"
  if [ -n "${2:-}" ]; then echo "$2" >"$t/status.json"; fi
}
fail() {
  echo "FAIL: $*" >&2
  exit 1
}
idle='{"workers":[{"id":"w1","leases":[]}],"queue":[]}'
busy='{"workers":[{"id":"w1","leases":["/nix/store/x.drv"]}],"queue":[]}'
queued='{"workers":[],"queue":[{"drvPath":"/nix/store/y.drv"}]}'

# up: a stopped instance starts; nixda answers.
reset stopped "$idle"
bash "$script" up >/dev/null 2>&1 || fail "up"
grep -q "start-instances --instance-ids i-1" "$t/aws.log" || fail "up: no start"
grep -q "nixda-root nixda status" "$t/ssh.log" || fail "up: no status through SSH"
grep -q "tag:nixda:coordinator-instance,Values=nixda" "$t/aws.log" || fail "up: the tag filter"

# up: no answer through SSH → failure after the time limit.
reset stopped
if bash "$script" up >/dev/null 2>&1; then fail "up without SSH must fail"; fi

# down: builds run → refused, no stop.
reset running "$busy"
if bash "$script" down >/dev/null 2>&1; then fail "down with a running build must fail"; fi
grep -q stop-instances "$t/aws.log" && fail "down with a running build: stopped"

# down: a waiting build → refused.
reset running "$queued"
if bash "$script" down >/dev/null 2>&1; then fail "down with a waiting build must fail"; fi

# down --force: stops; terminates the worker.
reset running "$busy"
bash "$script" down --force >/dev/null 2>&1 || fail "down --force"
grep -q "stop-instances --instance-ids i-1" "$t/aws.log" || fail "down --force: no stop"

# down: idle → terminates the workers, then stops.
reset running "$idle"
bash "$script" down >/dev/null 2>&1 || fail "down"
grep -q "nixda workers terminate w1" "$t/ssh.log" || fail "down: the worker is not terminated"
grep -q "stop-instances" "$t/aws.log" || fail "down: no stop"

# down: no answer through SSH → refused without --force.
reset running
if bash "$script" down >/dev/null 2>&1; then fail "down without SSH must fail"; fi
grep -q stop-instances "$t/aws.log" && fail "down without SSH: stopped"

# status; the environment selects the ID and the SSH host.
reset running "$idle"
out=$(NIXDA_COORDINATOR_ID=c2 NIXDA_COORDINATOR_SSH=other bash "$script" status 2>&1) || fail "status"
grep -q "running, public address 198.51.100.7" <<<"$out" || fail "status: $out"
grep -q "Values=c2" "$t/aws.log" || fail "status: NIXDA_COORDINATOR_ID"
grep -q "^other nixda status" "$t/ssh.log" || fail "status: NIXDA_COORDINATOR_SSH"

echo "nixda-coordinator: all tests passed"
