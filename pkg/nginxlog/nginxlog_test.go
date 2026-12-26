package nginxlog_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/sky-bai/opsagent/pkg/nginxlog"
	"github.com/sky-bai/opsagent/pkg/sdk"
)

func options() nginxlog.Options {
	return nginxlog.Options{Service: "orders", Route: "/orders/:id", Method: "GET", Duration: time.Minute}
}

const (
	before = `{"time_iso8601":"2026-01-09T00:00:00+08:00","request_method":"GET","uri":"/orders/secret?token=private","status":200,"request_time":0.120,"remote_addr":"192.0.2.4"}`
	after  = `{"time_iso8601":"2026-01-08T16:01:59Z","request_method":"GET","uri":"/orders/secret","status":"503","request_time":"1.001"}`
	first  = `192.0.2.4 - - [09/Jan/2026:00:00:00 +0800] "GET /orders/secret?token=private HTTP/1.1" 200 123 "-" "client secret" 0.120`
	last   = `2001:db8::1 - - [08/Jan/2026:16:01:59 +0000] "GET /orders/secret HTTP/2.0" 503 0 "https://example.org/?token=private" "client secret" 1.001`
)

func TestEquivalentFormats(t *testing.T) {
	// Last matching timestamp, not file order, determines the exclusive end.
	wantEnd := time.Date(2026, 1, 8, 16, 2, 0, 0, time.UTC)
	want := nginxlog.Result{Lines: 2,
		Previous: nginxlog.Window{Start: wantEnd.Add(-2 * time.Minute), End: wantEnd.Add(-time.Minute), Requests: 1, P50MS: 120, P95MS: 120, P99MS: 120},
		Current:  nginxlog.Window{Start: wantEnd.Add(-time.Minute), End: wantEnd, Requests: 1, Errors5xx: 1, P50MS: 1001, P95MS: 1001, P99MS: 1001},
	}
	for _, tc := range []struct{ format, input string }{
		{"", after + "\r\n" + before}, {"auto", last + "\n" + first + "\n"},
		{"json", before + "\n" + after}, {"combined", first + "\n" + last},
	} {
		o := options()
		o.Format = tc.format
		got, err := nginxlog.Read(context.Background(), iotest.OneByteReader(strings.NewReader(tc.input)), o)
		if err != nil || got != want {
			t.Fatalf("%s: got %+v, err=%v", tc.format, got, err)
		}
	}
	snapshot := sdk.Snapshot{Service: options().Service, Entry: "api", Start: want.Current.Start, Minutes: 1, Signals: want.Signals()}
	rep, err := sdk.New().Diagnose(context.Background(), snapshot)
	if err != nil || len(rep.Evidence) == 0 || rep.Evidence[0].Tool != "api" || !reflect.DeepEqual(rep.Evidence[0].Values, map[string]int{"previous_p95_ms": 120, "p95_ms": 1001, "requests": 1, "errors_5xx": 1}) || len(rep.Missing) == 0 {
		t.Fatalf("snapshot incompatible: %+v, err=%v", rep, err)
	}
	raw, err := json.Marshal([]any{want, snapshot, rep})
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"secret", "private", "192.0.2.4", "example.org", "2001:db8", "/orders/"} {
		if strings.Contains(string(raw), marker) {
			t.Fatal("raw input in aggregates")
		}
	}
}

