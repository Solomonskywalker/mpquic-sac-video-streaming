"""Print a measured scheduler comparison from three analyze.py summary files."""

import argparse
import json
from pathlib import Path


def format_stat(summary, name, scale=1):
    stat = summary["aggregate"][name]
    if stat["mean"] is None:
        return "unmeasured"
    mean = stat["mean"] * scale
    stdev = stat["stdev"]
    return f"{mean:.3f} ± {stdev * scale:.3f}" if stdev is not None else f"{mean:.3f} (one run)"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("round_robin", type=Path)
    parser.add_argument("min_rtt", type=Path)
    parser.add_argument("sac", type=Path)
    args = parser.parse_args()
    reports = [(name, json.loads(path.read_text())) for name, path in (
        ("Round robin", args.round_robin), ("MinRTT", args.min_rtt), ("SAC", args.sac))]
    print("| Scheduler | Runs | Goodput (Mbps) | Modeled rebuffer (s) | QoE proxy (s) | OFO data-packet rate (%) | Peak server heap (MiB) | SAC inference (ms) |")
    print("|---|---:|---:|---:|---:|---:|---:|---:|")
    for name, report in reports:
        a = report["aggregate"]
        print(f"| {name} | {len(report['runs'])} | "
              f"{format_stat(report, 'goodput_mbps')} | "
              f"{format_stat(report, 'modeled_rebuffer_seconds')} | "
              f"{format_stat(report, 'qoe_proxy_seconds')} | "
              f"{format_stat(report, 'ofo_packet_rate', 100)} | "
              f"{format_stat(report, 'server_peak_heap_bytes', 1 / 1048576)} | "
              f"{format_stat(report, 'sac_inference_mean_ms')} |")
    if any(len(report["runs"]) < 5 for _, report in reports):
        print("\nPreliminary comparison: at least five runs per scheduler are needed for the planned evaluation.")


if __name__ == "__main__":
    main()
