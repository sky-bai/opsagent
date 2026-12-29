package app

import (
	"slices"
	"strings"
	"time"
)

type caseStateCounts struct {
	Active  int `json:"active"`
	Revoked int `json:"revoked"`
	Expired int `json:"expired"`
	Future  int `json:"not_yet_reviewed"`
}

// The snapshot contains current revocations, not a history of status changes.
func (c reviewedCase) state(at time.Time, counts *caseStateCounts) string {
	switch {
	case c.Status == "revoked":
		counts.Revoked++
		return "revoked"
	case at.Before(c.ReviewedAt):
		counts.Future++
		return "not_yet_reviewed"
	case !at.Before(c.ValidUntil):
		counts.Expired++
		return "expired"
	default:
		counts.Active++
		return "active"
	}
}

type missingCase struct {
	ID       string   `json:"id"`
	Revision int      `json:"revision"`
	Missing  []string `json:"missing_signals"`
}

type caseExplanation struct {
	Reason  string          `json:"reason"`
	States  caseStateCounts `json:"states"`
	Matched int             `json:"matched"`
	Omitted int             `json:"omitted"`
	Missing []missingCase   `json:"incomplete"`
}

// Normal monitoring stops after three hits. Only explicit explanations
// scan beyond that point or retain missing signal names.
func (book *casebook) search(env, service string, at time.Time, signals []string, details *caseExplanation) []reviewedCase {
	var hits []reviewedCase
	var counts caseStateCounts
	for _, c := range book.Cases {
		if c.Environment != env || c.Service != service || c.state(at, &counts) != "active" {
			continue
		}
		var missing []string
		complete := true
		for _, s := range c.Signals {
			if !slices.Contains(signals, s) {
				complete = false
				if details == nil {
					break
				}
				missing = append(missing, s)
			}
		}
		if !complete {
			if details != nil {
				details.Missing = append(details.Missing, missingCase{c.ID, c.Revision, missing})
			}
			continue
		}
		if len(hits) < 3 {
			hits = append(hits, c)
		}
		if details == nil && len(hits) == 3 {
			break
		}
		if details != nil {
			details.Matched++
		}
	}
	if details != nil {
		details.States = counts
		details.Omitted = details.Matched - len(hits)
		switch {
		case counts == (caseStateCounts{}):
			details.Reason = "no_scoped_cases"
		case counts.Active == 0:
			details.Reason = "no_active_cases"
		case len(hits) == 0:
			details.Reason = "missing_signals"
		default:
			details.Reason = "matched"
		}
	}
	return hits
}

type auditEntry struct {
	ID         string    `json:"id"`
	Revision   int       `json:"revision"`
	State      string    `json:"state"`
	ValidUntil time.Time `json:"valid_until"`
	Expiring   bool      `json:"expiring_soon,omitempty"`
	Check      string    `json:"check"`
}

type coverageGroup struct {
	Signals []string `json:"signals"`
	IDs     []string `json:"ids"`
}

type caseAudit struct {
	WithinDays int             `json:"within_days"`
	States     caseStateCounts `json:"states"`
	Expiring   int             `json:"expiring_soon"`
	Entries    []auditEntry    `json:"entries"`
	Overlaps   []coverageGroup `json:"overlapping_coverage"`
}

func (book *casebook) audit(env, service string, at time.Time, days int) caseAudit {
	result := caseAudit{WithinDays: days, Entries: []auditEntry{}, Overlaps: []coverageGroup{}}
	end := at.Add(time.Duration(days) * 24 * time.Hour)
	groups := map[string][]string{}
	for _, c := range book.Cases {
		if c.Environment != env || c.Service != service {
			continue
		}
		state := c.state(at, &result.States)
		soon := state == "active" && !c.ValidUntil.After(end)
		if soon {
			result.Expiring++
		}
		result.Entries = append(result.Entries, auditEntry{c.ID, c.Revision, state, c.ValidUntil, soon, c.Check})
		if state == "active" {
			// Signal names are validated and sorted on input.
			key := strings.Join(c.Signals, ",")
			groups[key] = append(groups[key], c.ID)
		}
	}
	var keys []string
	for key, ids := range groups {
		if len(ids) > 1 {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	for _, key := range keys {
		result.Overlaps = append(result.Overlaps, coverageGroup{strings.Split(key, ","), groups[key]})
	}
	return result
}
