package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFleetNoticeAuditExclusive(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	end := time.Date(2026, 1, 2, 8, 10, 0, 0, time.FixedZone("zone", 8*3600))
	path := filepath.Join(dir, "notice-20260102T001000Z-05m.json")
	done := make(chan error, 8)
	for i := 0; i < cap(done); i++ {
		go func() { done <- writeNoticeAudit(dir, end, 5, noticeAuditSummary{Status: "sent", Opened: 1}) }()
	}
	writers := 0
	for i := 0; i < cap(done); i++ {
		if err := <-done; err == nil {
			writers++
		} else if !errors.Is(err, errNoticeAudit) {
			t.Fatal(err)
		}
	}
	if writers != 1 {
		t.Fatal(writers)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode().Perm() != 0400 {
		t.Fatal(info, err)
	}
	if err := writeNoticeAudit(dir, end.UTC(), 5, "replacement"); err == nil {
		t.Fatal("replaced prior result")
	}
	raw, err := os.ReadFile(path)
	if err != nil || !bytes.Contains(raw, []byte(`"status":"sent"`)) {
		t.Fatal(string(raw), err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "missing")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if writeNoticeAudit(dir, end, 5, 1) == nil {
		t.Fatal("followed destination symlink")
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if writeNoticeAudit(dir, end, 10, 1) == nil {
		t.Fatal("accepted public audit directory")
	}
}

func TestFleetNoticeAuditSummary(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	var a noticeAuditSummary
	q := a.meter(func(context.Context, []chatMessage) (string, *cloudUsage, string) {
		if a.ModelRequests > 0 {
			return "private-marker", nil, "timeout"
		}
		return "private-marker", &cloudUsage{1, 2, 3}, ""
	})
	q(context.Background(), nil)
	q(context.Background(), nil)
	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	for i, status := range []string{"quiet", "daily_limit", "cooldown", "sent", "failed", "replayed"} {
		r := fleetReport{
			End: base.Add(time.Duration(i) * time.Minute), Minutes: 5,
			Notification: &fleetNotice{Status: status, Opened: 1, Recovered: 2, Suppressed: 3, Preview: "private-marker"},
			Services:     []fleetFinding{{fleetSeries: fleetSeries{Service: "private-marker"}}},
			noticeAdvice: &fleetProposal{Note: "private-marker"},
			noticeCheck:  &noticeDecision{Service: "private-marker", Reason: "partial", Summary: "private-marker"},
		}
		if err := a.save(dir, r); err != nil {
			t.Fatal(err)
		}
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 5 {
		t.Fatal(files, err)
	}
	for _, f := range files {
		raw, err := os.ReadFile(filepath.Join(dir, f.Name()))
		var got struct {
			Summary noticeAuditSummary `json:"summary"`
		}
		if err != nil || json.Unmarshal(raw, &got) != nil || strings.Contains(string(raw), "private-marker") {
			t.Fatal(string(raw), err)
		}
		v := got.Summary
		if v.Status == "" || v.Checked != 1 || v.Partial != 1 || v.Suppressed != 3 || v.Opened != 1 || v.Recovered != 2 || !v.AdviceAvailable || v.ModelRequests != 2 || v.UnknownUsage != 1 || v.Tokens != 3 {
			t.Fatal(v)
		}
	}
}

func TestFleetNoticeAuditCLI(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "audit")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "window")
	// Zero errors cannot open a notification or contact the fake robot.
	data := `{"schema":1,"start":"2026-01-02T00:00:00Z","minutes":5,"services":[{"service":"private-marker","source":"gateway","windows":[{"lines":100,"labeled":100,"errors":0},{"lines":100,"labeled":100,"errors":0}]}]}`
	if err := os.WriteFile(file, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPSAGENT_NOTIFY_WEBHOOK", "https://oapi.dingtalk.com/robot/send?access_token=fake")
	t.Setenv("OPSAGENT_NOTIFY_SECRET", "private-marker")
	args := []string{"--file", file, "--audit-dir", dir}
	live := []string{"--notify", "dingtalk", "--notify-state", filepath.Join(root, "state")}
	for _, flags := range [][]string{nil, {"--notify", "preview"}, {"--audit-dir", dir}} {
		if err := fleetCLI(context.Background(), append(args, flags...), &bytes.Buffer{}); err == nil {
			t.Fatal(flags)
		}
	}
	for _, status := range []string{"quiet", "replayed"} {
		var out bytes.Buffer
		if err := fleetCLI(context.Background(), append(args, live...), &out); err != nil || !strings.Contains(out.String(), `"status":"`+status+`"`) {
			t.Fatal(err, status)
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "notice-20260102T001000Z-05m.json"))
	if err != nil || !strings.Contains(string(raw), `"status":"quiet"`) || strings.Contains(string(raw), "private-marker") {
		t.Fatal(string(raw), err)
	}
}
