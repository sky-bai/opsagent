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

func versionInput(t *testing.T, deps []fleetDeployment, builds []fleetBuild) string {
	t.Helper()
	doc := map[string]any{"schema": 1, "start": "2026-01-01T00:05:00Z", "end": "2026-01-01T00:10:00Z", "deployments": deps}
	if builds != nil {
		doc["builds"] = builds
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestFleetVersionScope(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("a", fleetCleanWindow, fleetErrorWindow))
	ctx := context.Background()
	digest := "sha256:" + strings.Repeat("b", 64)
	rev := strings.Repeat("a", 40)
	dep := fleetDeployment{"a", "release", digest}
	build := fleetBuild{digest, rev}
	doc := versionInput(t, []fleetDeployment{dep, dep}, []fleetBuild{build})
	got, err := resolveFleetVersions(ctx, r, fleetFile(t, doc), "")
	if err != nil || !slices.Equal(got, []fleetVersion{{"a", "digest_matched", rev}}) {
		t.Fatal(got, err)
	}
	raw := versionInput(t, []fleetDeployment{{"a", "release", ""}}, nil)
	got, err = resolveFleetVersions(ctx, r, fleetFile(t, raw), "")
	if err != nil || got[0].Status != "unknown" {
		t.Fatal(got, err)
	}
	for _, bad := range []string{
		doc + doc, strings.Replace(doc, "00:10", "00:11", 1), strings.Replace(doc, "00:05", "00:04", 1), strings.Replace(doc, "schema", "Schema", 1),
		strings.Replace(doc, "sha256:", "md5:", 1), strings.Replace(doc, rev, "master", 1),
		strings.Replace(doc, "release", "../private", 1), strings.Replace(doc, "release", "--help", 1),
		strings.Replace(doc, `"tag":`, `"tag":"private","tag":`, 1), strings.Replace(doc, `"service":"a"`, `"service":"b"`, 1),
		versionInput(t, []fleetDeployment{{"a", "", ""}}, nil), versionInput(t, []fleetDeployment{}, nil),
		versionInput(t, []fleetDeployment{dep}, []fleetBuild{build, build}),
		doc + strings.Repeat(" ", fleetMaxBytes), versionInput(t, make([]fleetDeployment, 1025), nil),
	} {
		if got, err := resolveFleetVersions(ctx, r, fleetFile(t, bad), ""); got != nil || err != errFleetVersion {
			t.Fatal("accepted invalid manifest", err)
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := resolveFleetVersions(ctx, r, "", ""); err != context.Canceled {
		t.Fatal(err)
	}
}

func TestFleetVersionPinnedTree(t *testing.T) {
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
	commit := func(fn string) string {
		if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package x\nfunc "+fn+"(){}\n"), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", "main.go")
		git("commit", "-qm", fn)
		return git("rev-parse", "HEAD")
	}
	first := commit("Deployed")
	git("tag", "-a", "v1", "-m", "annotated")
	git("tag", "short")
	head := commit("Newer")
	git("branch", "not-a-tag")
	ctx := context.Background()
	r := diagnosisFixture(t, fleetServiceInput("a", fleetCleanWindow, fleetErrorWindow))
	digest := "sha256:" + strings.Repeat("1", 64)
	builds := []fleetBuild{{digest, first}}
	for _, tc := range []struct{ tag, digest, revision, status, location string }{
		{"v1", digest, "", "digest_matched", "revision_matched"},
		{"missing", digest, "", "digest_matched", "revision_matched"},
		{"v1", "", "", "tag_candidate", "tag_candidate"},
		{"short", "", "", "tag_candidate", "tag_candidate"},
		{"not-a-tag", "", "", "unknown", "version_unknown"},
		{"", digest, head, "digest_matched", "revision_mismatch"},
	} {
		p := fleetFile(t, versionInput(t, []fleetDeployment{{"a", tc.tag, tc.digest}}, builds))
		v, err := resolveFleetVersions(ctx, r, p, repo)
		if err != nil || len(v) != 1 || v[0].Status != tc.status {
			t.Fatal(v, err)
		}
		path := fleetFile(t, fleetFrameInput(`{"service":"a","file":"main.go","line":2,"revision":"`+tc.revision+`"}`))
		locations, err := locateVersionedFleetCode(ctx, r, path, repo, v)
		if err != nil || len(locations) != 1 || locations[0].Status != tc.location {
			t.Fatal(locations, err)
		}
		l := locations[0]
		if tc.location == "revision_matched" || tc.location == "tag_candidate" {
			if l.Function != "Deployed" || l.Commit != first || v[0].Revision != first {
				t.Fatal(l)
			}
		} else if l.Function != "" || l.Commit != "" {
			t.Fatal(l)
		}
	}
	git("tag", "v2")
	for _, tc := range []struct {
		deps []fleetDeployment
		want string
	}{
		{[]fleetDeployment{{"a", "v2", digest}}, "conflict"},
		{[]fleetDeployment{{"a", "v1", digest}, {"a", "v2", ""}}, "ambiguous"},
	} {
		v, err := resolveFleetVersions(ctx, r, fleetFile(t, versionInput(t, tc.deps, builds)), repo)
		if err != nil || v[0].Status != tc.want || v[0].Revision != "" {
			t.Fatal(err, v)
		}
	}
	path := fleetFile(t, fleetFrameInput(`{"service":"a","file":"main.go","line":2}`))
	for _, tc := range []struct {
		v    fleetVersion
		want string
	}{
		{fleetVersion{"other", "digest_matched", first}, "version_unknown"},
		{fleetVersion{"a", "ambiguous", ""}, "ambiguous"},
		{fleetVersion{"a", "conflict", ""}, "conflict"},
		{fleetVersion{"a", "digest_matched", strings.Repeat("9", 40)}, "source_unavailable"},
	} {
		result, err := locateVersionedFleetCode(ctx, r, path, repo, []fleetVersion{tc.v})
		if err != nil || result[0].Status != tc.want || result[0].Function != "" || result[0].Commit != "" {
			t.Fatal(result, err)
		}
	}
	if git("rev-parse", "HEAD") != head {
		t.Fatal("changed working tree")
	}
}
