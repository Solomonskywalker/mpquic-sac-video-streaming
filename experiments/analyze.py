"""Summarize measured runs, including receiver STREAM-frame reordering from qlog.

OFO rate = received data packets containing at least one new STREAM frame whose
offset is beyond the next contiguous byte expected on that stream, divided by
all received data packets. Duplicate/retransmitted ranges do not count as new.
"""

import argparse
import csv
import hashlib
import json
import statistics
from datetime import datetime
from pathlib import Path


def rows(path):
    with path.open(newline="") as stream:
        return list(csv.DictReader(stream))


def qlog_events(path):
    with path.open("rb") as stream:
        for line in stream:
            line = line.strip().lstrip(b"\x1e")
            if not line:
                continue
            try:
                yield json.loads(line)
            except json.JSONDecodeError:
                continue  # interrupted run may leave an incomplete final record


def stream_order_metrics(qlog_dir):
    next_byte = {}
    pending = {}
    data_packets = 0
    ofo_packets = 0
    by_path = {}
    for path in sorted(qlog_dir.glob("*_client.sqlog")):
        for event in qlog_events(path):
            if event.get("name") != "transport:packet_received":
                continue
            data = event.get("data", {})
            frames = [f for f in data.get("frames", []) if f.get("frame_type") == "stream" and f.get("length", 0) > 0]
            if not frames:
                continue
            path_id = str(data.get("header", {}).get("path_id", "unknown"))
            data_packets += 1
            path_counts = by_path.setdefault(path_id, {"data_packets": 0, "ofo_packets": 0})
            path_counts["data_packets"] += 1
            packet_ofo = False
            for frame in frames:
                stream_id = (path.name, frame["stream_id"])
                start = int(frame["offset"])
                end = start + int(frame["length"])
                expected = next_byte.get(stream_id, 0)
                intervals = pending.setdefault(stream_id, [])
                is_new = end > expected and not any(a <= start and end <= b for a, b in intervals)
                if is_new and start > expected:
                    packet_ofo = True
                if not is_new:
                    continue
                intervals.append((start, end))
                intervals.sort()
                merged = []
                for a, b in intervals:
                    if merged and a <= merged[-1][1]:
                        merged[-1] = (merged[-1][0], max(merged[-1][1], b))
                    else:
                        merged.append((a, b))
                while merged and merged[0][0] <= expected:
                    expected = max(expected, merged.pop(0)[1])
                next_byte[stream_id] = expected
                pending[stream_id] = merged
            if packet_ofo:
                ofo_packets += 1
                path_counts["ofo_packets"] += 1
    return {"data_packets": data_packets, "ofo_packets": ofo_packets,
            "ofo_packet_rate": ofo_packets / data_packets if data_packets else None,
            "by_path": by_path}


def verify_downloads(csv_path, source):
    downloaded = csv_path.parent
    for row in rows(csv_path):
        name = f"segment_{int(row['segment']):04d}.ts"
        expected = source / row["quality"] / name
        actual = downloaded / name
        if not actual.exists() or not expected.exists():
            raise ValueError(f"missing segment: {name}")
        def digest(path):
            value = hashlib.sha256()
            with path.open("rb") as stream:
                for block in iter(lambda: stream.read(1024 * 1024), b""):
                    value.update(block)
            return value.hexdigest()
        if digest(actual) != digest(expected):
            raise ValueError(f"segment differs from source: {name}")


