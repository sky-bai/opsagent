# Markdown handoff · 排障交接

Run from `examples/sdk-client` with Go 1.22+ and a fictional snapshot.
在该目录用虚构快照生成交接记录，按读取顺序核对证据和待验证的假设。

```sh
go run ./markdown < ../slow.json > handoff.md
go run ./markdown < ../missing.json
go run ./markdown < ../quiet.json
go test -mod=readonly -count=1 ./markdown
```

The first hypothesis in `slow.json` cites `db` and `sql` and suggests a check.
`missing.json` marks three tools unavailable. Only `api` was read for
`quiet.json`. An empty list of hypotheses leaves unchecked components unknown.

The example passes one JSON snapshot (up to 64 KiB including whitespace)
directly to the offline SDK. Invalid or oversized input produces only a
diagnostic on stderr and a nonzero exit. No upload or model call is made.
Review the service name and time window before sharing the report.
