// Package mysqlstats reads instance-wide InnoDB transaction aggregates.
// Use a dedicated MySQL account with PROCESS. That global privilege also
// permits viewing other sessions, so keep its credentials tightly scoped.
package mysqlstats

import (
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/go-sql-driver/mysql"
)

// Config accepts an explicit TCP endpoint, e.g. "127.0.0.1:3306".
// TLS verifies the server's identity using the system trust store.
// Plaintext connections are limited to literal loopback IP addresses.
type Config struct {
	Address, User, Password string
	TLS                     bool
}

const (
	timeout  = 5 * time.Second
	maxValue = 1_000_000_000
)

// Use the server's statement clock in the same session time zone as both
// DATETIME columns. INNODB_TRX timestamps have whole-second resolution.
// An inconsistent row must not disappear behind MAX or COALESCE.
const query = `SELECT
  COALESCE(MAX(TIMESTAMPDIFF(SECOND, trx_started, CURRENT_TIMESTAMP)), 0),
  COUNT(trx_wait_started),
  COALESCE(MAX(TIMESTAMPDIFF(SECOND, trx_wait_started, CURRENT_TIMESTAMP)), 0),
  COUNT(CASE WHEN trx_started IS NULL OR trx_started > CURRENT_TIMESTAMP
    OR trx_state IS NULL OR (trx_state = 'LOCK WAIT') <> (trx_wait_started IS NOT NULL)
    OR trx_wait_started NOT BETWEEN trx_started AND CURRENT_TIMESTAMP THEN 1 END)
FROM information_schema.innodb_trx`

var (
	errConfig     = errors.New("mysqlstats: invalid user or host:port, verified TLS required outside loopback")
	errRead       = errors.New("mysqlstats: unable to read InnoDB transactions")
	errPermission = errors.New("mysqlstats: access denied, reading INNODB_TRX requires PROCESS")
	errData       = errors.New("mysqlstats: invalid transaction aggregates")
)

// Read returns oldest_trx_ms, lock_waiters and max_lock_wait_ms. A successful
// query with no active transactions yields zeros. Failures return no sample.
func Read(ctx context.Context, cfg Config) (map[string]int, error) {
	opts, err := options(cfg)
	if err != nil {
		return nil, err
	}
	connector, err := mysql.NewConnector(opts)
	if err != nil {
		return nil, errConfig
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	db := sql.OpenDB(connector)
	defer db.Close()
	return collect(ctx, db)
}

func options(cfg Config) (*mysql.Config, error) {
	host, port, err := net.SplitHostPort(cfg.Address)
	p, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || portErr != nil || p == 0 || len(port) > 5 ||
		strings.TrimSpace(cfg.User) == "" || strings.IndexFunc(cfg.User, unicode.IsControl) >= 0 {
		return nil, errConfig
	}
	ip, ipErr := netip.ParseAddr(host)
	if ipErr != nil {
		if !cfg.TLS || strings.HasPrefix(cfg.Address, "[") || !hostname(host) {
			return nil, errConfig
		}
	} else if ip.Zone() != "" || (!cfg.TLS && !ip.IsLoopback()) {
		return nil, errConfig
	}

	opts := mysql.NewConfig()
	opts.Net, opts.Addr = "tcp", cfg.Address
	opts.User, opts.Passwd = cfg.User, cfg.Password
	opts.Logger = &mysql.NopLogger{}
	opts.Timeout, opts.ReadTimeout, opts.WriteTimeout = timeout, timeout, timeout
	opts.DialFunc = (&net.Dialer{}).DialContext
	if cfg.TLS {
		opts.TLS = &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	}
	return opts, nil
}

func hostname(s string) bool {
	if len(s) > 253 {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c == '-' || '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z') {
				return false
			}
		}
	}
	return true
}

func collect(ctx context.Context, db *sql.DB) (map[string]int, error) {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, readError(ctx, err)
	}
	defer rows.Close()
	var age, waiters, wait, invalid int64
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, readError(ctx, err)
		}
		return nil, errData
	}
	if rows.Scan(&age, &waiters, &wait, &invalid) != nil || rows.Next() || rows.NextResultSet() {
		return nil, errData
	}
	if err := rows.Err(); err != nil {
		return nil, readError(ctx, err)
	}
	if invalid != 0 || age < 0 || age > maxValue/1000 || waiters < 0 || waiters > maxValue ||
		wait < 0 || wait > age || (waiters == 0 && wait != 0) {
		return nil, errData
	}
	return map[string]int{
		"oldest_trx_ms":    int(age * 1000),
		"lock_waiters":     int(waiters),
		"max_lock_wait_ms": int(wait * 1000),
	}, nil
}

func readError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var serverErr *mysql.MySQLError
	if errors.As(err, &serverErr) && (serverErr.Number == 1227 || serverErr.Number == 1142) {
		return errPermission
	}
	return errRead
}
