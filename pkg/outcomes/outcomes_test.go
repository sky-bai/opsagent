package outcomes_test

import (
	"context"
	"encoding/json"
	"errors"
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
	service = "labels"
	prefix  = `{"time":"2026-01-08T09:00:00+08:00","service":"labels","status":`
	row     = prefix + `200}`
	mapping = `{"service":"labels","codes":{"OK":"success","REJECT":"failure","STOP":"cancelled","WAIT":"unknown","42":"failure","-7":"success","9007199254740993":"success"}}`
)

func options() outcomes.Options {
	return outcomes.Options{Service: service, Duration: time.Minute}
}

func withMapping(t *testing.T) outcomes.Options {
	t.Helper()
	opts := options()
	m, err := outcomes.ReadMapping(strings.NewReader(mapping), service)
	if err != nil {
		t.Fatal(err)
	}
	opts.Mapping = m
	return opts
}

func TestMixedOutcomes(t *testing.T) {
	input := strings.Join([]string{
		strings.Replace(prefix, "09:00:00", "09:00:59.999999999", 1) + `500,"outcome":"success"}`,
		prefix + `200,"outcome":"failure"}`,
		prefix + `201,"outcome":"failure"}`,
		prefix + `200,"result_code":"REJECT"}`,
		prefix + `100,"result_code":"OK"}`,
		prefix + `599,"result_code":"STOP"}`,
		prefix + `200,"result_code":"WAIT"}`,
		prefix + `503,"result_code":"secret"}`,
		prefix + `200,"outcome":"cancelled"}`,
		prefix + `200,"outcome":"unknown"}`,
		prefix + `200,"body":[{"outcome":"failure","message":"secret"}]}`,
		strings.Replace(prefix, "09:00:00", "08:59:59.999", 1) + `500,"outcome":"failure"}`,
	}, "\r\n")
	got, err := outcomes.Read(context.Background(), strings.NewReader(input), withMapping(t))
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 1, 8, 1, 0, 0, 0, time.UTC)
	rate := 0.6
	want := outcomes.Result{
		Start: start, End: start.Add(time.Minute), Lines: 12, Outside: 1, Matched: 11,
		Success: 2, Failure: 3, Cancelled: 2, Unknown: 4, Errors5xx: 3, HTTP200Failures: 2, Decidable: 5, FailureRate: &rate,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	out, err := json.Marshal(got)
	if err != nil || strings.Contains(string(out), "secret") || !strings.Contains(string(out), `"http_200_failures":2`) || !strings.Contains(string(out), `"failure_rate":0.6`) {
		t.Fatalf("output %s, %v", out, err)
	}
}

func TestNumericCodesMatchExactText(t *testing.T) {
	input := strings.Join([]string{
		prefix + `200,"result_code":42}`,
		prefix + `200,"result_code":"42"}`,
		prefix + `200,"result_code":"042"}`,
		prefix + `200,"result_code":-7}`,
		prefix + `200,"result_code":9007199254740993}`,
	}, "\n")
	got, err := outcomes.Read(context.Background(), strings.NewReader(input), withMapping(t))
	if err != nil || got.Failure != 2 || got.Success != 2 || got.Unknown != 1 {
		t.Fatalf("%+v, %v", got, err)
	}
}

func TestNoDecidableResults(t *testing.T) {
	for _, input := range []string{
		row + "\n" + prefix + `500,"result_code":"OK"}` + "\n" + prefix + `200,"outcome":"unknown"}`,
		prefix + `200,"outcome":"cancelled"}`,
	} {
		got, err := outcomes.Read(context.Background(), strings.NewReader(input), options())
		if err != nil || got.Unknown+got.Cancelled != got.Matched || got.Decidable != 0 || got.FailureRate != nil {
			t.Fatalf("%+v, %v", got, err)
		}
		out, err := json.Marshal(got)
		if err != nil || !strings.Contains(string(out), `"failure_rate":null`) {
			t.Fatalf("output %s, %v", out, err)
		}
	}
}

func TestWindowAndService(t *testing.T) {
	opts := options()
	opts.End = time.Date(2026, 1, 8, 9, 1, 0, 0, time.FixedZone("lab", 8*60*60))
	end := strings.Replace(row, "09:00:00", "09:01:00", 1)
	input := prefix + `200,"outcome":"success"}` + "\n" + end
	got, err := outcomes.Read(context.Background(), strings.NewReader(input), opts)
	if err != nil || got.End != opts.End.UTC() || got.Outside != 1 || got.Matched != 1 || got.FailureRate == nil || *got.FailureRate != 0 {
		t.Fatalf("%+v, %v", got, err)
	}
	reject(t, strings.NewReader(end), opts)
	reject(t, strings.NewReader(row+"\n"+strings.Replace(end, service, "secret", 1)), opts)
	opts = withMapping(t)
	opts.Service = "other"
	reject(t, strings.NewReader(strings.Replace(row, service, "other", 1)), opts)
}

func reject(t *testing.T, r io.Reader, opts outcomes.Options) {
	t.Helper()
	got, err := outcomes.Read(context.Background(), r, opts)
	if err == nil || got != (outcomes.Result{}) || strings.Contains(err.Error(), "secret") {
		t.Fatalf("rejected input returned %+v, %v", got, err)
	}
}

