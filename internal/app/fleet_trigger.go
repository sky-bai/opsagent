package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

const (
	fleetReviewLimit    = 8
	fleetReviewCooldown = 15 * time.Minute
)

var errFleetReviewState = errors.New("无法保留复核额度，请检查专用状态文件和锁")

type fleetReviewState struct {
	Schema int       `json:"schema"`
	End    time.Time `json:"window_end"`
	Last   time.Time `json:"reserved_at"`
	Used   int       `json:"used"`
}

// Reserve before contacting the provider. An ambiguous failure or cancellation
// still costs one slot. This file is shared by one scheduled input stream.
func reserveFleetReview(path string, end, now time.Time) (string, error) {
	if path == "" {
		return "", errFleetReviewState
	}
	lock := path + ".lock"
	if err := os.Mkdir(lock, 0700); err != nil {
		if os.IsExist(err) {
			return "busy", nil
		}
		return "", errFleetReviewState
	}
	defer os.Remove(lock)
	used := 0
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() || info.Size() > 1024 || info.Mode().Perm()&0077 != 0 {
			return "", errFleetReviewState
		}
		raw, err := os.ReadFile(path)
		var prev fleetReviewState
		if err != nil || decodePolicy(raw, &prev) != nil || prev.Schema != 1 || prev.Used < 1 || prev.Used > fleetReviewLimit || prev.End.IsZero() || prev.Last.IsZero() {
			return "", errFleetReviewState
		}
		if !end.After(prev.End) {
			return "replayed_window", nil
		}
		if now.Sub(prev.Last) < fleetReviewCooldown {
			return "cooldown", nil
		}
		if prev.Last.UTC().Format(time.DateOnly) == now.UTC().Format(time.DateOnly) {
			used = prev.Used
		}
		if used >= fleetReviewLimit {
			return "daily_limit", nil
		}
	} else if !os.IsNotExist(err) {
		return "", errFleetReviewState
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".fleet-review-*")
	if err != nil {
		return "", errFleetReviewState
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(fleetReviewState{1, end.UTC(), now.UTC(), used + 1})
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil || os.Rename(f.Name(), path) != nil {
		return "", errFleetReviewState
	}
	return "reserved", nil
}
