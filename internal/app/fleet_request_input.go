package app

import (
	"regexp"
	"slices"
	"strings"
)

// evidenceRequest is an in-memory projection of a trusted entry result.
// Trace is private. Entry and Route must already be approved aliases.
// Downstream statuses are span evidence and never belong in Outcome.
type evidenceRequest struct {
	Trace                 string `json:"-"`
	Entry, Route, Outcome string
}

// Keep the same admission rules as VictoriaLogs tracked projections. Match
// case-sensitive identities without trimming, normalization or prefix joins.
var requestTracePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

func validRequestTrace(id string) bool {
	if !requestTracePattern.MatchString(id) || strings.Trim(id, "0-_.") == "" {
		return false
	}
	switch strings.ToLower(id) {
	case "unknown", "none", "null", "nil", "undefined", "na", "n.a.", "missing", "unset", "false", "true":
		return false
	}
	return true
}

// linkRequests joins one incident's error traces to entry observations. Only
// the temporary integer IDs can enter blastEvidence. The returned map stays
// local to this join and the subsequent span join. Gaps count each untraceable
// error row plus one per distinct trace with an unresolved entry or outcome.
func linkRequests(root string, errors []string, rows []evidenceRequest) ([]blastRequest, map[string]int, int) {
	type match struct {
		request   blastRequest
		ambiguous bool
	}
	matches := map[string]*match{}
	gaps := 0
	for _, id := range errors {
		if !validRequestTrace(id) {
			gaps++
			continue
		}
		if matches[id] == nil {
			matches[id] = &match{}
		}
	}
	if !servicePattern.MatchString(root) || len(matches) > 2048 {
		return nil, nil, gaps + len(matches)
	}
	for _, v := range rows {
		m := matches[v.Trace]
		if m == nil || m.ambiguous {
			continue
		}
		if !servicePattern.MatchString(v.Entry) || !servicePattern.MatchString(v.Route) ||
			matches[v.Entry] != nil || matches[v.Route] != nil {
			m.ambiguous = true
			continue
		}
		if v.Outcome != "success" && v.Outcome != "failure" {
			v.Outcome = "unknown"
		}
		switch {
		case m.request.Entry == "":
			m.request = blastRequest{Entry: v.Entry, Route: v.Route, Outcome: v.Outcome}
		case m.request.Entry != v.Entry || m.request.Route != v.Route:
			// One trace may span retries at different entry points. Lacking
			// a distinct attempt key, never pick the first or last entry.
			m.ambiguous = true
		case m.request.Outcome != v.Outcome:
			m.request.Outcome = "unknown"
		}
	}
	keys := make([]string, 0, len(matches))
	entries := map[string]bool{root: true}
	for trace, m := range matches {
		if m.ambiguous || m.request.Entry == "" {
			gaps++
			continue
		}
		keys = append(keys, trace)
		entries[m.request.Entry] = true
	}
	if len(entries) > 256 {
		return nil, nil, gaps + len(keys)
	}
	slices.Sort(keys)
	requests := make([]blastRequest, 0, len(keys))
	ids := make(map[string]int, len(keys))
	for i, trace := range keys {
		r := matches[trace].request
		if r.Outcome == "unknown" {
			gaps++
		}
		r.ID = i + 1
		requests = append(requests, r)
		ids[trace] = r.ID
	}
	return requests, ids, gaps
}
