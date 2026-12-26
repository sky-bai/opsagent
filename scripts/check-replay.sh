#!/usr/bin/env bash
# Run from the repository root or an extracted distribution. No server or model is needed.
set -euo pipefail
cli=${1:?pass the path to the opsagent binary}
script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
bash "$script_dir/check-quickstart.sh" "$cli"
config=configs/collect.example.yaml
unset OPSAGENT_COLLECT_PROVIDER OPSAGENT_COLLECT_CASE OPSAGENT_COLLECT_WINDOW_MINUTES OPSAGENT_COLLECT_TIMEOUT

echo "Checking the YAML template"
"$cli" collect -config "$config" -check-config |
  jq -se 'length == 1 and (.[0] |
    (.provider == "memory") and (.case == "slow") and
    (.window_minutes == 15) and (.timeout == "2s") and
    (.sources == {provider:"yaml",case:"yaml",window_minutes:"yaml",timeout:"yaml"}))'

echo "Checking explicit overrides"
export OPSAGENT_COLLECT_CASE=mq OPSAGENT_COLLECT_WINDOW_MINUTES=5 OPSAGENT_COLLECT_TIMEOUT=3s
"$cli" collect -config "$config" -timeout 1s -check-config |
  jq -se 'length == 1 and (.[0] |
    (.case == "mq") and (.sources.case == "env") and
    (.timeout == "1s") and (.sources.timeout == "flag"))'

echo "Checking the five-minute queue snapshot"
"$cli" collect -config "$config" -timeout 1s -at 2026-01-08T14:17:00+08:00 -snapshot |
  jq -se 'length == 1 and (.[0] |
    (.service == "billing-consumer") and (.entry == "mq") and
    (.start == "2026-01-08T06:10:00Z") and (.minutes == 5) and
    (.signals.mq.previous_lag == 50) and (.signals.mq.lag == 90050))'

echo "Checking the offline diagnostic drill"
"$cli" drill -json |
  jq -e 'map(.case) == ["slow", "errors", "mq", "network"] and
    all(.[]; .loop.request_attempts == 0 and .review.request_attempts == 0 and
      .stop == "checks_complete" and (.review.next_check | length > 0))'

echo "Checking bounded offline replanning"
"$cli" replan -json |
  jq -e '.request_attempts == 0 and .stop_reason == "read_budget" and
    (.report.evidence | map(.tool)) == ["api","host","logs","redis","origin"] and
    .pending == ["db","sql"] and (.revisions | length == 2)'

echo "Checking shared evidence, approval replay and offline comparisons"
"$cli" team -json |
  jq -e '(.team.steps | map(.tool)) == ["api","host","logs","redis","db"] and
    .team.steps[2].owners == ["cache","database"] and .team.pending == ["origin","sql"]'
"$cli" skill -decision repeat |
  jq -e '.events == ["approved","duplicate"] and .simulated_tickets == 1'
"$cli" compare |
  jq -e '(.rows | length) == 16 and all(.rows[]; .request_attempts == 0)'

echo "Checking Nginx timing exports against the same two windows"
for sample in timed.jsonl timed.txt; do
  "$cli" diagnose --source nginx --file "$script_dir/../examples/nginx/$sample" \
    --service orders-api --method GET --route '/orders/:id' --duration 30m --json |
    jq -se 'length == 1 and (.[0] |
      [.lines, .filtered, .outside_window] == [7,1,1] and
      [.previous.requests, .previous.errors_5xx, .previous.p95_ms] == [2,0,120] and
      [.current.requests, .current.errors_5xx, .current.p95_ms] == [3,1,3200] and
      .report.missing == ["host","logs","db","sql"] and
      (.report.findings | length) == 0)'
done
