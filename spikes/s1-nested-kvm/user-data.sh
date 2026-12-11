#!/usr/bin/env bash
# Spike S-1: the user data of the EC2 instance (NixOS AMI; amazon-init runs a user data that starts with "#!").
# All output goes to the serial console (aws ec2 get-console-output), each line with the prefix "S1".
# The instance switches itself off at the end, and after at most 50 minutes in any case
# (InstanceInitiatedShutdownBehavior=terminate: off means terminated).
export PATH=/run/current-system/sw/bin:$PATH
export NIX_CONFIG="experimental-features = nix-command flakes"
shutdown -h +50 "S-1 timer" || true
exec > >(sed -u 's/^/S1 /' > /dev/ttyS0) 2>&1
set -x
date -u +%FT%TZ
uname -a
nproc; free -g | head -2
grep -o -m1 -w vmx /proc/cpuinfo || echo "no vmx flag"
ls -l /dev/kvm || echo "no /dev/kvm"
nix --version
nix config show system-features 2>/dev/null || nix show-config | grep system-features
mkdir -p /root/s1 && cd /root/s1 || exit 1
base64 -d > test.nix <<'EOF'
@TEST_NIX_BASE64@
EOF
for run in cold warm; do
  start=$(date +%s)
  nix build -L --no-link --impure --expr "import ./test.nix { nonce = \"$run-$(date +%s)\"; }" 2>&1 |
    grep -E 'test script finished|finished: |kvm in the guest|error|warning: .*kvm' | tail -20
  echo "RESULT $run exit=${PIPESTATUS[0]} seconds=$(( $(date +%s) - start ))" | tee -a /root/s1/results
done
echo "S1-DONE"
# The results also directly to the console, then time for the console log before the shutdown.
grep -h RESULT /root/s1/results 2>/dev/null > /dev/ttyS0
sleep 20
poweroff
