# Two-path Linux testbed

The scripts in this directory define the testbed. Network namespaces, virtual
Ethernet interfaces, and traffic control queues are kernel objects; they cannot
be stored as files in the repository. Run the scripts on the Linux host where
the experiment will execute.

| Path | Client namespace/interface/address | Server namespace/interface/address | Baseline rate | Added one-way delay per interface | Loss per interface |
|---|---|---|---:|---:|---:|
| Wi-Fi | `mpquic-client` / `wifi` / `10.10.1.2/24` | `mpquic-server` / `wifi` / `10.10.1.1/24` | 20 Mbit/s | 10 ms | 0.5% |
| LTE | `mpquic-client` / `lte` / `10.10.2.2/24` | `mpquic-server` / `lte` / `10.10.2.1/24` | 8 Mbit/s | 30 ms | 1% |

`tc netem` is applied to both ends of each virtual link. The nominal added RTT
is therefore about 20 ms on Wi-Fi and 60 ms on LTE, before host and protocol
overhead. Packet loss can happen in either direction. These are emulated links,
not measurements of a physical Wi-Fi or cellular modem.

| Profile | Wi-Fi rate / delay / loss | LTE rate / delay / loss |
|---|---|---|
| `baseline` | 20 Mbit/s / 10 ms / 0.5% | 8 Mbit/s / 30 ms / 1% |
| `wifi_degraded` | 3 Mbit/s / 65 ms / 4% | 8 Mbit/s / 30 ms / 1% |
| `lte_degraded` | 20 Mbit/s / 10 ms / 0.5% | 2 Mbit/s / 90 ms / 5% |
| `dynamic` | Baseline for 20 s, degraded for 20 s, then baseline | Baseline throughout |

Create the links once with `sudo bash environment/setup_network.sh`. The
script refuses to replace existing namespaces. If namespaces already exist,
inspect them with `sudo ip -n mpquic-client addr` and
`sudo ip -n mpquic-server addr`. Apply a static profile with
`sudo bash environment/shaping.sh baseline`. The experiment runner applies its
chosen profile at the start of every run and records the result in `results/`.

Check connectivity with:

```bash
sudo ip netns exec mpquic-client ping -c 1 10.10.1.1
sudo ip netns exec mpquic-client ping -c 1 10.10.2.1
```

The parameters are in `shaping.sh`; edit them there to change the experiment.
Keep the same parameters for all compared schedulers and record any changes in
the report. Run the full experiment on a Linux host with `sudo`, `iproute2`,
`tc`, and ICMP ping available.
