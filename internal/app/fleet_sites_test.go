package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

const fleetSiteDeclaration = "package verdict\nconst Declined = 456731\n"

func sampleFleetTarget() *fleetSiteTarget {
	return &fleetSiteTarget{
		base:     fleetSite{Service: "orders", Constant: "Declined", Declaration: "codes/values.go", Revision: strings.Repeat("a", 40), Anchor: "revision_matched"},
		location: fleetBusinessLocation{File: "codes/values.go", Constant: "Declined", Line: 2, Status: "revision_matched", Requests: 1, Revision: strings.Repeat("a", 40)},
	}
}

// Emulate the NUL-delimited output of ls-tree with a bounded, read-only
// in-memory blob store. No repository, network or compiler is needed.
func scanFleetFixture(t *testing.T, src map[string]string, extra string, b *fleetSiteBudget) []fleetSite {
	t.Helper()
	var tree strings.Builder
	blobs := map[string][]byte{}
	for name, body := range src {
		hash := fmt.Sprintf("%040x", len(blobs)+1)
		fmt.Fprintf(&tree, "100644 blob %s %8d\t%s\x00", hash, len(body), name)
		blobs[hash] = []byte(body)
	}
	tree.WriteString(extra)
	target := sampleFleetTarget()
	b.scan(context.Background(), []byte(tree.String()), []*fleetSiteTarget{target}, func(hash string) []byte {
		data, ok := blobs[hash]
		if !ok {
			t.Fatal("untrusted blob read", hash)
		}
		delete(blobs, hash)
		return data
	})
	return target.results()
}

func TestFleetSitesCandidates(t *testing.T) {
	src := map[string]string{
		"go.mod":          "module sample.test/store\n",
		"codes/values.go": fleetSiteDeclaration + "func Self() int {return Declined}\n",
		"codes/other.go":  "package verdict\nfunc InPackage() int { return (Declined) }\n",
		"api/alias.go": `package api
import reply "sample.test/store/codes"
//line fake.go:1024
func (h Handler) Submit(c Context) {
 c.JSON(200, map[string]int{"code":reply.Declined})
 c.AbortWithStatusJSON(200, &Payload{ErrorCode: reply.Declined})
}
func Make() int {return reply.Declined}
func Send() error {return FailWithCode(reply.Declined)}
func Reject(ctx Context) {response.ErrorWithCodeAndData(ctx, reply.Declined, data)}
`,
		"api/implicit.go": `package api
import "sample.test/store/codes"
func Parse() Payload {return Payload{Code:verdict.Declined}}
`,
	}
	rows := scanFleetFixture(t, src, "", &fleetSiteBudget{})
	want := []string{"Submit:5:response", "Submit:6:response", "Make:8:return", "Send:9:response", "Reject:10:response", "Parse:3:return", "InPackage:2:return", "Self:3:return"}
	if len(rows) != len(want) {
		t.Fatal(rows)
	}
	var txt strings.Builder
	for i, v := range rows {
		if v.Status != "candidate" || v.Service != "orders" || v.Anchor != "revision_matched" || v.Constant != "Declined" || fmt.Sprintf("%s:%d:%s", v.Function, v.Line, v.Kind) != want[i] {
			t.Fatal(i, v)
		}
		v.writeText(&txt)
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"456731", "fake.go", "reply.", "sample.test", "map[string]"} {
		if strings.Contains(txt.String()+string(raw), s) {
			t.Fatal("source leaked", s)
		}
	}
}

func TestFleetSitesIgnoreUnrelated(t *testing.T) {
	src := map[string]string{
		"go.mod": "module sample.test/store\n",
		"codes/values.go": fleetSiteDeclaration + `
func Shadow(Declined int) int {return Declined}
func Local() int {const Declined = 9; return Declined}
func Skip() bool {log.Print(Declined); return x == Declined}
func Metric() Payload {return Payload{Duration: Declined}}
func Closure() func() int {return func() int {return Declined}}
`,
		"codes/other.go":    "package unrelated\nfunc Other() int {return Declined}",
		"codes/use_test.go": "package verdict\nfunc Test() int {return Declined}",
		"different/path.go": "package verdict\nfunc Other() int {return Declined}",
		"api/bad.go": `package api
import reply "other.test/store/codes"
func Ignore() int {return reply.Declined}
`,
		"api/dot.go": `package api
import . "sample.test/store/codes"
func Ignore() int {return Declined}
`,
		"api/alias.go": `package api
import reply "sample.test/store/codes"
func Shadow(reply Other) int {return reply.Declined}
func ShadowAgain() int {reply := Other{}; return reply.Declined}
func Method() int {return h.reply.Declined}
func Ignore() string {return "reply.Declined"}
func WrongField() int {return h.Declined}
`,
		"vendor/service/example.go": `package service
import reply "sample.test/store/codes"
func Vendored() int {return reply.Declined}
`,
	}
	got := scanFleetFixture(t, src, "", &fleetSiteBudget{})
	if len(got) != 1 || got[0].Status != "not_found" {
		t.Fatal(got)
	}
}

