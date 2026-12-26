package mysqlstats

import (
	"context"
	"crypto/tls"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"maps"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
)

func TestOptions(t *testing.T) {
	for _, tc := range []struct {
		address    string
		serverName string
	}{
		{"127.0.0.1:3306", ""},
		{"[::1]:3306", ""},
		{"db-1.example.test:3306", "db-1.example.test"},
		{"[2001:db8::1]:3306", "2001:db8::1"},
		{"192.0.2.1:65535", "192.0.2.1"},
	} {
		cfg := Config{Address: tc.address, User: "reader", Password: "pass@tcp(x)/?multiStatements=true", TLS: tc.serverName != ""}
		got, err := options(cfg)
		if err != nil {
			t.Fatalf("%s: %v", tc.address, err)
		}
		if got.Net != "tcp" || got.Addr != cfg.Address || got.User != cfg.User || got.Passwd != cfg.Password ||
			got.AllowFallbackToPlaintext || got.MultiStatements || got.AllowAllFiles || got.DBName != "" ||
			got.Timeout != timeout || got.ReadTimeout != timeout || got.WriteTimeout != timeout ||
			got.MaxAllowedPacket <= 0 || len(got.Params) != 0 {
			t.Fatal("unexpected driver settings")
		}
		if _, ok := got.Logger.(*mysql.NopLogger); !ok {
			t.Fatal("driver logger must be silent")
		}
		if (got.TLS != nil) != cfg.TLS || cfg.TLS && (got.TLS.InsecureSkipVerify || got.TLS.MinVersion < tls.VersionTLS12 || got.TLS.ServerName != tc.serverName) {
			t.Fatal("unexpected TLS settings")
		}
	}
}

func TestRejectUnsafeConfig(t *testing.T) {
	for _, address := range []string{"", "localhost:3306", "db.example:3306", "0.0.0.0:3306", "192.0.2.1:3306", "[::]:3306", "[2001:db8::1]:3306"} {
		if _, err := options(Config{Address: address, User: "reader"}); err != errConfig {
			t.Errorf("accepted plaintext to %q", address)
		}
	}
	for _, address := range []string{
		"db:0", "db:-1", "db:65536", "db:mysql", ":3306", "127.0.0.1", "[::1%en0]:3306",
		"reader:pass@tcp(db:3306)/db", "secret@db:3306", "db:3306?tls=false",
		"db/path:3306", "db name:3306", "bad..name:3306", "-name:3306", "db;select:3306", "[db]:3306",
	} {
		if result, err := Read(context.Background(), Config{Address: address, User: "reader", TLS: true}); err != errConfig || result != nil {
			t.Errorf("expected static config error for %q", address)
		}
	}
	for _, user := range []string{"", "  ", "bad\x00user", "bad\nuser"} {
		if _, err := options(Config{Address: "127.0.0.1:3306", User: user}); err != errConfig {
			t.Error("invalid user accepted")
		}
	}
}

func TestReadCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if result, err := Read(ctx, Config{Address: "127.0.0.1:3306", User: "reader"}); result != nil || err != context.Canceled {
		t.Fatalf("canceled read returned %v, %v", result, err)
	}
}

// sample implements a one-query connector, connection and row stream.
type sample struct {
	driver.Conn
	rows                 [][]driver.Value
	queryErr, errorAtEnd error
	queries              []string
}

func (s *sample) Connect(context.Context) (driver.Conn, error) { return s, nil }
func (s *sample) Driver() driver.Driver                        { return nil }
func (s *sample) Close() error                                 { return nil }
func (s *sample) QueryContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	s.queries = append(s.queries, q)
	if s.queryErr != nil {
		return nil, s.queryErr
	}
	return s, nil
}
func (s *sample) Columns() []string { return []string{"age", "waiters", "wait", "invalid"} }
func (s *sample) Next(dest []driver.Value) error {
	if len(s.rows) == 0 {
		if s.errorAtEnd != nil {
			return s.errorAtEnd
		}
		return io.EOF
	}
	copy(dest, s.rows[0])
	s.rows = s.rows[1:]
	return nil
}

func TestCollect(t *testing.T) {
	secret := errors.New("reader:secret@db.example")
	denied := &mysql.MySQLError{Number: 1227, Message: secret.Error()}
	zero := []driver.Value{0, 0, 0, 0}
	for _, tc := range []struct {
		name string
		data *sample
		want map[string]int
		err  error
	}{
		{"idle", &sample{rows: [][]driver.Value{zero}}, map[string]int{"oldest_trx_ms": 0, "lock_waiters": 0, "max_lock_wait_ms": 0}, nil},
		{"active", &sample{rows: [][]driver.Value{{[]byte("9"), []byte("2"), []byte("3"), []byte("0")}}}, map[string]int{"oldest_trx_ms": 9000, "lock_waiters": 2, "max_lock_wait_ms": 3000}, nil},
		{"subsecond", &sample{rows: [][]driver.Value{{0, 1, 0, 0}}}, map[string]int{"oldest_trx_ms": 0, "lock_waiters": 1, "max_lock_wait_ms": 0}, nil},
		{"missing PROCESS", &sample{queryErr: denied}, nil, errPermission},
		{"permission during iteration", &sample{errorAtEnd: denied}, nil, errPermission},
		{"network failure", &sample{queryErr: secret}, nil, errRead},
		{"partial response", &sample{rows: [][]driver.Value{zero}, errorAtEnd: secret}, nil, errRead},
		{"missing aggregate", &sample{}, nil, errData},
		{"extra row", &sample{rows: [][]driver.Value{zero, zero}}, nil, errData},
		{"invalid row", &sample{rows: [][]driver.Value{{1, 1, 1, 1}}}, nil, errData},
		{"unknown age", &sample{rows: [][]driver.Value{{nil, 1, 1, 0}}}, nil, errData},
		{"negative age", &sample{rows: [][]driver.Value{{-1, 0, 0, 0}}}, nil, errData},
		{"excessive duration", &sample{rows: [][]driver.Value{{1_000_001, 0, 0, 0}}}, nil, errData},
		{"count overflow", &sample{rows: [][]driver.Value{{2, maxValue + 1, 0, 0}}}, nil, errData},
		{"negative count", &sample{rows: [][]driver.Value{{2, -1, 0, 0}}}, nil, errData},
		{"negative wait", &sample{rows: [][]driver.Value{{2, 1, -1, 0}}}, nil, errData},
		{"impossible wait", &sample{rows: [][]driver.Value{{2, 1, 3, 0}}}, nil, errData},
		{"missing waiter", &sample{rows: [][]driver.Value{{2, 0, 1, 0}}}, nil, errData},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := sql.OpenDB(tc.data)
			defer db.Close()
			got, err := collect(context.Background(), db)
			if err != tc.err || !maps.Equal(got, tc.want) || (err != nil && got != nil) {
				t.Fatalf("got %v, %v", got, err)
			}
			if len(tc.data.queries) != 1 || tc.data.queries[0] != query || !strings.HasPrefix(query, "SELECT ") && !strings.HasPrefix(query, "SELECT\n") ||
				!strings.Contains(query, "FROM information_schema.innodb_trx") || strings.Contains(query, ";") {
				t.Error("expected one fixed aggregate query")
			}
		})
	}
}
