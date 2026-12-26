package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/sky-bai/opsagent/pkg/provider"
	"github.com/sky-bai/opsagent/pkg/sdk"
)

func query() provider.Query {
	return provider.Query{Service: service, Start: time.Unix(startSec, 0).UTC(), End: time.Unix(startSec+300, 0).UTC()}
}

func TestBoundaries(t *testing.T) {
	q := query()
	m, l, err := queries(q)
	if err != nil || m.StartMS != 1767873599999 || m.EndMS != 1767873899999 || l.From != 1767873600 || l.To != 1767873900 {
		t.Fatal(m, l, err)
	}
	a := adapter{archive{}}
	for _, bad := range []provider.Query{
		{Service: "other", Start: q.Start, End: q.End},
		{Service: service, Start: q.Start.Add(time.Second), End: q.End.Add(time.Second)},
		{Service: service, Start: q.Start, End: q.End.Add(time.Minute)},
	} {
		if _, err := (adapter{}).Fetch(context.Background(), bad); err == nil {
			t.Fatal("invalid query reached reader")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.Fetch(ctx, q); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestCollectAndDiagnose(t *testing.T) {
	ctx := context.Background()
	var buf bytes.Buffer
	if err := run(ctx, "complete", true, &buf); err != nil {
		t.Fatal(err)
	}
	var snap sdk.Snapshot
	if err := json.Unmarshal(buf.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if !snap.Start.Equal(query().Start) || snap.Minutes != 5 || snap.Service != service || snap.Entry != "api" ||
		!reflect.DeepEqual(snap.Signals, map[string]map[string]int{
			"api":     {"previous_p95_ms": 120, "p95_ms": 1800, "requests": 10000, "errors_5xx": 4},
			"logs":    {"pool_timeouts": 0, "upstream_errors": 0, "consumer_errors": 0},
			"network": {"egress_mbps": 975, "limit_mbps": 1000, "loss_pct": 3, "rtt_ms": 210},
		}) {
		t.Fatal(buf.String())
	}
	direct, err := sdk.New().DiagnoseJSON(ctx, buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if err := run(ctx, "complete", false, &buf); err != nil {
		t.Fatal(err)
	}
	var viaAdapter sdk.Report
	if err := json.Unmarshal(buf.Bytes(), &viaAdapter); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(direct, viaAdapter) || !slices.Equal(direct.Missing, []string{"host", "db", "sql"}) ||
		len(direct.Findings) != 1 || !slices.Equal(direct.Findings[0].Sources, []string{"network"}) {
		t.Fatal(buf.String())
	}
	for _, private := range []string{instance, address, "page-2", "demo-project"} {
		if bytes.Contains(buf.Bytes(), []byte(private)) {
			t.Fatal("source metadata leaked")
		}
	}
}

func TestNoPartialOutput(t *testing.T) {
	for _, name := range []string{"foreign", "gap", "partial", "stale", "denied", "baseline"} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			if err := run(context.Background(), name, false, &out); !errors.Is(err, sdk.ErrFetch) || out.Len() != 0 {
				t.Fatal(err, out.String())
			}
		})
	}
}

// Alter one field in a valid page without changing query construction.
type changedPage struct {
	archive
	change func(*metricPage, []point)
}

func (f changedPage) metric(ctx context.Context, q metricQuery, token string) ([]byte, error) {
	b, err := f.archive.metric(ctx, q, token)
	if err != nil {
		return nil, err
	}
	var p metricPage
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, err
	}
	var rows []point
	if err := json.Unmarshal([]byte(p.Datapoints), &rows); err != nil {
		return nil, err
	}
	f.change(&p, rows)
	data, err := json.Marshal(rows)
	if err != nil {
		return nil, err
	}
	p.Datapoints = string(data)
	return json.Marshal(p)
}

func TestInvalidMetric(t *testing.T) {
	for name, change := range map[string]func(*metricPage, []point){
		"wrong period":    func(p *metricPage, _ []point) { p.Period = "300" },
		"repeated token":  func(p *metricPage, _ []point) { p.NextToken = "page-2" },
		"missing page":    func(p *metricPage, _ []point) { p.NextToken = "" },
		"rejected":        func(p *metricPage, _ []point) { p.Success = false },
		"foreign ip":      func(_ *metricPage, r []point) { r[0].IP = "192.0.2.99" },
		"wrong account":   func(_ *metricPage, r []point) { r[0].Account = "other" },
		"end excluded":    func(_ *metricPage, r []point) { r[0].Time = query().End.UnixMilli() },
		"duplicate":       func(_ *metricPage, r []point) { r[0].Time = r[1].Time },
		"off grid":        func(_ *metricPage, r []point) { r[0].Time++ },
		"missing average": func(_ *metricPage, r []point) { r[0].Average = nil },
		"fractional Mbps": func(_ *metricPage, r []point) { *r[0].Average++ },
	} {
		t.Run(name, func(t *testing.T) {
			p := adapter{changedPage{archive{}, change}}
			if _, err := p.Fetch(context.Background(), query()); err == nil {
				t.Fatal("invalid page accepted")
			}
		})
	}
}

func TestLogFields(t *testing.T) {
	_, l, _ := queries(query())
	data, err := (archive{}).logs(context.Background(), l)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"pool_timeouts", "p95_ms", "rtt_ms", "service", "to_s"} {
		b := bytes.ReplaceAll(data, []byte(key), []byte("other"))
		if _, err := summary(b, l); err == nil {
			t.Fatal(key)
		}
	}
}

func TestSharedAdapter(t *testing.T) {
	a := adapter{archive{}}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w, err := a.Fetch(context.Background(), query())
			if err != nil || w.Metrics["network"]["egress_mbps"] != 975 {
				t.Error("window changed")
				return
			}
			w.Metrics["network"]["egress_mbps"] = 0
		}()
	}
	wg.Wait()
}
