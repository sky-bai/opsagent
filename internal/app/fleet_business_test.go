package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestFleetBusinessClassify(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("a", fleetCleanWindow, fleetErrorWindow), fleetServiceInput("b", fleetCleanWindow, fleetCleanWindow), fleetServiceInput("c", fleetCleanWindow, fleetCleanWindow))
	const policies = `{"service":"a","success_codes":[0],"codebook":[
		{"code":14829,"class":"rejection"},
		{"code":-21837,"class":"fault","file":"private/secret.go","constant":"PrivateCode"}]},
		{"service":"b","success_codes":[1],"codebook":[{"code":14829,"class":"fault"},{"code":0,"class":"rejection"}]},
		{"service":"c","success_codes":[0]}`
	req := func(service, id string, status, code int) string {
		return fmt.Sprintf(`{"service":%q,"id":%q,"start_ms":1,"end_ms":1,"http_status":%d,"business_code":%d}`, service, id, status, code)
	}
	requests := strings.Join([]string{
		req("a", "r1", 200, 14829), req("a", "private-id", 201, -21837), req("a", "private-id", 201, -21837),
		req("a", "r2", 201, -21837), req("a", "r3", 202, 43567), req("a", "r4", 500, -21837), req("a", "r5", 200, 0),
		`{"service":"a","id":"manual","start_ms":0,"end_ms":1,"outcome":"failed"}`,
		`{"service":"a","id":"unknown","start_ms":0,"end_ms":1,"http_status":200}`,
		req("b", "r1", 200, 14829), req("b", "r2", 200, 0), req("c", "r1", 200, 14829),
	}, ",")
	var d fleetRequestExport
	var summary []fleetOutcomeSummary
	if _, err := loadFleetSamples(r, fleetFile(t, fleetOutcomeInput(policies, requests, "")), &summary, &d); err != nil {
		t.Fatal(err)
	}
	got, err := inspectFleetBusiness(context.Background(), d, "")
	want := []fleetBusinessReview{
		{Service: "a", Rejected: 1, Faults: 2, Unclassified: 1, Locations: []fleetBusinessLocation{{Class: "fault", Requests: 2, Status: "not_checked"}}},
		{Service: "b", Rejected: 1, Faults: 1},
		{Service: "c", Unclassified: 1},
	}
	if err != nil || !reflect.DeepEqual(got, want) || len(got) != len(summary) {
		t.Fatal(got, err)
	}
	var text strings.Builder
	for i, v := range got {
		if v.Rejected+v.Faults+v.Unclassified != summary[i].BusinessFailures2xx {
			t.Fatal(v, summary[i])
		}
		v.writeText(&text)
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"14829", "21837", "43567", "private", "PrivateCode"} {
		if strings.Contains(string(raw)+text.String(), private) {
			t.Fatal("input leaked")
		}
	}
	partial, err := inspectFleetBusiness(context.Background(), d, t.TempDir())
	if err != nil || partial[0].Locations[0].Status != "source_unavailable" || partial[0].Faults != 2 {
		t.Fatal(partial, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, err := inspectFleetBusiness(ctx, d, ""); got != nil || err != context.Canceled {
		t.Fatal(got, err)
	}
}

func TestFleetBusinessStrict(t *testing.T) {
	const valid = `{"code":23,"class":"fault","file":"pkg/codes.go","constant":"Code"}`
	bad := []string{
		`{"class":"fault"}`, `{"code":0,"class":"fault"}`, `{"code":2147483648,"class":"fault"}`, valid + "," + valid,
		`{"code":23,"class":"rejection","revision":"` + strings.Repeat("a", 40) + `"}`,
		strings.Replace(valid, "fault", "ignore", 1), strings.Replace(valid, "pkg/codes.go", "../secret.go", 1),
		strings.Replace(valid, "pkg/codes.go", "/secret.go", 1), strings.Replace(valid, "pkg/codes.go", "secret.txt", 1),
		strings.Replace(valid, "Code", "func", 1), strings.Replace(valid, "Code", "_", 1),
		strings.Replace(valid, `,"file":"pkg/codes.go"`, "", 1), strings.Replace(valid, `,"constant":"Code"`, "", 1),
		strings.Replace(valid, `}`, `,"revision":"HEAD"}`, 1),
	}
	var many, files []string
	for i := 1; i <= 65; i++ {
		many = append(many, fmt.Sprintf(`{"code":%d,"class":"fault"}`, i))
		if i <= 33 {
			files = append(files, strings.Replace(valid, "23", fmt.Sprint(i), 1))
		}
	}
	bad = append(bad, strings.Join(many, ","), strings.Join(files, ","))
	for i, entries := range bad {
		var d fleetRequestExport
		raw := fleetOutcomeInput(`{"service":"a","success_codes":[0],"codebook":[`+entries+`]}`, "", "")
		if err := json.Unmarshal([]byte(raw), &d); err != nil {
			if strings.Contains(entries, "2147483648") {
				continue
			}
			t.Fatal(err)
		}
		if got, err := inspectFleetBusiness(context.Background(), d, ""); err != errFleetRequests || got != nil {
			t.Fatal("invalid codebook", i, got, err)
		}
	}
}

func TestFleetBusinessLiteral(t *testing.T) {
	for _, tc := range []struct {
		src        string
		line, code int
	}{
		{"const Code = 0", 2, 0},
		{"//line misleading.go:92\nconst Code int32 = -(0x8000_0000)", 3, -2147483648},
		{"const (\nFirst, Code = 8, +0x2A\n)", 3, 42},
		{"const Code = 2147483648", 0, 0}, {"const Code = 9+1", 0, 0},
		{"const Code = iota", 0, 0}, {"const (A = 1; Code)", 0, 0},
		{"const Code=1\nconst Code=2", 0, 0}, {"const Code=\"23\"", 0, 0},
		{"var Code=1", 0, 0}, {"func f(){ const Code=1 }", 0, 0}, {"const Code =", 0, 0},
	} {
		if line, code := fleetBusinessLiteral([]byte("package sample\n"+tc.src), "Code"); line != tc.line || code != tc.code {
			t.Fatalf("%s: %d, %d", tc.src, line, code)
		}
	}
}

func TestFleetBusinessGuide(t *testing.T) {
	b, err := os.ReadFile("../../docs/fleet-business.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(string(b), "```json\n")
	raw, _, _ := strings.Cut(rest, "\n```")
	input, err := readExport("../../examples/fleet/windows.json", readFleet)
	if err != nil {
		t.Fatal(err)
	}
	var d fleetRequestExport
	if _, err := loadFleetSamples(input.analyze(), fleetFile(t, raw), nil, &d); err != nil {
		t.Fatal(err)
	}
	got, err := inspectFleetBusiness(context.Background(), d, "")
	if err != nil || len(got) != 1 || got[0].Service != "orders" || got[0].Rejected != 1 || got[0].Faults != 1 || got[0].Unclassified != 1 || len(got[0].Locations) != 1 || got[0].Locations[0].Status != "not_checked" {
		t.Fatal(got, err)
	}
}

// Reuse a committed Go fixture when tests run in a checkout. No Git writes,
// network, working-tree source reads or private repository are needed.
func TestFleetBusinessCommittedLiteral(t *testing.T) {
	ctx := context.Background()
	const repo = "../.."
	if !fleetRepoRoot(repo) {
		t.Skip("source archive without Git metadata")
	}
	head := strings.TrimSpace(string(fleetGit(ctx, repo, 64, "rev-parse", "--verify", "HEAD")))
	if !fleetRevision.MatchString(head) {
		t.Skip("Git commit unavailable")
	}
	const file = "internal/app/fleet_topology.go"
	blob := fleetGit(ctx, repo, 1<<20, "cat-file", "blob", head+":"+file)
	line := 0
	for i, raw := range strings.Split(string(blob), "\n") {
		if raw == fmt.Sprintf("const fleetMaxEdges = %d", fleetMaxEdges) {
			line = i + 1
			break
		}
	}
	if line == 0 {
		t.Skip("committed fixture unavailable in this checkout")
	}
	code := fleetMaxEdges
	entry := fleetBusinessCode{Code: &code, Class: "fault", File: file, Constant: "fleetMaxEdges", Revision: head}
	match := entry.locate(ctx, repo, "", 2)
	if match.Status != "revision_matched" || match.Line != line || match.Constant != entry.Constant || match.File != file || match.Revision != head || match.Requests != 2 {
		t.Fatal(match)
	}
	entry.Revision = ""
	if got := entry.locate(ctx, repo, head, 1); got.Status != "local_candidate" || got.Revision != head {
		t.Fatal(got)
	}
	entry.Revision = strings.Repeat("0", 40)
	if got := entry.locate(ctx, repo, head, 1); got.Status != "source_unavailable" || got.Line != 0 {
		t.Fatal(got)
	}
	entry.Revision = head
	code++
	if got := entry.locate(ctx, repo, head, 1); got.Status != "value_mismatch" || got.File != "" || got.Constant != "" || got.Line != 0 {
		t.Fatal(got)
	}
	entry.Constant = "MissingConstant"
	if got := entry.locate(ctx, repo, head, 1); got.Status != "unresolved" || got.Line != 0 {
		t.Fatal(got)
	}
	entry.File = "missing/no_such_file.go"
	if got := entry.locate(ctx, repo, head, 1); got.Status != "source_unavailable" || got.Line != 0 {
		t.Fatal(got)
	}
}
