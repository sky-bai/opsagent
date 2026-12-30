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

func chainFixture() (burstConfig, *burstReport) {
	c := burstConfig{Schema: 1, Source: "edge", Service: "api", Dependencies: []string{"worker"}, RoutePaths: []string{"/orders"}, CodeLocations: true, Chain: &deadlineChain{"/orders", "handlers/orders.go:13", "handlers/orders.go:42", "worker", "/shop.Inventory/Reserve", 2000}}
	b := &burstReport{Service: c.Service, Peak: &burstPeak{Start: time.Unix(500, 0), End: time.Unix(530, 0)}, Code: &burstCallers{Status: "matched"}}
	for _, f := range []string{c.Chain.First, c.Chain.Second} {
		b.Code.Sites = append(b.Code.Sites, burstCaller{Caller: f, Location: fleetLocation{fleetFrame: fleetFrame{Service: c.Service}}, Matches: []callerMatch{{Path: "/orders", Hits: 9, Signal: "deadline"}}})
	}
	return c, b
}

const (
	pairOK = `{"both":"4","unique":"4","controls":"5","same":"3","close":"4","near":"4"}`
	rpcOK  = `{"measured":"4","near":"4","median":"1999.5","controls":"5","control_near":"1","control_median":"610"}`
	dbOK   = `{"unique":"4","errors":"2","missing":"1","commits":"1","slow":"0","pool":"0","locks":"0"}`
)

func TestBurstDeadlineBranching(t *testing.T) {
	for _, v := range []struct {
		name   string
		rows   []string
		status string
	}{
		{"complete", []string{pairOK, rpcOK, dbOK}, "checked"},
		{"disjoint", []string{`{"both":"0","unique":"0","controls":"5","same":"0","close":"0","near":"0"}`}, "no_unique_pair"},
		{"repeated", []string{`{"both":"4","unique":"0","controls":"5","same":"0","close":"0","near":"0"}`}, "no_unique_pair"},
		{"no timing", []string{pairOK, `{"measured":"0","near":"0","controls":"0","control_near":"0"}`}, "no_rpc_timing"},
		{"fast", []string{pairOK, `{"measured":"4","near":"0","median":"62","controls":"0","control_near":"0"}`}, "budget_not_reproduced"},
		{"partial", []string{pairOK, ""}, "partial"},
		{"extra field", []string{pairOK[:len(pairOK)-1] + `,"traceid":"private"}`}, "partial"},
		{"too many", []string{strings.Replace(pairOK, `"both":"4"`, `"both":"9"`, 1)}, "partial"},
		{"nan", []string{pairOK, strings.Replace(rpcOK, "1999.5", "NaN", 1)}, "partial"},
		{"changed population", []string{pairOK, rpcOK, strings.Replace(dbOK, "4", "3", 1)}, "partial"},
	} {
		t.Run(v.name, func(t *testing.T) {
			c, b := chainFixture()
			i := 0
			ok := b.deepen(context.Background(), c, func(_ context.Context, q probeRequest) ([]byte, error) {
				if i >= len(v.rows) || q.Start != b.Peak.Start || q.End != b.Peak.End || q.Limit != 2 || q.Source != c.Source || !strings.HasPrefix(q.Kind, "chain_"+[]string{"pair", "rpc", "database"}[i]+"_") || !strings.Contains(q.Query, "stats by (traceid)") || strings.Contains(q.Query, "| fields") {
					t.Fatal("unbounded or unnecessary request")
				}
				row := v.rows[i]
				i++
				if row == "" {
					return nil, errors.New("private")
				}
				return []byte(row + "\n"), nil
			})
			if ok != (v.status != "partial") || b.Chain.Status != v.status || b.Reads != len(v.rows) || strings.Contains(b.Chain.text(), "private") {
				t.Fatalf("%v %+v", ok, b.Chain)
			}
			if v.status == "checked" && (!strings.Contains(b.Chain.text(), "1999.50") || !strings.Contains(b.Chain.text(), "610.00") || b.Chain.DB.Missing != 1 || b.Chain.Change == "") {
				t.Fatal(b.Chain)
			}
			if v.status != "checked" && ok && b.Chain.Stop == "" {
				t.Fatal("no stop explanation")
			}
			if v.status != "checked" && b.Chain.Finding != "" {
				t.Fatal("unsupported claim")
			}
		})
	}
}
func TestBurstDeadlineScope(t *testing.T) {
	c, b := chainFixture()
	if !c.validChain() {
		t.Fatal("invalid fixture")
	}
	for _, mutate := range []func(*deadlineChain){
		func(p *deadlineChain) { p.First = "../x.go:1" },
		func(p *deadlineChain) { p.First = p.Second },
		func(p *deadlineChain) { p.Path = "/private" },
		func(p *deadlineChain) { p.RPCService = "other" },
		func(p *deadlineChain) { p.Method = "/a/Injected | fields _msg" },
		func(p *deadlineChain) { p.Budget = 0 },
	} {
		x, _ := chainFixture()
		mutate(x.Chain)
		if x.validChain() {
			t.Fatal("accepted invalid chain")
		}
	}
	b.Code.Sites[0].Matches[0].Signal = "error"
	if !b.deepen(context.Background(), c, nil) || b.Reads != 0 || b.Chain != nil {
		t.Fatal("not a timeout")
	}
	c, b = chainFixture()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if b.deepen(ctx, c, nil) || b.Reads != 0 {
		t.Fatal("ignored cancellation")
	}
}

