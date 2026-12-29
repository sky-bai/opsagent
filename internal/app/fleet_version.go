package app

import (
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Only immutable image-to-commit attestations are treated as build evidence.
// A local Git tag, even an annotated one, remains a mutable candidate.
type fleetVersion struct {
	Service  string `json:"service"`
	Status   string `json:"status"`
	Revision string `json:"revision,omitempty"`
}

type fleetDeployment struct {
	Service string `json:"service"`
	Tag     string `json:"tag,omitempty"`
	Digest  string `json:"digest,omitempty"`
}

type fleetBuild struct {
	Digest   string `json:"digest"`
	Revision string `json:"revision"`
}

var (
	fleetImageTag   = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$`)
	fleetDigest     = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	errFleetVersion = errors.New("请检查部署清单的末窗、服务、镜像标签、摘要和构建提交，部署与构建记录各最多 1024 条")
)

// Require an explicit repository root so a typo cannot select its parent.
func fleetRepoRoot(repo string) bool {
	if repo == "" {
		return false
	}
	info, err := os.Lstat(filepath.Join(repo, ".git"))
	return err == nil && (info.IsDir() || info.Mode().IsRegular())
}

func resolveFleetVersions(ctx context.Context, r fleetReport, path, repo string) ([]fleetVersion, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return readExport(path, func(rd io.Reader) ([]fleetVersion, error) {
		var doc struct {
			Schema      int               `json:"schema"`
			Start       time.Time         `json:"start"`
			End         time.Time         `json:"end"`
			Deployments []fleetDeployment `json:"deployments"`
			Builds      []fleetBuild      `json:"builds"`
		}
		raw, err := io.ReadAll(io.LimitReader(rd, fleetMaxBytes+1))
		if err != nil || len(raw) > fleetMaxBytes || decodePolicy(raw, &doc) != nil || doc.Schema != 1 || !doc.End.Equal(r.End) || !doc.Start.Equal(r.End.Add(-time.Duration(r.Minutes)*time.Minute)) || len(doc.Deployments) == 0 || len(doc.Deployments) > 1024 || len(doc.Builds) > 1024 {
			return nil, errFleetVersion
		}
		builds := map[string]string{}
		for _, b := range doc.Builds {
			if !fleetDigest.MatchString(b.Digest) || !fleetRevision.MatchString(b.Revision) || builds[b.Digest] != "" {
				return nil, errFleetVersion
			}
			builds[b.Digest] = b.Revision
		}
		known := map[string]bool{}
		for _, s := range r.Services {
			known[s.Service] = true
		}
		group := map[string]fleetDeployment{}
		mixed := map[string]bool{}
		for _, d := range doc.Deployments {
			if !known[d.Service] || d.Tag == "" && d.Digest == "" || d.Digest != "" && !fleetDigest.MatchString(d.Digest) || d.Tag != "" && (!fleetImageTag.MatchString(d.Tag) || strings.Contains(d.Tag, "..") || strings.HasSuffix(d.Tag, ".") || strings.HasSuffix(d.Tag, ".lock")) {
				return nil, errFleetVersion
			}
			if prev, ok := group[d.Service]; ok && prev != d {
				mixed[d.Service] = true
			}
			group[d.Service] = d
		}
		out := make([]fleetVersion, 0, len(group))
		for name, d := range group {
			v := fleetVersion{Service: name, Status: "unknown"}
			switch {
			case mixed[name]:
				v.Status = "ambiguous"
			case builds[d.Digest] != "":
				v.Status = "digest_matched"
				v.Revision = builds[d.Digest]
			}
			out = append(out, v)
		}
		slices.SortFunc(out, func(a, b fleetVersion) int { return cmp.Compare(a.Service, b.Service) })
		if !fleetRepoRoot(repo) {
			return out, ctx.Err()
		}
		budget, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		tags := map[string]string{}
		for i, v := range out {
			tag := group[v.Service].Tag
			if tag == "" || v.Status == "ambiguous" {
				continue
			}
			sha, ok := tags[tag]
			if !ok {
				// Resolve the exact tag namespace, then peel annotated tags.
				ref := "refs/tags/" + tag
				oid := strings.TrimSpace(string(fleetGit(budget, repo, 64, "show-ref", "--verify", "--hash", ref)))
				if fleetRevision.MatchString(oid) {
					sha = strings.TrimSpace(string(fleetGit(budget, repo, 64, "rev-parse", "--verify", oid+"^{commit}")))
					if !fleetRevision.MatchString(sha) {
						sha = ""
					}
				}
				tags[tag] = sha
			}
			if sha == "" {
				continue
			}
			switch {
			case v.Revision == "":
				out[i].Status = "tag_candidate"
				out[i].Revision = sha
			case v.Revision != sha:
				out[i].Status = "conflict"
				out[i].Revision = ""
			}
		}
		if err := budget.Err(); err != nil {
			return nil, err
		}
		return out, nil
	})
}
