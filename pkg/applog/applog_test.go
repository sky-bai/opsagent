package applog_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/sky-bai/opsagent/pkg/applog"
)

const (
	service = "orders-api"
	row     = `{"time":"2026-01-08T09:00:00+08:00","service":"orders-api","event":"pool_timeout"}`
	extra   = `{"time":"2026-01-08T01:00:59.999999999Z","event":"other","service":"orders-api","msg":"pool_timeout","Authorization":"dummy-secret","db":{"password":"dummy-secret","details":[null,1,{"event":"consumer_error"}]}}`
)

func options() applog.Options {
	return applog.Options{Service: service, Duration: time.Minute}
}

func TestWindowAndProjection(t *testing.T) {
	// End is inferred from the latest timestamp, even if it is the first line.
	input := strings.Join([]string{
		extra, row,
		strings.Replace(row, "pool_timeout", "consumer_error", 1),
		strings.Replace(row, "pool_timeout", "upstream_error", 1),
		strings.Replace(row, "09:00:00", "08:59:59.999", 1),
	}, "\r\n")
	ctx := context.Background()
	got, err := applog.Read(ctx, strings.NewReader(input), options())
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 1, 8, 1, 0, 0, 0, time.UTC)
	want := applog.Result{Start: start, End: start.Add(time.Minute), Lines: 5, Outside: 1, Matched: 4, Other: 1, PoolTimeouts: 1, UpstreamErrors: 1, ConsumerErrors: 1}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	signals := got.Signals()
	if !reflect.DeepEqual(signals, map[string]map[string]int{"logs": {"pool_timeouts": 1, "upstream_errors": 1, "consumer_errors": 1}}) {
		t.Fatal(signals)
	}
	signals["logs"]["pool_timeouts"] = 8
	if got.Signals()["logs"]["pool_timeouts"] != 1 {
		t.Fatal("mutated signals")
	}
	var buf bytes.Buffer
	if err := applog.Project(ctx, strings.NewReader(input), service, &buf); err != nil {
		t.Fatal(err)
	}
	if first := strings.Split(buf.String(), "\n")[0]; first != `{"time":"2026-01-08T01:00:59.999999999Z","service":"orders-api","event":"other"}` || strings.Contains(buf.String(), "secret") {
		t.Fatalf("invalid projection: %q", first)
	}
	again, err := applog.Read(ctx, &buf, options())
	if err != nil || again != want {
		t.Fatalf("round trip %+v %v", again, err)
	}
}

func TestExplicitHalfOpenWindow(t *testing.T) {
	o := options()
	o.End = time.Date(2026, 1, 8, 9, 1, 0, 0, time.FixedZone("lab", 8*60*60))
	input := row + "\n" + strings.Replace(row, "09:00:00", "09:01:00", 1)
	got, err := applog.Read(context.Background(), strings.NewReader(input), o)
	if err != nil || got.Matched != 1 || got.Outside != 1 || got.End != o.End.UTC() {
		t.Fatalf("%+v %v", got, err)
	}
	o.End = o.End.Add(time.Hour)
	if got, err := applog.Read(context.Background(), strings.NewReader(input), o); err == nil || got != (applog.Result{}) {
		t.Fatalf("empty window accepted: %+v", got)
	}
}

func reject(t *testing.T, bad string) {
	t.Helper()
	ctx := context.Background()
	in := row + "\n" + bad + "\n"
	got, err := applog.Read(ctx, strings.NewReader(in), options())
	if got != (applog.Result{}) || err == nil || strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("bad input returned %+v, %v", got, err)
	}
	var buf bytes.Buffer
	err = applog.Project(ctx, strings.NewReader(in), service, &buf)
	if err == nil || strings.Contains(err.Error(), "secret") || buf.Len() != 0 {
		t.Fatalf("unsafe output: %v, length %d", err, buf.Len())
	}
}

func TestRejectAmbiguousRecords(t *testing.T) {
	for _, bad := range []string{"", "null", "[]", "{", row + " {}", row + " secret",
		strings.Replace(row, service, "secret", 1),
		strings.Replace(row, "pool_timeout", "unknown-secret", 1),
		strings.Replace(row, `"pool_timeout"`, "null", 1),
		strings.Replace(row, `"pool_timeout"`, "{}", 1),
		strings.Replace(row, `"orders-api"`, "123", 1),
		strings.Replace(row, `"event"`, `"msg"`, 1),
		strings.Replace(row, "+08:00", "", 1),
		strings.Replace(row, "+08:00", "+24:00", 1),
		strings.Replace(row, "+08:00", ".1234567890Z", 1),
		strings.Replace(row, "01-08", "02-30", 1),
		strings.Replace(row, "time", "Time", 1),
		strings.Replace(row, "time", "\xff", 1),
		strings.TrimSuffix(row, "}") + `,"e\u0076ent":"other"}`,
		strings.TrimSuffix(row, "}") + `,"extra":[{"secret":1,"secret":2}]}`,
		strings.TrimSuffix(row, "}") + `,"extra":` + strings.Repeat("[", 32) + "0" + strings.Repeat("]", 32) + "}",
	} {
		reject(t, bad)
	}
}

func TestOptionsAndLimits(t *testing.T) {
	ctx := context.Background()
	for _, o := range []applog.Options{
		{Service: "bad label", Duration: time.Minute}, {Duration: time.Minute},
		{Service: service, Duration: time.Second}, {Service: service, Duration: 61 * time.Second}, {Service: service, Duration: 25 * time.Hour},
		{Service: service, Duration: time.Minute, End: time.Date(1, 1, 1, 0, 0, 2, 0, time.UTC)},
	} {
		if _, err := applog.Read(ctx, strings.NewReader(row), o); err == nil {
			t.Fatal("accepted invalid options")
		}
	}
	fullLine := row + strings.Repeat(" ", applog.MaxLineBytes-len(row)-1)
	fullExport := strings.Repeat(fullLine+"\n", applog.MaxBytes/applog.MaxLineBytes)
	if _, err := applog.Read(ctx, strings.NewReader(fullExport), options()); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("secret")
	for _, r := range []io.Reader{nil, strings.NewReader(""), strings.NewReader(fullLine + " "), strings.NewReader(fullExport + " "), io.MultiReader(strings.NewReader(row+"\n"), iotest.ErrReader(failure))} {
		var out bytes.Buffer
		err := applog.Project(ctx, r, service, &out)
		if err == nil || out.Len() != 0 || strings.Contains(err.Error(), "secret") {
			t.Fatalf("input limit: %v", err)
		}
	}
	if err := applog.Project(ctx, strings.NewReader(row), service, nil); err == nil {
		t.Fatal("nil output")
	}
	if err := applog.Project(ctx, strings.NewReader(row), service, failWriter{}); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal("writer failure")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := applog.Read(canceled, strings.NewReader(row), options()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("secret") }

func FuzzProjection(f *testing.F) {
	f.Add(row)
	f.Add(extra)
	f.Add(row + "\n" + extra)
	f.Add(strings.TrimSuffix(row, "}"))
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > applog.MaxLineBytes*2 {
			t.Skip()
		}
		var out bytes.Buffer
		if err := applog.Project(context.Background(), strings.NewReader(s), service, &out); err != nil {
			if out.Len() != 0 {
				t.Fatal("partial projection")
			}
			return
		}
		var next bytes.Buffer
		if err := applog.Project(context.Background(), bytes.NewReader(out.Bytes()), service, &next); err != nil || !bytes.Equal(out.Bytes(), next.Bytes()) {
			t.Fatal("projection not idempotent")
		}
	})
}
