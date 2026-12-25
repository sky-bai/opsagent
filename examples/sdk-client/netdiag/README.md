# Network diagnostics · 网络诊断

The [media API snapshot](../../network.json) shows 975 Mbps on a 1,000 Mbps egress link, 3% loss and a 210 ms round trip. Is the public link limiting traffic? Which part of one HTTP request was slow? This example uses eleven fictional inputs and an optional local experiment. No credentials, external endpoints, cloud clients or packet captures are needed.

From `examples/sdk-client` with Go 1.22+:

```sh
go run ./netdiag -case alert -input
go run ./netdiag -case alert
go run ./netdiag -case limited
go run ./netdiag -case burst
go run ./netdiag -case loopback
go test -count=1 ./netdiag
```

[Fixtures](main.go) add data that cannot be inferred from the original snapshot. [Analysis](analyze.go) returns observations and read-only follow-ups. The public CLI, SDK and existing alert path stay unchanged.

| Case | Evidence | Next check |
| --- | --- | --- |
| `alert` | 97.5% average utilization, RTT 40 → 210 ms, 3 lost probes out of 100 | Compare shorter windows, peer RTT and retransmissions. No direct rate-limit drop metric is supplied |
| `limited` | Same utilization, 45 packets/s explicitly dropped by the egress limiter, downloads account for 80% of wire bytes | Align drops with slow requests and inspect concurrent downloads |
| `burst` | 10% average utilization with 5 limiter drops/s | Inspect finer intervals and policy changes |
| `unknown` | Traffic observed without an effective cap | Identify the limiting resource before computing utilization |
| `dial` | 12 failed dials out of 200, no lost probes in 100 | Separate timeout, refusal and other establishment errors |
| `other`, `reset` | Mismatched link or decreasing byte counter | Collect compatible readings |
| `acquire`, `reused` | 260 of 300 ms spent acquiring a connection | Distinguish setup from waiting for an existing connection |
| `wait`, `read` | 260 of 300 ms waiting for first response byte or from first byte to EOF | Compare peer spans or response streaming and size |

## Boundaries

- The rate is `8 × (end bytes − start bytes) / seconds / 1,000,000` in decimal Mbps. Both readings must be from the same public egress resource and counter epoch. The collector must enforce these assumptions and provide a stable effective cap. Zero cap means unknown. Download wire bytes must be an attributed subset measured at the same boundary. Private Redis traffic, incoming API bodies and raw application payload sizes cannot be added to public egress.
- Path observations must match the resource, epoch and interval. Probe loss, failed dials and drops attributed to the egress limiter have different denominators. An absent counter stays unknown. A zero denominator yields no percentage. Look up the exact units in the [EIP metrics reference](https://help.aliyun.com/zh/eip/monitoring-and-alerting).
- The example flags utilization at or above 90%, RTT at least twice a positive baseline, any observed loss or dial errors, and download share at or above half. For calls of at least 20 ms it highlights stages taking at least half the time. These are illustrative prompts to investigate, not production alert thresholds.
- [Loopback](loopback.go) starts a disposable local HTTP/1.1 server and makes two GETs with a dedicated client and no proxy. One response pauses 80 ms before headers. The other flushes headers, pauses 80 ms and sends the same two-byte body. No user-supplied targets are supported. The test suite also runs this experiment.
- [Go httptrace](https://pkg.go.dev/net/http/httptrace) callbacks can overlap. This limited experiment synchronizes the server with the request-write hook, protects timestamps and expects one ordered exchange. Elapsed times are in microseconds. Connection acquisition may include pool wait, DNS, TCP and TLS. The post-write interval includes transit and remote processing. The final interval includes the rest of the headers, any server pauses and the entire read through EOF. A slow read alone cannot localize a bottleneck.
