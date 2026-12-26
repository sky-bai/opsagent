// Package outcomes counts business outcomes and HTTP errors independently in
// finite, single-service JSON Lines and CRI exports. Each record needs an RFC3339
// time, service and integer HTTP status. An optional outcome or result_code
// specifies the business result. Extra fields never affect classification.
package outcomes

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/sky-bai/opsagent/pkg/applog"
)

// Options selects [End-Duration, End). Duration is 1 to 1440 whole minutes.
// A zero End selects the next whole second after the latest record.
// Without a Mapping, all result_code values count as unknown.
type Options struct {
	Service  string
	End      time.Time
	Duration time.Duration
	Mapping  *Mapping
}

// Result summarizes a UTC window. FailureRate is Failure / Decidable, where
// Decidable counts successes and failures. A nil rate means no such records.
type Result struct {
	Start           time.Time `json:"start"`
	End             time.Time `json:"end"`
	Lines           int       `json:"lines"`
	Outside         int       `json:"outside"`
	Matched         int       `json:"matched"`
	Success         int       `json:"success"`
	Failure         int       `json:"failure"`
	Cancelled       int       `json:"cancelled"`
	Unknown         int       `json:"unknown"`
	Errors5xx       int       `json:"errors_5xx"`
	HTTP200Failures int       `json:"http_200_failures"`
	Decidable       int       `json:"decidable"`
	FailureRate     *float64  `json:"failure_rate"`
}

// Only retain the fields needed for counting once the window is known.
type record struct {
	at      time.Time
	outcome string
	ms      int32
	status  int16
	stderr  bool
}

// Read validates every record, including those outside the selected window.
// It applies the applog export and line limits. Invalid data, an empty window
// or cancellation returns a zero Result and an error without input content.
func Read(ctx context.Context, r io.Reader, opts Options) (Result, error) {
	return opts.read(ctx, r, false, opts.parse, nil)
}

// ReadBatch counts all records in an incremental JSON Lines batch. Start is
// the earliest timestamp and End is one nanosecond after the latest. An empty
// batch succeeds with a zero Result. The same limits and validation as Read
// apply. The caller is responsible for providing complete records.
func ReadBatch(ctx context.Context, r io.Reader, service string, mapping *Mapping) (Result, error) {
	opts := Options{Service: service, Mapping: mapping}
	return opts.read(ctx, r, true, opts.parse, nil)
}

func (opts Options) validate(batch bool) error {
	if !serviceName.MatchString(opts.Service) {
		return errors.New("outcomes: need input and valid service")
	}
	if opts.Mapping != nil && opts.Mapping.service != opts.Service {
		return errors.New("outcomes: mapping service mismatch")
	}
	if batch {
		if !opts.End.IsZero() || opts.Duration != 0 {
			return errors.New("outcomes: batch mode requires zero end and duration")
		}
		return nil
	}
	if opts.Duration < time.Minute || opts.Duration > 24*time.Hour || opts.Duration%time.Minute != 0 {
		return errors.New("outcomes: duration must be whole minutes between 1m and 24h")
	}
	if !opts.End.IsZero() && !validWindow(opts.End.UTC().Add(-opts.Duration), opts.End.UTC()) {
		return errors.New("outcomes: invalid window")
	}
	return nil
}

func validWindow(start, end time.Time) bool {
	return start.Year() >= 1 && !start.IsZero() && end.Year() <= 9999
}

// parse validates before returning the filter decision. observe receives
// only in-window records, so stream counts and latencies use the same sample.
type parseFunc func([]byte) (rec record, match bool, err error)

func (opts Options) read(ctx context.Context, r io.Reader, batch bool, parse parseFunc, observe func(record)) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if r == nil {
		return Result{}, errors.New("outcomes: need input and valid service")
	}
	if err := opts.validate(batch); err != nil {
		return Result{}, err
	}

	limited := &io.LimitedReader{R: r, N: applog.MaxBytes + 1}
	sc := bufio.NewScanner(limited)
	sc.Buffer(nil, applog.MaxLineBytes)
	// Monitors and aligned replays already know the window. Count as we
	// read, buffering compact records only when we need to discover End.
	end := opts.End.UTC()
	result := Result{Start: end.Add(-opts.Duration), End: end}
	var records []record
	var latest time.Time
	for sc.Scan() && limited.N > 0 {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		rec, match, err := parse(sc.Bytes())
		if err != nil {
			return Result{}, fmt.Errorf("outcomes: line %d: %w", result.Lines+1, err)
		}
		result.Lines++
		if !match {
			continue
		}
		if batch {
			if result.Start.IsZero() || rec.at.Before(result.Start) {
				result.Start = rec.at
			}
			if !rec.at.Before(result.End) {
				result.End = rec.at.Add(time.Nanosecond)
			}
		}
		if batch || !end.IsZero() {
			result.add(rec, observe)
			continue
		}
		records = append(records, rec)
		if rec.at.After(latest) {
			latest = rec.at
		}
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if limited.N == 0 || sc.Err() != nil {
		return Result{}, errors.New("outcomes: read failed or export exceeds 8 MiB or line limit (under 16 KiB)")
	}
	if batch && result.Matched == 0 {
		return result, nil
	}
	if result.Lines == 0 {
		return Result{}, errors.New("outcomes: empty export")
	}
	if !batch && end.IsZero() {
		if latest.IsZero() {
			return Result{}, errors.New("outcomes: no records in selected window")
		}
		result.End = latest.Truncate(time.Second).Add(time.Second)
		result.Start = result.End.Add(-opts.Duration)
	}
	if !validWindow(result.Start, result.End) {
		return Result{}, errors.New("outcomes: invalid window")
	}
	for _, rec := range records {
		result.add(rec, observe)
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if result.Matched == 0 {
		return Result{}, errors.New("outcomes: no records in selected window")
	}
	result.Decidable = result.Success + result.Failure
	if result.Decidable != 0 {
		rate := float64(result.Failure) / float64(result.Decidable)
		result.FailureRate = &rate
	}
	return result, nil
}

func (result *Result) add(rec record, observe func(record)) {
	if rec.at.Before(result.Start) || !rec.at.Before(result.End) {
		result.Outside++
		return
	}
	result.Matched++
	if observe != nil {
		observe(rec)
	}
	if rec.status >= 500 {
		result.Errors5xx++
	}
	switch rec.outcome {
	case "success":
		result.Success++
	case "failure":
		result.Failure++
		if rec.status == 200 {
			result.HTTP200Failures++
		}
	case "cancelled":
		result.Cancelled++
	case "unknown":
		result.Unknown++
	}
}
