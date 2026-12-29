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

func TestFleetDiffCommittedAnchors(t *testing.T) {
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
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	commit := func() string {
		git("add", ".")
		git("commit", "-qm", "private message")
		return git("rev-parse", "HEAD")
	}
	const before = "package shop\nfunc Submit() int {\n println(1)\n println(2)\n return 1\n}\n"
	const after = "package shop\nfunc Submit() int {\n println(1)\n println(2)\n return 2\n}\n"
	git("init", "-q")
	write("same.go", before)
	write("edit.go", before)
	write("del.go", before)
	write("offset.go", before)
	write("deleted.go", before)
	write("method.go", "package shop\nfunc (a A) Call() int { return 1 }\nfunc (b B) Call() int { return 2 }\n")
	base := commit()
	write("edit.go", after)
	write("del.go", strings.Replace(before, " println(2)\n", "", 1))
	write("offset.go", strings.Replace(before, "func", "func Sibling(){}\nfunc", 1))
	write("added.go", after)
	write("method.go", "package shop\nfunc (a A) Call() int { return 3 }\nfunc (b B) Call() int { return 2 }\n")
	write("bad.go", "package shop\nfunc broken\n")
	write("adjusted.go", "//line private.go:1\n"+after)
	write("ambiguous.go", "package shop\nfunc A(){};func B(){}\n")
	write("large.go", after+"//"+strings.Repeat("x", 1<<20))
	git("rm", "-q", "deleted.go")
	linked := os.Symlink("same.go", filepath.Join(repo, "alias.go")) == nil
	head := commit()
	write("edit.go", "package shop\nfunc Dirty(){}\n")
	ctx := context.Background()
	check := func(file string, line int, status, fn string) {
		t.Helper()
		got := compareFleetAnchor(ctx, repo, base, head, file, line)
		if got.Status != status || got.Function != fn {
			t.Fatalf("%s:%d got %+v, want %s and %s", file, line, got, status, fn)
		}
		raw, err := json.Marshal(got)
		if err != nil || strings.Contains(string(raw), repo) || strings.Contains(string(raw), "return") {
			t.Fatal("unexpected output")
		}
	}
	check("same.go", 5, "unchanged", "Submit")
	check("edit.go", 5, "line_changed", "Submit")
	check("edit.go", 2, "function_changed", "Submit")
	check("del.go", 3, "function_changed", "Submit")
	check("del.go", 4, "function_changed", "Submit")
	check("offset.go", 6, "file_changed", "Submit")
	check("method.go", 2, "line_changed", "Call")
	check("method.go", 3, "file_changed", "Call")
	check("added.go", 5, "file_added", "Submit")
	check("edit.go", 1, "unavailable", "")
	check("edit.go", 99, "unavailable", "")
	if linked {
		check("alias.go", 3, "unavailable", "")
	}
	for _, file := range []string{"bad.go", "deleted.go", "large.go", "adjusted.go", "ambiguous.go", "../edit.go", "-edit.go", "/edit.go", "missing.go"} {
		check(file, 2, "unavailable", "")
	}
	for _, rev := range []string{"HEAD", strings.Repeat("0", 40)} {
		if got := compareFleetAnchor(ctx, repo, rev, head, "edit.go", 5); got.Status != "unavailable" {
			t.Fatal(got)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if got := compareFleetAnchor(cancelled, repo, base, head, "edit.go", 5); got.Status != "unavailable" {
		t.Fatal(got)
	}
}

func TestFleetDiffHunks(t *testing.T) {
	const patch = "@@ -2 +1,0 @@\n-removed\n@@ -10,0 +10,2 @@ func Order()\n+first\n+second\n@@ -30 +31 @@\n-old\n+new\n"
	for _, line := range []int{1, 2, 9, 10, 11, 12, 30, 31} {
		edited, ok := fleetLineEdited([]byte(patch), line)
		if !ok || edited != (line == 10 || line == 11 || line == 31) {
			t.Fatal(line, edited, ok)
		}
	}
	for _, patch := range []string{"", "no hunks", "@@ bad @@", "@@ -1 +999999999999999999999 @@", "@@ -1 +1,999999999999999999999 @@"} {
		if _, ok := fleetLineEdited([]byte(patch), 3); ok {
			t.Fatal(patch)
		}
	}
}
