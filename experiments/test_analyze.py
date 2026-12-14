import json
import tempfile
import unittest
from pathlib import Path

from analyze import stream_order_metrics, summarize_run


class ReorderingTest(unittest.TestCase):
    def test_gap_filling_and_duplicate_frames(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "trace_client.sqlog"
            with path.open("wb") as stream:
                for offset, path_id in ((0, 0), (200, 1), (100, 0), (200, 1)):
                    event = {"name": "transport:packet_received", "data": {
                        "header": {"path_id": path_id}, "frames": [{"frame_type": "stream",
                        "stream_id": 4, "offset": offset, "length": 100}]}}
                    stream.write(b"\x1e" + json.dumps(event).encode() + b"\n")
            result = stream_order_metrics(Path(directory))
            self.assertEqual(result["data_packets"], 4)
            self.assertEqual(result["ofo_packets"], 1)
            self.assertEqual(result["ofo_packet_rate"], 0.25)
            self.assertEqual(result["by_path"]["1"]["ofo_packets"], 1)


class SummaryTest(unittest.TestCase):
    def test_run_without_server_telemetry(self):
        with tempfile.TemporaryDirectory() as directory:
            run = Path(directory) / "run_01" / "360p"
            run.mkdir(parents=True)
            with (run / "segment_metrics.csv").open("w", newline="") as stream:
                stream.write("segment,quality,bytes_received,download_time_ms\n")
                stream.write("0,360p,1000,100\n")
            result = summarize_run(run / "segment_metrics.csv")
            self.assertIsNone(result["server_peak_heap_bytes"])
            self.assertIsNone(result["modeled_rebuffer_seconds"])


if __name__ == "__main__":
    unittest.main()
