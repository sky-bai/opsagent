package outcomes_test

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

	"github.com/sky-bai/opsagent/pkg/applog"
	"github.com/sky-bai/opsagent/pkg/outcomes"
)

const (
	criTime = "2026-01-08T09:00:00+08:00"
	criRow  = criTime + ` stdout F {"service":"labels","status":200,"method":"POST","route":"/orders/:id","duration_ms":120,"result_code":"OK"}`
)

func readCRI(t *testing.T, input string, opts outcomes.CRIOptions) outcomes.CRIResult {
	t.Helper()
	got, err := outcomes.ReadCRI(context.Background(), strings.NewReader(input), opts)
	if err != nil {
		t.Fatal(err)
	}
	if got.Lines != got.Matched+got.Outside+got.Filtered || got.Matched != got.Stdout+got.Stderr {
		t.Fatalf("inconsistent counts %+v", got)
	}
	return got
}

func rejectCRI(t *testing.T, r io.Reader, opts outcomes.CRIOptions) string {
	t.Helper()
	got, err := outcomes.ReadCRI(context.Background(), r, opts)
	if err == nil || got != (outcomes.CRIResult{}) || strings.Contains(err.Error(), "secret") {
		t.Fatalf("rejected input returned %+v, %v", got, err)
	}
	return err.Error()
}

func TestCRIWindowAndExactFilters(t *testing.T) {
	opts := outcomes.CRIOptions{Options: withMapping(t), Method: "POST", Route: "/orders/:id"}
	last := strings.Replace(criRow, criTime, "2026-01-08T01:00:59.999999999Z", 1)
	last = strings.Replace(last, "stdout", "stderr", 1)
	last = strings.Replace(last, `120,"result_code":"OK"`, `0,"outcome":"failure","request_id":"secret","time":"ignored"`, 1)
	outside := strings.Replace(criRow, criTime, "2026-01-08T00:59:59.999999999Z", 1)
	later := strings.Replace(criRow, criTime, "2026-01-09T01:00:00Z", 1)
	input := strings.Join([]string{
		last, outside, criRow,
		strings.Replace(criRow, "200", "503", 1),
		strings.Replace(criRow, `"OK"`, `"STOP"`, 1),
		strings.Replace(criRow, `"OK"`, `"secret"`, 1),
		strings.Replace(later, "POST", "GET", 1),
		strings.Replace(later, ":id", "secret", 1),
		strings.Replace(later, ":id", ":other", 1),
	}, "\r\n")
	got := readCRI(t, input, opts)
	start := time.Date(2026, 1, 8, 1, 0, 0, 0, time.UTC)
	rate := 1.0 / 3
	want := outcomes.CRIResult{
		Result: outcomes.Result{
			Start: start, End: start.Add(time.Minute), Lines: 9, Outside: 1, Matched: 5,
			Success: 2, Failure: 1, Cancelled: 1, Unknown: 1, Errors5xx: 1, HTTP200Failures: 1,
			Decidable: 3, FailureRate: &rate,
		},
		Filtered: 3, Stdout: 4, Stderr: 1, P50MS: 120, P95MS: 120, P99MS: 120,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"secret", "labels", "POST", "/orders", "request_id", "OK", "ignored"} {
		if strings.Contains(string(data), s) {
			t.Fatalf("unexpected field in %s", data)
		}
	}
	for _, key := range []string{`"filtered":3`, `"stdout":4`, `"stderr":1`, `"p50_ms":120`, `"p95_ms":120`, `"p99_ms":120`, `"http_200_failures":1`} {
		if !strings.Contains(string(data), key) {
			t.Fatalf("missing %s in %s", key, data)
		}
	}
	opts.End = start.Add(time.Minute)
	boundary := strings.Replace(criRow, criTime, "2026-01-08T01:01:00Z", 1)
	got = readCRI(t, boundary+"\n"+last, opts)
	if got.Matched != 1 || got.Outside != 1 || got.P99MS != 0 || got.Stderr != 1 {
		t.Fatalf("exclusive end %+v", got)
	}
	rejectCRI(t, strings.NewReader(boundary), opts)
	opts.End = time.Time{}
	opts.Route = "/"
	rejectCRI(t, strings.NewReader(input), opts)
}

