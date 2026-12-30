#!/usr/bin/env bash
# Run from the repository root on a Linux amd64 runner with Go, GNU tar and jq.
set -euo pipefail
export LC_ALL=C GOWORK=off CGO_ENABLED=0

number='(0|[1-9][0-9]*)'
if [[ $# != 2 || ! ${1:-} =~ ^v$number\.$number\.$number$ || -z ${2:-} ]]; then
  echo "Usage: bash scripts/package.sh vX.Y.Z EMPTY_OUTPUT_DIR" >&2
  exit 2
fi
version=$1
mkdir -p -- "$2"
out=$(cd -- "$2" && pwd -P)
if [[ -n $(find "$out" -mindepth 1 -maxdepth 1 -print -quit) ]]; then
  echo "Output directory must be empty" >&2
  exit 2
fi

repo=$PWD
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
stage=$work/stage
mkdir -p "$stage/docs" "$stage/examples/cri" "$stage/examples/outcomes" "$stage/examples/sources" "$stage/configs" "$work/dist" "$stage/examples/incident" "$stage/examples/nginx"
mkdir -p "$stage/examples/incidents/device-command-polling"
cp examples/incidents/device-command-polling/spans.jsonl "$stage/examples/incidents/device-command-polling/"
mkdir -p "$stage/docs/assets" "$stage/scripts"
cp docs/{cri-follow,discovery,rca-acceptance,review-quality,casebook-acceptance}.md "$stage/docs/"
cp docs/assets/{discovery,discovery-mobile}.png "$stage/docs/assets/"
cp scripts/{compare-investigations.py,test_compare_investigations.py} "$stage/scripts/"
cp scripts/{check-discovery,review-quality,check-casebook,test_casebook,test_review_quality}.py "$stage/scripts/"
sed -i "s|(monitor-ai.md|(https://github.com/sky-bai/opsagent/blob/$version/docs/monitor-ai.md|g" "$stage/docs/"{discovery,review-quality}.md
# Keep the walkthrough usable offline, with links back to the tagged reference.
sed -i "s|(monitor.md)|(https://github.com/sky-bai/opsagent/blob/$version/docs/monitor.md)|g; s|(resources/rotation-recovery.md)|(https://github.com/sky-bai/opsagent/blob/$version/docs/resources/rotation-recovery.md)|g" "$stage/docs/cri-follow.md"
mkdir -p "$stage/examples/fleet/burst"
cp examples/fleet/burst/{README.md,config.json,replay.json,window.json} "$stage/examples/fleet/burst/"
cp examples/fleet/*.json examples/fleet/terminal-collector.sh "$stage/examples/fleet/"
# Only the synthetic replay belongs in a public archive.
mkdir -p "$stage/examples/fleet-verify/"{windows,reviews}
cp examples/fleet-verify/{memory,checks}.json "$stage/examples/fleet-verify/"
cp examples/fleet-verify/windows/orders.json "$stage/examples/fleet-verify/windows/"
cp examples/fleet-verify/reviews/first.json "$stage/examples/fleet-verify/reviews/"
mkdir -p "$stage/examples/fleet-changes"
cp examples/fleet-changes/{README.md,replay.sh} "$stage/examples/fleet-changes/"
cp docs/fleet*.md "$stage/docs/"
mkdir -p "$stage/examples/casebook/eval"
cp examples/casebook/{orders.json,README.md} "$stage/examples/casebook/"
sed -i "s|(../../docs/monitor-ai.md)|(https://github.com/sky-bai/opsagent/blob/$version/docs/monitor-ai.md)|g" "$stage/examples/casebook/README.md"
cp examples/casebook/eval/{cases,queries}.json "$stage/examples/casebook/eval/"
cp examples/incident/{app.jsonl,db.json,host.json,README.md} "$stage/examples/incident/"
cp examples/cri/{requests.cri,mixed.cri,discovery-policy.json,README.md} "$stage/examples/cri/"
sed -i "s|(\.\./\.\./docs/resources/|(https://github.com/sky-bai/opsagent/blob/$version/docs/resources/|g" "$stage/examples/cri/README.md"
cp examples/outcomes/{orders.jsonl,orders-map.json,labels.jsonl,labels-map.json,README.md} "$stage/examples/outcomes/"
cp examples/sources/{mysql.json,redis.json,rabbitmq.json,README.md} "$stage/examples/sources/"
cp examples/nginx/{timed.jsonl,timed.txt} "$stage/examples/nginx/"
cp LICENSE THIRD_PARTY_NOTICES.md "$stage/"
cp configs/collect.example.yaml "$stage/configs/"
goroot=$(go env GOROOT)
cp "$goroot/LICENSE" "$stage/GO-LICENSE"
cp "$goroot/PATENTS" "$stage/GO-PATENTS"

for os in linux darwin; do
  for arch in amd64 arm64; do
    archive="opsagent_${version}_${os}_${arch}.tar.gz"
    echo "Building $archive"
    GOOS=$os GOARCH=$arch go build -mod=readonly -trimpath -buildvcs=false \
      -ldflags='-s -w' -o "$stage/opsagent" ./cmd/opsagent
    tar --mtime=@0 --owner=0 --group=0 --numeric-owner -czf "$work/dist/$archive" \
      -C "$stage" opsagent LICENSE THIRD_PARTY_NOTICES.md GO-LICENSE GO-PATENTS configs/collect.example.yaml docs/ scripts/ examples/
  done
done

(
  cd "$work/dist"
  sha256sum -- *.tar.gz > SHA256SUMS
  sha256sum --check --strict SHA256SUMS
  mkdir "$work/check"
  tar -xzf "opsagent_${version}_linux_amd64.tar.gz" -C "$work/check"
  cd "$work/check"
  test -s docs/cri-follow.md
  test -s docs/discovery.md
  test -s docs/rca-acceptance.md
  test -s docs/review-quality.md
  test -s docs/casebook-acceptance.md
  test -s docs/fleet-rank.md
  test -s docs/fleet-investigate-probe.md
  test -s docs/fleet-stages.md
  d=examples/fleet/burst
  ./opsagent fleet --file "$d/window.json" --auto-review \
    --burst-config "$d/config.json" --burst-file "$d/replay.json" --notify preview |
    jq -e '.burst.status == "complete" and .burst.reads == 6 and
      .burst.routes.scope == "multiple" and .burst.code.status == "matched" and
      .burst.code.sites[0].matches[0].traces == 37 and .root_cause == "unknown" and
      (.notification.preview | contains(".go:") | not)'
  ./opsagent fleet collect --mode plan --config examples/fleet/collect-clusters.json |
    jq -e 'length == 3 and (.[0].query | contains("as p12"))'
  ./opsagent fleet collect --mode plan --config examples/fleet/collect.json |
    jq -e 'length == 3 and .[0].source == "edge" and (.[0].query | contains("as p3"))'
  OPSAGENT_COMPARE_BINARY="$PWD/opsagent" python3 scripts/test_compare_investigations.py
  ./opsagent fleet --file examples/fleet/windows.json --requests examples/fleet/review.json \
    --traces examples/fleet/traces.json --inventory examples/fleet/inventory.json --repair |
    jq -e '.root_cause == "unknown" and .ranking[0].service == "orders" and .ranking[0].score == 36 and .traces[0].status == "linked" and (.gaps | length > 0)'
  for doc in docs/fleet-{changes,rollout,diff,callees}.md; do
    test -s "$doc"
  done
  bash examples/fleet-changes/replay.sh ./opsagent json |
    jq -e '.root_cause == "unknown" and .changes[0].status == "compared" and
      .changes[0].rollout.timing == "aligned" and
      .changes[0].candidates[0].diff.function == "Validate" and
      .changes[0].candidates[0].diff.status == "function_changed" and
      (.changes[0].candidates[0].history.commits | length == 1) and
      .changes[0].candidates[1].diff.status == "unchanged"'
  test -s docs/fleet-bug.md
  ./opsagent fleet --file examples/fleet/windows.json --requests examples/fleet/requests.json \
    --traces examples/fleet/traces.json --follow-depth 3 --follow-file examples/fleet/follow.json \
    --events examples/fleet/events.json --evidence examples/fleet/evidence.json \
    --plan evidence-first --bug-report |
    jq -e '.root_cause == "unknown" and [.follow.steps[].service] == ["orders","payments","catalog"] and
      [.clusters[] | [.count,.duplicates]] == [[2,1],[1,0]] and
      any(.confidence[]; .service == "orders" and .kind == "redis" and .level == "moderate") and
      (.bug_report | startswith("# ") and contains("回归测试"))'
  test -s docs/fleet-notify.md
  ./opsagent fleet --file examples/fleet/notify.json --auto-review --notify preview |
    jq -e '.proposal.source == "rules" and .notification.status == "preview" and
      .notification.opened == 1 and .notification.recovered == 0 and
      (.notification.preview | contains("orders") and contains("32") and (contains("catalog") | not))'
  test -x examples/fleet/terminal-collector.sh
  ./opsagent fleet --file examples/fleet/notice-batch-windows.json \
    --auto-review --incident-review rules --notify preview \
    --notice-evidence examples/fleet/notice-results.json --notice-advice examples/fleet/notice-advice.json |
    jq -e '.notification.opened == 1 and .notification.suppressed == 1 and
      .incident_review.request_attempts == 0 and (.notification.preview | contains("worker 模型建议"))'
  ./opsagent fleet investigate --file examples/fleet/investigate.json --notify preview |
    jq -e '[.cases[].episode.fingerprint] == ["pattern-01","pattern-02"] and
      .quality.model_requests == 0 and all(.cases[]; .investigation.requests == 0) and
      (.cases[0] | .episode.recovered and .impact.candidates == ["store"] and
        .impact.coincident == ["billing"] and .impact.requests == 4 and
        .impact.failed == 3 and .impact.failure_rate == 0.75 and
        .postmortem.conclusion == "dependency" and .postmortem.knowledge_candidate) and
      (.cases[1] | .episode.recovered == false and .postmortem == null and
        .impact.unknown == 1 and (.impact | has("failure_rate") and .failure_rate == null)) and
      [.decisions[] | select(.status == "would_send") | [.opened,.escalated,.recovered]] ==
        [[1,0,0],[0,1,0],[1,0,1]]'
  test -s docs/fleet-hypotheses.md
  ./opsagent fleet --file examples/fleet/windows.json --signals examples/fleet/signals.json \
    --trends --auto-review --review preview |
    jq -e '.proposal.gate == "preview" and (.proposal.preview | length == 2) and
      .proposal.signal == "retry_storm" and .proposal.usage == null and
      any(.patterns[]; .service == "shipping" and .kind == "job_anomaly" and .count == 2) and
      any(.trends[]; .service == "payments" and .kind == "missing")'
  test -s docs/fleet-daily.md
  mkdir "$work/daily"
  cp examples/fleet/windows.json "$work/daily/first.json"
  cp examples/fleet/windows.json "$work/daily/repeated.json"
  ./opsagent fleet daily --dir "$work/daily" --date 2026-01-01 --format json |
    jq -e '.status == "partial" and .errors == 23 and .duplicate_windows == 19 and
      (.sources | length == 7) and .sources[0].service == "payments"'
  for doc in docs/fleet-{verify,incidents,reflect,adaptive}.md; do
    test -s "$doc"
  done
  ./opsagent fleet verify --dir examples/fleet-verify/windows --reviews examples/fleet-verify/reviews \
    --memory examples/fleet-verify/memory.json --environment lab --checks examples/fleet-verify/checks.json |
    jq -e '.root_cause == "unknown" and .quality.contradicted == 1 and .quality.reflections == 1 and
      (.results[0].investigation.steps | length == 3) and .results[0].memory[0].id == "KB-1401" and
      .incidents[0].recurrences == 1'
  test -s examples/casebook/README.md
  ./opsagent casebook search --file examples/casebook/orders.json \
    --env lab --service orders-api --as-of 2026-01-01T00:00:00Z --signals latency,http |
    jq -e '.root_cause == "unknown" and [.historical_cases[].id] == ["KB-0001"] and .historical_cases[0].revision == 2'
  ./opsagent casebook check --file examples/casebook/orders.json | jq -e '.cases == 2'
  ./opsagent casebook search --file examples/casebook/orders.json \
    --env lab --service orders-api --as-of 2026-01-01T00:00:00Z --signals latency --explain |
    jq -e '.explanation.reason == "missing_signals" and [.explanation.incomplete[] | [.id, .missing_signals]] == [["KB-0002",["mysql"]],["KB-0001",["http"]]]'
  ./opsagent casebook audit --file examples/casebook/orders.json \
    --env lab --service orders-api --as-of 2029-12-02T00:00:00Z --within-days 30 |
    jq -e '.expiring_soon == 2 and .states.active == 2'
  python3 scripts/test_review_quality.py
  python3 scripts/test_casebook.py
  python3 scripts/check-casebook.py ./opsagent
  test -s docs/assets/discovery.png
  test -s docs/assets/discovery-mobile.png
  jq -e '.routes | length > 0' examples/cri/discovery-policy.json
  python3 scripts/check-discovery.py ./opsagent
  python3 scripts/check-discovery.py ./opsagent --rca
  printf '%s\n' '{"ai_status":"disabled","discovery":{"routes":[]}}' |
    python3 scripts/review-quality.py | jq -e '.records == 1 and .ai_status.disabled == 1'
  test -s examples/incidents/device-command-polling/spans.jsonl
  # Check the shipped binary and YAML together, outside the source tree.
  bash "$repo/scripts/check-replay.sh" ./opsagent
  ./opsagent -case slow -json |
    jq -se 'length == 1 and (.[0] |
      .service == "orders-api" and
      [.evidence[].tool] == ["api","host","logs","db","sql"] and
      .findings[0].sources == ["db","sql"])'
)
mv "$work/dist"/* "$out/"