func TestExplicitBoundariesAndFilters(t *testing.T) {
	o := options()
	o.End = time.Date(2026, 1, 9, 0, 2, 0, 0, time.FixedZone("local", 8*3600))
	replace := func(text, old, new string) string { return strings.Replace(text, old, new, 1) }
	lines := []string{
		replace(after, "16:01:59", "15:59:59"), // before both windows
		before,                                 // exactly at the previous start
		replace(after, "16:01:59", "16:01:00"), // exactly at the current start
		replace(after, "16:01:59", "16:02:00"), // exactly at the exclusive end
		replace(after, "GET", "POST"),
		replace(after, "/orders/secret", "/orders/"),
		replace(after, "/orders/secret", "/orders/secret/items"),
		replace(after, "/orders/secret", "/payments/secret"),
		replace(after, "16:01:59", "23:00:00"),
	}
	got, err := nginxlog.Read(context.Background(), strings.NewReader(strings.Join(lines, "\n")), o)
	if err != nil || got.Lines != 9 || got.Outside != 3 || got.Filtered != 4 || got.Previous.Requests != 1 || got.Current.Requests != 1 || got.Current.Errors5xx != 1 || got.Current.End != o.End.UTC() {
		t.Fatalf("got %+v, err=%v", got, err)
	}
	o.End = time.Time{}
	got, err = nginxlog.Read(context.Background(), strings.NewReader(before+"\n"+after+"\n"+replace(lines[8], "GET", "POST")), o)
	if err != nil || got.Filtered != 1 || got.Current.End.Hour() != 16 {
		t.Fatalf("filtered traffic changed the window: %+v, err=%v", got, err)
	}
}

func TestNearestRankAndStatusBoundaries(t *testing.T) {
	var buf strings.Builder
	fmt.Fprintln(&buf, strings.Replace(before, "0.120", "0.000", 1))
	for i := 20; i > 0; i-- {
		code := 499
		if i == 1 {
			code = 500
		}
		if i == 20 {
			code = 599
		}
		fmt.Fprintln(&buf, strings.NewReplacer("503", fmt.Sprint(code), "1.001", fmt.Sprintf("0.%03d", i)).Replace(after))
	}
	o := options()
	o.Method, o.Route = "", ""
	got, err := nginxlog.Read(context.Background(), strings.NewReader(buf.String()), o)
	if err != nil || got.Previous.P50MS != 0 || got.Previous.P95MS != 0 || got.Previous.P99MS != 0 ||
		got.Current.P50MS != 10 || got.Current.P95MS != 19 || got.Current.P99MS != 20 ||
		got.Current.Requests != 20 || got.Current.Errors5xx != 2 {
		t.Fatalf("got %+v, err=%v", got, err)
	}
}

func TestNearestRankAfterRouteFilter(t *testing.T) {
	// Use 100 and 101 requests to exercise exact and fractional ranks.
	var buf strings.Builder
	for i := 100; i >= 1; i-- {
		fmt.Fprintln(&buf, strings.Replace(before, "0.120", fmt.Sprintf("0.%03d", i), 1))
	}
	for i := 201; i >= 101; i-- {
		fmt.Fprintln(&buf, strings.Replace(after, "1.001", fmt.Sprintf("0.%03d", i), 1))
	}
	fmt.Fprintln(&buf, strings.Replace(before, "/orders/", "/payments/", 1))
	fmt.Fprintln(&buf, strings.Replace(after, "/orders/", "/payments/", 1))

	got, err := nginxlog.Read(context.Background(), strings.NewReader(buf.String()), options())
	if err != nil {
		t.Fatal(err)
	}
	prev, cur := got.Previous, got.Current
	if got.Filtered != 2 || prev.Requests != 100 || cur.Requests != 101 ||
		prev.P50MS != 50 || prev.P95MS != 95 || prev.P99MS != 99 ||
		cur.P50MS != 151 || cur.P95MS != 196 || cur.P99MS != 200 {
		t.Fatalf("unexpected filtered windows: %+v", got)
	}
	want := map[string]map[string]int{"api": {
		"previous_p95_ms": 95, "p95_ms": 196, "requests": 101, "errors_5xx": 101,
	}}
	if signals := got.Signals(); !reflect.DeepEqual(signals, want) {
		t.Fatalf("unexpected SDK signals: %+v", signals)
	}
}

func reject(t *testing.T, in io.Reader, o nginxlog.Options, msg string) {
	t.Helper()
	result, err := nginxlog.Read(context.Background(), in, o)
	if result != (nginxlog.Result{}) || err == nil || !strings.Contains(err.Error(), msg) || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "private") {
		t.Fatalf("wanted safe failure containing %q, got %+v, err=%v", msg, result, err)
	}
}

