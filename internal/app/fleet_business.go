package app

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"time"
)

type fleetBusinessPolicy struct {
	Codebook []fleetBusinessCode `json:"codebook,omitempty"`
}

type fleetBusinessCode struct {
	Code     *int   `json:"code"`
	Class    string `json:"class"`
	File     string `json:"file,omitempty"`
	Constant string `json:"constant,omitempty"`
	Revision string `json:"revision,omitempty"`
}

type fleetBusinessReview struct {
	Service      string                  `json:"service"`
	Rejected     int                     `json:"rejected"`
	Faults       int                     `json:"faults"`
	Unclassified int                     `json:"unclassified"`
	Locations    []fleetBusinessLocation `json:"locations,omitempty"`
}

type fleetBusinessLocation struct {
	Class    string `json:"class"`
	Requests int    `json:"requests"`
	Status   string `json:"status"`
	File     string `json:"file,omitempty"`
	Constant string `json:"constant,omitempty"`
	Revision string `json:"revision,omitempty"`
	Line     int    `json:"line,omitempty"`
}

func (v fleetBusinessReview) writeText(b *strings.Builder) {
	fmt.Fprintf(b, "业务失败 %s  预期拒绝 %d  疑似异常 %d  未分类 %d\n", v.Service, v.Rejected, v.Faults, v.Unclassified)
	for _, l := range v.Locations {
		fmt.Fprintf(b, "  常量核对 %s  请求 %d  %s", l.Class, l.Requests, l.Status)
		if l.Line > 0 {
			fmt.Fprintf(b, "  %s:%d  %s  %s", l.File, l.Line, l.Constant, l.Revision)
		}
		b.WriteByte('\n')
	}
}

// Called after resolveFleetOutcomes checks per-service policies and duplicate
// observations. Classification uses only reviewed rules, never source text.
func inspectFleetBusiness(ctx context.Context, d fleetRequestExport, repo string) ([]fleetBusinessReview, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	books := map[string][]fleetBusinessCode{}
	targets := 0
	for _, p := range d.Policies {
		if _, dup := books[p.Service]; dup || len(p.Codebook) > 64 {
			return nil, errFleetRequests
		}
		seen := map[int]bool{}
		for _, c := range p.Codebook {
			if c.Code == nil || int(int32(*c.Code)) != *c.Code || seen[*c.Code] || slices.Contains(p.SuccessCodes, *c.Code) ||
				(c.Class != "rejection" && c.Class != "fault") {
				return nil, errFleetRequests
			}
			seen[*c.Code] = true
			if c.File == "" && c.Constant == "" && c.Revision == "" {
				continue
			}
			targets++
			if targets > 32 || len(c.File) > 256 || !fleetGoPath.MatchString(c.File) ||
				len(c.Constant) > 128 || !token.IsIdentifier(c.Constant) || c.Constant == "_" ||
				c.Revision != "" && !fleetRevision.MatchString(c.Revision) {
				return nil, errFleetRequests
			}
		}
		books[p.Service] = p.Codebook
	}

	counts := map[string]map[int]int{}
	seen := map[[2]string]bool{}
	for _, v := range d.Requests {
		key := [2]string{v.Service, v.ID}
		if v.Outcome != "failed" || v.HTTPStatus == nil || *v.HTTPStatus/100 != 2 || v.BusinessCode == nil || seen[key] {
			continue
		}
		seen[key] = true
		if counts[v.Service] == nil {
			counts[v.Service] = map[int]int{}
		}
		counts[v.Service][*v.BusinessCode]++
	}
	names := make([]string, 0, len(counts))
	for name := range counts {
		names = append(names, name)
	}
	slices.Sort(names)
	budget, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var head string
	if targets > 0 && len(names) > 0 && fleetRepoRoot(repo) {
		head = strings.TrimSpace(string(fleetGit(budget, repo, 64, "rev-parse", "--verify", "HEAD")))
	}
	var out []fleetBusinessReview
	for _, name := range names {
		v := fleetBusinessReview{Service: name}
		for _, c := range books[name] {
			n := counts[name][*c.Code]
			if n == 0 {
				continue
			}
			delete(counts[name], *c.Code)
			if c.Class == "rejection" {
				v.Rejected += n
			} else {
				v.Faults += n
			}
			if c.File != "" {
				v.Locations = append(v.Locations, c.locate(budget, repo, head, n))
			}
		}
		for _, n := range counts[name] {
			v.Unclassified += n
		}
		out = append(out, v)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (c fleetBusinessCode) locate(ctx context.Context, repo, head string, n int) fleetBusinessLocation {
	l := fleetBusinessLocation{Class: c.Class, Requests: n, Status: "not_checked"}
	if repo == "" {
		return l
	}
	l.Status = "source_unavailable"
	rev := c.Revision
	if rev == "" {
		rev = head
	}
	if !fleetRepoRoot(repo) || !fleetRevision.MatchString(rev) || string(fleetGit(ctx, repo, 32, "cat-file", "-t", rev)) != "commit\n" {
		return l
	}
	meta := strings.Fields(string(fleetGit(ctx, repo, 512, "ls-tree", rev, "--", c.File)))
	if len(meta) != 4 || meta[0] != "100644" && meta[0] != "100755" || meta[1] != "blob" || !fleetRevision.MatchString(meta[2]) || meta[3] != c.File {
		return l
	}
	src := fleetGit(ctx, repo, 1<<20, "cat-file", "blob", meta[2])
	if len(src) == 0 {
		return l
	}
	line, code := fleetBusinessLiteral(src, c.Constant)
	switch {
	case line == 0:
		l.Status = "unresolved"
	case code != *c.Code:
		l.Status = "value_mismatch"
	default:
		l.File, l.Constant, l.Revision, l.Line = c.File, c.Constant, rev, line
		l.Status = "revision_matched"
		if c.Revision == "" {
			l.Status = "local_candidate"
		}
	}
	return l
}

// Only an unambiguous package-level literal is evidence. Never evaluate code,
// infer iota or trust //line directives for the physical declaration line.
func fleetBusinessLiteral(src []byte, name string) (int, int) {
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, "", src, parser.SkipObjectResolution)
	if err != nil {
		return 0, 0
	}
	var line, code int
	for _, decl := range f.Decls {
		g, ok := decl.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, spec := range g.Specs {
			v := spec.(*ast.ValueSpec)
			for i, id := range v.Names {
				if id.Name != name {
					continue
				}
				if line != 0 || len(v.Values) != len(v.Names) {
					return 0, 0
				}
				expr := ast.Unparen(v.Values[i])
				sign := ""
				if u, ok := expr.(*ast.UnaryExpr); ok && (u.Op == token.SUB || u.Op == token.ADD) {
					sign, expr = u.Op.String(), ast.Unparen(u.X)
				}
				lit, ok := expr.(*ast.BasicLit)
				if !ok || lit.Kind != token.INT {
					return 0, 0
				}
				value, err := strconv.ParseInt(sign+lit.Value, 0, 32)
				if err != nil {
					return 0, 0
				}
				line, code = fs.PositionFor(id.Pos(), false).Line, int(value)
			}
		}
	}
	return line, code
}
