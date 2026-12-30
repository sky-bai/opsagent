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

func TestBurstCallerCommittedPaths(t *testing.T) {
	const caller = "handlers/pay.go"
	for _, tc := range []struct{ tree, path, status string }{
		{caller + "\x00", caller, ""},
		{"app/" + caller + "\x00", "app/" + caller, ""},
		{"app/" + caller + "\x00" + caller + "\x00", "", "ambiguous_path"},
		{"app/" + caller + "\x00elsewhere/" + caller + "\x00", "", "ambiguous_path"},
		{"app/" + caller + "\x00.ignored/" + caller + "\x00", "", "ambiguous_path"},
		{"app/" + caller + "\x00partial", "", "source_unavailable"},
		{"x" + caller + "\x00", "", "source_unavailable"},
		{"../" + caller + "\x00", "", "source_unavailable"},
	} {
		if path, status := burstCommittedPath([]byte(tc.tree), caller); path != tc.path || status != tc.status {
			t.Fatalf("%q: %q %s", tc.tree, path, status)
		}
	}
}

func TestBurstCallerDeployment(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_AUTHOR_NAME=demo", "GIT_AUTHOR_EMAIL=demo@example.org", "GIT_COMMITTER_NAME=demo", "GIT_COMMITTER_EMAIL=demo@example.org"}
		raw, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(raw))
	}
	git("init", "-q")
	write := func(file, fn string) {
		t.Helper()
		path := filepath.Join(repo, file)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("package handler\nfunc "+fn+"(){\n println(\"sensitive\")\n}\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const file = "cmd/gateway/handlers/pay.go"
	write(file, "Deployed")
	write("pkg/ambiguous.go", "First")
	write("other/pkg/ambiguous.go", "Second")
	git("add", ".")
	git("commit", "-qm", "build")
	rev := git("rev-parse", "HEAD")
	write(file, "Newer")
	git("commit", "-qam", "later")
	head := git("rev-parse", "HEAD")
	write(file, "Dirty")
	ctx := context.Background()
	frames := []fleetFrame{
		{"api", "handlers/pay.go", 3, ""},
		{"api", file, 3, rev},
		{"api", "pkg/ambiguous.go", 3, ""},
		{"api", file, 3, head},
		{"api", "missing.go", 3, ""},
		{"api", file, 10, ""},
		{"tag", file, 3, ""},
		{"unknown", file, 3, head},
		{"conflict", file, 3, ""},
		{"mixed", file, 3, ""},
		{"api", "../bad.go", 3, ""},
	}
	ver := []fleetVersion{{"api", "digest_matched", rev}, {"tag", "tag_candidate", rev}, {"conflict", "conflict", ""}, {"mixed", "digest_matched", rev}, {"mixed", "digest_matched", head}}
	got := resolveBurstFrames(ctx, frames, repo, ver, nil)
	if len(got) != len(frames) {
		t.Fatal(len(got))
	}
	for i, want := range []string{"revision_matched", "revision_matched", "ambiguous_path", "revision_mismatch", "source_unavailable", "unresolved", "tag_candidate", "version_unknown", "conflict", "ambiguous", "invalid_frame"} {
		l := got[i]
		if l.Status != want {
			t.Fatalf("frame %d: %+v", i, l)
		}
		if want == "revision_matched" || want == "tag_candidate" {
			if l.File != file || l.Revision != rev || l.Function != "Deployed" {
				t.Fatalf("frame %d: %+v", i, l)
			}
		} else if l.Function != "" {
			t.Fatalf("unexpected function in frame %d", i)
		}
	}
	cfg := burstConfig{CodeLocations: true, SourcePaths: []burstSourcePath{
		{"api", "pkg/ambiguous.go", "other/pkg/ambiguous.go"},
		{"tag", "pkg/ambiguous.go", "pkg/ambiguous.go"},
		{"api", "handlers/pay.go", "missing/pay.go"},
		{"tag", "cmd/pay.go", file},
	}}
	paths, ok := cfg.sourceMap([]string{"api", "tag"})
	if !ok {
		t.Fatal("valid map rejected")
	}
	mapped := resolveBurstFrames(ctx, []fleetFrame{frames[2], {"tag", "pkg/ambiguous.go", 3, ""}, frames[0], {"tag", "cmd/pay.go", 3, ""}}, repo, ver, paths)
	if mapped[0].Status != "revision_matched" || mapped[0].Function != "Second" ||
		mapped[1].Status != "tag_candidate" || mapped[1].Function != "First" ||
		mapped[2].Status != "source_unavailable" || mapped[2].Function != "" ||
		mapped[3].Status != "tag_candidate" || mapped[3].Function != "Deployed" {
		t.Fatalf("service mapping failed: %+v", mapped)
	}
	raw, err := json.Marshal(got)
	if err != nil || strings.Contains(string(raw), "sensitive") || strings.Contains(string(raw), "../bad.go") {
		t.Fatal("leak")
	}
	if l := resolveBurstFrames(ctx, frames[:1], repo, nil, nil)[0]; l.Status != "version_unknown" || l.Function != "" {
		t.Fatal(l)
	}
	if l := resolveBurstFrames(ctx, frames[:1], "", nil, nil)[0]; l.Status != "frame_only" || l.Function != "" {
		t.Fatal(l)
	}
	interrupted, cancel := context.WithCancel(ctx)
	cancel()
	if l := resolveBurstFrames(interrupted, frames[:1], repo, ver, nil)[0]; l.Status != "truncated" || l.Function != "" {
		t.Fatal(l)
	}
}

func TestBurstCallerPathPolicy(t *testing.T) {
	valid := burstSourcePath{"api", "api/a.go", "src/api/a.go"}
	for _, tc := range [][]burstSourcePath{{valid, valid}, {{"unknown", "api/a.go", "src/api/a.go"}}, {{"api", "../a.go", "src/a.go"}}, {{"api", "api/a.go", "/src/a.go"}}, {{"api", "api/a.go", "src/b.go"}}, {{"api", "api/a.go", "src/../a.go"}}, make([]burstSourcePath, 129)} {
		if _, ok := (burstConfig{CodeLocations: true, SourcePaths: tc}).sourceMap([]string{"api"}); ok {
			t.Fatal("accepted invalid source map")
		}
	}
	if _, ok := (burstConfig{SourcePaths: []burstSourcePath{valid}}).sourceMap([]string{"api"}); ok {
		t.Fatal("mapping without code locations")
	}
}
