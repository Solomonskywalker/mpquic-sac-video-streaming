#!/usr/bin/env bash
set -euo pipefail

if [[ $EUID -ne 0 ]]; then
    echo "Run with sudo: sudo bash environment/setup_network.sh" >&2
    exit 1
fi
if ip netns list | grep -Eq '^(mpquic-client|mpquic-server)( |$)'; then
    echo "At least one MPQUIC namespace already exists; inspect it instead of replacing it." >&2
    exit 1
fi
ip netns add mpquic-client
ip netns add mpquic-server
ip link add cwifi type veth peer name swifi
ip link set cwifi netns mpquic-client
ip link set swifi netns mpquic-server
ip link add clte type veth peer name slte
ip link set clte netns mpquic-client
ip link set slte netns mpquic-server
ip -n mpquic-client link set cwifi name wifi
ip -n mpquic-server link set swifi name wifi
ip -n mpquic-client link set clte name lte
ip -n mpquic-server link set slte name lte
ip -n mpquic-client addr add 10.10.1.2/24 dev wifi
ip -n mpquic-server addr add 10.10.1.1/24 dev wifi
ip -n mpquic-client addr add 10.10.2.2/24 dev lte
ip -n mpquic-server addr add 10.10.2.1/24 dev lte
for ns in mpquic-client mpquic-server; do
    ip -n "$ns" link set lo up
    ip -n "$ns" link set wifi up
    ip -n "$ns" link set lte up
done
echo "Two MPQUIC namespace paths created. Apply a shaping profile next."
