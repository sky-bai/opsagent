// Package nginxlog converts a bounded Nginx access log export into aggregate
// metrics or a reduced JSON Lines projection. It never opens files, sends
// data, or calls a model.
//
// A JSON Lines record must contain time_iso8601, request_method, uri, status
// and request_time. Use Nginx log_format escape=json. Additional scalar fields
// are ignored. The combined format requires the normal Nginx combined fields
// followed by a space and $request_time. Both formats use seconds (0 to 86400,
// at most three fractional digits). Invalid lines fail the entire read, even
// when outside the target windows. Supply an export of exactly one service.
package nginxlog

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Options selects two adjacent windows for one service. Service is a required
// SDK label, not a filter. End is exclusive and must have whole-second precision.
// If End is zero, use one second after the latest matching request.
// Duration is the width of EACH window in whole minutes (1m through 24h).
// Format must be "json", "combined", or "auto" (default, one format per file).
// Empty Method or Route means all. A route such as /orders/:id matches one
// nonempty segment in place of :id. Query strings are ignored.
type Options struct {
	Service  string
	Method   string
	Route    string
	Duration time.Duration
	End      time.Time
	Format   string
}

// Window contains aggregate counts and nearest-rank request latencies in milliseconds.
type Window struct {
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
	Requests  int       `json:"requests"`
	Errors5xx int       `json:"errors_5xx"`
	P50MS     int       `json:"p50_ms"`
	P95MS     int       `json:"p95_ms"`
	P99MS     int       `json:"p99_ms"`
}

// Result combines per-window metrics with the export accounting counters.
type Result struct {
	Lines    int    `json:"lines"`
	Filtered int    `json:"filtered"`
	Outside  int    `json:"outside_window"`
	Previous Window `json:"previous"`
	Current  Window `json:"current"`
}

// Read aggregates a single finite export, returning a zero Result on any error.
// Cancellation is checked between reads. The caller must arrange for any
// blocked read to return. Neither window may be empty. The caller is responsible
// for checking that the export covers both windows without sampling or gaps.
// A zero previous P95 is valid timing data. In that case the SDK does not
// support a relative comparison. Report aggregates only, without diagnosing.
func Read(ctx context.Context, r io.Reader, opts Options) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if r == nil {
		return Result{}, errors.New("nginx: missing input")
	}
	match, err := opts.validate()
	if err != nil {
		return Result{}, err
	}

	// Keep only timestamps and metrics, never the path, log line or credentials.
	// A fixed-size input limit also bounds the number of observations. Retaining
	// samples allows unordered exports, a derived end time and exact quantiles.
	var result Result
	var samples []sample
	var latest time.Time
	result.Lines, result.Filtered, err = scan(ctx, r, opts.Format, match, func(rec record) error {
		samples = append(samples, rec.sample)
		if rec.at.After(latest) {
			latest = rec.at
		}
		return nil
	})
	if err != nil {
		return Result{}, err
	}
	end := opts.End.UTC()
	if end.IsZero() {
		end = latest.Truncate(time.Second).Add(time.Second)
	}
	mid := end.Add(-opts.Duration)
	start := mid.Add(-opts.Duration)
	if start.Year() < 1 || end.Year() > 9999 {
		return Result{}, errors.New("nginx: invalid window range")
	}
	var previous, current bucket
	for _, s := range samples {
		switch {
		case s.at.Before(start) || !s.at.Before(end):
			result.Outside++
		case s.at.Before(mid):
			previous.add(s)
		default:
			current.add(s)
		}
	}
	if len(previous.values) == 0 || len(current.values) == 0 {
		return Result{}, fmt.Errorf("nginx: need matching requests in both windows (previous=%d current=%d)", len(previous.values), len(current.values))
	}
	result.Previous = previous.window(start, mid)
	result.Current = current.window(mid, end)
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	return result, nil
}

