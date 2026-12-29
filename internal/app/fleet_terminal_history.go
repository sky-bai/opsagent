package app

import (
	"io"
	"math"
	"regexp"
	"time"
)

// Link binds ephemeral aliases across adjacent exports. Never report its value.
var terminalLinkPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)

// This is a separate cohort. Do not add it to the single-window attempt count:
// a receipt without a local start can resolve an attempt in the carry cohort.
type terminalCarry struct {
	currentOnly terminalLifecycle
	Service     string            `json:"service"`
	Scope       string            `json:"scope"`
	Lifecycle   terminalLifecycle `json:"lifecycle"`
}

type terminalPast struct {
	Schema  int                `json:"schema"`
	Windows []terminalDocument `json:"windows"`
}

func (r fleetReport) terminalHistory(path string, current terminalDocument) ([]terminalCarry, error) {
	h, err := readExport(path, func(src io.Reader) (terminalPast, error) {
		var doc terminalPast
		raw, err := io.ReadAll(io.LimitReader(src, fleetMaxBytes+1))
		if err != nil || len(raw) > fleetMaxBytes || decodeLocalDocument(raw, &doc, 9, false) != nil ||
			doc.Schema != 1 || len(doc.Windows) < 1 || len(doc.Windows) > 2 {
			return terminalPast{}, errTerminalEvidence
		}
		return doc, nil
	})
	if err != nil {
		return nil, errTerminalEvidence
	}
	return r.linkTerminals(h.Windows, current)
}

func (r fleetReport) linkTerminals(past []terminalDocument, current terminalDocument) ([]terminalCarry, error) {
	width := time.Duration(r.Minutes) * time.Minute
	if r.Minutes < 1 || r.Minutes > 60 || current.Schema != 1 || !current.End.Equal(r.End) || !current.Start.Equal(r.End.Add(-width)) {
		return nil, errTerminalEvidence
	}
	type identity struct{ service, source string }
	observed := map[identity][]*fleetWindow{}
	for _, f := range r.Services {
		observed[identity{f.Service, f.Source}] = f.Windows
	}
	hasData := func(service, source string, back int) bool {
		windows := observed[identity{service, source}]
		i := len(windows) - 1 - back
		return i >= 0 && windows[i] != nil && windows[i].Lines > 0
	}
	type key struct{ service, scope string }
	linked := map[key][]terminalStream{}
	var order []key
	// Read from the latest window backwards. An explicit [] is valid, but a
	// missing stream or missing observation cannot bridge a collection gap.
	for back := 0; back <= len(past); back++ {
		d := current
		if back > 0 {
			d = past[len(past)-back]
		}
		end := r.End.Add(-time.Duration(back) * width)
		if d.Schema != 1 || !d.End.Equal(end) || !d.Start.Equal(end.Add(-width)) || len(d.Streams) < 1 || len(d.Streams) > 256 {
			return nil, errTerminalEvidence
		}
		if back > 0 && len(d.Streams) != len(linked) {
			return nil, errTerminalEvidence
		}
		for _, s := range d.Streams {
			if back == 0 && s.Link == "" {
				continue
			}
			if !terminalLinkPattern.MatchString(s.Link) || s.Events == nil || s.Errors != nil || s.Rules != nil || s.Replies != nil || !hasData(s.Service, s.Source, back) {
				return nil, errTerminalEvidence
			}
			if s.ReceiptService != "" || s.ReceiptSource != "" {
				if s.Scope != "device" || !hasData(s.ReceiptService, s.ReceiptSource, back) {
					return nil, errTerminalEvidence
				}
			}
			if _, err := analyzeTerminalEvents(s.Scope, s.Events, width.Microseconds()); err != nil {
				return nil, errTerminalEvidence
			}
			k := key{s.Service, s.Scope}
			windows := linked[k]
			if len(windows) != back {
				return nil, errTerminalEvidence
			}
			if back == 0 {
				order = append(order, k)
			} else {
				now := windows[0]
				if now.Link != s.Link || now.Source != s.Source || now.ReceiptService != s.ReceiptService || now.ReceiptSource != s.ReceiptSource {
					return nil, errTerminalEvidence
				}
			}
			linked[k] = append(windows, s)
		}
	}
	if len(linked) == 0 {
		return nil, errTerminalEvidence
	}
	out := make([]terminalCarry, 0, len(order))
	for _, k := range order {
		life, currentOnly, err := carryAttempts(linked[k], width.Microseconds())
		if err != nil {
			return nil, errTerminalEvidence
		}
		out = append(out, terminalCarry{Service: k.service, Scope: k.scope, Lifecycle: life, currentOnly: currentOnly})
	}
	return out, nil
}

// The newest stream is first. Select only attempts that still needed a
// definitive result just before the current window started.
func carryAttempts(streams []terminalStream, width int64) (terminalLifecycle, terminalLifecycle, error) {
	type attempt struct{ id, number int }
	previous := map[attempt][]terminalEvent{}
	base := int64(len(streams)-1) * width
	scope := streams[0].Scope
	for back := len(streams) - 1; back > 0; back-- {
		shift := base - int64(back)*width
		for _, e := range streams[back].Events {
			moved, err := moveTerminalEvent(e, shift)
			if err != nil {
				return terminalLifecycle{}, terminalLifecycle{}, err
			}
			k := attempt{e.ID, e.Attempt}
			previous[k] = append(previous[k], moved)
		}
	}
	var combined []terminalEvent
	for k, events := range previous {
		life, err := summarizeTerminalEvents(scope, events, base)
		if err != nil {
			return terminalLifecycle{}, terminalLifecycle{}, err
		}
		if life.Pending+life.Overdue+life.TimedOut == 0 {
			delete(previous, k)
			continue
		}
		combined = append(combined, events...)
	}
	var rest []terminalEvent
	for _, e := range streams[0].Events {
		if _, ok := previous[attempt{e.ID, e.Attempt}]; !ok {
			rest = append(rest, e)
			continue
		}
		moved, err := moveTerminalEvent(e, base)
		if err != nil {
			return terminalLifecycle{}, terminalLifecycle{}, err
		}
		combined = append(combined, moved)
	}
	life, err := summarizeTerminalEvents(scope, combined, base+width)
	if err != nil {
		return terminalLifecycle{}, terminalLifecycle{}, err
	}
	unlinked, err := summarizeTerminalEvents(scope, rest, width)
	return life, unlinked, err
}

func moveTerminalEvent(e terminalEvent, shift int64) (terminalEvent, error) {
	at := *e.At + shift
	e.At = &at
	if e.Deadline != nil {
		if *e.Deadline > math.MaxInt64-shift {
			return terminalEvent{}, errTerminalEvidence
		}
		deadline := *e.Deadline + shift
		e.Deadline = &deadline
	}
	return e, nil
}

// A receipt with a verified earlier start must not be counted again as
// an orphan when grading this window. Preserve the original window report.
func separateCohorts(items []terminalReport, carry []terminalCarry) []terminalReport {
	if len(carry) == 0 {
		return items
	}
	out := append([]terminalReport(nil), items...)
	for _, c := range carry {
		for i, t := range out {
			if t.Service == c.Service && t.Scope == c.Scope {
				cur := c.currentOnly
				out[i].Lifecycle = &cur
			}
		}
	}
	return out
}
