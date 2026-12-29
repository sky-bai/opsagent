package app

import (
	"io"
	"time"
)

// Observations count distinct operations in a closed cohort, never log lines.
// A missing overlap cannot be interpreted as zero.
type verifyObservation struct {
	Service    string    `json:"service"`
	Source     string    `json:"source"`
	Start      time.Time `json:"start"`
	Minutes    int       `json:"minutes"`
	Signal     string    `json:"signal"`
	Related    string    `json:"related_signal,omitempty"`
	Operations *int      `json:"operations"`
	Matched    *int      `json:"matched"`
	Other      *int      `json:"other,omitempty"`
	Overlap    *int      `json:"overlap,omitempty"`
}
type verifyObservationKey struct {
	verifyKey
	signal, related string
	minutes         int
}
type verifyObservations map[verifyObservationKey]verifyObservation

func (v verifyObservation) valid() bool {
	if !servicePattern.MatchString(v.Service) || !servicePattern.MatchString(v.Source) || v.Start.IsZero() || !v.Start.Equal(v.Start.Truncate(time.Minute)) || v.Minutes < 1 || v.Minutes > 60 ||
		len(proposalOptions(v.Signal)) == 0 || v.Operations == nil || v.Matched == nil || *v.Matched < 0 || *v.Matched > *v.Operations || *v.Operations > 1e9 {
		return false
	}
	if v.Related == "" {
		return v.Other == nil && v.Overlap == nil
	}
	return v.Related != v.Signal && len(proposalOptions(v.Related)) != 0 && v.Other != nil && v.Overlap != nil &&
		*v.Overlap >= 0 && *v.Overlap <= *v.Matched && *v.Overlap <= *v.Other && *v.Other <= *v.Operations && *v.Matched-*v.Overlap <= *v.Operations-*v.Other
}

func readObservations(path string) (verifyObservations, error) {
	if path == "" {
		return nil, nil
	}
	return readExport(path, func(src io.Reader) (verifyObservations, error) {
		var doc struct {
			Schema int                 `json:"schema"`
			Rows   []verifyObservation `json:"rows"`
		}
		b, err := io.ReadAll(io.LimitReader(src, fleetMaxBytes+1))
		if err != nil || len(b) > fleetMaxBytes || decodePolicy(b, &doc) != nil || doc.Schema != 1 || doc.Rows == nil || len(doc.Rows) > 1024 {
			return nil, errObservation
		}
		index := verifyObservations{}
		for _, v := range doc.Rows {
			k := verifyObservationKey{verifyKey{v.Service, v.Source, v.Start.UTC()}, v.Signal, v.Related, v.Minutes}
			if _, exists := index[k]; exists || !v.valid() {
				return nil, errObservation
			}
			index[k] = v
		}
		return index, nil
	})
}

func (o verifyObservations) verdict(v verifyReview, after verifyPoint) (string, string) {
	p := v.proposal
	a := v.before
	if !incidentComplete(a.Window) {
		return "unknown", "incomplete_origin"
	}
	if v.related != "" {
		x, ok := o[verifyObservationKey{verifyKey{a.Service, a.Source, a.Start}, p.Signal, v.related, a.Minutes}]
		if !ok || *x.Operations < 20 || *x.Matched == 0 || *x.Other == 0 {
			return "unknown", "missing_joint_sample"
		}
		if (*x.Overlap > 0) == (p.Prediction == "coincident") {
			return "supported", "joint_observation"
		}
		return "contradicted", "joint_observation"
	}
	if after.Window == nil {
		return "unknown", "missing_next"
	}
	if !incidentComparable(a, after) {
		return "unknown", "incomparable_windows"
	}
	var present bool
	switch p.Signal {
	case "error_lines":
		present = after.Window.Errors > 0
	case "burst":
		present = fleetBurst(a.Window, after.Window)
	default:
		x, ok := o[verifyObservationKey{verifyKey{a.Service, a.Source, after.Start}, p.Signal, "", a.Minutes}]
		if !ok || *x.Operations < 20 {
			return "unknown", "missing_signal_sample"
		}
		present = *x.Matched > 0
		if (p.Signal == "invalid_input" || p.Signal == "timeout" || p.Signal == "rejected") && present && after.Window.Errors == 0 {
			return "unknown", "conflicting_signal"
		}
	}
	reason := "signal_absent"
	if present {
		reason = "signal_present"
	}
	if present == (p.Prediction == "persists") {
		return "supported", reason
	}
	return "contradicted", reason
}
