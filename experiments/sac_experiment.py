"""Train or evaluate a SAC traffic-share policy against the live MPQUIC testbed.

Run the weighted Go server first. This script starts one namespace client per
episode, communicates with the server through a Unix socket, and records the
actual observations, actions and rewards. It never fabricates network results.
"""

import argparse
import csv
import json
import socket
import subprocess
import time
from datetime import datetime, timezone
from pathlib import Path

import gymnasium as gym
import numpy as np
from gymnasium import spaces
from stable_baselines3 import SAC


def control(socket_path: Path, share: float | None = None) -> dict:
    request = {} if share is None else {"wifi_share": float(share)}
    with socket.socket(socket.AF_UNIX) as sock:
        sock.settimeout(5)
        sock.connect(str(socket_path))
        sock.sendall((json.dumps(request) + "\n").encode())
        with sock.makefile("r") as stream:
            response = json.loads(stream.readline())
    if response.get("error"):
        raise RuntimeError(response["error"])
    return response


def completed_segments(csv_path: Path) -> list[dict]:
    if not csv_path.exists():
        return []
    with csv_path.open(newline="") as stream:
        return [row for row in csv.DictReader(stream) if row.get("segment")]


class LiveMPQUICEnv(gym.Env):
    metadata = {"render_modes": []}

    def __init__(self, client_binary: Path, socket_path: Path, results: Path,
                 segments: int = 16, interval: float = 0.5, quality: str = "360p",
                 namespace: str = "mpquic-client", realtime: bool = True):
        super().__init__()
        self.client_binary = client_binary.resolve()
        self.socket_path = socket_path.resolve()
        self.results = results.resolve()
        self.segments = segments
        self.interval = interval
        self.quality = quality
        self.namespace = namespace
        self.realtime = realtime
        self.action_space = spaces.Box(low=0.0, high=1.0, shape=(1,), dtype=np.float32)
        # Two paths * six normalized counters + client buffer + chosen share.
        self.observation_space = spaces.Box(low=0.0, high=100.0, shape=(14,), dtype=np.float32)
        self.client = None
        self.log_file = None
        self.run_id = 0
        self.last_stats = {}
        self.last_completed = 0
        self.last_share = 0.5
        self.last_sample = time.monotonic()
        self.current_dir = None

    def _stop_client(self):
        if self.client is not None:
            if self.client.poll() is None:
                self.client.terminate()
                try:
                    self.client.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    self.client.kill()
                    self.client.wait()
            self.client = None
        if self.log_file is not None:
            self.log_file.close()
            self.log_file = None

    def _read(self):
        state = control(self.socket_path)
        paths = state.get("paths") or {}
        rows = completed_segments(self.current_dir / self.quality / "segment_metrics.csv")
        return state, paths, rows

    def _observation(self, paths, rows, elapsed):
        values = []
        for path_id in ("0", "1"):
            current = paths.get(path_id, {})
            previous = self.last_stats.get(path_id, {})
            sent = max(0, current.get("BytesSent", 0) - previous.get("BytesSent", 0))
            lost = max(0, current.get("PacketsLost", 0) - previous.get("PacketsLost", 0))
            packets = max(0, current.get("PacketsSent", 0) - previous.get("PacketsSent", 0))
            values.extend((
                current.get("SmoothedRTT", 0) / 1e8,  # Go time.Duration nanoseconds / 100 ms
                current.get("RTTVar", 0) / 1e8,
                current.get("CongestionWindow", 0) / 1e6,
                current.get("BytesInFlight", 0) / 1e6,
                lost / max(1, packets),
                sent * 8 / max(elapsed, 1e-3) / 20e6,
            ))
        buffer = float(rows[-1].get("modeled_buffer_seconds", 0)) if rows else 0.0
        values.extend((buffer / 20.0, self.last_share))
        return np.clip(np.asarray(values, dtype=np.float32), 0, 100)

    def reset(self, *, seed=None, options=None):
        super().reset(seed=seed)
        self._stop_client()
        previous_generation = control(self.socket_path)["generation"]
        self.run_id += 1
        self.current_dir = self.results / f"episode_{self.run_id:04d}"
        self.current_dir.mkdir(parents=True, exist_ok=False)
        self.log_file = (self.current_dir / "client.log").open("w")
        command = ["sudo", "-n", "ip", "netns", "exec", self.namespace,
                   str(self.client_binary), "-quality", self.quality,
                   "-segments", str(self.segments), "-output", str(self.current_dir),
                   "-qlog-dir", str(self.current_dir / "qlog")]
        if self.realtime:
            command.append("-realtime")
        self.client = subprocess.Popen(command, stdout=self.log_file, stderr=subprocess.STDOUT)
        self.last_share = 0.5
        control(self.socket_path, self.last_share)
        deadline = time.monotonic() + 15
        while time.monotonic() < deadline:
            state, paths, rows = self._read()
            if state["generation"] > previous_generation and "0" in paths and "1" in paths:
                self.last_stats = paths
                self.last_completed = len(rows)
                self.last_sample = time.monotonic()
                return self._observation(paths, rows, self.interval), {"run_dir": str(self.current_dir)}
            if self.client.poll() is not None:
                raise RuntimeError(f"client exited during path setup; see {self.current_dir / 'client.log'}")
            time.sleep(0.1)
        raise TimeoutError(f"two paths were not visible; see {self.current_dir / 'client.log'}")

    def step(self, action):
        share = float(np.clip(action[0], 0, 1))
        control(self.socket_path, share)
        self.last_share = share
        time.sleep(self.interval)
        now = time.monotonic()
        elapsed = now - self.last_sample
        _, paths, rows = self._read()
        new_rows = rows[self.last_completed:]
        delivered = sum(int(row["bytes_received"]) for row in new_rows)
        rebuffer_ms = sum(float(row.get("modeled_rebuffer_ms", 0)) for row in new_rows)
        goodput_mbps = delivered * 8 / max(elapsed, 1e-3) / 1e6
        # A documented scalar objective: delivered application bits, with a
        # stall penalty. The quality is fixed, so no bitrate-switch penalty.
        reward = goodput_mbps - 0.02 * rebuffer_ms / max(elapsed, 1e-3)
        observation = self._observation(paths, rows, elapsed)
        self.last_stats = paths
        self.last_completed = len(rows)
        self.last_sample = now
        done = self.client.poll() is not None
        if done and self.client.returncode != 0:
            raise RuntimeError(f"client failed; see {self.current_dir / 'client.log'}")
        info = {"run_dir": str(self.current_dir), "wifi_share": share,
                "goodput_mbps": goodput_mbps, "rebuffer_ms": rebuffer_ms,
                "completed_segments": len(rows)}
        with (self.current_dir / "steps.jsonl").open("a") as stream:
            stream.write(json.dumps({"at": datetime.now(timezone.utc).isoformat(),
                                     "action": share, "observation": observation.tolist(),
                                     "reward": reward, **info}) + "\n")
        return observation, reward, done, False, info

    def close(self):
        self._stop_client()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("mode", choices=("train", "eval"))
    parser.add_argument("--client", type=Path, required=True)
    parser.add_argument("--socket", type=Path, required=True)
    parser.add_argument("--results", type=Path, required=True)
    parser.add_argument("--model", type=Path, required=True)
    parser.add_argument("--segments", type=int, default=16)
    parser.add_argument("--interval", type=float, default=0.5)
    parser.add_argument("--timesteps", type=int, default=2000)
    parser.add_argument("--seed", type=int, default=1)
    parser.add_argument("--quality", choices=("360p", "480p", "534p"), default="360p")
    args = parser.parse_args()
    if args.interval <= 0 or args.segments < 1:
        parser.error("interval and segments must be positive")
    env = LiveMPQUICEnv(args.client, args.socket, args.results, args.segments,
                        args.interval, args.quality)
    try:
        if args.mode == "train":
            model = SAC("MlpPolicy", env, verbose=1, seed=args.seed,
                        learning_starts=100, buffer_size=10000)
            model.learn(total_timesteps=args.timesteps)
            args.model.parent.mkdir(parents=True, exist_ok=True)
            model.save(str(args.model))
        else:
            model = SAC.load(str(args.model))
            observation, _ = env.reset(seed=args.seed)
            done = False
            inference_ms = []
            while not done:
                started = time.perf_counter()
                action, _ = model.predict(observation, deterministic=True)
                inference_ms.append((time.perf_counter() - started) * 1000)
                observation, _, done, _, info = env.step(action)
            (env.current_dir / "inference.json").write_text(json.dumps({
                "calls": len(inference_ms), "mean_ms": float(np.mean(inference_ms)),
                "max_ms": max(inference_ms)}, indent=2) + "\n")
            print(json.dumps(info, indent=2))
    finally:
        env.close()


if __name__ == "__main__":
    main()
