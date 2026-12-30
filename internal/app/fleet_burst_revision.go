package app

import (
	"bytes"
	"context"
	"path"
	"time"
)

// A service can log shortened paths, including paths that omit an
// intermediate package. Only an explicit operator mapping can disambiguate.
type burstSourcePath struct {
	Service string `json:"service"`
	Logged  string `json:"logged"`
	File    string `json:"file"`
}

type burstPathKey struct{ service, logged string }

func (c burstConfig) sourceMap(names []string) (map[burstPathKey]string, bool) {
	if len(c.SourcePaths) > 128 || len(c.SourcePaths) > 0 && !c.CodeLocations {
		return nil, false
	}
	allowed := burstDependencyScope(names)
	paths := make(map[burstPathKey]string)
	for _, item := range c.SourcePaths {
		key := burstPathKey{item.Service, item.Logged}
		if !allowed[item.Service] || paths[key] != "" || len(item.Logged) > 131 || len(item.File) > 256 ||
			!fleetGoPath.MatchString(item.Logged) || !fleetGoPath.MatchString(item.File) || path.Base(item.Logged) != path.Base(item.File) {
			return nil, false
		}
		paths[key] = item.File
	}
	return paths, true
}

// resolveBurstFrames keeps the observed positions in order even on a partial
// match. Unlike manually supplied frames, a log-derived caller is never
// resolved against the checkout's HEAD. Only use the window's build mapping.
func resolveBurstFrames(ctx context.Context, frames []fleetFrame, repo string, versions []fleetVersion, paths map[burstPathKey]string) []fleetLocation {
	budget, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	byService := make(map[string]fleetVersion)
	for _, v := range versions {
		if prev, ok := byService[v.Service]; ok && prev != v {
			v = fleetVersion{Service: v.Service, Status: "ambiguous"}
		}
		byService[v.Service] = v
	}
	// At most five services in a burst. Cache complete tree listings, even
	// on failure, to bound work when several callers share a deployment.
	trees := make(map[string][]byte)
	repoOK := fleetRepoRoot(repo)
	out := make([]fleetLocation, len(frames))
	for i, f := range frames {
		l := &out[i]
		if !servicePattern.MatchString(f.Service) || len(f.File) > 256 || !fleetGoPath.MatchString(f.File) || f.Line < 1 || f.Line > 1_000_000 || f.Revision != "" && !fleetRevision.MatchString(f.Revision) {
			l.Status = "invalid_frame"
			continue
		}
		l.fleetFrame = f
		v := byService[f.Service]
		switch {
		case repo == "" && versions == nil:
			l.Status = "frame_only"
		case v.Status == "ambiguous" || v.Status == "conflict":
			l.Status = v.Status
		case v.Status != "digest_matched" && v.Status != "tag_candidate" || !fleetRevision.MatchString(v.Revision):
			l.Status = "version_unknown"
		case f.Revision != "" && f.Revision != v.Revision:
			l.Status = "revision_mismatch"
		case repo == "":
			l.Status = "frame_only"
		case !repoOK:
			l.Status = "source_unavailable"
		case i >= 32 || budget.Err() != nil:
			l.Status = "truncated"
		default:
			l.Revision = v.Revision
			tree, ok := trees[v.Revision]
			if !ok {
				if len(trees) >= 5 {
					l.Status = "truncated"
					continue
				}
				if string(fleetGit(budget, repo, 32, "cat-file", "-t", v.Revision)) == "commit\n" {
					tree = fleetGit(budget, repo, 2<<20, "ls-tree", "-r", "-z", "--name-only", v.Revision)
				}
				trees[v.Revision] = tree
			}
			name, status := burstCommittedPath(tree, f.File)
			if target := paths[burstPathKey{f.Service, f.File}]; target != "" {
				// Exact, service-scoped overrides must also exist in this commit.
				// Do not fall back to another file if the mapping is stale.
				if len(tree) == 0 || tree[len(tree)-1] != 0 || !bytes.HasPrefix(tree, []byte(target+"\x00")) && !bytes.Contains(tree, []byte("\x00"+target+"\x00")) {
					l.Status = "source_unavailable"
					continue
				}
				name, status = target, ""
			}
			if status != "" {
				l.Status = status
				continue
			}
			l.File = name
			// Reuse the exact regular-blob and Go AST checks. History traversal
			// is unnecessary: this is a log site, not a regression attribution.
			l.resolve(budget, repo, v.Revision, false)
			if l.Status == "revision_matched" && v.Status == "tag_candidate" {
				l.Status = "tag_candidate"
			}
		}
	}
	return out
}

// A caller may contain only the last directory and basename. Count all
// matches (even disallowed names or symlinks) before accepting a unique one.
// A root-level file cannot shadow another path with the same suffix.
func burstCommittedPath(tree []byte, file string) (string, string) {
	if len(tree) == 0 || tree[len(tree)-1] != 0 {
		return "", "source_unavailable"
	}
	suffix := []byte("/" + file)
	var match []byte
	for len(tree) > 0 {
		var path []byte
		path, tree, _ = bytes.Cut(tree, []byte{0})
		if !bytes.Equal(path, suffix[1:]) && !bytes.HasSuffix(path, suffix) {
			continue
		}
		if match != nil {
			return "", "ambiguous_path"
		}
		match = path
	}
	if len(match) > 256 || !fleetGoPath.Match(match) {
		return "", "source_unavailable"
	}
	return string(match), ""
}
