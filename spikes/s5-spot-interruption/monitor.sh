#!/bin/sh
# Spike S-5, on the instance (a transient systemd unit): log the spot events of the metadata service every second,
# and the stop of the unit (the shutdown). Output: /root/s5.log and the serial console.
# systemd-run gives a short PATH on NixOS (without the system packages).
export PATH=/run/current-system/sw/bin:$PATH
imds=http://169.254.169.254/latest
log() { echo "$(date -u +%T.%3N) $*" | tee -a /root/s5.log > /dev/ttyS0; }
trap 'log "SIGTERM: the system shuts down"; exit 0' TERM
tok=$(curl -s -X PUT "$imds/api/token" -H 'X-aws-ec2-metadata-token-ttl-seconds: 21600')
get() { curl -s -f -H "X-aws-ec2-metadata-token: $tok" "$imds/meta-data/$1" || echo none; }
log "monitor started"
la="" lr=""
while :; do
  a=$(get spot/instance-action) r=$(get events/recommendations/rebalance)
  [ "$a" != "$la" ] && log "instance-action: $a"
  [ "$r" != "$lr" ] && log "rebalance: $r"
  la=$a lr=$r
  sleep 1
done
