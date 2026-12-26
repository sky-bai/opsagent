package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSampleLiveAndOfflineBoundary(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "private-user" || p != "private-password" || r.Method != "GET" || r.RequestURI != "/api/queues/%2F/private-queue" {
			t.Error("unexpected request")
			w.WriteHeader(403)
			return
		}
		id := calls.Add(1)
		fmt.Fprintf(w, `{"name":"private-queue","vhost":"/","messages":%d,"message_stats":{"publish":%d,"ack":5},"extra":"private-response"}`, id*10, id*10+5)
	}))
	defer server.Close()
	for k, v := range map[string]string{"ADDR": strings.TrimPrefix(server.URL, "http://"), "USER": "private-user", "PASSWORD": "private-password", "QUEUE": "private-queue", "VHOST": ""} {
		t.Setenv("OPSAGENT_RABBITMQ_"+k, v)
	}
	var out bytes.Buffer
	args := []string{"sample", "--source", "rabbitmq", "--interval", "100ms", "--plain-loopback", "--service", "lab"}
	if err := Run(context.Background(), args, &out); err == nil || calls.Load() != 0 || out.Len() != 0 {
		t.Fatal("implicit live request")
	}
	if err := Run(context.Background(), append(args, "--live"), &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "private-") || strings.Contains(out.String(), "127.0.0.1") || calls.Load() != 2 {
		t.Fatal("unexpected sample")
	}
	path := filepath.Join(t.TempDir(), "sample.json")
	if err := os.WriteFile(path, out.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := Run(context.Background(), []string{"diagnose", "--source", "rabbitmq", "--service", "lab", "--file", path, "--json"}, &out); err != nil {
		t.Fatal(err)
	}
	var r Report
	if json.Unmarshal(out.Bytes(), &r) != nil || len(r.Evidence) != 1 || !r.Evidence.has("mq", "积压增长") || len(r.Findings) != 1 || calls.Load() != 2 {
		t.Fatal("incorrect offline report")
	}
}

func TestSampleFlagBoundaries(t *testing.T) {
	for _, source := range []string{"MYSQL", "REDIS", "RABBITMQ"} {
		t.Setenv("OPSAGENT_"+source+"_ADDR", "private-endpoint.invalid:1234")
		t.Setenv("OPSAGENT_"+source+"_USER", "private-user")
		t.Setenv("OPSAGENT_"+source+"_PASSWORD", "private-credential")
	}
	for _, args := range []string{
		"sample --source mysql --live --service lab --interval 1s",
		"sample --source redis --live --service lab --interval 31s",
		"sample --source redis --live --service lab --memory-limit-bytes -1",
		"sample --source redis --live --service private-@",
		"sample --source rabbitmq --live --service lab --memory-limit-bytes 1",
		"sample --source mysql --live --service lab --plain-loopback",
		"sample --source redis --live --service lab --plain-loopback",
		"sample --source rabbitmq --live --service lab --plain-loopback",
		"sample --source redis --live --service lab --password private-credential",
		"sample --source unknown --live --service lab",
		"diagnose --source mysql --service lab --file private-file --live",
	} {
		var out bytes.Buffer
		err := Run(context.Background(), strings.Fields(args), &out)
		if err == nil || strings.Contains(err.Error(), "private-") || out.Len() != 0 {
			t.Errorf("expected safe failure for %q", args)
		}
	}
}

func TestSampleFiles(t *testing.T) {
	ctx := context.Background()
	dir := "../../examples/sources/"
	for _, source := range []string{"mysql", "redis", "rabbitmq"} {
		service := "orders-api"
		if source == "rabbitmq" {
			service = "billing-consumer"
		}
		var out bytes.Buffer
		err := Run(ctx, []string{"diagnose", "--source", source, "--service", service, "--file", dir + source + ".json"}, &out)
		if err != nil || !strings.Contains(out.String(), "排查线索") {
			t.Fatalf("%s: %v %s", source, err, out.String())
		}
	}
	b, err := os.ReadFile(dir + "redis.json")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "short.json")
	base := "diagnose --source redis --file " + path + " --service orders-api"
	joint := "diagnose --file ../../examples/nginx/timed.jsonl --service orders-api --end 2026-01-08T02:00:00Z --redis-file " + path
	for _, tc := range []struct {
		cmd, old, new string
		ok            bool
	}{
		{base, "", "", true}, {joint, "", "", true},
		{base, "orders-api", "other", false}, {base, "redis", "mysql", false},
		{base, `"memory_pct": 76`, `"memory_pct": 0, "memory_pct": 76`, false},
		{base, "76", "101", false}, {base, "76", "null", false},
		{base, `"metrics"`, `"private-raw":"private-secret","metrics"`, false},
		{base, "01:55:02", "01:55:00", false}, {base, "01:55:02", "01:57:02", false},
		{base + " --duration 1m", "", "", false}, {base + " --mysql-file ignored", "", "", false},
		{joint, "01:55:0", "01:29:0", false}, {joint, "01:55:0", "01:30:0", true},
		{joint, "01:55:00", "01:55:01", true},
		{joint, "01:55:0", "02:00:0", false},
		{joint + " --mysql-file " + path, "", "", false},
	} {
		data := strings.ReplaceAll(string(b), tc.old, tc.new)
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err := Run(ctx, strings.Fields(tc.cmd), &out)
		if (err == nil) != tc.ok || err != nil && (out.Len() != 0 || strings.Contains(err.Error(), "private-")) {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}
