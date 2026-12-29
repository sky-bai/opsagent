package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFleetTerminalEvidence(t *testing.T) {
	root := filepath.Join("..", "..", "examples", "fleet")
	doc, err := os.ReadFile(filepath.Join(root, "terminal-evidence.json"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "private-marker.json")
	run := func(raw string, format string) (string, error) {
		t.Helper()
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err := fleetCLI(context.Background(), []string{"--file", filepath.Join(root, "notice-batch-windows.json"), "--terminal-evidence", path, "--format", format, "--notify", "preview"}, &out)
		if strings.Contains(out.String(), "private-marker") || err != nil && strings.Contains(err.Error(), "private-marker") {
			t.Fatal("private evidence exposed")
		}
		return out.String(), err
	}
	out, err := run(string(doc), "json")
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &top); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"trace":`, `"method":`, `"at_us":`, `"id":`, `"code":`} {
		if strings.Contains(string(top["terminals"]), key) {
			t.Fatal("raw identifiers exposed", key)
		}
	}
	var got struct {
		Terminals    []terminalReport
		Notification fleetNotice
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Terminals) != 3 || got.Notification.Opened != 2 || got.Notification.Suppressed != 0 || strings.Contains(got.Notification.Preview, "RPC") {
		t.Fatal("wrong terminal coverage or notification changed")
	}
	rpc, device, job := got.Terminals[0], got.Terminals[1], got.Terminals[2]
	if rpc.Sample == nil || *rpc.Sample != (terminalSample{WindowErrors: 7, ErrorRows: 5, WithMethod: 3, ReplyRows: 5}) || rpc.RPC.Groups != 4 || rpc.RPC.Matched != 3 || rpc.RPC.UniqueTrace != 1 || rpc.RPC.TimeOnly != 1 || rpc.Codes.Total != 3 || rpc.Codes.Parameter != 1 || rpc.Codes.Rejection != 1 || rpc.Codes.Fault != 1 || device.Lifecycle.Overdue != 1 || device.Lifecycle.Success != 1 || job.Lifecycle.TimedOut != 1 || job.Lifecycle.Retries != 1 || job.Lifecycle.Success != 1 {
		t.Fatal(out)
	}
	for _, format := range []string{"text", "markdown"} {
		out, err := run(string(doc), format)
		if err != nil || !strings.Contains(out, "设备指令") || !strings.Contains(out, "异步任务") || !strings.Contains(out, "RPC api") {
			t.Fatal(err, format)
		}
	}
	for _, pair := range [][2]string{
		{"00:10:00", "00:05:00"}, {"00:15:00", "00:16:00"}, {`"source": "app"`, `"source": "wrong"`},
		{`"receipt_source": "jobs"`, `"receipt_source": "wrong"`}, {`"trace": 1`, `"trace": 1, "trace": 2`},
		{`"scope": "device"`, `"scope": "rpc"`}, {`"scope": "job"`, `"scope": "other"`},
		{`"scope": "job"`, `"scope": "job", "rules": []`}, {`"trace": 1`, `"trace": 1, "payload": "private-marker"`},
		{`"at_us": 30`, `"at_us": null`}, {`"at_us": 30`, `"at_us": 300000000`},
	} {
		raw := strings.Replace(string(doc), pair[0], pair[1], 1)
		if out, err := run(raw, "json"); err == nil || out != "" {
			t.Errorf("invalid case %s: %v", pair[0], err)
		}
	}
}
