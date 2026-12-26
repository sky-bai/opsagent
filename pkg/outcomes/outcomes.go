// Package outcomes counts business outcomes and HTTP errors independently in
// a finite, single-service JSON Lines export. Each record needs an RFC3339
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
	status  int64
	outcome string
}

// Read validates every record, including those outside the selected window.
// It applies the applog export and line limits. Invalid data, an empty window
// or cancellation returns a zero Result and an error without input content.
func Read(ctx context.Context, r io.Reader, opts Options) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if r == nil || !serviceName.MatchString(opts.Service) {
		return Result{}, errors.New("outcomes: need input and valid service")
	}
	if opts.Mapping != nil && opts.Mapping.service != opts.Service {
		return Result{}, errors.New("outcomes: mapping service mismatch")
	}
	if opts.Duration < time.Minute || opts.Duration > 24*time.Hour || opts.Duration%time.Minute != 0 {
		return Result{}, errors.New("outcomes: duration must be whole minutes between 1m and 24h")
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
		rec, ok := parse(sc.Bytes(), opts)
		if !ok {
			return Result{}, fmt.Errorf("outcomes: line %d: invalid JSON, time, service, status or business result", result.Lines+1)
		}
		result.Lines++
		if !end.IsZero() {
			result.add(rec)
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
	if result.Lines == 0 {
		return Result{}, errors.New("outcomes: empty export")
	}
	if end.IsZero() {
		result.End = latest.Truncate(time.Second).Add(time.Second)
		result.Start = result.End.Add(-opts.Duration)
	}
	if result.Start.Year() < 1 || result.End.Year() > 9999 || result.Start.IsZero() {
		return Result{}, errors.New("outcomes: invalid window")
	}
	for _, rec := range records {
		result.add(rec)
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

func (result *Result) add(rec record) {
	if rec.at.Before(result.Start) || !rec.at.Before(result.End) {
		result.Outside++
		return
	}
	result.Matched++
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
