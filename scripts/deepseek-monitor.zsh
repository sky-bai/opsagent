#!/bin/zsh -f
# Synthetic monitor exercise. Keep secrets out of process arguments and files.
unsetopt XTRACE
set -eu
unset DEEPSEEK_API_KEY OPENAI_API_KEY OLLAMA_API_KEY lesson_key
umask 077
cd -- "${0:A:h:h}"
if (( $# > 1 )); then
  print -u2 'Usage: scripts/deepseek-monitor.zsh [--offline|--suite]'
  exit 2
fi
typeset -a scenarios
scenarios=(pool)
case "${1:-}" in
  --offline|--suite) scenarios+=(upstream consumer) ;;
  '') ;;
  *) print -u2 'Usage: scripts/deepseek-monitor.zsh [--offline|--suite]'; exit 2 ;;
esac
work=$(mktemp -d "${TMPDIR:-/tmp}/opsagent-monitor.XXXXXXXX")
trap 'rm -f -- "$work/opsagent" "$work/events.jsonl"; rmdir -- "$work"' EXIT
GOMAXPROCS=2 go build -mod=readonly -p=2 -o "$work/opsagent" ./cmd/opsagent
zmodload zsh/datetime
typeset -a opts
if [[ ${1:-} != --offline ]]; then
  [[ -t 0 ]] || { print -u2 '请在自己的交互式终端运行。'; exit 1; }
  print -u2 "仅发送虚构告警的聚合指标和候选。最多 ${#scenarios} 次 DeepSeek API 请求，可能计费。直接回车取消。"
  read -rs 'lesson_key?DeepSeek 官方 API Key（隐藏输入）> '
  print -u2
  [[ -n "$lesson_key" ]] || { print -u2 '已取消，未发出请求。'; exit 0; }
  opts=(--ai --ai-provider deepseek --ai-budget 1 --ai-max-output-tokens 256)
fi
for scenario in "${scenarios[@]}"; do
  print -u2 "虚构场景 $scenario"
  stamp=$(TZ=UTC strftime '%Y-%m-%dT%H:%M:%SZ' $((EPOCHSECONDS - 120)))
  {
    for kind in pool_timeout upstream_error consumer_error; do
      count=1
      [[ $kind == ${scenario}_* ]] && count=20
      repeat $count print -r -- "{\"time\":\"$stamp\",\"service\":\"orders-api\",\"event\":\"$kind\"}"
    done
  } > "$work/events.jsonl"
  DEEPSEEK_API_KEY="${lesson_key:-}" "$work/opsagent" monitor --live --once \
    --service orders-api --app-log "$work/events.jsonl" "${opts[@]}"
done
