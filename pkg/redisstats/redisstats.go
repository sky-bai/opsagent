// Package redisstats reads bounded Redis INFO samples from a single server.
// Only aggregate counters are returned. The collector never reads any keys.
package redisstats

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"math"
	"math/bits"
	"net"
	"strconv"
	"strings"
	"time"
)

// Config addresses one server at host:port. TLS verifies the peer with the
// system roots and is mandatory except for literal loopback IP addresses.
// User requires Password. Without User the password-only AUTH form is used.
// MemoryLimitBytes supplies a fallback budget only when maxmemory is zero.
type Config struct {
	Address          string
	User             string
	Password         string
	TLS              bool
	MemoryLimitBytes int64
}

var (
	errConfig = errors.New("redis: invalid address, credentials, memory budget or sampling interval")
	errRead   = errors.New("redis: INFO failed or returned invalid metrics")
)

// Read waits interval (100 ms to 30 s) between two INFO replies. The operation
// has a five-second I/O allowance in addition to the interval. An earlier
// context deadline wins. The results describe one instance across all databases.
//
// hit_rate_pct uses the interval deltas of keyspace_hits and keyspace_misses.
// memory_pct uses the final used_memory and maxmemory, capped at 100 even
// when over budget. Both percentages are floored to preserve integer threshold
// comparisons. connected_clients is the final count including this connection.
// Missing counters, a restart, a rollback or zero lookups yield no metric group.
func Read(ctx context.Context, cfg Config, interval time.Duration) (map[string]int, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	host, port, err := net.SplitHostPort(cfg.Address)
	n, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || host == "" || strings.ContainsAny(host, " \r\n\t/@?#%") || n == 0 || portErr != nil ||
		interval < 100*time.Millisecond || interval > 30*time.Second || cfg.MemoryLimitBytes < 0 ||
		(cfg.User != "" && cfg.Password == "") || len(cfg.User) > 4096 || len(cfg.Password) > 4096 {
		return nil, errConfig
	}
	if !cfg.TLS && !net.ParseIP(host).IsLoopback() {
		return nil, errors.New("redis: TLS required outside literal loopback IP addresses")
	}

	ctx, cancel := context.WithTimeout(ctx, interval+5*time.Second)
	defer cancel()
	var conn net.Conn
	if cfg.TLS {
		d := tls.Dialer{Config: &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host}}
		conn, err = d.DialContext(ctx, "tcp", cfg.Address)
	} else {
		conn, err = (&net.Dialer{}).DialContext(ctx, "tcp", cfg.Address)
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("redis: connection or TLS handshake failed")
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	metrics, err := collect(ctx, conn, cfg, interval)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return metrics, err
}

func collect(ctx context.Context, conn io.ReadWriter, cfg Config, interval time.Duration) (map[string]int, error) {
	r := bufio.NewReader(conn)
	if cfg.Password != "" {
		args := []string{"AUTH"}
		if cfg.User != "" {
			args = append(args, cfg.User)
		}
		args = append(args, cfg.Password)
		// RESP bulk strings keep embedded CRLF inside the credential, never a command.
		var cmd strings.Builder
		fmt.Fprintf(&cmd, "*%d\r\n", len(args))
		for _, arg := range args {
			fmt.Fprintf(&cmd, "$%d\r\n%s\r\n", len(arg), arg)
		}
		if _, err := io.WriteString(conn, cmd.String()); err != nil {
			return nil, errRead
		}
		reply, err := r.ReadSlice('\n')
		if err != nil || string(reply) != "+OK\r\n" {
			return nil, errors.New("redis: authentication failed")
		}
	}
	a, err := info(conn, r)
	if err != nil {
		return nil, err
	}
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
	}
	b, err := info(conn, r)
	if err != nil {
		return nil, err
	}
	return summarize(a, b, uint64(cfg.MemoryLimitBytes))
}

type sample struct {
	id                                 string
	hits, misses, used, limit, clients uint64
}

func summarize(a, b sample, budget uint64) (map[string]int, error) {
	if a.id != b.id || b.hits < a.hits || b.misses < a.misses {
		return nil, errors.New("redis: server identity changed or counters decreased")
	}
	hits := b.hits - a.hits
	total, carry := bits.Add64(hits, b.misses-a.misses, 0)
	if carry != 0 {
		return nil, errRead
	}
	if total == 0 {
		return nil, errors.New("redis: no lookups in this interval")
	}
	if b.limit == 0 {
		b.limit = budget
	}
	if b.limit == 0 {
		return nil, errors.New("redis: maxmemory unset, supply a memory budget in bytes")
	}
	return map[string]int{
		"hit_rate_pct":      pct(hits, total),
		"memory_pct":        pct(b.used, b.limit),
		"connected_clients": int(b.clients),
	}, nil
}

func pct(value, total uint64) int {
	if value >= total {
		return 100
	}
	hi, lo := bits.Mul64(value, 100)
	q, _ := bits.Div64(hi, lo, total)
	return int(q)
}

// Expect a single RESP2 bulk string. Bound the length line via ReadSlice
// and the entire payload before allocating. Ignore server-supplied errors.
func info(w io.Writer, r *bufio.Reader) (sample, error) {
	if _, err := io.WriteString(w, "*1\r\n$4\r\nINFO\r\n"); err != nil {
		return sample{}, errRead
	}
	header, err := r.ReadSlice('\n')
	if err != nil || len(header) < 4 || header[0] != '$' || header[len(header)-2] != '\r' {
		return sample{}, errRead
	}
	size, err := strconv.ParseUint(string(header[1:len(header)-2]), 10, 32)
	if err != nil || size == 0 || size > 1<<20 {
		return sample{}, errRead
	}
	body := make([]byte, int(size)+2)
	if _, err := io.ReadFull(r, body); err != nil || string(body[size:]) != "\r\n" {
		return sample{}, errRead
	}
	return parse(string(body[:size]))
}

func parse(body string) (sample, error) {
	var s sample
	required := map[string]*uint64{
		"keyspace_hits": &s.hits, "keyspace_misses": &s.misses, "used_memory": &s.used,
		"maxmemory": &s.limit, "connected_clients": &s.clients,
	}
	seen := make(map[string]bool)
	for body != "" {
		var line string
		line, body, _ = strings.Cut(body, "\n")
		key, raw, _ := strings.Cut(strings.TrimSuffix(line, "\r"), ":")
		field := required[key]
		if field == nil && key != "run_id" {
			continue
		}
		if seen[key] || raw == "" {
			return sample{}, errRead
		}
		seen[key] = true
		if key == "run_id" {
			if len(raw) > 128 || strings.ContainsAny(raw, " \t\r") {
				return sample{}, errRead
			}
			s.id = raw
			continue
		}
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return sample{}, errRead
		}
		*field = v
	}
	if len(seen) != len(required)+1 || s.clients > math.MaxInt {
		return sample{}, errRead
	}
	return s, nil
}
