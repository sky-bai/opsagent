package outcomes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/sky-bai/opsagent/pkg/applog"
)

// CRIOptions selects complete CRI records. Nonempty Route and Method filters
// compare exact template and method strings, before applying the time window.
// With zero End, the latest matching timestamp determines the window.
// Batch instead counts every matching record and requires zero End and Duration.
type CRIOptions struct {
	Options
	Route, Method string
	Batch         bool
}

// CRIResult reports stream counts and nearest-rank latencies for Matched
// records. Lines = Filtered + Outside + Matched. Batch timestamps follow
// ReadBatch, or are zero along with the percentiles if nothing matched.
type CRIResult struct {
	Result
	Filtered int `json:"filtered"`
	Stdout   int `json:"stdout"`
	Stderr   int `json:"stderr"`
	P50MS    int `json:"p50_ms"`
	P95MS    int `json:"p95_ms"`
	P99MS    int `json:"p99_ms"`
}

var (
	methodName = regexp.MustCompile(`^[A-Z]+(-[A-Z]+)*$`)
	routePart  = regexp.MustCompile(`^([A-Za-z0-9_.~-]+|:[A-Za-z_][A-Za-z0-9_]*)$`)
)

// Accept /, literals and named parameters such as /orders/:id. No URL
// decoding or path normalization is performed before comparison.
func validRoute(route string) bool {
	if !strings.HasPrefix(route, "/") || len(route) >= applog.MaxLineBytes {
		return false
	}
	for rest := route[1:]; rest != ""; {
		var part string
		part, rest, _ = strings.Cut(rest, "/")
		if part == "." || part == ".." || !routePart.MatchString(part) {
			return false
		}
	}
	return true
}

// Validate checks the service, mapping, filters and window without reading input.
func (opts CRIOptions) Validate() error {
	if err := opts.Options.validate(opts.Batch); err != nil {
		return err
	}
	return opts.validateFilters()
}

func (opts CRIOptions) validateFilters() error {
	if opts.Method != "" && (len(opts.Method) >= applog.MaxLineBytes || !methodName.MatchString(opts.Method)) {
		return errors.New("outcomes: invalid CRI method filter")
	}
	if opts.Route != "" && !validRoute(opts.Route) {
		return errors.New("outcomes: invalid CRI route template filter")
	}
	return nil
}

// ReadCRI reads an RFC3339Nano timestamp, stdout or stderr, F and one JSON
// object separated by spaces per line. The outer timestamp is authoritative.
// Each object needs service, status, uppercase method, route template and
// integer duration_ms (0..86400000). Business results follow Read.
// Every line is validated, including filtered and out-of-window records.
// Limits are 8 MiB per input and under 16 KiB per line. Any error returns
// a zero result. Cancellation is checked between records and after sorting.
func ReadCRI(ctx context.Context, r io.Reader, opts CRIOptions) (CRIResult, error) {
	if err := ctx.Err(); err != nil {
		return CRIResult{}, err
	}
	if err := opts.validateFilters(); err != nil {
		return CRIResult{}, err
	}

	var result CRIResult
	var durations []int32
	base, err := opts.Options.read(ctx, r, opts.Batch, opts.parseCRI, func(rec record) {
		if rec.stderr {
			result.Stderr++
		} else {
			result.Stdout++
		}
		durations = append(durations, rec.ms)
	})
	if err != nil {
		return CRIResult{}, err
	}
	result.Result = base
	result.Filtered = base.Lines - base.Outside - base.Matched
	if n := len(durations); n > 0 {
		slices.Sort(durations)
		// One-based rank ceil(p*n/100). The export limit bounds p*n.
		nearestRank := func(p int) int { return int(durations[(p*n+99)/100-1]) }
		result.P50MS = nearestRank(50)
		result.P95MS = nearestRank(95)
		result.P99MS = nearestRank(99)
	}
	if err := ctx.Err(); err != nil {
		return CRIResult{}, err
	}
	return result, nil
}

func (opts CRIOptions) parseCRI(line []byte) (record, bool, error) {
	parts := bytes.SplitN(line, []byte(" "), 4)
	if len(parts) != 4 || (string(parts[1]) != "stdout" && string(parts[1]) != "stderr") {
		return record{}, false, errors.New("invalid CRI header or stream")
	}
	switch string(parts[2]) {
	case "F":
	case "P":
		return record{}, false, errors.New("unsupported partial CRI record (P), expected complete F record")
	default:
		return record{}, false, errors.New("unknown CRI tag, expected F")
	}

	obj := object(parts[3])
	rec, ok := opts.classify(string(parts[0]), obj)
	if !ok {
		return record{}, false, errors.New("invalid CRI JSON, time, service, status or business result")
	}
	method, _ := obj["method"].(string)
	route, _ := obj["route"].(string)
	duration, _ := obj["duration_ms"].(json.Number)
	ms, err := duration.Int64()
	if !methodName.MatchString(method) || !validRoute(route) || err != nil || ms < 0 || ms > (24*time.Hour).Milliseconds() {
		return record{}, false, errors.New("invalid CRI method, route template or duration_ms")
	}
	rec.ms = int32(ms)
	rec.stderr = string(parts[1]) == "stderr"
	match := (opts.Method == "" || opts.Method == method) && (opts.Route == "" || opts.Route == route)
	return rec, match, nil
}
