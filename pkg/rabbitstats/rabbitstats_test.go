package rabbitstats

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const payload = `{"name":"billing","vhost":"/","messages":12,"message_stats":{"publish":120,"ack":108,"ack_details":{"rate":0.1}},"consumers":1}`

func settings(addr string) Config {
	return Config{Address: addr, User: "test", Password: "private:value", VHost: "/", Queue: "billing"}
}

func TestQueuePoll(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		if r.Method != "GET" || r.RequestURI != "/api/queues/%2F/in%2Fbound%20%3F%23%25" || !ok || user != "test" || password != "private:value" {
			t.Error("request did not match the queue or credentials")
			w.WriteHeader(400)
			return
		}
		data := strings.Replace(payload, "billing", "in/bound ?#%", 1)
		switch calls.Add(1) {
		case 1:
		case 2:
			data = strings.Replace(data, `"messages":12`, `"messages":22`, 1)
			data = strings.Replace(data, `"publish":120`, `"publish":130`, 1)
		default:
			t.Error("extra request")
		}
		fmt.Fprint(w, data)
	}))
	defer server.Close()
	cfg := settings(server.Listener.Addr().String())
	cfg.Queue = "in/bound ?#%"
	got, err := Read(context.Background(), cfg, 100*time.Millisecond)
	if err != nil || calls.Load() != 2 || got["previous_lag"] != 12 || got["lag"] != 22 || got["in_per_s"] <= 0 || got["out_per_s"] != 0 {
		t.Fatalf("Read = %v, %v", got, err)
	}
}

func TestEndpoint(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:15672", "[::1]:1234"} {
		target, err := endpoint(settings(addr))
		if err != nil || target != "http://"+addr+"/api/queues/%2F/billing" {
			t.Fatalf("endpoint = %q, %v", target, err)
		}
	}
	cfg := settings("rabbit.example:15671")
	cfg.TLS = true
	cfg.VHost = "tenant/a"
	if got, err := endpoint(cfg); err != nil || got != "https://rabbit.example:15671/api/queues/tenant%2Fa/billing" {
		t.Fatalf("endpoint = %q, %v", got, err)
	}
	for _, addr := range []string{"", "localhost:1234", "127.0.0.1:0", "127.0.0.1:65536", "127.0.0.1", "192.0.2.1:15672", "https://host:443", "user@host:443", "[::1%eth0]:1234", ":15672"} {
		if _, err := endpoint(settings(addr)); err == nil {
			t.Errorf("accepted invalid endpoint %q", addr)
		}
	}
	for _, modify := range []func(*Config){
		func(c *Config) { c.Queue = ".." }, func(c *Config) { c.VHost = "" }, func(c *Config) { c.Password = "" }, func(c *Config) { c.User = "user:x" }, func(c *Config) { c.Queue = strings.Repeat("q", 256) },
		func(c *Config) { c.TLS = true; c.Address = "x/y:443" },
	} {
		bad := cfg
		modify(&bad)
		if out, err := Read(context.Background(), bad, time.Second); !errors.Is(err, errConfig) || out != nil {
			t.Fatal("invalid settings should never reach the network")
		}
	}
	for _, interval := range []time.Duration{0, time.Millisecond, 31 * time.Second} {
		if _, err := Read(context.Background(), cfg, interval); !errors.Is(err, errCounters) {
			t.Fatal(err)
		}
	}
}

func TestCounterWindows(t *testing.T) {
	a := snapshot{messages: 4, publish: math.MaxUint64 - 11, ack: 10}
	b := snapshot{messages: 0, publish: math.MaxUint64, ack: 25}
	got, err := metrics(a, b, 2*time.Second)
	want := map[string]int{"previous_lag": 4, "lag": 0, "in_per_s": 6, "out_per_s": 8}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("rates = %v, %v", got, err)
	}
	for _, tc := range []struct {
		a, b    snapshot
		elapsed time.Duration
	}{
		{a, b, 0}, {a, b, time.Minute + 1}, {b, a, time.Second},
		{snapshot{ack: 10}, snapshot{ack: 9}, time.Second},
		{snapshot{}, snapshot{publish: math.MaxUint64}, time.Second},
	} {
		if out, err := metrics(tc.a, tc.b, tc.elapsed); !errors.Is(err, errCounters) || out != nil {
			t.Fatalf("unexpected result %v %v", out, err)
		}
	}
}

func TestDecode(t *testing.T) {
	cfg := settings("127.0.0.1:15672")
	if got, err := decode([]byte(payload), cfg); err != nil || got != (snapshot{messages: 12, publish: 120, ack: 108}) {
		t.Fatalf("%v %v", got, err)
	}
	for _, change := range [][2]string{
		{"billing", "other"}, {`"vhost":"/"`, `"vhost":"prod"`},
		{`"messages":12,`, ""}, {`"messages":12`, `"messages":-1`}, {`"messages":12`, `"messages":1000000001`},
		{`"messages":12`, `"messages":null`}, {`"messages":12`, `"messages":2.1`}, {`"messages":12`, `"messages":1,"messages":2`},
		{`"publish":120`, `"publish":-1`}, {`"publish":120`, `"publish":1,"publish":2`}, {`"ack":108,`, ""},
		{`"ack":108`, `"ack":null`}, {`"ack":108`, `"ack":"108"`}, {`"ack":108`, `"ack":18446744073709551616`},
		{`"message_stats"`, `"other"`}, {`"message_stats"`, `"message_stats":{},"message_stats"`},
		{`"name"`, `"Name"`}, {"billing", "\xff"},
	} {
		if _, err := decode([]byte(strings.Replace(payload, change[0], change[1], 1)), cfg); err == nil {
			t.Error("accepted malformed field", change[0])
		}
	}
	for _, input := range []string{"", payload + "{}", payload[:len(payload)-1], "[]", `{"broken":}`} {
		if _, err := decode([]byte(input), cfg); err == nil {
			t.Error("accepted malformed body")
		}
	}
}

func TestRejectUnsafeResponses(t *testing.T) {
	for _, status := range []int{301, 307, 401, 403, 404, 500, 200} {
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if status == 307 || status == 301 {
				w.Header().Set("Location", "/private")
			}
			w.WriteHeader(status)
			fmt.Fprint(w, "private", strings.Repeat("x", maxBody))
		}))
		cfg := settings(server.Listener.Addr().String())
		m, err := Read(context.Background(), cfg, time.Second)
		server.Close()
		if calls.Load() != 1 || m != nil || err == nil || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), cfg.Address) {
			t.Fatalf("unexpected request count or unsafe error for %d", status)
		}
	}
}

func TestCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Read(ctx, Config{}, 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	go func() {
		select {
		case <-started:
			cancel()
		case <-ctx.Done():
		}
	}()
	if m, err := Read(ctx, settings(srv.Listener.Addr().String()), time.Second); m != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v %v", m, err)
	}
}

func TestReadDiscardsPartialSample(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			fmt.Fprint(w, payload)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	cfg := settings(srv.Listener.Addr().String())
	if out, err := Read(context.Background(), cfg, 100*time.Millisecond); out != nil || !errors.Is(err, errRead) || calls.Load() != 2 {
		t.Fatalf("second request failed: %v %v", out, err)
	}
	calls.Store(0)
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	if out, err := Read(ctx, cfg, 5*time.Second); out != nil || !errors.Is(err, context.DeadlineExceeded) || calls.Load() != 1 {
		t.Fatalf("deadline: %v %v", out, err)
	}
}
