package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type changeFixture struct {
	dir string
	t   *testing.T
}

func newChangeFixture(t *testing.T) changeFixture {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	f := changeFixture{t.TempDir(), t}
	f.git("init", "-q")
	return f
}
func (f changeFixture) git(args ...string) string {
	f.t.Helper()
	c := exec.Command("git", args...)
	c.Dir = f.dir
	c.Env = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_AUTHOR_NAME=private-marker", "GIT_COMMITTER_NAME=private-marker", "GIT_AUTHOR_EMAIL=hidden@example.org", "GIT_COMMITTER_EMAIL=hidden@example.org"}
	b, err := c.CombinedOutput()
	if err != nil {
		f.t.Fatal(args, err, string(b))
	}
	return strings.TrimSpace(string(b))
}
func (f changeFixture) write(file, src string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, file), []byte(src), 0600); err != nil {
		f.t.Fatal(err)
	}
}
func (f changeFixture) commit() string {
	f.git("add", "--all")
	f.git("commit", "-qm", "private-marker")
	return f.git("rev-parse", "HEAD")
}

func TestFleetHistoryRange(t *testing.T) {
	f := newChangeFixture(t)
	ctx := context.Background()
	f.write("work.go", "package demo\nconst N=0\n")
	base := f.commit()
	var revisions []string
	for i := 1; i <= 7; i++ {
		f.write("work.go", fmt.Sprintf("package demo\nconst N=%d\n", i))
		revisions = append(revisions, f.commit())
	}
	f.write("other.go", "package demo\n")
	head := f.commit()
	for _, v := range []struct{ base, head, status string }{
		{base, head, "verified"}, {base, base, "same_revision"}, {head, base, "not_ancestor"},
		{base, "HEAD", "range_unavailable"}, {strings.Repeat("1", 40), head, "missing_commit"},
	} {
		if s := fleetRangeStatus(ctx, f.dir, v.base, v.head); s != v.status {
			t.Fatal(s, v)
		}
	}
	got := fleetFileTouches(ctx, f.dir, base, head, "work.go")
	slices.Reverse(revisions)
	if got.Status != "truncated" || !slices.Equal(got.Commits, revisions[:5]) {
		t.Fatal(got)
	}
	got = fleetFileTouches(ctx, f.dir, revisions[2], head, "work.go")
	if got.Status != "complete" || !slices.Equal(got.Commits, revisions[:2]) {
		t.Fatal(got)
	}
	for _, file := range []string{"../work.go", "*.go", "--all", "missing.go"} {
		if got = fleetFileTouches(ctx, f.dir, base, head, file); got.Status != "unavailable" || len(got.Commits) != 0 {
			t.Fatal(file, got)
		}
	}
	// Simulate a history boundary in this disposable repository.
	f.write(".git/shallow", base+"\n")
	if status := fleetRangeStatus(ctx, f.dir, base, head); status != "shallow_history" {
		t.Fatal(status)
	}
}

func TestFleetChangesIntegration(t *testing.T) {
	ctx := context.Background()
	f := newChangeFixture(t)
	f.write("submit.go", "package demo\nfunc Submit() int {\n return Validate()\n}\n")
	f.write("validate.go", "package demo\nfunc Validate() int {\n return 0\n}\n")
	base := f.commit()
	f.write("validate.go", "package demo\nfunc Validate() int {\n return 8 // private-marker\n}\n")
	head := f.commit()
	f.write("validate.go", "package demo\nfunc WrongTree(){}\n")
	f.commit()
	f.write("submit.go", "package demo\nfunc WrongCopy(){}\n")
	const clean = `{"lines":100,"labeled":100,"errors":0}`
	const broken = `{"lines":100,"labeled":100,"errors":22}`
	windows := fleetFile(t, fleetInput(fleetServiceInput("orders", clean, broken)))
	frame := `{"service":"orders","file":"submit.go","line":3}`
	frames := fleetFile(t, fleetFrameInput(frame+","+frame))
	digest := "sha256:" + strings.Repeat("d", 64)
	deployments := fleetFile(t, versionInput(t, []fleetDeployment{{"orders", "", digest}}, []fleetBuild{{digest, head}}))
	changes := fleetFile(t, `{"schema":1,"start":"2026-01-01T00:05:00Z","end":"2026-01-01T00:10:00Z","rollouts":[{"service":"orders","source":"app","base":"`+base+`","deployed_at":"2026-01-01T00:05:00Z"}]}`)
	args := []string{"fleet", "--file", windows, "--repo", f.dir, "--frames", frames, "--deployments", deployments}
	run := func(flags ...string) []byte {
		t.Helper()
		var b bytes.Buffer
		if err := Run(ctx, flags, &b); err != nil {
			t.Fatal(err)
		}
		for _, private := range []string{"private-marker", "hidden@example.org", "WrongTree", "WrongCopy", f.dir, "return 8"} {
			if strings.Contains(b.String(), private) {
				t.Fatal("local detail leaked", private)
			}
		}
		return b.Bytes()
	}
	if bytes.Contains(run(args...), []byte(`"changes"`)) {
		t.Fatal("not opt-in")
	}
	full := append(slices.Clone(args), "--changes", changes)
	var r fleetReport
	if err := json.Unmarshal(run(full...), &r); err != nil || len(r.Changes) != 1 || r.RootCause != "unknown" {
		t.Fatal(err, r.Changes)
	}
	x := r.Changes[0]
	if x.Status != "compared" || x.Rollout.Timing != "aligned" || len(x.Candidates) != 2 {
		t.Fatal(x)
	}
	a, b := x.Candidates[0], x.Candidates[1]
	if a.Diff.Function != "Validate" || a.Diff.Status != "function_changed" || a.Priority != "review" || len(a.Via) != 1 || a.Via[0].Line != 3 || !slices.Equal(a.History.Commits, []string{head}) {
		t.Fatal(a)
	}
	if b.Diff.Status != "unchanged" || b.Priority != "context" || b.Calls != "matched" || !slices.Equal(b.Evidence, []string{"frame"}) {
		t.Fatal(b)
	}
	for _, format := range []string{"text", "markdown"} {
		out := string(run(append(slices.Clone(full), "--format", format)...))
		if !strings.Contains(out, "validate.go:2") || !strings.Contains(out, "confirm_execution") || !strings.Contains(out, "function_changed") {
			t.Fatal(out)
		}
	}
	// The model must see exactly the same anonymous evidence with or without changes.
	preview := func(flags []string) []chatMessage {
		var got fleetReport
		raw := run(append(slices.Clone(flags), "--review", "preview", "--auto-review")...)
		if err := json.Unmarshal(raw, &got); err != nil || got.Proposal == nil || len(got.Proposal.Preview) == 0 {
			t.Fatal(err)
		}
		return got.Proposal.Preview
	}
	if !slices.Equal(preview(args), preview(full)) {
		t.Fatal("changed model payload")
	}
	for _, flags := range [][]string{{"fleet", "--file", windows, "--changes", changes}, append(slices.Clone(args[:5]), "--deployments", deployments, "--changes", changes), append(slices.Clone(full), "--changes", changes)} {
		var out bytes.Buffer
		if err := Run(ctx, flags, &out); err == nil || out.Len() != 0 {
			t.Fatal("expected fail closed", flags)
		}
	}
}

