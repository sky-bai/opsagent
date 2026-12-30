package app

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBurstCallerPurpose(t *testing.T) {
	raw := `{"code_locations":true,"function_purposes":[{"service":"api","file":"orders/query.go","revision":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","function":"List","purpose_zh":"查询用户的订单列表"}]}`
	var cfg burstConfig
	if err := decodeLocalDocument([]byte(raw), &cfg, 6, false); err != nil {
		t.Fatal(err)
	}
	labels, ok := cfg.purposeMap([]string{"api"})
	if !ok {
		t.Fatal("valid purpose rejected")
	}
	l := fleetLocation{fleetFrame: fleetFrame{"api", "orders/query.go", 12, strings.Repeat("a", 40)}, Function: "List", Status: "tag_candidate"}
	label := labels.lookup(l)
	c := &burstCallers{Sites: []burstCaller{{Location: l, Purpose: label, Caller: "orders/query.go:12"}}}
	out, _ := json.Marshal(c)
	if label != "查询用户的订单列表" || !strings.Contains(c.text(), "候选函数 List（查询用户的订单列表）") || !strings.Contains(string(out), `"purpose_zh":"查询用户的订单列表"`) {
		t.Fatal("missing local purpose")
	}
	l.Status = "revision_matched"
	if labels.lookup(l) != label {
		t.Fatal("verified build omitted")
	}
	for _, change := range []func(*fleetLocation){
		func(v *fleetLocation) { v.Revision = strings.Repeat("b", 40) },
		func(v *fleetLocation) { v.Service = "worker" },
		func(v *fleetLocation) { v.File = "other/query.go" },
		func(v *fleetLocation) { v.Function = "Get" },
		func(v *fleetLocation) { v.Status = "frame_only" },
	} {
		other := l
		change(&other)
		if labels.lookup(other) != "" {
			t.Fatal("used unrelated purpose")
		}
	}
	for _, bad := range []string{"", "unverified", "订单\n读取", "订单[链接]", strings.Repeat("订", 97)} {
		cfg.Purposes[0].Label = bad
		if _, ok := cfg.purposeMap([]string{"api"}); ok {
			t.Fatal("invalid description accepted")
		}
	}
	cfg.Purposes[0].Label = label
	cfg.Purposes = append(cfg.Purposes, cfg.Purposes[0])
	if _, ok := cfg.purposeMap([]string{"api"}); ok {
		t.Fatal("duplicate label")
	}
}
