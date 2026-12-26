package redisstats

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const (
	infoCommand = "*1\r\n$4\r\nINFO\r\n"
	first       = "# Server\r\nrun_id:node-a\r\n\r\n# Clients\r\nconnected_clients:7\r\nkeyspace_hits:100\r\nkeyspace_misses:10\r\nused_memory:60\r\nmaxmemory:100\r\nother:ignored\r\n"
	last        = "run_id:node-a\r\nconnected_clients:9\r\nkeyspace_hits:108\r\nkeyspace_misses:12\r\nused_memory:90\r\nmaxmemory:100\r\n"
)

func bulk(s string) string { return fmt.Sprintf("$%d\r\n%s\r\n", len(s), s) }

func serve(t *testing.T, handle func(net.Conn) error) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			done <- err
			return
		}
		defer c.Close()
		if err := c.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
			done <- err
			return
		}
		done <- handle(c)
	}()
	t.Cleanup(func() {
		l.Close()
		if err := <-done; err != nil {
			t.Errorf("fixture: %v", err)
		}
	})
	return l.Addr().String()
}

func expect(c net.Conn, want string) error {
	b := make([]byte, len(want))
	if _, err := io.ReadFull(c, b); err != nil {
		return err
	}
	if string(b) != want {
		return errors.New("unexpected command frame")
	}
	return nil
}