func TestInvalidRecords(t *testing.T) {
	bad := []string{
		"", "null", "[]", "{", row + " {}", row + " secret", row + "\xff",
		strings.Replace(row, "time", "Time", 1),
		strings.Replace(row, "service", "other", 1),
		strings.Replace(row, "status", "other", 1),
		strings.Replace(row, "+08:00", "+24:00", 1),
		strings.Replace(row, "01-08", "02-29", 1),
		strings.Replace(row, "+08:00", ".1234567890Z", 1),
		prefix + `200,"outcome":"success","result_code":"OK"}`,
		prefix + `200,"outcome":"secret"}`, prefix + `200,"outcome":null}`,
		prefix + `200,"st\u0061tus":200}`, prefix + `200,"extra":[{"secret":null,"secret":2}]}`,
		prefix + `200,"body":` + strings.Repeat("[", 32) + "0" + strings.Repeat("]", 32) + "}",
	}
	for _, status := range []string{"99", "600", "200.0", "2e2", `"200"`, "true", "null", "{}", "[]"} {
		bad = append(bad, prefix+status+"}")
	}
	for _, code := range []string{`""`, `"secret name"`, `"x()"`, `"x;secret"`, `"` + strings.Repeat("x", 65) + `"`, "false", "null", "{}", "[]", "2.5", "2e0"} {
		bad = append(bad, prefix+`200,"result_code":`+code+"}")
	}
	for _, line := range bad {
		reject(t, strings.NewReader(row+"\n"+line+"\n"), options())
	}
}

func TestStrictMapping(t *testing.T) {
	for _, input := range []string{
		"", "null", "[]", "{}", mapping + " {}", mapping + "\xff",
		`{"service":"labels","codes":{}}`, `{"service":"labels","codes":[]}`, `{"service":"labels","codes":null}`,
		strings.Replace(mapping, service, "secret", 1),
		strings.Replace(mapping, "service", "Service", 1),
		strings.Replace(mapping, `"codes"`, `"script":"secret","codes"`, 1),
		strings.Replace(mapping, `"codes"`, `"service":"labels","codes"`, 1),
		strings.Replace(mapping, `"OK"`, `"OK":"success","OK"`, 1),
		strings.Replace(mapping, `"OK"`, `"O\u004b":"failure","OK"`, 1),
		strings.Replace(mapping, "OK", "secret()", 1),
		strings.Replace(mapping, "OK", "", 1),
		strings.Replace(mapping, `"success"`, `{"secret":"failure"}`, 1),
		strings.Replace(mapping, "success", "secret", 1),
		mapping + strings.Repeat(" ", 64<<10),
	} {
		m, err := outcomes.ReadMapping(strings.NewReader(input), service)
		if err == nil || m != nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("invalid mapping returned %v, %v", m, err)
		}
	}
	for _, r := range []io.Reader{nil, iotest.ErrReader(errors.New("secret"))} {
		if _, err := outcomes.ReadMapping(r, service); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("mapping read failure: %v", err)
		}
	}
}

func TestOptionsAndLimits(t *testing.T) {
	for _, opts := range []outcomes.Options{
		{Service: "bad label", Duration: time.Minute}, {Duration: time.Minute},
		{Service: service, Duration: time.Second}, {Service: service, Duration: 61 * time.Second}, {Service: service, Duration: 25 * time.Hour},
		{Service: service, Duration: time.Minute, End: time.Date(1, 1, 1, 0, 0, 2, 0, time.UTC)},
	} {
		reject(t, strings.NewReader(row), opts)
	}
	line := row + strings.Repeat(" ", applog.MaxLineBytes-len(row)-1)
	export := strings.Repeat(line+"\n", applog.MaxBytes/applog.MaxLineBytes)
	if _, err := outcomes.Read(context.Background(), strings.NewReader(export), options()); err != nil {
		t.Fatal(err)
	}
	for _, r := range []io.Reader{nil, strings.NewReader(""), strings.NewReader(line + " "), strings.NewReader(export + " "), io.MultiReader(strings.NewReader(row+"\n"), iotest.ErrReader(errors.New("secret")))} {
		reject(t, r, options())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := outcomes.Read(ctx, strings.NewReader(row), options()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestReadBatch(t *testing.T) {
	opts := withMapping(t)
	read := func(r io.Reader) (outcomes.Result, error) {
		return outcomes.ReadBatch(context.Background(), r, service, opts.Mapping)
	}
	last := strings.Replace(prefix, "2026-01-08T09:00:00", "2026-02-09T09:00:00.999999999", 1) + `503,"result_code":"OK"}`
	first := prefix + `200,"result_code":42}`
	got, err := read(strings.NewReader(last + "\n" + first + "\n" + row))
	rate := 0.5
	want := outcomes.Result{
		Start: time.Date(2026, 1, 8, 1, 0, 0, 0, time.UTC),
		End:   time.Date(2026, 2, 9, 1, 0, 1, 0, time.UTC),
		Lines: 3, Matched: 3, Success: 1, Failure: 1, Unknown: 1,
		Errors5xx: 1, HTTP200Failures: 1, Decidable: 2, FailureRate: &rate,
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, %v, want %+v", got, err, want)
	}
	if got, err := read(strings.NewReader("")); err != nil || got != (outcomes.Result{}) {
		t.Fatalf("empty batch returned %+v, %v", got, err)
	}
	for _, r := range []io.Reader{
		nil, strings.NewReader(row + "\nsecret"), strings.NewReader(row + "\n" + strings.Replace(row, service, "secret", 1)),
		strings.NewReader(prefix + `200,"outcome":"success","result_code":"OK"}`),
		io.MultiReader(strings.NewReader(row+"\n"), iotest.ErrReader(errors.New("secret"))),
	} {
		if got, err := read(r); err == nil || got != (outcomes.Result{}) || strings.Contains(err.Error(), "secret") {
			t.Fatalf("rejected batch returned %+v, %v", got, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := outcomes.ReadBatch(ctx, strings.NewReader(row), service, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