func TestFleetChangeRanking(t *testing.T) {
	for _, v := range []struct{ kind, diff, timing, priority string }{
		{"frame", "line_changed", "aligned", "first"}, {"site", "line_changed", "aligned", "review"},
		{"callee", "function_changed", "aligned", "review"}, {"frame", "file_added", "mixed_window", "review"},
		{"frame", "line_changed", "preexisting", "context"}, {"frame", "line_changed", "no_onset", "context"},
		{"frame", "file_changed", "aligned", "context"}, {"frame", "unchanged", "aligned", "context"}, {"site", "unavailable", "aligned", "context"},
	} {
		a := changeCandidate{Evidence: []string{v.kind}, Diff: fleetDiff{Status: v.diff}}
		a.classify(v.timing)
		if a.Priority != v.priority || a.Next == "" {
			t.Fatal(v, a)
		}
	}
	rev := strings.Repeat("a", 40)
	c := fleetChange{Rollout: fleetRollout{Service: "api", Head: rev}}
	r := fleetReport{Locations: []fleetLocation{{fleetFrame: fleetFrame{Service: "api", File: "a.go", Line: 2, Revision: rev}, Status: "revision_matched"}}}
	r.Sites = []fleetSite{
		{Service: "api", File: "a.go", Line: 2, Revision: rev, Status: "candidate"},
		{Service: "api", File: "b.go", Line: 2, Revision: strings.Repeat("b", 40), Status: "candidate"},
		{Service: "other", File: "c.go", Line: 2, Revision: rev, Status: "candidate"},
	}
	roots := c.roots(r)
	if len(roots) != 1 || !slices.Equal(roots[changePosition{"a.go", 2}].Evidence, []string{"frame", "site"}) || !slices.Contains(c.Gaps, "incomplete_sites") {
		t.Fatal(roots, c.Gaps)
	}
}

func TestFleetChangeDirectEvidence(t *testing.T) {
	f := newChangeFixture(t)
	f.write("submit.go", "package demo\nfunc Submit() bool {\n return true\n}\n")
	base := f.commit()
	f.write("submit.go", "package demo\nfunc Submit() bool {\n return false\n}\n")
	head := f.commit()
	r := diagnosisFixture(t, fleetServiceInput("orders", `{"lines":100,"labeled":100,"errors":0}`, `{"lines":100,"labeled":100,"errors":3}`))
	r.Versions = []fleetVersion{{Service: "orders", Status: "digest_matched", Revision: head}}
	r.Locations = []fleetLocation{{fleetFrame: fleetFrame{Service: "orders", File: "submit.go", Revision: head, Line: 3}, Status: "revision_matched"}}
	r.Sites = []fleetSite{{Service: "orders", File: "submit.go", Line: 3, Status: "candidate", Revision: head}}
	path := fleetFile(t, `{"schema":1,"start":"2026-01-01T00:05:00Z","end":"2026-01-01T00:10:00Z","rollouts":[{"service":"orders","source":"app","base":"`+base+`","deployed_at":"2026-01-01T00:05:00Z"}]}`)
	check := func(status, priority string) {
		t.Helper()
		v, err := correlateFleetChanges(context.Background(), r, path, f.dir)
		if err != nil || len(v) != 1 || v[0].Status != status {
			t.Fatal(err, v)
		}
		candidates := v[0].Candidates
		if priority == "" {
			if len(candidates) > 0 {
				t.Fatal(candidates)
			}
		} else if len(candidates) != 1 || candidates[0].Priority != priority || candidates[0].Diff.Status != "line_changed" {
			t.Fatal(candidates)
		}
	}
	check("compared", "first")
	r.Locations = nil
	check("compared", "review")
	r.Sites[0].Revision = base
	check("no_anchor", "")
	r.Versions[0].Status = "tag_candidate"
	check("unverified_version", "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := correlateFleetChanges(ctx, r, path, f.dir); err != context.Canceled {
		t.Fatal(err)
	}
}