func TestRead(t *testing.T) {
	address := serve(t, func(c net.Conn) error {
		for _, step := range []struct{ want, reply string }{
			{"*3\r\n$4\r\nAUTH\r\n$4\r\nuser\r\n$4\r\np\r\nx\r\n", "+OK\r\n"},
			{infoCommand, bulk(first)}, {infoCommand, bulk(last)},
		} {
			if err := expect(c, step.want); err != nil {
				return err
			}
			if _, err := io.WriteString(c, step.reply); err != nil {
				return err
			}
		}
		return nil
	})
	got, err := Read(context.Background(), Config{Address: address, User: "user", Password: "p\r\nx", MemoryLimitBytes: 50}, 100*time.Millisecond)
	want := map[string]int{"hit_rate_pct": 80, "memory_pct": 90, "connected_clients": 9}
	if err != nil || !maps.Equal(got, want) {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestAuthenticationErrorIsPrivate(t *testing.T) {
	address := serve(t, func(c net.Conn) error {
		if err := expect(c, "*2\r\n$4\r\nAUTH\r\n$6\r\nsecret\r\n"); err != nil {
			return err
		}
		_, err := io.WriteString(c, "-ERR secret from instance-a\r\n")
		return err
	})
	got, err := Read(context.Background(), Config{Address: address, Password: "secret"}, time.Second)
	if got != nil || err == nil || err.Error() != "redis: authentication failed" {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestReadCancellationInterruptsBlockedRead(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	address := serve(t, func(c net.Conn) error {
		if err := expect(c, infoCommand); err != nil {
			return err
		}
		cancel()
		var b [1]byte
		if _, err := c.Read(b[:]); err != io.EOF {
			return fmt.Errorf("expected client to close: %v", err)
		}
		return nil
	})
	got, err := Read(ctx, Config{Address: address}, time.Second)
	if got != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestReadRejectsUntrustedCertificate(t *testing.T) {
	s := httptest.NewTLSServer(nil)
	defer s.Close()
	got, err := Read(context.Background(), Config{Address: s.Listener.Addr().String(), TLS: true}, time.Second)
	if got != nil || err == nil || err.Error() != "redis: connection or TLS handshake failed" {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestConfig(t *testing.T) {
	const addr = "127.0.0.1:6379"
	for _, cfg := range []Config{
		{}, {Address: ":123"}, {Address: "redis://u:secret@localhost:6379", TLS: true},
		{Address: "localhost:6379"}, {Address: "192.0.2.1:6379"},
		{Address: "127.0.0.1:0"}, {Address: "[::1]:65536"}, {Address: addr, User: "name"},
		{Address: addr, Password: strings.Repeat("x", 4097)}, {Address: addr, MemoryLimitBytes: -1},
	} {
		got, err := Read(context.Background(), cfg, time.Second)
		if got != nil || err == nil || (err != errConfig && err.Error() != "redis: TLS required outside literal loopback IP addresses") {
			t.Fatalf("got %v, %v", got, err)
		}
	}
	for _, interval := range []time.Duration{0, 99 * time.Millisecond, 31 * time.Second, time.Duration(math.MaxInt64)} {
		if _, err := Read(context.Background(), Config{Address: addr}, interval); err != errConfig {
			t.Errorf("interval %s: %v", interval, err)
		}
	}
}

func TestRejectBadFrames(t *testing.T) {
	for _, frame := range []string{
		"-ERR private detail\r\n", "$-1\r\n", "$0\r\n", "$1048577\r\n", strings.Repeat("$", 5000),
		"$4\r\nabc", "$3\r\nabc\n\n", "$3\nabc\r\n", bulk(first + "keyspace_hits:1\r\n"),
		bulk(strings.Replace(first, "node-a", "", 1)), bulk(strings.Replace(first, "node-a", strings.Repeat("z", 129), 1)),
		bulk(strings.Replace(first, "connected_clients:7", "connected_clients:18446744073709551615", 1)),
		bulk(strings.Replace(first, "used_memory:60", "used_memory:-1", 1)),
		bulk(strings.Replace(first, "maxmemory:100", "", 1)),
	} {
		if _, err := info(io.Discard, bufio.NewReader(strings.NewReader(frame))); err != errRead {
			t.Errorf("unexpected error %v", err)
		}
	}
}

func TestSummarize(t *testing.T) {
	a := sample{id: "a", hits: 2, misses: 3}
	for _, test := range []struct {
		name                string
		b                   sample
		budget              uint64
		wantHit, wantMemory int
	}{
		{"no lookups", a, 1, -1, 0},
		{"restart", sample{id: "b", hits: 3, misses: 4}, 1, -1, 0},
		{"hits reset", sample{id: "a", hits: 1, misses: 5}, 1, -1, 0},
		{"misses reset", sample{id: "a", hits: 5, misses: 1}, 1, -1, 0},
		{"overflow", sample{id: "a", hits: math.MaxUint64, misses: 8}, 1, -1, 0},
		{"missing limit", sample{id: "a", hits: 3, misses: 4}, 0, -1, 0},
		{"budget", sample{id: "a", hits: 4, misses: 4, used: 2}, 3, 66, 66},
		{"over budget", sample{id: "a", hits: 2, misses: 4, used: 101}, 100, 0, 100},
		{"all hits", sample{id: "a", hits: 3, misses: 3, used: 0, limit: 1}, 0, 100, 0},
		{"large counters", sample{id: "a", hits: math.MaxUint64, misses: 4, used: math.MaxUint64 - 1, limit: math.MaxUint64}, 0, 99, 99},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := summarize(a, test.b, test.budget)
			if test.wantHit < 0 {
				if err == nil || got != nil {
					t.Fatalf("expected unavailable, got %v, %v", got, err)
				}
				return
			}
			if err != nil || got["hit_rate_pct"] != test.wantHit || got["memory_pct"] != test.wantMemory {
				t.Fatalf("got %v, %v", got, err)
			}
		})
	}
}

func TestDeadline(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if got, err := Read(ctx, Config{}, time.Second); got != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("already expired: got %v, %v", got, err)
	}
	// Simulate a deadline between samples without a wall-clock sleep.
	var commands strings.Builder
	conn := struct {
		io.Reader
		io.Writer
	}{strings.NewReader(bulk(first)), &commands}
	got, err := collect(ctx, conn, Config{}, time.Second)
	if got != nil || !errors.Is(err, context.DeadlineExceeded) || commands.String() != infoCommand {
		t.Fatalf("expected to stop before the second INFO, got %v, %v", got, err)
	}
}
