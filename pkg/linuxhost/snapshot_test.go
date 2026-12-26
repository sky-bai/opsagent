package linuxhost

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

const valid = `{"service":"api","start":"2026-05-10T00:00:00+08:00","end":"2026-05-09T16:00:00.100Z","cpu_pct":0,"memory_pct":100}`

func TestRead(t *testing.T) {
	s, err := Read(context.Background(), strings.NewReader(valid+strings.Repeat(" ", MaxBytes-len(valid))), "api")
	if err != nil || s.Service != "api" || s.End.Sub(s.Start) != MinInterval || s.Start.Location() != time.UTC ||
		s.End.Location() != time.UTC || s.CPUPercent != 0 || s.MemoryPercent != 100 {
		t.Fatalf("got %+v (%v)", s, err)
	}
	signals := s.Signals()
	if len(signals) != 1 || len(signals["host"]) != 2 || signals["host"]["memory_pct"] != 100 || signals["host"]["cpu_pct"] != 0 {
		t.Fatal("unexpected metrics")
	}
	signals["host"]["cpu_pct"] = 75
	if s.Signals()["host"]["cpu_pct"] != 0 {
		t.Fatal("mutated original")
	}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := Read(context.Background(), strings.NewReader(string(raw)), "api"); err != nil || s != r {
		t.Fatal("snapshot did not round trip")
	}
}

func TestRejectBadSnapshot(t *testing.T) {
	change := func(from, to string) string { return strings.Replace(valid, from, to, 1) }
	for i, data := range []string{
		"", "[]", "{", "null", valid + valid, valid + " private", valid + strings.Repeat(" ", MaxBytes-len(valid)+1),
		valid[:len(valid)-1], change("api", "private"), change(`"api"`, "null"),
		change("cpu_pct", "CPU_pct"), change("cpu_pct", "private"), change(`,"cpu_pct":0`, ""),
		change(`"cpu_pct":0`, `"cpu_pct":0,"cpu_\u0070ct":0`),
		change("100}", "101}"), change("100}", "-1}"), change("100}", "null}"), change("100}", "10.0}"),
		change("100}", `"42"}`), change("100}", "{}"), change("100}", "}"),
		change("+08:00", ""), change("+08:00", "+24:00"), change("05-10", "02-30"),
		change("00.100Z", "00.099Z"), change("00.100Z", "00.000Z"),
		change("16:00:00.100Z", "16:01:00.001Z"), change("16:00:00.100Z", "15:59:59Z"),
		change("00.100Z", "00.1234567899Z"), change("00.100Z", "00,100Z"),
	} {
		s, err := Read(context.Background(), strings.NewReader(data), "api")
		if err == nil || s != (SampleResult{}) || strings.Contains(err.Error(), "private") {
			t.Fatalf("invalid input %d accepted or leaked", i)
		}
	}
}

type cancelReader struct{ cancel context.CancelFunc }

func (c cancelReader) Read([]byte) (int, error) { c.cancel(); return 0, io.EOF }

func TestReadGuardrails(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for _, r := range []io.Reader{cancelReader{cancel}, strings.NewReader(valid)} {
		if _, err := Read(ctx, r, "api"); !errors.Is(err, context.Canceled) {
			t.Fatal("expected canceled read")
		}
	}
	for _, r := range []io.Reader{nil, iotest.ErrReader(errors.New("private"))} {
		if _, err := Read(context.Background(), r, "api"); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal("expected safe read failure")
		}
	}
	if _, err := Read(context.Background(), strings.NewReader(valid), "bad service"); err == nil {
		t.Fatal("expected invalid service")
	}
}
