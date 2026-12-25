// Package correlation reconstructs one synchronous gateway request from a
// bounded, sanitized JSON Lines export. It supports sequential orders attempts
// and parallel dependencies on a shared timeline. See examples/sdk-client/correlation
// for the required fields and fictional inputs.
package correlation

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

type span struct {
	Trace   string `json:"trace_id"`
	Request string `json:"request_id"`
	ID      string `json:"span_id"`
	Parent  string `json:"parent_span_id"`
	Service string `json:"service"`
	Interval
	Status   int `json:"status"`
	Attempt  int `json:"attempt"`
	Attempts int `json:"attempts"`
}

var (
	hexID     = regexp.MustCompile(`^[0-9a-f]+$`)
	requestID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

func validID(s string, length int) bool {
	return len(s) == length && hexID.MatchString(s) && strings.Trim(s, "0") != ""
}

// Reject duplicate keys, missing timestamps, nulls and extra fields. Never
// include a decoder error or raw identifier in diagnostics.
func decode(line []byte) (span, bool) {
	d := json.NewDecoder(bytes.NewReader(line))
	d.UseNumber()
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return span{}, false
	}
	seen := map[string]bool{}
	for d.More() {
		key, err := d.Token()
		k, ok := key.(string)
		if err != nil || !ok || seen[k] {
			return span{}, false
		}
		seen[k] = true
		switch k {
		case "trace_id", "request_id", "span_id", "parent_span_id", "service", "start_ms", "end_ms", "status", "attempt", "attempts":
		default:
			return span{}, false
		}
		value, err := d.Token()
		if _, nested := value.(json.Delim); err != nil || nested || value == nil {
			return span{}, false
		}
	}
	var s span
	if !seen["start_ms"] || !seen["parent_span_id"] || json.Unmarshal(line, &s) != nil ||
		!validID(s.Trace, 32) || !validID(s.ID, 16) || !requestID.MatchString(s.Request) ||
		s.Start < 0 || s.End <= s.Start || s.End > 86400000 {
		return span{}, false
	}
	if s.Service == "gateway" {
		return s, s.Start == 0 && s.Parent == "" && s.Status >= 100 && s.Status <= 599 && s.Attempts > 0 && !seen["attempt"]
	}
	if !validID(s.Parent, 16) || seen["attempts"] {
		return span{}, false
	}
	switch s.Service {
	case "orders":
		return s, s.Attempt > 0 && s.Status >= 100 && s.Status <= 599
	case "mysql", "redis", "inventory", "payment":
		return s, !seen["attempt"] && !seen["status"]
	}
	return span{}, false
}

// Replay reads up to 512 completed spans, each shorter than 4 KiB.
// It validates every row, selects the given trace and coalesces identical spans.
// The caller must scope and sanitize the export before calling Replay.
// On invalid or inconsistent input Replay returns a zero Report and an error.
func Replay(in io.Reader, trace string) (Report, error) {
	if !validID(trace, 32) {
		return Report{}, errors.New("provide a 32-character lowercase hex trace ID other than all zeros")
	}
	byID := map[string]span{}
	var duplicates, lines int
	sc := bufio.NewScanner(in)
	sc.Buffer(nil, 4096)
	for sc.Scan() {
		lines++
		if lines > 512 {
			return Report{}, errors.New("export exceeds 512 records")
		}
		s, ok := decode(sc.Bytes())
		if !ok {
			return Report{}, fmt.Errorf("invalid span at line %d", lines)
		}
		if s.Trace != trace {
			continue
		}
		if prior, ok := byID[s.ID]; ok {
			if prior != s {
				return Report{}, errors.New("conflicting copies of one span")
			}
			duplicates++
			continue
		}
		byID[s.ID] = s
	}
	if sc.Err() != nil {
		return Report{}, errors.New("export read failed or line too long")
	}
	return correlate(byID, duplicates)
}
