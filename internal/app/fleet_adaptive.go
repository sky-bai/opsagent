package app

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"
)

type fleetCadence struct {
	digest   string
	interval time.Duration
}

func validEvidenceDigest(digest string) bool {
	if digest == "" {
		return true // Legacy or fixed cadence.
	}
	_, err := hex.DecodeString(digest)
	return err == nil && len(digest) == sha256.Size*2
}

// Compare only the candidates that could actually reach the provider. Local
// aliases are included in the digest, never added to the outgoing prompt.
// Ranking changes, window timestamps and small count fluctuations should not
// turn the same evidence into a new request.
func adaptiveFleetCadence(r fleetReport, facts []proposalFact) fleetCadence {
	sources := make(map[string]string, len(r.Services))
	for _, s := range r.Services {
		sources[s.Service] = s.Source
	}
	interval := time.Hour
	keys := make([]string, 0, len(facts))
	for _, f := range facts {
		severe := f.Count >= 100 || f.Signal == "job_anomaly" || f.Signal == "retry_storm" || f.Trend == "spike"
		if severe {
			interval = 30 * time.Minute
		}
		// Job failures and missed starts have different allowed explanations.
		var options []string
		for _, opt := range f.Options {
			options = append(options, opt.Hypothesis)
		}
		keys = append(keys, fmt.Sprintf("%s/%s/%s/%s/%t/%s", f.service, sources[f.service], f.Signal, f.Trend, severe, strings.Join(options, ",")))
	}
	slices.Sort(keys)
	digest := sha256.Sum256([]byte(strings.Join(keys, "\n")))
	return fleetCadence{digest: hex.EncodeToString(digest[:]), interval: interval}
}
