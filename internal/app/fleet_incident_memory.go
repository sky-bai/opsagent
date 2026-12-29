package app

import (
	"cmp"
	"errors"
	"io"
	"slices"
	"time"
)

// Matches are historical references. Only fixed codes, never executable
// instructions or unreviewed text, may appear in a verification report.
type incidentMatch struct {
	ID         string `json:"id"`
	Revision   int    `json:"revision"`
	PastCause  string `json:"past_cause"`
	Resolution string `json:"resolution"`
	Check      string `json:"check"`
}

type incidentRecord struct {
	ID          string    `json:"id"`
	Revision    int       `json:"revision"`
	Environment string    `json:"environment"`
	Service     string    `json:"service"`
	Source      string    `json:"source"`
	Signal      string    `json:"signal"`
	Status      string    `json:"status"`
	ReviewedAt  time.Time `json:"reviewed_at"`
	ValidUntil  time.Time `json:"valid_until"`
	PastCause   string    `json:"past_cause"`
	Resolution  string    `json:"resolution"`
}

type incidentMemory struct {
	records []incidentRecord
}

var errIncidentMemory = errors.New("请同时提供 --memory 和 --environment，并核对历史记录的范围、时间、编号及原因与解决办法，最多 128 条、64 KiB")

// The cause must also be a valid hypothesis for the case's own signal.
var incidentResolutions = map[string]string{
	"contract_mismatch":   "align_contract",
	"batch_input":         "correct_batch",
	"deadline_budget":     "align_deadlines",
	"downstream_latency":  "optimize_downstream",
	"policy_rejection":    "correct_policy",
	"schedule_gap":        "restore_schedule",
	"execution_failure":   "repair_job",
	"retry_amplification": "limit_retries",
	"repeated_logging":    "deduplicate_logging",
	"workload_change":     "rebalance_load",
}

func (r incidentRecord) check() string {
	for _, option := range proposalOptions(r.Signal) {
		if option.Hypothesis == r.PastCause {
			return option.Check
		}
	}
	return ""
}

func loadIncidentMemory(path, environment string) (*incidentMemory, error) {
	if path == "" && environment == "" {
		return nil, nil
	}
	if path == "" || !alertLabel.MatchString(environment) {
		return nil, errIncidentMemory
	}
	return readExport(path, func(src io.Reader) (*incidentMemory, error) {
		var doc struct {
			Schema int              `json:"schema"`
			Cases  []incidentRecord `json:"cases"`
		}
		raw, err := io.ReadAll(io.LimitReader(src, maxSnapshotBytes+1))
		if err != nil || len(raw) > maxSnapshotBytes || decodePolicy(raw, &doc) != nil || doc.Schema != 1 || doc.Cases == nil || len(doc.Cases) > 128 {
			return nil, errIncidentMemory
		}
		memory := &incidentMemory{}
		seen := map[string]bool{}
		for _, r := range doc.Cases {
			if !caseID.MatchString(r.ID) || seen[r.ID] || r.Revision < 1 || r.Revision > 999999 ||
				!alertLabel.MatchString(r.Environment) || !servicePattern.MatchString(r.Service) || !servicePattern.MatchString(r.Source) ||
				(r.Status != "confirmed" && r.Status != "revoked" && r.Status != "draft") ||
				r.ReviewedAt.IsZero() || !r.ValidUntil.After(r.ReviewedAt) ||
				r.check() == "" || r.Resolution == "" || incidentResolutions[r.PastCause] != r.Resolution {
				return nil, errIncidentMemory
			}
			seen[r.ID] = true
			if r.Status == "confirmed" && r.Environment == environment {
				memory.records = append(memory.records, r)
			}
		}
		slices.SortFunc(memory.records, func(a, b incidentRecord) int {
			if n := b.ReviewedAt.Compare(a.ReviewedAt); n != 0 {
				return n
			}
			return cmp.Compare(a.ID, b.ID)
		})
		return memory, nil
	})
}

func (m *incidentMemory) recall(service, source, signal string, at time.Time) []incidentMatch {
	if m == nil || at.IsZero() {
		return nil
	}
	var matches []incidentMatch
	for _, r := range m.records {
		if r.Service != service || r.Source != source || r.Signal != signal || at.Before(r.ReviewedAt) || !at.Before(r.ValidUntil) {
			continue
		}
		matches = append(matches, incidentMatch{ID: r.ID, Revision: r.Revision, PastCause: r.PastCause, Resolution: r.Resolution, Check: r.check()})
		if len(matches) == 3 {
			break
		}
	}
	return matches
}
