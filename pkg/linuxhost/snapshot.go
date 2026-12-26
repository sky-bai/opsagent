// Package linuxhost samples host-wide CPU and memory on Linux, or reads an
// exported sample on any platform. Service is a caller-assigned label. It
// does not identify a process, VM or container from the kernel counters.
package linuxhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"time"
)

const (
	// MaxBytes bounds a single replay file.
	MaxBytes = 64 << 10
	// MinInterval and MaxInterval bound the requested sampling delay.
	MinInterval = 100 * time.Millisecond
	MaxInterval = 30 * time.Second
)

// SampleResult is one short observation, not a full incident-window average.
// CPUPercent is busy time over the interval (idle and iowait excluded).
// MemoryPercent is 100 * (MemTotal - MemAvailable) / MemTotal at the end.
// Both percentages are rounded to the nearest whole percent.
type SampleResult struct {
	Service       string    `json:"service"`
	Start         time.Time `json:"start"`
	End           time.Time `json:"end"`
	CPUPercent    int       `json:"cpu_pct"`
	MemoryPercent int       `json:"memory_pct"`
}

// Signals returns a fresh host metric group for an OpsAgent snapshot.
func (s SampleResult) Signals() map[string]map[string]int {
	return map[string]map[string]int{"host": {
		"cpu_pct": s.CPUPercent, "memory_pct": s.MemoryPercent,
	}}
}

var (
	serviceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)
	timestamp   = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)
	errSnapshot = errors.New("linuxhost: invalid snapshot, service or sample interval")
)

// Read accepts exactly one JSON sample for the expected service. Both
// timestamps must be RFC3339 with an explicit zone. The observed interval
// must be 100 ms to 1 minute, allowing scheduling delay beyond MaxInterval.
// Times are normalized to UTC. Check containment in the incident window
// before combining this sample with other evidence.
func Read(ctx context.Context, r io.Reader, service string) (SampleResult, error) {
	if err := ctx.Err(); err != nil {
		return SampleResult{}, err
	}
	if r == nil || !serviceName.MatchString(service) {
		return SampleResult{}, errSnapshot
	}
	data, err := io.ReadAll(io.LimitReader(r, MaxBytes+1))
	if ctx.Err() != nil {
		return SampleResult{}, ctx.Err()
	}
	if err != nil || len(data) > MaxBytes {
		return SampleResult{}, errors.New("linuxhost: read failed or snapshot exceeds 64 KiB")
	}
	s, err := decode(data)
	if err != nil || s.Service != service || !s.validInterval() {
		return SampleResult{}, errSnapshot
	}
	return s, nil
}

func (s SampleResult) validInterval() bool {
	duration := s.End.Sub(s.Start)
	return !s.Start.IsZero() && s.Start.Year() >= 1 && s.End.Year() <= 9999 &&
		duration >= MinInterval && duration <= time.Minute
}

// Token-level decoding rejects duplicate and case-folded keys, nulls,
// nested values, and absent percentages (zero is a valid reading).
func decode(data []byte) (SampleResult, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var s SampleResult
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return s, errSnapshot
	}
	seen := make(map[string]bool)
	for d.More() {
		key, err := d.Token()
		k, ok := key.(string)
		if err != nil || !ok || seen[k] {
			return s, errSnapshot
		}
		seen[k] = true
		value, err := d.Token()
		if err != nil {
			return s, errSnapshot
		}
		switch k {
		case "service":
			s.Service, _ = value.(string)
		case "start", "end":
			text, _ := value.(string)
			if !timestamp.MatchString(text) {
				return s, errSnapshot
			}
			t, err := time.Parse(time.RFC3339Nano, text)
			if err != nil || t.Year() < 1 {
				return s, errSnapshot
			}
			if k == "start" {
				s.Start = t.UTC()
			} else {
				s.End = t.UTC()
			}
		case "cpu_pct", "memory_pct":
			n, _ := value.(json.Number)
			percent, err := n.Int64()
			if err != nil || percent < 0 || percent > 100 {
				return s, errSnapshot
			}
			if k == "cpu_pct" {
				s.CPUPercent = int(percent)
			} else {
				s.MemoryPercent = int(percent)
			}
		default:
			return s, errSnapshot
		}
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') || len(seen) != 5 {
		return s, errSnapshot
	}
	if _, err := d.Token(); err != io.EOF {
		return s, errSnapshot
	}
	return s, nil
}
