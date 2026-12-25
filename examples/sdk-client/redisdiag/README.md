# Redis diagnostics · Redis 诊断

Why did a catalog request slow down? The existing [Redis snapshot](../../redis.json) reports 95% memory budget usage, 60% hit rate and 500 clients. This standalone example adds **fictional** observations that the snapshot cannot supply. No Redis connection, key scan, database query or model is involved.

From `examples/sdk-client` with Go 1.22+:

```sh
go run ./redisdiag -case eviction -input
go run ./redisdiag -case eviction
go run ./redisdiag -case ratio
go run ./redisdiag -case both
go test -count=1 ./redisdiag
```

## Read the evidence

Three synchronized counter readings define two adjacent 900-second windows. [The analyzer](analyze.go) subtracts the endpoints, then calculates hits / (hits + misses) per window. It rejects changes of node or collection epoch, unequal durations and decreasing counters. Collectors must rotate the epoch if either source restarts or resets, even if the next counter exceeds its previous value. No lookups yields a null hit percentage.

| Case | Evidence | Next check |
| --- | --- | --- |
| `eviction` | Hit rate 98% → 60%, evictions 2 → 1,200, misses 200 → 4,000, tagged MySQL queries 160 → 3,200 | Check memory policy and trace individual misses |
| `ratio` | Same hit-rate drop, lookups 10,000 → 250, misses 200 → 100, tagged queries 160 → 80 | Check traffic mix before inferring more database work |
| `expiry` | Expirations 30 → 3,000, evictions flat | Inspect TTL distribution and burst timing |
| `missing` | Hit rate drops without a current fallback counter | Collect application-side fallback evidence |
| `hot` | K1 accounts for 6,200 of 10,000 app key reads and uses 512 bytes | Check request rate and shard saturation |
| `big` | K1 has 12 reads and uses 8 MiB | Check type, cardinality and reply size |
| `both` | K1 has 6,200 reads and uses 8 MiB | Retain both checks |
| `client` | One 260 ms client call spent 240 ms waiting for a pool connection | Inspect pool occupancy and connection holding time |
| `idle` | No lookups in the second window | Check workload and collection coverage |
| `reset` | Hits counter decreased | Collect a fresh baseline |
| `other` | Last reading is from a different node | Align the source |

[The fixtures](main.go) assume a single workload and one node. Redis [INFO](https://redis.io/docs/latest/commands/info/) counts key lookups, evictions and expirations. A separate application counter counts MySQL queries tagged as cache fallbacks. Increased counts in the same window do not establish causation. A miss may never reach MySQL or may trigger multiple queries. Check traces and database latency separately.

- Illustrative checks flag a hit-rate drop of at least 10 percentage points, then look for increases in evictions or expirations. The joint rise in misses and tagged queries is checked independently of the rate.
- Key samples represent selected, distinct opaque aliases within the current window. The denominator for concentration is all application key reads, independent of Redis lookup counters. A candidate needs at least 1,000 reads and a share of at least 20%. A separate check flags memory at or above 1 MiB. [MEMORY USAGE](https://redis.io/docs/latest/commands/memory-usage/) can estimate nested values by sampling. Memory and response size are different quantities. These cutoffs are example policy, not Redis defaults.
- A client call triggers a pool check if at least half its elapsed time went to acquiring a connection. One call does not characterize all requests. [SLOWLOG](https://redis.io/docs/latest/commands/slowlog-get/) excludes client I/O.
- Only bundled inputs are supported. `-input` displays the observations. No key names or values are needed. The example does not change OpsAgent's SDK, CLI, existing alert rules or deployment.
