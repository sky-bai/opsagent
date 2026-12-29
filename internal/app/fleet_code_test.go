package app

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func fleetFrameInput(frame string) string {
	return `{"schema":1,"start":"2026-01-01T00:05:00Z","end":"2026-01-01T00:10:00Z","frames":[` + frame + `]}`
}

func TestFleetCodeScope(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("orders", fleetCleanWindow, fleetErrorWindow), fleetServiceInput("quiet", fleetErrorWindow, fleetCleanWindow))
	const frame = `{"service":"orders","file":"internal/main.go","line":3}`
	path := fleetFile(t, fleetFrameInput(frame))
	got, err := locateFleetCode(context.Background(), r, path, "")
	if err != nil || len(got) != 1 || got[0].Status != "frame_only" || got[0].Function != "" {
		t.Fatal(got, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := locateFleetCode(ctx, r, path, ""); err != context.Canceled {
		t.Fatal(err)
	}
	bad := []string{
		fleetFrameInput(""), fleetFrameInput(frame + strings.Repeat(","+frame, 32)),
		strings.Replace(fleetFrameInput(frame), "00:05:00", "00:00:00", 1),
		strings.Replace(fleetFrameInput(frame), "00:10:00", "00:15:00", 1),
		strings.Replace(fleetFrameInput(frame), "orders", "quiet", 1),
		strings.Replace(fleetFrameInput(frame), "orders", "private", 1),
		strings.Replace(fleetFrameInput(frame), "3}", `3,"line":4}`, 1),
		strings.Replace(fleetFrameInput(frame), "3}", `3,"revision":"HEAD"}`, 1),
		strings.Replace(fleetFrameInput(frame), "3}", `3,"message":"private"}`, 1),
		strings.Replace(fleetFrameInput(frame), "3}", "0}", 1),
	}
	for _, f := range []string{"../private.go", "/private.go", "a/../../private.go", "-cmd.go", "main.js", "HEAD:private.go", ".git/config.go", "a//file.go", "x\\u0000.go"} {
		bad = append(bad, strings.Replace(fleetFrameInput(frame), "internal/main.go", f, 1))
	}
	for _, s := range bad {
		v, err := locateFleetCode(context.Background(), r, fleetFile(t, s), "")
		if err == nil || v != nil || strings.Contains(err.Error(), "private") {
			t.Fatal("unsafe frame accepted or data leaked")
		}
	}
}

func TestFleetCodeCommittedLine(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_AUTHOR_NAME=demo", "GIT_AUTHOR_EMAIL=demo@example.org", "GIT_COMMITTER_NAME=demo", "GIT_COMMITTER_EMAIL=demo@example.org"}
		b, err := cmd.Output()
		if err != nil {
			t.Fatal(err, string(b))
		}
		return strings.TrimSpace(string(b))
	}
	git("init", "-q")
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const src = "package orders\nfunc Submit(){\nprintln(\"private line\")\n}\n"
	write(src)
	git("add", "main.go")
	git("commit", "-qm", "private change")
	first := git("rev-parse", "HEAD")
	write(src + "func other(){}\n")
	git("commit", "-qam", "unrelated")
	head := git("rev-parse", "HEAD")
	write(strings.Replace(src, "Submit", "Dirty", 1))
	r := diagnosisFixture(t, fleetServiceInput("orders", fleetCleanWindow, fleetErrorWindow))
	frames := []fleetFrame{
		{"orders", "main.go", 3, head}, {"orders", "main.go", 3, first}, {"orders", "main.go", 3, ""},
		{"orders", "main.go", 98, head}, {"orders", "missing.go", 3, head},
	}
	b, err := json.Marshal(frames)
	if err != nil {
		t.Fatal(err)
	}
	path := fleetFile(t, fleetFrameInput(strings.Trim(string(b), "[]")))
	got, err := locateFleetCode(context.Background(), r, path, repo)
	if err != nil || len(got) != len(frames) {
		t.Fatal(got, err)
	}
	for i, want := range []string{"revision_matched", "revision_mismatch", "local_candidate", "unresolved", "source_unavailable"} {
		if got[i].Status != want {
			t.Fatalf("location %d = %+v", i, got[i])
		}
		if i == 0 || i == 2 {
			if got[i].Function != "Submit" || got[i].Commit != first {
				t.Fatalf("expected pinned function and earlier line commit: %+v", got[i])
			}
		} else if got[i].Function != "" || got[i].Commit != "" {
			t.Fatal("unverified location")
		}
	}
	out, err := json.Marshal(got)
	if err != nil || strings.Contains(string(out), "private") || !strings.Contains(string(out), `"file":"main.go"`) {
		t.Fatal("leaked or missing frame fields")
	}
}