// scan validates every line, including filtered records. Neither parser
// errors nor callbacks may echo untrusted input.
func scan(ctx context.Context, r io.Reader, format string, match filter, visit func(record) error) (lines, filtered int, err error) {
	limited := &io.LimitedReader{R: r, N: MaxBytes + 1}
	sc := bufio.NewScanner(limited)
	sc.Buffer(nil, MaxLineBytes)
	for sc.Scan() && limited.N > 0 {
		if err := ctx.Err(); err != nil {
			return 0, 0, err
		}
		lines++
		line := sc.Bytes()
		if format == "" || format == "auto" {
			format = "combined"
			if bytes.HasPrefix(bytes.TrimSpace(line), []byte("{")) {
				format = "json"
			}
		}
		s, target, err := parseRecord(line, format, match)
		if err != nil {
			return 0, 0, fmt.Errorf("nginx: line %d: %w", lines, err)
		}
		if !target {
			filtered++
			continue
		}
		if err := visit(s); err != nil {
			return 0, 0, fmt.Errorf("nginx: line %d: %w", lines, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return 0, 0, err
	}
	if limited.N == 0 || sc.Err() != nil {
		return 0, 0, errors.New("nginx: read failed or export exceeds 8 MiB or line limit (under 16 KiB)")
	}
	if filtered == lines {
		return 0, 0, errors.New("nginx: no matching requests")
	}
	return lines, filtered, nil
}

// Signals returns a new API metric group for the SDK snapshot. No host,
// application error counter, database or query data is implied by access logs.
// P50 and P99 are for display only. SDK comparisons require a positive Previous.P95MS.
func (r Result) Signals() map[string]map[string]int {
	return map[string]map[string]int{"api": {
		"previous_p95_ms": r.Previous.P95MS, "p95_ms": r.Current.P95MS,
		"requests": r.Current.Requests, "errors_5xx": r.Current.Errors5xx,
	}}
}

// MaxBytes limits a complete export. Lines must be shorter than MaxLineBytes.
const (
	MaxBytes     = 8 << 20
	MaxLineBytes = 16 << 10
)

var (
	serviceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)
	methodName  = regexp.MustCompile(`^[A-Z]+(-[A-Z]+)*$`)
	parameter   = regexp.MustCompile(`^:[A-Za-z_][A-Za-z0-9_]*$`)
	literal     = regexp.MustCompile(`^[A-Za-z0-9_.~-]+$`)
)

type filter struct {
	method string
	route  []string
}

func (o Options) validate() (filter, error) {
	if !serviceName.MatchString(o.Service) {
		return filter{}, errors.New("nginx: invalid service")
	}
	if o.Duration < time.Minute || o.Duration > 24*time.Hour || o.Duration%time.Minute != 0 {
		return filter{}, errors.New("nginx: duration must be whole minutes between 1m and 24h")
	}
	if o.End.Nanosecond() != 0 {
		return filter{}, errors.New("nginx: use a whole-second end time")
	}
	return o.selection()
}

func (o Options) selection() (filter, error) {
	if o.Format != "" && o.Format != "auto" && o.Format != "json" && o.Format != "combined" {
		return filter{}, errors.New("nginx: format must be auto, json or combined")
	}
	if o.Method != "" && !methodName.MatchString(o.Method) {
		return filter{}, errors.New("nginx: invalid method")
	}
	f := filter{method: o.Method}
	if o.Route != "" {
		if !strings.HasPrefix(o.Route, "/") || len(o.Route) > MaxLineBytes {
			return filter{}, errors.New("nginx: route must start with / and fit on one line")
		}
		f.route = strings.Split(o.Route[1:], "/")
		for i, part := range f.route {
			if part == "" && i == len(f.route)-1 {
				continue
			}
			if !literal.MatchString(part) && !parameter.MatchString(part) {
				return filter{}, errors.New("nginx: invalid route template, use /orders/:id")
			}
		}
	}
	return f, nil
}

func (f filter) matches(method, path string) bool {
	if f.method != "" && method != f.method {
		return false
	}
	if f.route == nil {
		return true
	}
	actual := strings.Split(path[1:], "/")
	if len(actual) != len(f.route) {
		return false
	}
	for i, want := range f.route {
		if strings.HasPrefix(want, ":") && actual[i] != "" {
			continue
		}
		if actual[i] != want {
			return false
		}
	}
	return true
}

type sample struct {
	at     time.Time
	ms     int
	failed bool
}

type bucket struct {
	values   []int
	failures int
}

func (b *bucket) add(s sample) {
	b.values = append(b.values, s.ms)
	if s.failed {
		b.failures++
	}
}

func (b bucket) window(start, end time.Time) Window {
	slices.Sort(b.values)
	n := len(b.values)
	// One-based rank ceil(p*n/100). MaxBytes bounds p*n even on 32-bit systems.
	nearestRank := func(p int) int {
		rank := (p*n + 99) / 100
		return b.values[rank-1]
	}
	return Window{
		Start: start, End: end, Requests: n, Errors5xx: b.failures,
		P50MS: nearestRank(50), P95MS: nearestRank(95), P99MS: nearestRank(99),
	}
}
