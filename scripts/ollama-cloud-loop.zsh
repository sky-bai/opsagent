#!/bin/zsh -f
# macOS 多轮实验。先编译，随后在本机终端隐藏输入；不写密钥文件。
unsetopt XTRACE
set -eu
if (( $# > 1 )) || [[ $# == 1 && $1 != -functions && $1 != -rag ]]; then
  print -u2 "用法：ollama-cloud-loop.zsh [-functions|-rag]"
  exit 1
fi
cd -- "${0:A:h:h}"
work=$(mktemp -d "${TMPDIR:-/tmp}/opsagent-live.XXXXXXXX")
trap 'rm -f -- "$work/opsagent"; rmdir -- "$work"' EXIT
unset OLLAMA_API_KEY DEEPSEEK_API_KEY
GOMAXPROCS=1 go build -p=1 -o "$work/opsagent" ./cmd/opsagent
if [[ ! -t 0 ]]; then
  print -u2 "请在自己的交互式终端运行。"
  exit 1
fi
case ${1:-} in
  -functions) print "原生函数调用，附带候选工具定义。" ;;
  -rag) print "函数调用与历史检索，附带候选定义和匹配的内置虚构复盘摘要。" ;;
esac
print "将向 Ollama Cloud（ollama.com，deepseek-v4.1-flash）发送内置虚构告警的已读指标，最多请求 3 次，消耗云端额度，可能产生费用。直接回车可取消。"
IFS= read -rs 'lesson_key?Ollama API Key（输入时不显示）> '
print
if [[ -z $lesson_key ]]; then
  print "已取消，未发出请求。"
  exit 0
fi
OLLAMA_API_KEY="$lesson_key" "$work/opsagent" loop -live "$@"
