#!/bin/zsh -f
# macOS 单次实验。先编译，随后在本机终端隐藏输入；不写密钥文件。
unsetopt XTRACE
set -eu
cd -- "${0:A:h:h}"
work=$(mktemp -d "${TMPDIR:-/tmp}/opsagent-live.XXXXXXXX")
trap 'rm -f -- "$work/opsagent"; rmdir -- "$work"' EXIT
unset DEEPSEEK_API_KEY
GOMAXPROCS=1 go build -p=1 -o "$work/opsagent" ./cmd/opsagent
if [[ ! -t 0 ]]; then
  print -u2 "请在自己的交互式终端运行。"
  exit 1
fi
print "将向 DeepSeek 官方接口发送一次内置虚构告警，可能产生费用。直接回车可取消。"
read -rs 'lesson_key?DeepSeek API Key（输入时不显示）> '
print
if [[ -z $lesson_key ]]; then
  print "已取消，未发出请求。"
  exit 0
fi
DEEPSEEK_API_KEY="$lesson_key" "$work/opsagent" deepseek -live
