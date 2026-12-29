package app

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func fleetCalleeFixture(t *testing.T, src map[string]string) (string, string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_AUTHOR_NAME=demo", "GIT_AUTHOR_EMAIL=test@example.org", "GIT_COMMITTER_NAME=demo", "GIT_COMMITTER_EMAIL=test@example.org"}
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%v %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	for name, body := range src {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if body == "SYMLINK" {
			if err := os.Symlink("hidden.txt", p); err != nil {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("add", ".")
	git("commit", "-qm", "private commit message")
	return dir, git("rev-parse", "HEAD")
}

func TestFleetCalleePinned(t *testing.T) {
	dir, rev := fleetCalleeFixture(t, map[string]string{
		"worker/tasks.go": `package worker
func Submit(shadow func()) {
	Dispatch()
	(Dispatch)()
	defer Close()
	shadow()
	node.Elsewhere()
	x := func(){ Inside() }
	x()
	if ok { Hide:=x; Hide() }
	Submit(x)
}
func Close() {}
`,
		"worker/functions.go": `package worker
func Dispatch(){ Deeper() }
func Deeper(){}
func shadow(){}
func Elsewhere(){}
func Inside(){}
func Hide(){}
`,
		"worker/tasks_test.go": "package worker\nfunc Dispatch(){}",
		"worker/other.go":      "package another\nfunc Dispatch(){}",
		"notworker/tasks.go":   "package worker\nfunc Dispatch(){}",
	})
	if err := os.WriteFile(filepath.Join(dir, "worker", "functions.go"), []byte("private dirty data"), 0600); err != nil {
		t.Fatal(err)
	}
	got := findFleetCallees(context.Background(), dir, rev, "worker/tasks.go", 3)
	want := []fleetCallee{{"worker/functions.go", 2, "Dispatch"}, {"worker/tasks.go", 13, "Close"}}
	if got.Status != "matched" || !slices.Equal(got.Targets, want) {
		t.Fatal(got)
	}
	raw, err := json.Marshal(got)
	if err != nil || strings.Contains(string(raw), "private") || strings.Contains(string(raw), dir) {
		t.Fatal(err, string(raw))
	}
	for _, line := range []int{1, 8, 100} {
		x := findFleetCallees(context.Background(), dir, rev, "worker/tasks.go", line)
		if x.Status != "ambiguous" || len(x.Targets) > 0 {
			t.Fatal(line, x)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := findFleetCallees(ctx, dir, rev, "worker/tasks.go", 3); got.Status != "unavailable" {
		t.Fatal(got)
	}
	for _, name := range []string{"worker/tasks_test.go", "../tasks.go", "/tasks.go", "vendor/tasks.go", "absent.go", "-unsafe.go", "worker/./tasks.go"} {
		got := findFleetCallees(context.Background(), dir, rev, name, 3)
		if got.Status != "unavailable" || len(got.Targets) != 0 {
			t.Fatal(name, got)
		}
	}
	for _, revision := range []string{"HEAD", rev + "^", strings.Repeat("0", 40)} {
		if got := findFleetCallees(context.Background(), dir, revision, "worker/tasks.go", 3); got.Status != "unavailable" {
			t.Fatal(got)
		}
	}
}

func TestFleetCalleeScopesAndLimits(t *testing.T) {
	dir, rev := fleetCalleeFixture(t, map[string]string{
		"main.go":             "package a\nfunc Run(){ F(); D(); A(); B(); C(); }\nfunc A(){}\nfunc B(){}\nfunc C(){}\nfunc D(){}\nfunc F(){}",
		"variant/main.go":     "package a\nfunc Run(){ Call() }",
		"variant/b_linux.go":  "package a\nvar Call func()",
		"variant/b_darwin.go": "package a\nfunc Call(){}",
		"ambiguous/main.go":   "package a\nfunc Run(){ Call() }",
		"ambiguous/a.go":      "package a\nfunc Call(){}",
		"ambiguous/b.go":      "package a\nfunc Call(){}",
		"shadow/main.go":      "package a\nfunc Run(){ f:=other; f(); target.X(); println(1) }\nfunc f(){}",
		"dot/main.go":         "package a\nimport . \"example.test/elsewhere\"\nfunc Run(){ Call() }\nfunc Call(){}",
		"collision/main.go":   "package a\nfunc A(){};func B(){A()}",
		"line/main.go":        "package a\n//line elsewhere.go:500\nfunc Run(){ A() }",
		"link/main.go":        "SYMLINK",
		"link/hidden.txt":     "package a\nfunc Run(){A()}\nfunc A(){}",
		"large/main.go":       strings.Repeat("x", 1<<20+1),
		"broken/main.go":      "package a\nfunc Run(){ Call() }",
		"broken/bad.go":       "wrong",
	})
	for _, test := range []struct {
		file   string
		line   int
		status string
	}{
		{"main.go", 2, "truncated"}, {"ambiguous/main.go", 2, "ambiguous"}, {"variant/main.go", 2, "ambiguous"}, {"shadow/main.go", 2, "no_calls"},
		{"dot/main.go", 3, "ambiguous"}, {"collision/main.go", 2, "ambiguous"}, {"line/main.go", 3, "unavailable"},
		{"link/main.go", 2, "unavailable"}, {"large/main.go", 2, "truncated"}, {"broken/main.go", 2, "unavailable"},
	} {
		t.Run(test.file, func(t *testing.T) {
			x := findFleetCallees(context.Background(), dir, rev, test.file, test.line)
			if x.Status != test.status {
				t.Fatalf("got %+v, want %s", x, test.status)
			}
			if test.file == "main.go" {
				if !slices.Equal(x.Targets, []fleetCallee{{"main.go", 3, "A"}, {"main.go", 4, "B"}, {"main.go", 5, "C"}, {"main.go", 6, "D"}}) {
					t.Fatal(x)
				}
			} else if len(x.Targets) != 0 {
				t.Fatal(x)
			}
		})
	}
}
