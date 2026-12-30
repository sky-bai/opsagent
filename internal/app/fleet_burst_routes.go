package app

import (
	"bytes"
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Paths are counted only on explicitly configured, static-path sources.
// Grouping never exports the query string. Only configured labels can be
// copied to a report or notification. Unlisted paths count toward coverage.
type burstRoute struct {
	Path             string `json:"path,omitempty"`
	Requests         int    `json:"requests"`
	Slow             int    `json:"slow"`
	BaselineRequests int    `json:"baseline_requests"`
	BaselineSlow     int    `json:"baseline_slow"`
}

type burstRoutes struct {
	Scope      string       `json:"scope"`
	Active     int          `json:"active"`
	Comparable int          `json:"comparable"`
	Affected   int          `json:"affected"`
	Top        []burstRoute `json:"top,omitempty"`
}

const burstRouteLimit = 513

var burstPath = regexp.MustCompile(`^/[A-Za-z0-9/_.-]{0,160}$`)

func validBurstPaths(paths []string) bool {
	if len(paths) > 128 {
		return false
	}
	seen := map[string]bool{}
	for _, p := range paths {
		if !burstPath.MatchString(p) || len(p) > 64 || seen[p] {
			return false
		}
		seen[p] = true
	}
	return true
}

func burstRouteQuery(service string, p burstPeak) string {
	if !servicePattern.MatchString(service) {
		return ""
	}
	focus := "_time:[" + p.Start.UTC().Format("2006-01-02T15:04:05Z") + "," + p.End.UTC().Format("2006-01-02T15:04:05Z") + ")"
	return "service:=" + strconv.Quote(service) + ` AND latency_ms:range[0,86400000] | extract_regexp "^(?P<endpoint>/[^?# ]{0,160})(?:[?#]|$)" from uri | stats by (endpoint) count() as total, count() if (latency_ms:range[1500,86400000]) as slow, count() if (` + focus + `) as focus, count() if (` + focus + ` AND latency_ms:range[1500,86400000]) as affected`
}

func parseBurstRoutes(raw []byte, p burstPeak, paths []string) *burstRoutes {
	if len(raw) == 0 || len(raw) > fleetMaxBytes || raw[len(raw)-1] != '\n' || !validBurstPaths(paths) {
		return nil
	}
	v := &burstRoutes{Scope: "undetermined"}
	seen := map[string]bool{}
	var total, slow, focus, affected int
	for len(raw) > 0 {
		line, rest, ok := bytes.Cut(raw, []byte{'\n'})
		var row map[string]string
		if !ok || len(line) > 1024 || decodePolicy(line, &row) != nil || len(row) != 5 {
			return nil
		}
		raw = rest
		path := row["endpoint"]
		if !burstPath.MatchString(path) || seen[path] || len(seen) >= burstRouteLimit-1 {
			return nil
		}
		seen[path] = true
		var n, s, w, k int
		for key, dst := range map[string]*int{"total": &n, "slow": &s, "focus": &w, "affected": &k} {
			num, err := strconv.ParseUint(row[key], 10, 31)
			if err != nil || num > 1_000_000_000 || strconv.FormatUint(num, 10) != row[key] {
				return nil
			}
			*dst = int(num)
		}
		if n == 0 || n > p.WindowRequests-total || w > n || k > w || k > s || s-k > n-w {
			return nil
		}
		total += n
		slow += s
		focus += w
		affected += k
		if w == 0 {
			continue
		}
		v.Active++
		base, prior := n-w, s-k
		if w < 20 || base < 50 {
			continue
		}
		v.Comparable++
		// Compare with the rest of this same window. A very busy endpoint
		// with a steady slow fraction should not be blamed for a new spike.
		cur, ref := int64(k)*int64(base), int64(prior)*int64(w)
		if k < 5 || cur < 3*ref || 20*(cur-ref) < int64(base)*int64(w) {
			continue
		}
		v.Affected++
		if !slices.Contains(paths, path) {
			path = ""
		}
		v.Top = append(v.Top, burstRoute{path, w, k, base, prior})
	}
	if total != p.WindowRequests || slow != p.WindowSlow || focus != p.Requests || affected != p.Slow || v.Active == 0 {
		return nil
	}
	switch {
	case v.Affected == 1:
		v.Scope = "single"
	case v.Affected == v.Active:
		v.Scope = "all_observed"
	case v.Affected > 1:
		v.Scope = "multiple"
	}
	slices.SortFunc(v.Top, func(a, b burstRoute) int {
		return cmp.Or(cmp.Compare(b.Slow, a.Slow), cmp.Compare(a.Requests, b.Requests), strings.Compare(a.Path, b.Path))
	})
	v.Top = v.Top[:min(3, len(v.Top))]
	return v
}

func (v *burstRoutes) message() string {
	if v == nil {
		return ""
	}
	s := fmt.Sprintf("范围 · %d 个活跃接口中，%d 个明显变慢", v.Active, v.Affected)
	switch v.Scope {
	case "all_observed":
		s = fmt.Sprintf("范围 · 本时段全部 %d 个活跃接口均变慢", v.Active)
	case "single":
		if v.Active == 1 {
			s = "范围 · 本时段只观测到 1 个接口，出现明显延迟"
		} else if v.Comparable == v.Active {
			s = fmt.Sprintf("范围 · %d 个活跃接口中仅 1 个明显变慢", v.Active)
		}
	case "undetermined":
		return ""
	}
	if n := v.Active - v.Comparable; n > 0 {
		s += fmt.Sprintf("，%d 个样本不足", n)
	}
	listed := false
	for _, r := range v.Top {
		if r.Path != "" {
			if !listed && v.Affected > 1 {
				s += "\n慢请求最多的接口（次数 / 接口内占比）"
				listed = true
			}
			if v.Affected > 1 {
				s += fmt.Sprintf("\n%s · %d 次 / %.1f%%", r.Path, r.Slow, 100*float64(r.Slow)/float64(r.Requests))
			} else {
				s += fmt.Sprintf("\n%s · %d 次慢请求，占该接口请求的 %.1f%%", r.Path, r.Slow, 100*float64(r.Slow)/float64(r.Requests))
			}
		}
	}
	return s
}
