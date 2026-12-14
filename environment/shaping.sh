#!/usr/bin/env bash
set -euo pipefail

if [[ $EUID -ne 0 ]]; then
    echo "Run with sudo: sudo bash environment/shaping.sh PROFILE" >&2
    exit 1
fi
profile=${1:-baseline}
case "$profile" in
    baseline)
        wifi=(delay 10ms loss 0.5% rate 20mbit)
        lte=(delay 30ms loss 1% rate 8mbit)
        ;;
    wifi_degraded)
        wifi=(delay 65ms loss 4% rate 3mbit)
        lte=(delay 30ms loss 1% rate 8mbit)
        ;;
    lte_degraded)
        wifi=(delay 10ms loss 0.5% rate 20mbit)
        lte=(delay 90ms loss 5% rate 2mbit)
        ;;
    *)
        echo "Profiles: baseline, wifi_degraded, lte_degraded" >&2
        exit 1
        ;;
esac
for ns in mpquic-client mpquic-server; do
    ip netns exec "$ns" tc qdisc replace dev wifi root netem "${wifi[@]}"
    ip netns exec "$ns" tc qdisc replace dev lte root netem "${lte[@]}"
done
echo "Applied $profile to both directions of both paths."
