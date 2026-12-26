module example.com/opsagent-client

go 1.22

require github.com/sky-bai/opsagent v0.0.0

require (
	filippo.io/edwards25519 v1.1.1 // indirect
	github.com/go-sql-driver/mysql v1.9.3 // indirect
	go.etcd.io/bbolt v1.3.11 // indirect
	go.yaml.in/yaml/v3 v3.0.5 // indirect
	golang.org/x/sys v0.4.0 // indirect
)

replace github.com/sky-bai/opsagent => ../..
