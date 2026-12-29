package app

import (
	"context"
	"strconv"
	"strings"
)

// Commit identity is the only exported history metadata. A file-level touch
// is a lead, not attribution of a line, a function, or an incident.
type fleetTouches struct {
	Status  string   `json:"status"`
	Commits []string `json:"commits,omitempty"`
}

const fleetTouchLimit = 5

func fleetRangeStatus(ctx context.Context, repo, base, head string) string {
	if !fleetRepoRoot(repo) || !fleetRevision.MatchString(base) || !fleetRevision.MatchString(head) {
		return "range_unavailable"
	}
	switch string(fleetGit(ctx, repo, 16, "rev-parse", "--is-shallow-repository")) {
	case "true\n":
		return "shallow_history"
	case "false\n":
	default:
		return "range_unavailable"
	}
	for _, rev := range []string{base, head} {
		if string(fleetGit(ctx, repo, 16, "cat-file", "-t", rev)) != "commit\n" {
			return "missing_commit"
		}
	}
	if base == head {
		return "same_revision"
	}
	// Resolving the common ancestor also rejects a baseline from an unrelated
	// branch. Do not fall back to HEAD if history is missing.
	common := strings.TrimSpace(string(fleetGit(ctx, repo, 64, "merge-base", base, head)))
	if !fleetRevision.MatchString(common) {
		return "range_unavailable"
	}
	if common != base {
		return "not_ancestor"
	}
	return "verified"
}

// Call only after validating the service's pinned ancestry. Full-history
// follows the parents of merges. Renames are not followed across paths.
func fleetFileTouches(ctx context.Context, repo, base, head, file string) fleetTouches {
	unavailable := fleetTouches{Status: "unavailable"}
	if !fleetRevision.MatchString(base) || !fleetRevision.MatchString(head) || !fleetGoPath.MatchString(file) || len(file) > 256 {
		return unavailable
	}
	raw := fleetGit(ctx, repo, 512, "rev-list", "--full-history", "--topo-order", "--max-count="+strconv.Itoa(fleetTouchLimit+1), base+".."+head, "--", file)
	ids := strings.Fields(string(raw))
	if len(ids) == 0 || len(ids) > fleetTouchLimit+1 {
		return unavailable
	}
	for _, id := range ids {
		if !fleetRevision.MatchString(id) || id == base {
			return unavailable
		}
	}
	if len(ids) > fleetTouchLimit {
		return fleetTouches{Status: "truncated", Commits: ids[:fleetTouchLimit]}
	}
	return fleetTouches{Status: "complete", Commits: ids}
}
