#!/bin/zsh -f
# Synthetic monitor exercise. Keep secrets out of process arguments and files.
unsetopt XTRACE
set -eu
unset DEEPSEEK_API_KEY OPENAI_API_KEY OLLAMA_API_KEY lesson_key
umask 077
cd -- "${0:A:h:h}"
usage() {
  print -u2 'Usage: scripts/monitor-cloud.zsh --offline | (ollama-cloud|deepseek|openai) [--suite]'
  exit 2
}
(( $# == 1 || $# == 2 )) || usage
provider=$1
case "$provider" in
  --offline) (( $# == 1 )) || usage ;;
  ollama-cloud) keyvar=OLLAMA_API_KEY ;;
  deepseek) keyvar=DEEPSEEK_API_KEY ;;
  openai) keyvar=OPENAI_API_KEY ;;
  *) usage ;;
esac
typeset -a scenarios
scenarios=(pool)
if [[ $provider == --offline || ${2:-} == --suite ]]; then
  scenarios+=(upstream consumer)
elif (( $# != 1 )); then
  usage
fi
work=$(mktemp -d "${TMPDIR:-/tmp}/opsagent-monitor.XXXXXXXX")
trap 'rm -f -- "$work/opsagent" "$work/events.jsonl"; rmdir -- "$work"' EXIT
GOMAXPROCS=2 go build -mod=readonly -p=2 -o "$work/opsagent" ./cmd/opsagent
zmodload zsh/datetime
typeset -a opts
if [[ $provider != --offline ]]; then
  [[ -t 0 ]] || { print -u2 '请在自己的交互式终端运行。'; exit 1; }
  if [[ $provider == ollama-cloud ]]; then print -u2 "DeepSeek V4.1 Flash 1214 · max · 每次最多 4096 个输出 Token"; fi
  print -u2 "仅发送虚构告警的聚合指标和候选。最多 ${#scenarios} 次 $provider API 请求，可能计费。直接回车取消。"
  IFS= read -rs "lesson_key?${keyvar}（隐藏输入）> "
  print -u2
  [[ -n "$lesson_key" ]] || { print -u2 '已取消，未发出请求。'; exit 0; }
  opts=(--ai --ai-provider "$provider" --ai-budget 1)
  if [[ $provider == ollama-cloud ]]; then
    opts+=(--ai-thinking max --ai-max-output-tokens 4096)
  else
    opts+=(--ai-max-output-tokens 256)
  fi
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
  (
    if [[ $provider != --offline ]]; then
      export "$keyvar=$lesson_key"
    fi
    exec "$work/opsagent" monitor --live --once \
      --service orders-api --app-log "$work/events.jsonl" "${opts[@]}"
  )
done
