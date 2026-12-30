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

func TestBurstStageSourceEvidence(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.org", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.org"}
		raw, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v %s", args[0], err, raw)
		}
		return strings.TrimSpace(string(raw))
	}
	git("init", "-q")
	const file = "worker/store/stock.go"
	write := func(fn string) {
		t.Helper()
		f := filepath.Join(repo, file)
		if err := os.MkdirAll(filepath.Dir(f), 0700); err != nil {
			t.Fatal(err)
		}
		src := "package store\nfunc " + fn + "() {\n println(\"source-private\")\n}\n" +
			"type A struct{}\ntype B struct{}\nfunc (A) Save() {}\nfunc (B) Save() {}\nfunc Finish() {}\n"
		if err := os.WriteFile(f, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("Reserve")
	git("add", ".")
	git("commit", "-qm", "release")
	rev := git("rev-parse", "HEAD")
	write("Latest")
	git("commit", "-qam", "newer")
	head := git("rev-parse", "HEAD")
	write("Uncommitted")
	stages := []stageSpec{
		{ID: "read", File: file, Line: 3, Function: "Reserve"},
		{ID: "commit", File: file, Line: 9, Function: "Finish"},
		{ID: "write", File: file, Line: 7, Function: "Save"},
		{ID: "lock", File: "store/stock.go", Line: 3, Function: "Reserve"},
		{ID: "pool", File: file, Line: 9, Function: "Reserve"},
		{ID: "other", File: file, Line: 1, Function: "Reserve"},
		{ID: "begin", File: "../bad.go", Line: 3, Function: "Reserve"},
		{ID: "other"},
	}
	v := fleetVersion{Service: "worker", Status: "digest_matched", Revision: rev}
	resolve := func(versions ...fleetVersion) []stageSource {
		return resolveStageSources(context.Background(), repo, versions, "worker", stages)
	}
	got := resolve(v)
	if len(got) != len(stages) {
		t.Fatal(len(got))
	}
	for i, want := range []string{"revision_matched", "revision_matched", "ambiguous_function", "source_unavailable", "source_mismatch", "unresolved", "invalid_frame", "not_configured"} {
		s := got[i]
		if s.Status != want {
			t.Fatalf("stage %d: %+v", i, s)
		}
		if i < 2 {
			if s.File != file || s.Line != stages[i].Line || s.Function != stages[i].Function || s.Change == "" {
				t.Fatal(s)
			}
		} else if s.Change != "" || s.Function != "" || s.File != "" {
			t.Fatalf("unverified stage %d: %+v", i, s)
		}
	}
	raw, err := json.Marshal(got)
	if err != nil || strings.Contains(string(raw), "source-private") || strings.Contains(string(raw), "../") {
		t.Fatal("unsafe source output")
	}
	tag := v
	tag.Status = "tag_candidate"
	if result := resolve(tag)[0]; result.Status != "tag_candidate" || !strings.Contains(result.Change, "候选") {
		t.Fatal(result)
	}
	newer := v
	newer.Revision = head
	other := v
	other.Service = "elsewhere"
	for _, vers := range [][]fleetVersion{nil, {other}, {newer}, {v, newer}, {{Service: "worker", Status: "conflict", Revision: rev}}} {
		if s := resolve(vers...)[0]; s.Change != "" || s.Function != "" {
			t.Fatal(s)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if s := resolveStageSources(ctx, repo, []fleetVersion{v}, "worker", stages[:1])[0]; s.Status != "truncated" || s.Change != "" {
		t.Fatal(s)
	}
}

func TestBurstStageActionTypes(t *testing.T) {
	for id, word := range map[string]string{"pool": "连接", "begin": "事务", "lock": "锁", "read": "查询", "write": "写入", "commit": "提交", "rollback": "回滚", "other": "耗时"} {
		if !strings.Contains(stageChange(id), word) {
			t.Error(id)
		}
	}
	if stageChange("unsupported") != "" {
		t.Error("unknown stage received advice")
	}
}
