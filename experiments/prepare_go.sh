#!/usr/bin/env bash
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
checkout="$root/mpquic/mp-quic-go"
revision=084c13ea

if [[ ! -d "$checkout/.git" ]]; then
    mkdir -p "$root/mpquic"
    git clone https://github.com/qoke/mp-quic-go.git "$checkout"
    git -C "$checkout" checkout --detach "$revision"
fi
actual=$(git -C "$checkout" rev-parse --short=8 HEAD)
if [[ "$actual" != "$revision" ]]; then
    echo "Expected MPQUIC revision $revision, found $actual. Select the pinned revision before building." >&2
    exit 1
fi
cp -a "$root/go_overlay/cmd/." "$checkout/cmd/"
mkdir -p "$root/build"
(
    cd "$checkout"
    go build -o "$root/build/wifi-lte-client" ./cmd/wifi-lte-client
    go build -o "$root/build/wifi-lte-server" ./cmd/wifi-lte-server
    go test ./cmd/wifi-lte-server
)
