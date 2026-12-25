# Match a Go call site to a deployed revision

Run from `examples/sdk-client` with Git, Go 1.22+ and an executable temporary directory.

```sh
go run ./codecorr
go run ./codecorr -case wrong-source
go run ./codecorr -case unstamped
go test -count=1 ./codecorr
```

[txcorr](../txcorr) identifies a fictional payment attempt (`R8 / S7`, attempt 2, `order_update`). We reuse those values as a fixture and add a simulated deployment record for `orders-a`, version `v1`. The examples do not exchange live data.

[replay.go](replay.go) creates a disposable Git repository, commits [v1](testdata/v1/orders.go), builds it with `-trimpath -buildvcs=true` and commits [v2](testdata/v2/orders.go). It runs the original binary while the checkout is on v2. The two reported revisions belong to the temporary repository. Your checkout stays untouched. The only compiled service is the bundled fixture. No application logs, model, database or external repository are needed.

[The service](testdata/main.go) collects build settings and real Go frames inside a stand-in for a database write. [correlate.go](correlate.go) checks the attempt, instance, clean build and exact deployment revision. It verifies each frame against the syntax tree of `git show <deployed-revision>:orders.go`, from the write back to its handler.

| Case | Expected status | Why |
| --- | --- | --- |
| `matched` | `matched` | `PayHandler:4 → PayOrder:8 → UpdateOrder:12` calls `orderUpdate()` in v1 |
| `other-span` | `scope_mismatch` | Another span shares the trace |
| `unstamped` | `unknown_build` | No revision in the observation |
| `dirty` | `unverified_tree` | Local changes at build time |
| `conflict` | `revision_mismatch` | Binary and deployment disagree |
| `missing` | `missing_source` | Deployed source unavailable |
| `no-stack` | `unverified_stack` | No operation frames |
| `wrong-source` | `unverified_stack` | Substituting v2 changes line 12 to `validateOrder()` in the same function |

Negative cases change a single input after replay. They return a next check and omit attribution. A command failure (for example, Git unavailable) exits with an error.

The match supports inspecting the transaction boundary. It cannot establish lock duration, SQL cost or a defect. This example recognizes only three known, direct, single-line calls in one file. It assumes a trusted local Git history and simulated deployment mapping. Build settings alone do not authenticate an artifact. A production integration would need independent workload identity and artifact provenance. The example does not change OpsAgent release flags, SDK, CLI or alert behavior.
