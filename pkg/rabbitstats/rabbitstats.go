// Package rabbitstats samples one queue through the RabbitMQ management HTTP
// API. It never opens an AMQP connection, reads message bodies or mutates state.
package rabbitstats

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Config selects one queue and a management API account. Address is a
// host:port pair. Use the literal "/" for the default virtual host. TLS
// requires a trusted server certificate. Plain HTTP is limited to loopback IPs.
type Config struct {
	Address, User, Password, VHost, Queue string
	TLS                                   bool
}

const (
	maxValue = 1_000_000_000 // OpsAgent metric limit
	maxBody  = 1 << 20
)

var (
	errConfig   = errors.New("rabbitstats: check host:port, TLS, credentials, vhost and queue")
	errRead     = errors.New("rabbitstats: queue request failed")
	errData     = errors.New("rabbitstats: invalid queue or missing statistics, check queue scope and manual acknowledgements")
	errCounters = errors.New("rabbitstats: invalid sample interval, counter reset or rate out of range")
)

// Read returns the mq metric group. It waits interval (100ms to 30s) between
// two GETs, each with a five-second timeout. Prefer intervals longer than the
// broker's statistics refresh period. The queue must use manual acknowledgements.
// Lag is the total of ready and unacknowledged messages. Rates are whole
// publishes and acknowledgements per second, rounded over elapsed local time.
// Expiry, requeues and other removals may prevent a balance between these values.
func Read(ctx context.Context, cfg Config, interval time.Duration) (map[string]int, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if interval < 100*time.Millisecond || interval > 30*time.Second {
		return nil, errCounters
	}
	target, err := endpoint(cfg)
	if err != nil {
		return nil, err
	}
	tr := &http.Transport{
		Proxy: nil, DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Transport: tr, Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	before, err := fetch(ctx, client, target, cfg)
	if err != nil {
		return nil, err
	}
	started := time.Now()
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
	}
	after, err := fetch(ctx, client, target, cfg)
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return metrics(before, after, time.Since(started))
}

func endpoint(cfg Config) (string, error) {
	host, p, err := net.SplitHostPort(cfg.Address)
	port, e := strconv.ParseUint(p, 10, 16)
	if err != nil || e != nil || port == 0 || host == "" || cfg.User == "" || cfg.Password == "" || strings.Contains(cfg.User, ":") {
		return "", errConfig
	}
	for _, s := range []string{cfg.VHost, cfg.Queue} {
		if s == "" || s == "." || s == ".." || len(s) > 255 || !utf8.ValidString(s) || strings.ContainsAny(s, "\r\n\x00") {
			return "", errConfig
		}
	}
	ip, ipErr := netip.ParseAddr(host)
	if ipErr == nil {
		if ip.Zone() != "" {
			return "", errConfig
		}
	} else {
		for _, c := range host {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-') {
				return "", errConfig
			}
		}
	}
	scheme := "https"
	if !cfg.TLS {
		if ipErr != nil || !ip.IsLoopback() {
			return "", errConfig
		}
		scheme = "http"
	}
	return scheme + "://" + net.JoinHostPort(host, p) + "/api/queues/" + url.PathEscape(cfg.VHost) + "/" + url.PathEscape(cfg.Queue), nil
}

type snapshot struct {
	messages     int
	publish, ack uint64
}

func fetch(ctx context.Context, client *http.Client, target string, cfg Config) (snapshot, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return snapshot{}, errConfig
	}
	req.SetBasicAuth(cfg.User, cfg.Password)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return snapshot{}, ctx.Err()
		}
		return snapshot{}, errRead
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return snapshot{}, errors.New("rabbitstats: queue access denied")
	default:
		return snapshot{}, errRead
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if ctx.Err() != nil {
		return snapshot{}, ctx.Err()
	}
	if err != nil || len(body) > maxBody {
		return snapshot{}, errRead
	}
	return decode(body, cfg)
}

// RabbitMQ may return many extra fields. Require each consumed field exactly
// once, with its original spelling. Never reflect decoder errors or payloads.
func object(data []byte, fields map[string]any) bool {
	d := json.NewDecoder(bytes.NewReader(data))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	seen := make(map[string]bool, len(fields))
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		if err != nil || !ok {
			return false
		}
		var raw json.RawMessage
		if err := d.Decode(&raw); err != nil {
			return false
		}
		if dst, ok := fields[key]; ok {
			if seen[key] || bytes.Equal(raw, []byte("null")) || json.Unmarshal(raw, dst) != nil {
				return false
			}
			seen[key] = true
		}
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') || len(seen) != len(fields) {
		return false
	}
	_, err := d.Token()
	return err == io.EOF
}

func decode(data []byte, cfg Config) (snapshot, error) {
	var name, vhost string
	var stats json.RawMessage
	var s snapshot
	if !utf8.Valid(data) || !object(data, map[string]any{"name": &name, "vhost": &vhost, "messages": &s.messages, "message_stats": &stats}) ||
		name != cfg.Queue || vhost != cfg.VHost || s.messages < 0 || s.messages > maxValue ||
		!object(stats, map[string]any{"publish": &s.publish, "ack": &s.ack}) {
		return snapshot{}, errData
	}
	return s, nil
}

func metrics(a, b snapshot, elapsed time.Duration) (map[string]int, error) {
	if elapsed < 100*time.Millisecond || elapsed > time.Minute || b.publish < a.publish || b.ack < a.ack {
		return nil, errCounters
	}
	in := math.Round(float64(b.publish-a.publish) / elapsed.Seconds())
	out := math.Round(float64(b.ack-a.ack) / elapsed.Seconds())
	if in > maxValue || out > maxValue {
		return nil, errCounters
	}
	return map[string]int{"previous_lag": a.messages, "lag": b.messages, "in_per_s": int(in), "out_per_s": int(out)}, nil
}
