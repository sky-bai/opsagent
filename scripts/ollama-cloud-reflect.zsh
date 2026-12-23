#!/bin/zsh -f
# macOS 反思实验。先编译，随后在本机终端隐藏输入；不写密钥文件。
unsetopt XTRACE
set -eu
cd -- "${0:A:h:h}"
work=$(mktemp -d "${TMPDIR:-/tmp}/opsagent-live.XXXXXXXX")
trap 'rm -f -- "$work/opsagent"; rmdir -- "$work"' EXIT
unset OLLAMA_API_KEY DEEPSEEK_API_KEY
GOMAXPROCS=1 go build -p=1 -o "$work/opsagent" ./cmd/opsagent
if [[ ! -t 0 ]]; then
  print -u2 "请在自己的交互式终端运行。"
  exit 1
fi
print "将向 Ollama Cloud（ollama.com，deepseek-v4.1-flash）请求初稿和复核，最多两次，包含虚构指标、候选、匹配的历史原因和模拟借用峰值，消耗云端额度，可能产生费用。直接回车可取消。"
IFS= read -rs 'lesson_key?Ollama API Key（输入时不显示）> '
print
if [[ -z $lesson_key ]]; then
  print "已取消，未发出请求。"
  exit 0
fi
OLLAMA_API_KEY="$lesson_key" "$work/opsagent" reflect -probe burst -live
