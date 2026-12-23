package app

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func previewCase(t *testing.T, name, prefix string) contextPreview {
	t.Helper()
	var out bytes.Buffer
	if err := Run(context.Background(), []string{"-case", name, "-after", prefix, "-context"}, &out); err != nil {
		t.Fatal(err)
	}
	var view contextPreview
	dec := json.NewDecoder(bytes.NewReader(out.Bytes()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&view); err != nil || view.Tools == nil {
		t.Fatal(err, out.String())
	}
	return view
}

func TestContextPreview(t *testing.T) {
	for _, tc := range []struct {
		name, prefix string
		tools        []string
	}{
		{"slow", "api,logs", []string{"host", "db", "sql"}},
		{"slow", "api,logs,db", []string{"host", "sql"}},
		{"mysql-lock", "api,logs", []string{"host", "db", "sql"}},
		{"mysql-lock", "api,logs,db", []string{"host", "sql", "mysql"}},
		{"errors", "api,logs", []string{"host", "network"}},
		{"network", "network", []string{"host"}},
		{"quiet", "api", []string{}},
	} {
		view := previewCase(t, tc.name, tc.prefix)
		var read, available []string
		for _, o := range view.Observations {
			read = append(read, o.Tool)
		}
		for _, d := range view.Tools {
			available = append(available, d.Name)
			if d.Description == "" || len(d.Returns) == 0 {
				t.Fatal(d)
			}
		}
		if strings.Join(read, ",") != tc.prefix || !slices.Equal(available, tc.tools) {
			t.Fatal(tc.name, read, available)
		}
	}
	view := previewCase(t, "slow", "api,logs")
	db := view.Tools[1]
	if !slices.Equal(db.Returns, []outputField{{"in_use", "占用连接", ""}, {"capacity", "连接上限", ""}, {"wait_ms", "获取连接 P95", "ms"}}) || view.Observations[1].Values["pool_timeouts"] != 86 {
		t.Fatal(view)
	}
	missing := previewCase(t, "missing", "api,logs").Observations[1]
	zero := previewCase(t, "mysql-lock", "api,logs").Observations[1]
	if n, ok := zero.Values["pool_timeouts"]; !missing.Missing || missing.Values != nil || zero.Missing || !ok || n != 0 {
		t.Fatal(missing, zero)
	}
}

// 只改变未读指标和服务名。读 db 之前两份上下文应逐字节一致，读完后应能区分。
func TestContextEvidenceBoundary(t *testing.T) {
	a, b := sample(t, "slow"), sample(t, "slow")
	b.Service = "hidden-service"
	b.Signals["db"] = map[string]int{"capacity": 100, "in_use": 12, "wait_ms": 8}
	b.Signals["sql"]["max_ms"] = 9876
	render := func(s Snapshot, prefix string) []byte {
		t.Helper()
		step, err := replayNext(context.Background(), s, strings.Split(prefix, ","), nil)
		if err != nil {
			t.Fatal(err)
		}
		v, err := s.registry.previewContext(step.Observations, step.Allowed)
		if err != nil {
			t.Fatal(err)
		}
		body, err := json.Marshal(v)
		if err != nil || bytes.Contains(body, []byte(s.Service)) || bytes.Contains(body, []byte("9876")) {
			t.Fatal(err, string(body))
		}
		return body
	}
	if !bytes.Equal(render(a, "api,logs"), render(b, "api,logs")) {
		t.Fatal("未读指标改变了预览")
	}
	if bytes.Equal(render(a, "api,logs,db"), render(b, "api,logs,db")) {
		t.Fatal("未呈现新证据")
	}
}

func TestContextRegistry(t *testing.T) {
	reg, err := NewRegistry(append(builtinTools(), diskSpaceTool{})...)
	if err != nil {
		t.Fatal(err)
	}
	view, err := reg.previewContext(nil, []string{"diskspace"})
	if err != nil || len(view.Tools) != 1 || !slices.Equal(view.Tools[0].Returns, []outputField{{"used_pct", "空间使用率", "%"}}) {
		t.Fatal(view, err)
	}
	if _, err := reg.previewContext(nil, []string{"unknown"}); err == nil {
		t.Fatal("未拒绝未知工具")
	}
}

func TestContextScope(t *testing.T) {
	for _, args := range [][]string{
		{}, {"-serve"}, {"-after", "api", "-file", exampleDir + "slow.json"},
		{"-after", "api", "-model", "demo"}, {"-after", "api", "-prompt", "A"},
		{"-after", "api", "-tool", "db"}, {"-after", "api,api"}, {"-after", "api,mysql"}, {"-after", "logs"},
	} {
		var out bytes.Buffer
		if err := Run(context.Background(), append([]string{"-context"}, args...), &out); err == nil || out.Len() != 0 {
			t.Fatal(args, out.String())
		}
	}
}