func TestCRINearestRank(t *testing.T) {
	var input strings.Builder
	for i := 101; i > 0; i-- {
		fmt.Fprintln(&input, strings.Replace(criRow, "120", fmt.Sprint(i), 1))
	}
	got := readCRI(t, input.String(), outcomes.CRIOptions{Options: options()})
	if got.Matched != 101 || got.Unknown != 101 || got.FailureRate != nil || got.P50MS != 51 || got.P95MS != 96 || got.P99MS != 100 {
		t.Fatalf("%+v", got)
	}
}

func TestCRIBatch(t *testing.T) {
	opts := outcomes.CRIOptions{Options: withMapping(t), Batch: true, Route: "/orders/:id"}
	opts.Duration = 0
	latest := strings.Replace(criRow, criTime, "2026-02-10T11:25:10.123456789Z", 1)
	latest = strings.Replace(latest, "120", "86400000", 1)
	latest = strings.Replace(latest, `"OK"`, "42", 1)
	filtered := strings.Replace(criRow, ":id", ":key", 1)
	filtered = strings.Replace(filtered, criTime, "2025-01-01T00:00:00Z", 1)
	got := readCRI(t, latest+"\n"+filtered+"\n"+criRow, opts)
	start := time.Date(2026, 1, 8, 1, 0, 0, 0, time.UTC)
	end := time.Date(2026, 2, 10, 11, 25, 10, 123456790, time.UTC)
	if got.Start != start || got.End != end || got.Matched != 2 || got.Filtered != 1 || got.Outside != 0 ||
		got.Success != 1 || got.Failure != 1 || got.P50MS != 120 || got.P95MS != 86400000 || got.P99MS != 86400000 {
		t.Fatalf("%+v", got)
	}
	if got := readCRI(t, filtered, opts); got != (outcomes.CRIResult{Result: outcomes.Result{Lines: 1}, Filtered: 1}) {
		t.Fatalf("all filtered %+v", got)
	}
	if got := readCRI(t, "", opts); got != (outcomes.CRIResult{}) {
		t.Fatalf("empty batch %+v", got)
	}
	rejectCRI(t, strings.NewReader(strings.Replace(latest, "2026-02-10T11:25:10.123456789Z", "9999-12-31T23:59:59.999999999Z", 1)), opts)
}