func TestFleetSitesBounds(t *testing.T) {
	src := map[string]string{"codes/values.go": fleetSiteDeclaration}
	for _, extra := range []string{
		"120000 blob " + strings.Repeat("b", 40) + " 20\tcodes/link.go\x00",
		"100644 blob " + strings.Repeat("c", 40) + " 1048577\tcodes/oversized.go\x00",
		"100644 blob " + strings.Repeat("d", 40) + " 20\t../secret.go\x00",
	} {
		rows := scanFleetFixture(t, src, extra, &fleetSiteBudget{})
		if len(rows) != 1 || rows[0].Status != "truncated" {
			t.Fatal(rows)
		}
	}
	src["codes/n.go"] = "package verdict\nfunc Loop() int {\n" + strings.Repeat("return Declined\n", fleetSiteCandidates+1) + "}\n"
	got := scanFleetFixture(t, src, "", &fleetSiteBudget{})
	if len(got) != fleetSiteCandidates+1 || got[0].Status != "candidate" || got[len(got)-1].Status != "truncated" {
		t.Fatal(got)
	}
	for _, b := range []*fleetSiteBudget{{files: fleetSiteFiles - 1}, {bytes: fleetSiteBytes - len(fleetSiteDeclaration)}} {
		rows := scanFleetFixture(t, src, "", b)
		if len(rows) != 1 || rows[0].Status != "truncated" || b.files > fleetSiteFiles || b.bytes > fleetSiteBytes {
			t.Fatal(rows, b)
		}
	}
	src["codes/values.go"] = "package verdict\nconst Other = 3\n"
	if rows := scanFleetFixture(t, src, "", &fleetSiteBudget{}); len(rows) != 1 || rows[0].Status != "source_unavailable" {
		t.Fatal(rows)
	}
}

func TestFleetSitesRequireVerifiedAnchor(t *testing.T) {
	l := sampleFleetTarget().location
	r := fleetReport{Business: []fleetBusinessReview{{Service: "orders", Faults: 1, Locations: []fleetBusinessLocation{l}}}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rows, err := locateFleetSites(ctx, r, "")
	if err != nil || len(rows) != 1 || rows[0].Status != "source_unavailable" {
		t.Fatal(rows, err)
	}
	r.Business[0].Locations[0].Status = "value_mismatch"
	rows, err = locateFleetSites(ctx, r, "")
	if err != nil || len(rows) != 1 || rows[0].Status != "no_anchor" || rows[0].Constant != "" {
		t.Fatal(rows, err)
	}
	cancel()
	if rows, err := locateFleetSites(ctx, r, ""); err != context.Canceled || rows != nil {
		t.Fatal(rows, err)
	}
}

func TestFleetSitesCommittedFilter(t *testing.T) {
	const repo = "../.."
	if !fleetRepoRoot(repo) {
		t.Skip("source archive")
	}
	ctx := context.Background()
	rev := strings.TrimSpace(string(fleetGit(ctx, repo, 64, "rev-parse", "--verify", "HEAD")))
	if !fleetRevision.MatchString(rev) {
		t.Skip("Git unavailable")
	}
	const name = "internal/app/fleet_topology.go"
	data := fleetGit(ctx, repo, 1<<20, "cat-file", "blob", rev+":"+name)
	line, _ := fleetBusinessLiteral(data, "fleetMaxEdges")
	if line == 0 {
		t.Skip("committed fixture unavailable")
	}
	l := fleetBusinessLocation{File: name, Revision: rev, Line: line, Constant: "fleetMaxEdges", Status: "local_candidate", Requests: 1}
	target := &fleetSiteTarget{location: l, pkg: "app"}
	b := fleetSiteBudget{repo: repo}
	files := map[string]fleetSiteBlob{name: {size: len(data)}, "go.mod": {size: 512}}
	paths := []string{name, "go.mod"}
	matches, partial := b.prefilter(ctx, paths, []*fleetSiteTarget{target}, files)
	if partial || len(matches) != 1 || matches[0] != name {
		t.Fatal(matches, partial)
	}
	b.searched = 2048
	if matches, partial := b.prefilter(ctx, paths, []*fleetSiteTarget{target}, files); !partial || len(matches) != 0 {
		t.Fatal(matches, partial)
	}
	r := fleetReport{Business: []fleetBusinessReview{{Service: "demo", Faults: 1, Locations: []fleetBusinessLocation{l}}}}
	got, err := locateFleetSites(ctx, r, repo)
	if err != nil || len(got) == 0 || got[0].Anchor != "local_candidate" || got[0].Status == "source_unavailable" {
		t.Fatal(got, err)
	}
}
