#!/usr/bin/env bash
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
policy=${1:-}
profile=${2:-baseline}
runs=${3:-5}
if [[ ! "$policy" =~ ^(round-robin|min-rtt|train|sac)$ ]] || [[ ! "$runs" =~ ^[1-9][0-9]*$ ]]; then
    echo "Usage: bash experiments/run_linux.sh {round-robin|min-rtt|train|sac} {baseline|wifi_degraded|lte_degraded|dynamic} [runs]" >&2
    exit 1
fi
if [[ ! "$profile" =~ ^(baseline|wifi_degraded|lte_degraded|dynamic)$ ]]; then
    echo "Unknown profile: $profile" >&2
    exit 1
fi

bash "$root/experiments/prepare_go.sh"
sudo -v
for ns in mpquic-client mpquic-server; do
    if ! sudo -n ip netns list | grep -Eq "^${ns}( |$)"; then
        echo "Namespace $ns is missing. Run: sudo bash environment/setup_network.sh" >&2
        exit 1
    fi
done

python_bin=${PYTHON_BIN:-"$root/.venv/bin/python"}
if [[ "$policy" == train || "$policy" == sac ]] && [[ ! -x "$python_bin" ]]; then
    echo "Create a Python virtual environment and install requirements.txt, or set PYTHON_BIN." >&2
    exit 1
fi

server_pid=
changer_pid=
cleanup() {
    if [[ -n "$changer_pid" ]]; then
        kill "$changer_pid" 2>/dev/null || true
        wait "$changer_pid" 2>/dev/null || true
        changer_pid=
    fi
    if [[ -n "$server_pid" ]]; then
        kill "$server_pid" 2>/dev/null || true
        wait "$server_pid" 2>/dev/null || true
        server_pid=
    fi
}
trap cleanup EXIT INT TERM

apply_profile() {
    if [[ "$profile" == dynamic ]]; then
        sudo -n bash "$root/environment/shaping.sh" baseline
    else
        sudo -n bash "$root/environment/shaping.sh" "$profile"
    fi
}

start_changer() {
    if [[ "$profile" == dynamic ]]; then
        (
            sleep 20
            sudo -n bash "$root/environment/shaping.sh" wifi_degraded
            sleep 20
            sudo -n bash "$root/environment/shaping.sh" baseline
        ) &
        changer_pid=$!
    fi
}

stamp=$(date -u +%Y%m%dT%H%M%SZ)
base="$root/results/${policy}_${profile}_${stamp}"
mkdir -p "$base"
model="$root/models/sac.zip"
quality=${QUALITY:-360p}
segments=${SEGMENTS:-184}

for ((run=1; run<=runs; run++)); do
    if [[ "$policy" == train && "$run" -gt 1 ]]; then
        break
    fi
    run_dir=$(printf '%s/run_%02d' "$base" "$run")
    mkdir -p "$run_dir"
    go version >"$run_dir/go_version.txt"
    uname -a >"$run_dir/kernel.txt"
    git -C "$root/mpquic/mp-quic-go" rev-parse HEAD >"$run_dir/mpquic_revision.txt"
    if [[ -x "$python_bin" && ( "$policy" == train || "$policy" == sac ) ]]; then
        "$python_bin" -m pip freeze >"$run_dir/python_packages.txt"
    fi
    apply_profile
    sudo -n ip netns exec mpquic-client ping -c 1 -W 2 10.10.1.1 >"$run_dir/wifi_ping.txt"
    sudo -n ip netns exec mpquic-client ping -c 1 -W 2 10.10.2.1 >"$run_dir/lte_ping.txt"
    socket="/tmp/mpquic-${UID}-${BASHPID}-${run}.sock"
    server_policy=$policy
    if [[ "$policy" == train || "$policy" == sac ]]; then
        server_policy=weighted
    fi
    server_args=(-video-dir "$root/datasets/video_segments" -scheduler "$server_policy" -telemetry "$run_dir/server_path_metrics.csv")
    if [[ "$server_policy" == weighted ]]; then
        server_args+=(-control-socket "$socket")
    fi
    sudo -n ip netns exec mpquic-server "$root/build/wifi-lte-server" "${server_args[@]}" >"$run_dir/server.log" 2>&1 &
    server_pid=$!
    sleep 1
    if ! kill -0 "$server_pid" 2>/dev/null; then
        echo "Server failed: $run_dir/server.log" >&2
        exit 1
    fi
    start_changer
    if [[ "$policy" == train || "$policy" == sac ]]; then
        mode=eval
        steps=2000
        episode_segments=$segments
        if [[ "$policy" == train ]]; then
            mode=train
            episode_segments=${TRAIN_SEGMENTS:-16}
            steps=${TRAIN_TIMESTEPS:-2000}
        fi
        "$python_bin" "$root/experiments/sac_experiment.py" "$mode" \
            --client "$root/build/wifi-lte-client" --socket "$socket" \
            --results "$run_dir" --model "$model" --quality "$quality" \
            --segments "$episode_segments" --timesteps "$steps" --seed "$run" \
            >"$run_dir/agent.log" 2>&1
    else
        sudo -n ip netns exec mpquic-client "$root/build/wifi-lte-client" \
            -quality "$quality" -segments "$segments" -output "$run_dir" -realtime \
            -qlog-dir "$run_dir/qlog" \
            >"$run_dir/client.log" 2>&1
    fi
    cleanup
    echo "Completed $policy $profile run $run: $run_dir"
done
echo "Results: $base"