func TestFleetBurstChainReplay(t *testing.T) {
	const dir = "../../examples/fleet/burst/"
	c, b := chainFixture()
	var rows []burstResponse
	raw, err := os.ReadFile(dir + "replay.json")
	if err != nil || json.Unmarshal(raw, &rows) != nil {
		t.Fatal("fixture")
	}
	rows[4].Body += `{"service":"api","caller":"handlers/orders.go:13","events":"4","deadlines":"4","slow_queries":"0","health_failures":"0"}` + "\n"
	rows[5].Body += `{"paths":"[\"/orders\"]","sites":"api|handlers/orders.go:13||deadline","hits":"4","linked":"0"}` + "\n"
	// The existing fixture has 37 second-site matches. Only five of the
	// non-overlapping traces here have exactly one second-site record.
	b.Peak.Start, b.Peak.End = rows[4].Start, rows[4].End
	i := 0
	if !b.deepen(context.Background(), c, func(_ context.Context, q probeRequest) ([]byte, error) {
		body := []string{pairOK, rpcOK, dbOK}[i] + "\n"
		i++
		rows = append(rows, burstResponse{Source: q.Source, Kind: q.Kind, Services: rows[4].Services, Start: q.Start, End: q.End, Complete: true, Body: body})
		return []byte(body), nil
	}) {
		t.Fatal("build replay")
	}
	temp := t.TempDir()
	write := func(name string, data any) string {
		path := filepath.Join(temp, name)
		raw, e := json.Marshal(data)
		if e != nil || os.WriteFile(path, raw, 0600) != nil {
			t.Fatal(name)
		}
		return path
	}
	args := []string{"--file", dir + "window.json", "--burst-file", write("rows", rows), "--burst-config", write("config", c), "--notify", "preview", "--auto-review"}
	var out bytes.Buffer
	if err := fleetCLI(context.Background(), args, &out); err != nil {
		t.Fatal(err)
	}
	var r fleetReport
	if json.Unmarshal(out.Bytes(), &r) != nil || r.Burst.Chain.Status != "checked" || r.Burst.Reads != 9 || r.RootCause != "unknown" || strings.Contains(r.Notification.Preview, "1999") || strings.Contains(r.Notification.Preview, "Reserve") {
		t.Fatal("bad report or notification leak")
	}
	c.Chain.Budget++
	write("config", c)
	out.Reset()
	if fleetCLI(context.Background(), args, &out) == nil || out.Len() != 0 {
		t.Fatal("accepted mismatched replay")
	}
}
