package app

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestFleetObservationsBoundary(t *testing.T) {
	const ex = "../../examples/fleet/"
	inv := fleetFile(t, `{"schema":1,"start":"2026-01-01T00:00:00Z","end":"2026-01-01T00:15:00Z","ready":["unit-secret","another"],"mappings":[{"identity":"unit-secret","service":"orders","kind":"container"},{"identity":"unit-secret","service":"catalog","kind":"direct"}]}`)
	req := fleetFile(t, `{"schema":1,"start":"2026-01-01T00:10:00Z","end":"2026-01-01T00:15:00Z",
 "policies":[{"service":"catalog","success_codes":[0]}],
 "requests":[{"service":"catalog","id":"hidden-id","start_ms":8,"end_ms":8,"http_status":200,"business_code":86753},
 {"service":"orders","id":"q1","start_ms":0,"end_ms":2000,"precision_ms":1000,"http_status":503},
 {"service":"orders","id":"q2","start_ms":100,"end_ms":100,"http_status":502}],
 "events":[{"service":"orders","id":"q1","start_ms":1999,"end_ms":1999,"kind":"redis","signal":"error"},
 {"service":"orders","id":"q2","start_ms":100,"end_ms":100,"kind":"mysql","signal":"error"}]}`)
	args := []string{"fleet", "--file", ex + "windows.json", "--requests", req, "--inventory", inv, "--evidence", ex + "evidence.json", "--review", "preview", "--repair"}
	var out bytes.Buffer
	if err := Run(context.Background(), args, &out); err != nil {
		t.Fatal(err)
	}
	var r fleetReport
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Outcomes) != 2 || r.Outcomes[0].ZeroDuration != 1 || r.Outcomes[0].BusinessFailures2xx != 1 || r.Outcomes[1].HTTPFailures != 2 {
		t.Fatal(r.Outcomes)
	}
	if r.RequestChecks[0].Unlinked != 1 || r.RequestChecks[1].Failed != 1 || r.RequestChecks[1].PrecisionLimitedInside != 1 || r.RequestChecks[1].FailedMatched != 0 {
		t.Fatal(r.RequestChecks)
	}
	business := false
	for _, v := range r.Repairs {
		if v.Status != "collect_evidence" {
			t.Fatal(v)
		}
		if v.Kind == "business" && v.Service == "catalog" {
			business = true
		}
	}
	if !business {
		t.Fatal(r.Repairs)
	}
	preview := r.Investigation.Hypothesis.Preview
	var p struct {
		Observations fleetObservationCounts `json:"observations"`
	}
	if len(preview) != 2 || json.Unmarshal([]byte(preview[1].Content), &p) != nil {
		t.Fatal(preview)
	}
	o := p.Observations
	if o.Ready == nil || *o.Ready != 2 || o.CoveredAny == nil || *o.CoveredAny != 1 || o.PrecisionLimited != 1 || o.BusinessFailures != 1 || o.Sampled != 3 {
		t.Fatal(o)
	}
	for _, msg := range preview {
		for _, secret := range []string{"86753", "unit-secret", "hidden-id", "catalog", "orders", "http_status", "start_ms", "precision_ms"} {
			if strings.Contains(msg.Content, secret) {
				t.Fatal(secret)
			}
		}
	}
	out.Reset()
	if err := Run(context.Background(), append(args, "--format", "text"), &out); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"精度受限 1", "2xx 业务失败 1", "零耗时 1", "就绪身份 2"} {
		if !strings.Contains(out.String(), v) {
			t.Fatal(v)
		}
	}
}
