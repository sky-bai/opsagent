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

func TestFleetNotifyOffline(t *testing.T) {
	t.Setenv("OPSAGENT_NOTIFY_WEBHOOK", "invalid-marker")
	t.Setenv("OPSAGENT_NOTIFY_SECRET", "invalid-marker")
	file := filepath.Join("..", "..", "examples", "fleet", "notify.json")
	call := func(flags ...string) (string, error) {
		var out bytes.Buffer
		err := fleetCLI(context.Background(), append([]string{"--file", file}, flags...), &out)
		return out.String(), err
	}
	plain, err := call()
	if err != nil || strings.Contains(plain, "notification") {
		t.Fatal("notification must be opt-in", err)
	}
	for _, format := range []string{"json", "text", "markdown"} {
		raw, err := call("--notify", "preview", "--auto-review", "--format", format)
		if err != nil || !strings.Contains(raw, "告警 orders") || !strings.Contains(raw, "待验证") || strings.Contains(raw, "告警 catalog") || strings.Contains(raw, "invalid-marker") {
			t.Fatalf("%s: unexpected preview %v", format, err)
		}
		var r fleetReport
		if format == "json" && (json.Unmarshal([]byte(raw), &r) != nil || r.Notification == nil || r.Notification.Status != "preview" || r.Notification.Opened != 1 || strings.Contains(r.Notification.Preview, "gateway")) {
			t.Fatal("unsafe or missing preview")
		}
	}
	path := filepath.Join(t.TempDir(), "state")
	for _, flags := range [][]string{
		{"--notify", "dingtalk"}, {"--notify-state", path}, {"--notify", "preview", "--notify-state", path},
		{"--notify", "dingtalk", "--notify-state", path}, {"--notify", "preview", "--review", "ollama-cloud"},
		{"--notify", "preview", "--notify", "dingtalk"}, {"--notify", "preview", "--collector", "/bin/false"},
		{"--notify", "dingtalk", "--notify-state", path, "--review", "preview"}, {"--notify", "invalid-marker", "--notify-state", path},
	} {
		out, err := call(flags...)
		if err == nil || out != "" || strings.Contains(err.Error(), "invalid-marker") {
			t.Fatalf("did not reject invalid combination: %v", flags)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("invalid CLI wrote notification state")
	}
	t.Setenv("OPSAGENT_NOTIFY_WEBHOOK", "https://oapi.dingtalk.com/robot/send?access_token=fake")
	t.Setenv("OPSAGENT_NOTIFY_SECRET", "")
	if _, err := fleetNoticeSender("dingtalk", path, "off", fleetInputs{}); err == nil {
		t.Fatal("missing secret accepted")
	}
	t.Setenv("OPSAGENT_NOTIFY_SECRET", "sample-secret")
	if send, err := fleetNoticeSender("dingtalk", path, "off", fleetInputs{}); err != nil || send == nil {
		t.Fatal("signed config rejected", err)
	}
	if _, err := fleetNoticeSender("dingtalk", path, "ollama-cloud", fleetInputs{state: path}); err == nil {
		t.Fatal("shared state")
	}
}

func TestFleetNoticeProtectState(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "state")
	report := noticeFlowReport(0, nil, &fleetWindow{Lines: 70, Labeled: 70, Errors: 25})
	deny := func(ctx context.Context) {
		_, err := report.deliverNotice(ctx, path, func(context.Context, string) error { t.Fatal("unexpected send"); return nil })
		if err == nil {
			t.Fatal("should fail closed")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	deny(ctx)
	if err := os.Mkdir(path+".lock", 0700); err != nil {
		t.Fatal(err)
	}
	deny(context.Background())
	if err := os.Remove(path + ".lock"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "elsewhere"), path); err != nil {
		t.Fatal(err)
	}
	deny(context.Background())
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	deny(context.Background())
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	send := func(context.Context, string) error {
		deny(context.Background())
		return nil
	}
	if _, err := report.deliverNotice(context.Background(), path, send); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("state permissions")
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	deny(context.Background())
}