def summarize_run(csv_path, source=None):
    segment_rows = rows(csv_path)
    if not segment_rows:
        raise ValueError(f"empty metrics: {csv_path}")
    sequence = [int(row["segment"]) for row in segment_rows]
    if sequence != list(range(len(sequence))):
        raise ValueError(f"missing or repeated segment in {csv_path}")
    if source:
        verify_downloads(csv_path, source)
    total_bytes = sum(int(row["bytes_received"]) for row in segment_rows)
    first, last = segment_rows[0], segment_rows[-1]
    has_playback_model = "modeled_rebuffer_ms" in first
    if first.get("completion_time") and last.get("completion_time"):
        first_time = datetime.fromisoformat(first["completion_time"])
        last_time = datetime.fromisoformat(last["completion_time"])
        startup = float(first.get("startup_ms", 0)) / 1000
        wall_seconds = (last_time - first_time).total_seconds() + startup
    else:
        startup = None
        wall_seconds = sum(float(row["download_time_ms"]) for row in segment_rows) / 1000
    rebuffer = sum(float(row["modeled_rebuffer_ms"]) for row in segment_rows) / 1000 if has_playback_model else None
    # Fixed quality permits a simple, explicitly defined QoE proxy in seconds.
    video_seconds = 4 * len(segment_rows)
    if len(segment_rows) == 184:
        video_seconds -= 4 - 2.208333
    qoe_proxy = video_seconds - 4.3 * rebuffer - startup if rebuffer is not None and startup is not None else None
    run_dir = csv_path.parent.parent
    telemetry = run_dir / "server_path_metrics.csv"
    if not telemetry.exists():
        telemetry = run_dir.parent / "server_path_metrics.csv"
    path_stats = {}
    peak_heap = None
    if telemetry.exists():
        for row in rows(telemetry):
            path_stats[row["path_id"]] = row
            if row.get("heap_alloc_bytes"):
                peak_heap = max(peak_heap or 0, int(row["heap_alloc_bytes"]))
    qlog_dir = run_dir / "qlog"
    ofo = stream_order_metrics(qlog_dir) if qlog_dir.exists() else None
    inference_file = run_dir / "inference.json"
    inference = json.loads(inference_file.read_text()) if inference_file.exists() else None
    return {"run_dir": str(run_dir), "segments": len(segment_rows), "quality": first["quality"],
            "bytes_received": total_bytes, "duration_seconds": wall_seconds,
            "duration_kind": "wall" if first.get("completion_time") else "sum_of_downloads",
            "goodput_mbps": total_bytes * 8 / wall_seconds / 1e6 if wall_seconds > 0 else None,
            "startup_seconds": startup, "modeled_rebuffer_seconds": rebuffer,
            "qoe_proxy_seconds": qoe_proxy,
            "server_path_bytes": {k: int(v["bytes_sent"]) for k, v in path_stats.items()},
            "server_peak_heap_bytes": peak_heap, "sac_inference": inference,
            "ofo": ofo}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("results_dir", type=Path)
    parser.add_argument("--source", type=Path, help="verify every downloaded segment against the source dataset")
    args = parser.parse_args()
    csv_paths = sorted(args.results_dir.glob("run_*/**/segment_metrics.csv"))
    if not csv_paths:
        parser.error("no run_*/.../segment_metrics.csv files found")
    runs = [summarize_run(path, args.source) for path in csv_paths]
    metrics = ("goodput_mbps", "startup_seconds", "modeled_rebuffer_seconds",
               "qoe_proxy_seconds", "server_peak_heap_bytes")
    aggregate = {}
    for metric in metrics:
        values = [run[metric] for run in runs if run[metric] is not None]
        aggregate[metric] = {"mean": statistics.mean(values) if values else None,
                             "stdev": statistics.stdev(values) if len(values) > 1 else None}
    ofo_values = [run["ofo"]["ofo_packet_rate"] for run in runs if run["ofo"] and run["ofo"]["ofo_packet_rate"] is not None]
    aggregate["ofo_packet_rate"] = {"mean": statistics.mean(ofo_values) if ofo_values else None,
                                    "stdev": statistics.stdev(ofo_values) if len(ofo_values) > 1 else None}
    inference_values = [run["sac_inference"]["mean_ms"] for run in runs if run["sac_inference"]]
    aggregate["sac_inference_mean_ms"] = {
        "mean": statistics.mean(inference_values) if inference_values else None,
        "stdev": statistics.stdev(inference_values) if len(inference_values) > 1 else None}
    report = {"runs": runs, "aggregate": aggregate}
    output = args.results_dir / "summary.json"
    output.write_text(json.dumps(report, indent=2) + "\n")
    print(json.dumps(aggregate, indent=2))
    print(f"Full report: {output}")


if __name__ == "__main__":
    main()