func TestCRIRejectsInvalidRecordsEvenWhenFilteredOrOutside(t *testing.T) {
	opts := outcomes.CRIOptions{Options: options(), Route: "/orders/:id"}
	opts.End = time.Date(2026, 1, 8, 1, 1, 0, 0, time.UTC)
	outside := strings.Replace(criRow, criTime, "2026-01-09T01:00:00Z", 1)
	outside = strings.Replace(outside, "/orders/:id", "/secret", 1)
	for tag, want := range map[string]string{"P": "partial", "secret": "unknown CRI tag"} {
		bad := strings.Replace(outside, " F ", " "+tag+" ", 1)
		msg := rejectCRI(t, strings.NewReader(criRow+"\n"+bad+"\n"+criRow), opts)
		if !strings.Contains(msg, "line 2") || !strings.Contains(msg, want) {
			t.Fatalf("unexpected tag error %q", msg)
		}
	}
	replace := func(from, to string) string { return strings.Replace(outside, from, to, 1) }
	invalid := []string{
		"", "secret", "secret stdout F {}", outside + " {}", outside + "\xff", replace("stdout", "secret"),
		replace("stdout F", "stdout  F"), replace("stdout F", "stdout"), replace("2026-01-09", "2026-02-29"),
		replace("00Z", "00+24:00"), replace("00Z", "00.1234567890Z"),
		replace("labels", "secret"), replace("service", "Service"), replace("route", "path"),
		replace("method", "Method"), replace("duration_ms", "duration"), replace("status", "Status"),
		replace("200", "600"), replace("200", "200.5"), replace("POST", "post"), replace("POST", "GET secret"),
		replace(`"OK"`, `1.5`), replace(`"OK"`, `"OK","outcome":"success"`),
		replace(`"OK"`, `"OK","m\u0065thod":"GET"`),
		replace(`"OK"`, `"OK","extra":[{"secret":1,"secret":2}]`),
		replace(`"OK"`, `"OK","extra":`+strings.Repeat("[", 32)+"0"+strings.Repeat("]", 32)),
	}
	for _, ds := range []string{"-1", "86400001", "1.25", "1e2", `"120"`, "null", "true", "[]", "9223372036854775808"} {
		invalid = append(invalid, replace("120", ds))
	}
	for _, path := range []string{"", "secret", "/secret?a=1", "/secret#x", "/secret%3f", "/:9", "//secret", "/secret/../x", "/a b"} {
		invalid = append(invalid, replace("/secret", path))
	}
	for _, bad := range invalid {
		msg := rejectCRI(t, strings.NewReader(criRow+"\n"+bad+"\n"), opts)
		if !strings.Contains(msg, "line 2") {
			t.Fatalf("expected safe line number in %q", msg)
		}
	}
}

func TestCRIValidate(t *testing.T) {
	valid := outcomes.CRIOptions{Options: options(), Method: "M-SEARCH", Route: "/v1/test-1/:order_id/"}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	input := strings.Replace(criRow, "POST", valid.Method, 1)
	input = strings.Replace(input, "/orders/:id", valid.Route, 1)
	readCRI(t, input, valid)
	mismatched := withMapping(t)
	mismatched.Service = "other"
	for _, opts := range []outcomes.CRIOptions{
		{}, {Options: outcomes.Options{Service: service}}, {Options: mismatched},
		{Options: options(), Method: "secret"}, {Options: options(), Route: "/?secret"},
		{Options: options(), Batch: true},
		{Options: outcomes.Options{Service: service, End: time.Unix(1, 0)}, Batch: true},
		{Options: outcomes.Options{Service: service, Duration: time.Minute, End: time.Date(1, 1, 1, 0, 0, 15, 0, time.UTC)}},
	} {
		if err := opts.Validate(); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("invalid options %+v returned %v", opts, err)
		}
		rejectCRI(t, strings.NewReader(""), opts)
	}
}

func TestCRILimitsAndCancellation(t *testing.T) {
	opts := outcomes.CRIOptions{Options: options()}
	line := criRow + strings.Repeat(" ", applog.MaxLineBytes-len(criRow)-1)
	export := strings.Repeat(line+"\n", applog.MaxBytes/applog.MaxLineBytes)
	readCRI(t, export, opts)
	for _, r := range []io.Reader{
		nil, strings.NewReader(""), strings.NewReader(line + " "), strings.NewReader(export + " "),
		io.MultiReader(strings.NewReader(criRow+"\n"), iotest.ErrReader(errors.New("secret"))),
	} {
		rejectCRI(t, r, opts)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := io.MultiReader(strings.NewReader(criRow+"\n"), cancelReader{cancel})
	for range 2 {
		if got, err := outcomes.ReadCRI(ctx, r, opts); !errors.Is(err, context.Canceled) || got != (outcomes.CRIResult{}) {
			t.Fatalf("cancelled returned %+v, %v", got, err)
		}
	}
}

type cancelReader struct{ cancel context.CancelFunc }

func (r cancelReader) Read([]byte) (int, error) {
	r.cancel()
	return 0, io.EOF
}
