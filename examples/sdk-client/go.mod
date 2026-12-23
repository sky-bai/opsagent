module example.com/opsagent-client

go 1.22

require github.com/sky-bai/opsagent v0.0.0

require (
	go.etcd.io/bbolt v1.3.11 // indirect
	golang.org/x/sys v0.4.0 // indirect
)

replace github.com/sky-bai/opsagent => ../..
