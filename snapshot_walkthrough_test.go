package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

// 实战 03：内置文件和普通 Reader 走同一个 load，直到 read 才应用阈值。
func TestSnapshotWalkthrough(t *testing.T) {
	s, err := example("slow")
	if err != nil {
		t.Fatal(err)
	}
	f, err := examples.Open("examples/slow.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	again, err := load(f)
	if err != nil || !reflect.DeepEqual(s, again) {
		t.Fatalf("两条输入路径应得到相同快照，err=%v", err)
	}

	window := time.Duration(s.Minutes) * time.Minute
	t.Logf("%s 前窗 %s～%s，当前 %s～%s", s.Service, s.Start.Add(-window).Format("15:04"),
		s.Start.Format("15:04"), s.Start.Format("15:04"), s.Start.Add(window).Format("15:04"))
	o, err := s.read(s.Entry)
	if err != nil || s.Entry != "api" || o.Values["p95_ms"] != 3200 || !(History{o}).has("api", "延迟升高") {
		t.Fatalf("观察结果 %+v，err=%v", o, err)
	}
	t.Logf("Snapshot.Signals[%q] = %v", s.Entry, s.Signals[s.Entry])
	t.Logf("Observation.Signals = %v", o.Signals)
}

// 只替换 db 这一组，比较相同接口异常下的三种数据状态。
func TestSnapshotEvidence(t *testing.T) {
	const tmpl = `{"service":"demo","start":"2026-01-08T14:00:00+08:00","minutes":15,"entry":"api",
	"signals":{"api":{"previous_p95_ms":120,"p95_ms":3200,"requests":10000,"errors_5xx":35}%s}}`
	for _, tc := range []struct {
		label, db        string
		missing, invalid bool
	}{
		{"测得零值", `,"db":{"in_use":0,"capacity":100,"wait_ms":0}`, false, false},
		{"整组缺失", "", true, false},
		{"缺一个字段", `,"db":{"in_use":0,"capacity":100}`, false, true},
		{"拼错但字段总数不变", `,"db":{"in_use":0,"capacity":100,"wait_m":0}`, false, true},
		{"占用超过容量", `,"db":{"in_use":101,"capacity":100,"wait_ms":0}`, false, true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			s, err := load(strings.NewReader(fmt.Sprintf(tmpl, tc.db)))
			if tc.invalid {
				if err == nil {
					t.Fatal("应在 load 拒绝")
				}
				t.Logf("load 拒绝：%v", err)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			h, err := run(context.Background(), s.plan(), s.read, nil)
			o := h.get("db")
			_, present := o.Values["wait_ms"]
			if err != nil || o.Tool != "db" || o.Missing != tc.missing || present == tc.missing || o.Values["wait_ms"] != 0 {
				t.Fatalf("db=%+v err=%v", o, err)
			}
			t.Logf("load 通过，wait_ms 存在=%t，Missing=%t，显示 %s", present, o.Missing, o.text())
		})
	}
}

// 保留原始文本，避免经 map 重新编码后丢失重复键。
func TestSnapshotJSONLayers(t *testing.T) {
	for _, tc := range []struct {
		label, raw string
		permitted  bool
	}{
		{"合法深度", `{"signals":{"host":{"cpu_pct":32}}}`, true},
		{"不同对象同名键", `{"a":{"count":1},"b":{"count":2}}`, true},
		{"同一对象重复键", `{"count":1,"count":2}`, false},
		{"空值", `{"count":null}`, false},
		{"超深", `{"a":{"b":{"c":{"d":1}}}}`, false},
		{"尾随对象", `{"count":1}{}`, false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			var dst map[string]any
			err := strictJSON([]byte(tc.raw), &dst)
			if (err == nil) != tc.permitted {
				t.Fatalf("strictJSON=%v", err)
			}
			t.Logf("strictJSON → %v", err)
		})
	}
}

func TestSnapshotByteLimit(t *testing.T) {
	raw, err := json.Marshal(sample(t, "slow"))
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{65536, 65537} {
		data := append(bytes.Clone(raw), bytes.Repeat([]byte(" "), n-len(raw))...)
		_, err := load(bytes.NewReader(data))
		if (err == nil) != (n == 65536) {
			t.Fatalf("%d 字节：%v", n, err)
		}
		t.Logf("%d 字节，load → %v", n, err)
	}
}
