// Package applog counts structured, single-service application events from a
// finite JSON Lines export. Each record requires "time" (RFC3339 with up to
// nanoseconds), "service" and "event" (pool_timeout, upstream_error,
// consumer_error or other). Producers must explicitly classify events. Free
// text, severity and stack traces never determine a diagnosis.
//
// Read and Project share the same validation. Extra fields may contain nested
// JSON up to 32 containers deep, but are never retained. A malformed record,
// duplicate key, unknown event or mismatched service rejects the whole export,
// even outside the selected window.
package applog

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"time"
	"unicode/utf8"
)

// MaxBytes bounds the whole export. Individual records must be shorter than
// MaxLineBytes, excluding the line feed.
const (
	MaxBytes     = 8 << 20
	MaxLineBytes = 16 << 10
)

// Options selects a single window [End-Duration, End). A zero End chooses the
// next whole second after the latest record. Duration must be 1 to 1440 whole
// minutes. Every line must match Service, a non-sensitive SDK service label.
type Options struct {
	Service  string
	End      time.Time
	Duration time.Duration
}

// Result describes one UTC window. Matched counts all in-window records,
// including Other. Counts represent events, not distinct requests.
type Result struct {
	Start          time.Time `json:"start"`
	End            time.Time `json:"end"`
	Lines          int       `json:"lines"`
	Outside        int       `json:"outside"`
	Matched        int       `json:"matched"`
	Other          int       `json:"other"`
	PoolTimeouts   int       `json:"pool_timeouts"`
	UpstreamErrors int       `json:"upstream_errors"`
	ConsumerErrors int       `json:"consumer_errors"`
}

// Signals builds the logs metric group for a successful Read.
func (r Result) Signals() map[string]map[string]int {
	return map[string]map[string]int{"logs": {
		"pool_timeouts":   r.PoolTimeouts,
		"upstream_errors": r.UpstreamErrors,
		"consumer_errors": r.ConsumerErrors,
	}}
}

// Read counts a possibly unordered export. Any error returns a zero Result.
// The caller must independently check for sampling, gaps and duplicates.
func Read(ctx context.Context, r io.Reader, o Options) (Result, error) {
	if o.Duration < time.Minute || o.Duration > 24*time.Hour || o.Duration%time.Minute != 0 {
		return Result{}, errors.New("app: duration must be whole minutes between 1m and 24h")
	}
	records, err := readRecords(ctx, r, o.Service)
	if err != nil {
		return Result{}, err
	}
	end := o.End.UTC()
	if end.IsZero() {
		latest := records[0].Time
		for _, rec := range records[1:] {
			if rec.Time.After(latest) {
				latest = rec.Time
			}
		}
		end = latest.Truncate(time.Second).Add(time.Second)
	}
	result := Result{Start: end.Add(-o.Duration), End: end, Lines: len(records)}
	if result.Start.Year() < 1 || end.Year() > 9999 || result.Start.IsZero() {
		return Result{}, errors.New("app: invalid window")
	}
	for _, rec := range records {
		if rec.Time.Before(result.Start) || !rec.Time.Before(result.End) {
			result.Outside++
			continue
		}
		result.Matched++
		switch rec.Event {
		case "pool_timeout":
			result.PoolTimeouts++
		case "upstream_error":
			result.UpstreamErrors++
		case "consumer_error":
			result.ConsumerErrors++
		case "other":
			result.Other++
		}
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if result.Matched == 0 {
		return Result{}, errors.New("app: no events in selected window")
	}
	return result, nil
}

// Project writes only UTC time, the verified service label and event enum as
// JSON Lines, in input order. No output is attempted until validation succeeds.
// As with any stream, discard partial output if the destination itself fails.
func Project(ctx context.Context, r io.Reader, service string, out io.Writer) error {
	if out == nil {
		return errors.New("app: missing output")
	}
	records, err := readRecords(ctx, r, service)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, rec := range records {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := enc.Encode(rec); err != nil {
			return errors.New("app: cannot encode projection")
		}
		if buf.Len() > MaxBytes {
			return errors.New("app: projection exceeds 8 MiB")
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := buf.WriteTo(out); err != nil {
		return errors.New("app: cannot write projection")
	}
	return nil
}

// Only fields safe for projection may be stored in this type.
type record struct {
	Time    time.Time `json:"time"`
	Service string    `json:"service"`
	Event   string    `json:"event"`
}

var (
	serviceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)
	timestamp   = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)
)

func readRecords(ctx context.Context, r io.Reader, service string) ([]record, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r == nil || !serviceName.MatchString(service) {
		return nil, errors.New("app: need input and valid service")
	}
	limited := &io.LimitedReader{R: r, N: MaxBytes + 1}
	sc := bufio.NewScanner(limited)
	sc.Buffer(nil, MaxLineBytes)
	var records []record
	for sc.Scan() && limited.N > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rec, ok := parse(sc.Bytes(), service)
		if !ok {
			return nil, fmt.Errorf("app: line %d: invalid JSON, time, service or event", len(records)+1)
		}
		records = append(records, rec)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if limited.N == 0 || sc.Err() != nil {
		return nil, errors.New("app: read failed or export exceeds 8 MiB or line limit (under 16 KiB)")
	}
	if len(records) == 0 {
		return nil, errors.New("app: empty export")
	}
	return records, nil
}

func parse(line []byte, service string) (record, bool) {
	if !utf8.Valid(line) {
		return record{}, false
	}
	d := json.NewDecoder(bytes.NewReader(line))
	d.UseNumber()
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return record{}, false
	}
	var rec record
	if !container(d, '{', 1, &rec) || rec.Service != service {
		return record{}, false
	}
	if _, err := d.Token(); err != io.EOF {
		return record{}, false
	}
	if rec.Time.Year() < 1 || rec.Time.Year() > 9999 || rec.Time.IsZero() {
		return record{}, false
	}
	switch rec.Event {
	case "pool_timeout", "upstream_error", "consumer_error", "other":
		return rec, true
	}
	return record{}, false
}

// Validate keys even inside discarded objects. Never expose decoder errors as
// they can quote sensitive values. Only the outer object populates rec.
func container(d *json.Decoder, open json.Delim, depth int, rec *record) bool {
	if depth > 32 {
		return false
	}
	seen := make(map[string]bool)
	for d.More() {
		var key string
		if open == '{' {
			tok, err := d.Token()
			name, ok := tok.(string)
			if err != nil || !ok || seen[name] {
				return false
			}
			seen[name] = true
			key = name
		}
		value, err := d.Token()
		if err != nil {
			return false
		}
		if depth == 1 {
			s, ok := value.(string)
			switch key {
			case "time":
				if !ok || !timestamp.MatchString(s) {
					return false
				}
				t, err := time.Parse(time.RFC3339Nano, s)
				if err != nil {
					return false
				}
				rec.Time = t.UTC()
			case "service":
				rec.Service = s
			case "event":
				rec.Event = s
			}
		}
		if delim, ok := value.(json.Delim); ok && !container(d, delim, depth+1, rec) {
			return false
		}
	}
	_, err := d.Token()
	return err == nil
}