func TestRejectsIncompleteOrMalformedExports(t *testing.T) {
	ok := before + "\n" + after + "\n"
	for _, tc := range []struct{ data, msg string }{
		{"", "no matching"}, {before, "both windows"}, {before + "\n" + last, "line 2"},
		{first + "\n" + strings.TrimSuffix(last, " 1.001"), "standard combined"},
		{ok + strings.Replace(after, "request_time", "other", 1), "request_time"},
		{ok + strings.Replace(after, `"503"`, `"503","status":500`, 1), "line 3"},
		{ok + after + after, "line 3"}, {ok + "secret", "line 3"},
		{ok + strings.Replace(after, "16:01:59Z", "16:01:59+24:00", 1), "line 3"},
		{ok + strings.Replace(after, "/orders/secret", "/secret/%xx", 1), "line 3"},
		{ok + strings.Replace(after, "503", "600", 1), "line 3"},
		{ok + strings.Replace(after, "503", "099", 1), "line 3"},
		{ok + strings.Replace(after, "1.001", "-1", 1), "request_time"},
		{ok + strings.Replace(after, "1.001", "0.0001", 1), "request_time"},
		{ok + strings.Replace(after, "1.001", "86400.001", 1), "request_time"},
		{ok + strings.Repeat("x", nginxlog.MaxLineBytes), "limit"},
	} {
		reject(t, strings.NewReader(tc.data), options(), tc.msg)
	}
	reject(t, io.MultiReader(strings.NewReader(ok), iotest.ErrReader(errors.New("secret"))), options(), "read failed")
}

func TestExportSizeAndCancellation(t *testing.T) {
	// Large, valid records keep this test independent of line-count limits.
	pad := func(s string) string { return s + strings.Repeat(" ", 8191-len(s)) + "\n" }
	full := pad(before) + strings.Repeat(pad(after), nginxlog.MaxBytes/8192-1)
	got, err := nginxlog.Read(context.Background(), strings.NewReader(full), options())
	if err != nil || got.Lines != nginxlog.MaxBytes/8192 {
		t.Fatalf("at limit: %+v, %v", got, err)
	}
	reject(t, strings.NewReader(full+"\n"), options(), "limit")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := nginxlog.Read(ctx, strings.NewReader(full), options()); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}

func TestInvalidOptions(t *testing.T) {
	for _, change := range []func(*nginxlog.Options){
		func(o *nginxlog.Options) { o.Service = "secret value" },
		func(o *nginxlog.Options) { o.Method = "lowercase" },
		func(o *nginxlog.Options) { o.Route = "secret" },
		func(o *nginxlog.Options) { o.Route = "/orders/:id?token=secret" },
		func(o *nginxlog.Options) { o.Duration = 0 },
		func(o *nginxlog.Options) { o.Duration = 90 * time.Second },
		func(o *nginxlog.Options) { o.Duration = 25 * time.Hour },
		func(o *nginxlog.Options) { o.End = time.Unix(1000, 1) },
		func(o *nginxlog.Options) { o.Format = "secret" },
	} {
		o := options()
		change(&o)
		reject(t, strings.NewReader(before+"\n"+after), o, "nginx:")
	}
}

// Seed both accepted formats and a malformed record. Exercise the same strict
// read path as the CLI. Failed reads must not expose partially parsed metrics.
func FuzzRead(f *testing.F) {
	f.Add(before + "\n" + after)
	f.Add(first + "\n" + last)
	f.Add(before + "\n" + after + "\n{")
	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > nginxlog.MaxLineBytes*3 {
			t.Skip()
		}
		got, err := nginxlog.Read(context.Background(), strings.NewReader(input), options())
		if err != nil {
			if got != (nginxlog.Result{}) {
				t.Fatal("partial result on error")
			}
			return
		}
		if got.Filtered+got.Outside+got.Previous.Requests+got.Current.Requests != got.Lines || got.Previous.End != got.Current.Start {
			t.Fatal("window accounting")
		}
		for _, w := range []nginxlog.Window{got.Previous, got.Current} {
			if w.Requests < 1 || w.Errors5xx > w.Requests || w.End.Sub(w.Start) != options().Duration ||
				w.P50MS < 0 || w.P50MS > w.P95MS || w.P95MS > w.P99MS || w.P99MS > 86_400_000 {
				t.Fatal("invalid window")
			}
		}
	})
}
