# Message queue diagnostics · 消息队列诊断

The [billing snapshot](../../mq.json) starts at 50 outstanding messages and ends at 90,050 after five minutes. Both a producer burst and slower successful processing can give that result. This standalone example adds fictional adjacent windows and handler samples. It never connects to a broker, database or model.

From `examples/sdk-client` with Go 1.22+:

```sh
go run ./mqdiag -case burst -input
go run ./mqdiag -case burst
go run ./mqdiag -case slow
go run ./mqdiag -case retry
go run ./mqdiag -case recovery
go run ./mqdiag -case empty -input
go run ./mqdiag -case empty
go test -count=1 ./mqdiag
```

## Count logical work once

[The fixtures](main.go) count items for one fixed subscription and consumer group, including ready, in-flight and retry-waiting work. Each original item enters once. A successful business completion removes it once. A terminal failure moved to a dead-letter queue removes it from active work but leaves it unresolved. These examples assume no other exits, duplicates of successful completions, resets or replay into the subscription.

```text
closing = opening + new items - unique successes - dead letters
finished attempts = unique successes + failed attempts
```

Retries are a subset of attempts and may span windows. Some retries succeed. A missing attempt breakdown stays unknown. Error log lines do not count distinct messages. [The analyzer](analyze.go) rejects inconsistent boundaries and balances before computing rates. Complete partition breakdowns, when present, must reconcile with both totals.

| Case | Observation | Follow up |
| --- | --- | --- |
| `burst` | Arrivals rise from 200/s to 500/s, success stays 200/s | Compare producer traffic |
| `slow` | Arrivals stay 500/s, success drops from 500/s to 200/s | Inspect handler latency |
| `retry` | 600 finished attempts/s, just 200 successes/s | Group failures by opaque item ID and error class |
| `offline` | No active workers, zero completions | Check group membership and assignments |
| `mysql`, `redis`, `http` | One 250 ms handler spends 220 ms on a dependency | Sample more traces, then inspect that dependency |
| `recovery` | 30,050 remain, 700 successes/s vs 500 arrivals/s | About 151 s to drain if throughput holds |
| `empty` | 90,050 opening + 150,000 arrivals − 240,050 successes − 0 dead letters = 0 remaining | Check the next window. The report omits `drain_seconds` |
| `flat` | 90,050 remain at equal rates | No spare capacity at these rates |
| `skew` | Total drops, P1 grows from 50 to 10,050 | Inspect partition assignment and key distribution |
| `dlq` | 60,000 items leave for dead letters | Check failure reasons and unresolved work |
| `gap`, `other` | Balance differs by one item or the group changes | Recollect aligned observations |

For a shrinking queue, `drain_seconds` rounds up `closing × window_seconds / (successes - new items)`. This conditional estimate assumes stable rates, continued arrivals, and work that can be distributed across available workers. No estimate is shown for dead-letter exits, observed growing partitions, no active workers, non-shrinking or empty queues, or incompatible evidence. Without partition data, an aggregate estimate cannot rule out skew. A single sample spending at least half its time on a dependency prompts a check and does not establish a fleet-wide cause.

Broker metrics need explicit mapping. [RabbitMQ](https://www.rabbitmq.com/docs/monitoring) distinguishes ready and unacknowledged messages. [Kafka](https://kafka.apache.org/41/operations/basic-kafka-operations/) reports offsets and lag by partition. [RocketMQ](https://rocketmq.apache.org/docs/featureBehavior/10consumerretrypolicy/) describes retry and dead-letter states. Verify actual acknowledgement, retry and offset semantics before treating any of these as outstanding business work. No automatic scaling, acknowledgement or replay is performed.
