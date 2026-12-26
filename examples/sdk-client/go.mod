module example.com/opsagent-client

go 1.26.0

require github.com/sky-bai/opsagent v0.0.0

require (
	filippo.io/edwards25519 v1.2.0 // indirect
	github.com/go-sql-driver/mysql v1.11.0 // indirect
	go.etcd.io/bbolt v1.5.1 // indirect
	go.yaml.in/yaml/v3 v3.0.6 // indirect
	golang.org/x/sys v0.45.0 // indirect
)

replace github.com/sky-bai/opsagent => ../..
