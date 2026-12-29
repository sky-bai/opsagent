#!/bin/sh
# Offline fixture for notice-batch-windows.json. No arguments, files or network.
# Match the exact single-line request, including the UTC window and both aliases.
set -eu
[ "$#" -eq 0 ] || exit 1
IFS= read -r request || exit 1
expected='{"schema":1,"start":"2026-01-01T00:10:00Z","end":"2026-01-01T00:15:00Z","services":[{"service":"api","source":"app","lines":300000,"errors":7},{"service":"worker","source":"jobs","lines":300000,"errors":7}]}'
[ "$request" = "$expected" ] || exit 1
if IFS= read -r extra || [ -n "$extra" ]; then exit 1; fi

# Only api has a verified reply. Omit worker rather than inventing an outcome.
printf '%s\n' '{"schema":1,"start":"2026-01-01T00:10:00Z","end":"2026-01-01T00:15:00Z","streams":[{"service":"api","source":"app","scope":"rpc","errors":[{"trace":1,"method":1,"at_us":20}],"replies":[{"trace":1,"method":1,"start_us":10,"end_us":30,"transport":"ok","code":8}],"rules":[{"method":1,"code":8,"class":"fault"}]}]}'
