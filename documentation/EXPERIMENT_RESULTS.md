# MPQUIC-SAC experiment results

These results were collected on Linux using the two-path network testbed in
[`environment/TOPOLOGY.md`](../environment/TOPOLOGY.md). Each completed run
downloaded the 184-segment 360p video and was summarized with
[`experiments/analyze.py`](../experiments/analyze.py).

## Summary

Values are mean results from the available runs. Goodput is in Mbps, modeled
rebuffering and QoE proxy are in seconds, OFO is the percentage of received
data packets containing out-of-order new stream data, and heap is the mean
peak server heap in MiB.

| Profile | Scheduler | Runs | Goodput | Rebuffer | QoE proxy | OFO | Heap | SAC inference (ms) |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| baseline | Round-Robin | 5 | 0.516 | 0.000 | 734.113 | 64.375% | 3.283 | — |
| baseline | MinRTT | 5 | 0.516 | 0.000 | 734.062 | 59.147% | 3.322 | — |
| baseline | SAC | 5 | 0.516 | 0.000 | 734.104 | 65.060% | 3.206 | 9.618 |
| wifi_degraded | Round-Robin | 5 | 0.516 | 0.000 | 733.904 | 67.382% | 3.252 | — |
| wifi_degraded | MinRTT | 5 | 0.516 | 0.000 | 733.998 | 62.256% | 3.237 | — |
| wifi_degraded | SAC | 5 | 0.516 | 0.000 | 733.992 | 67.182% | 3.157 | 9.528 |
| lte_degraded | Round-Robin | 5 | 0.516 | 0.000 | 733.878 | 79.109% | 3.281 | — |
| lte_degraded | MinRTT | 5 | 0.516 | 0.000 | 733.912 | 74.687% | 3.297 | — |
| lte_degraded | SAC | 5 | 0.516 | 0.000 | 733.720 | 79.169% | 3.212 | 9.550 |
| dynamic | Round-Robin | 5 | 0.516 | 0.000 | 734.064 | 64.680% | 3.320 | — |
| dynamic | MinRTT | 5 | 0.516 | 0.000 | 734.108 | 59.600% | 3.296 | — |
| dynamic | SAC | 5 | 0.516 | 0.000 | 734.116 | 64.892% | 3.217 | 9.728 |

## Interpretation

- All reported runs completed with zero modeled rebuffering and approximately
  0.516 Mbps goodput under this workload.
- MinRTT produced the lowest OFO rate in each profile where it was compared,
  while SAC added approximately 9.6–9.7 ms mean inference latency.
- All scheduler/profile combinations now have five valid completed runs. The
  failed attempts caused by one-packet diagnostic ping loss were excluded from
  the final aggregates.

## Reproducibility

The tracked `summary.json` files contain the full per-run aggregates. Raw
downloads, qlogs, and generated binaries remain ignored because they are large
and can be regenerated. The source result directories were:

- `round-robin_baseline_20261219T072244Z`
- `round-robin_wifi_degraded_final` (combined from valid runs in
  `round-robin_wifi_degraded_20261220T064933Z` and
  `round-robin_wifi_degraded_20261220T180136Z`)
- `round-robin_lte_degraded_20261219T194836Z`
- `round-robin_dynamic_20261219T215204Z`
- `min-rtt_baseline_20261219T172130Z`
- `min-rtt_wifi_degraded_20261219T184737Z`
- `min-rtt_lte_degraded_20261219T204914Z`
- `min-rtt_dynamic_20261219T225242Z`
- `sac_baseline_20261220T030445Z`
- `sac_wifi_degraded_20261220T073809Z`
- `sac_lte_degraded_final` (from `sac_lte_degraded_20261220T091451Z`)
- `sac_dynamic_20261220T050857Z`
