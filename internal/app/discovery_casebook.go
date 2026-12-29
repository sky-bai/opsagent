package app

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
)

type caseRecall struct {
	Status     string          `json:"status"`
	References []caseReference `json:"references,omitempty"`
}

func (c *monitorConfig) loadCasebook(path string) error {
	if c.aiCaseReferences && (!c.ai || path == "" || c.caseEnv == "") {
		return errors.New("--ai-case-references 需同时指定 --ai、--casebook、--casebook-env 和 --discovery-rca")
	}
	if path == "" && c.caseEnv == "" {
		return nil
	}
	if path == "" || !alertLabel.MatchString(c.caseEnv) || !c.stream.discover || !c.stream.rca || c.demo {
		return errors.New("--casebook 和 --casebook-env 需同时指定且仅适用于 --discovery-rca")
	}
	book, err := readCasebook(path)
	if err != nil {
		return err
	}
	c.book = book
	return nil
}

// Called after notification, before optional ranking.
// Rebuild the same evidence projection as the ranker, never use its choice
// or let a historical reference become an input to its own retrieval.
func (c monitorConfig) recallCases(e *incident) {
	d := e.Discovery
	if d == nil || c.book == nil {
		return
	}
	d.CasebookStatus = "enabled"
	for _, row := range d.Routes {
		if row.RCA == nil {
			continue
		}
		row.RCA.Review = nil
		recall := &caseRecall{Status: "insufficient"}
		row.RCA.Recall = recall
		if d.State != "ready" || d.End.IsZero() {
			continue
		}
		var signals []string
		for _, candidate := range discoveryEvidence(row).Candidates {
			// A dependency conflicting with the service window needs review.
			if len(candidate.Counter) == 0 {
				signals = append(signals, candidate.ID)
			}
		}
		if len(signals) == 0 {
			continue
		}
		recall.Status = "no_match"
		for _, hit := range c.book.find(c.caseEnv, c.service, d.End, signals) {
			recall.References = append(recall.References, hit.reference())
		}
		if len(recall.References) > 0 {
			recall.Status = "matched"
		}
	}
	trimCasebook(e)
}

func trimCasebook(e *incident) {
	d := e.Discovery
	// A large existing incident must remain writable even without room for
	// the optional annotations. Never drop current observations to fit them.
	if raw, err := json.Marshal(e); err != nil || len(raw) > incidentBytes(e) {
		// The summary is derived. Drop it before losing source observations.
		if e.Report != nil {
			e.Report = nil
			if raw, err := json.Marshal(e); err == nil && len(raw) <= incidentBytes(e) {
				return
			}
		}
		for _, row := range d.Routes {
			if row.RCA != nil {
				row.RCA.Recall = nil
			}
		}
		d.CasebookStatus = "omitted"
		if raw, err := json.Marshal(e); err != nil || len(raw) > incidentBytes(e) {
			d.CasebookStatus = ""
		}
	}
}

// One namespace per route decision. A repair shares the same projection.
// The lookup table lives only until the validated choice has been resolved.
func attachCaseReferences(in *rcaInput, recall *caseRecall) map[string]*caseReference {
	if recall == nil || recall.Status != "matched" || len(recall.References) == 0 {
		return nil
	}
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil
	}
	prefix := "ref_" + hex.EncodeToString(nonce[:]) + "_"
	refs := make(map[string]*caseReference)
	in.CaseSignals = make(map[string][]string)
	for i := range recall.References {
		ref := &recall.References[i]
		for j := range in.Candidates {
			c := &in.Candidates[j]
			if c.ID != ref.direction || len(c.Counter) > 0 {
				continue
			}
			key := prefix + strconv.Itoa(i)
			c.Reviews = append(c.Reviews, key)
			in.CaseSignals[key] = ref.Matched
			refs[key] = ref
			break
		}
	}
	return refs
}
