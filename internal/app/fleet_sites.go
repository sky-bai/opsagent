package app

import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	fleetSiteFiles      = 128
	fleetSiteBytes      = 8 << 20
	fleetSiteCandidates = 8
)

type fleetSite struct {
	Service     string `json:"service"`
	Constant    string `json:"constant,omitempty"`
	Declaration string `json:"declaration,omitempty"`
	Revision    string `json:"revision,omitempty"`
	Anchor      string `json:"anchor,omitempty"`
	Status      string `json:"status"`
	Kind        string `json:"kind,omitempty"`
	File        string `json:"file,omitempty"`
	Function    string `json:"function,omitempty"`
	Line        int    `json:"line,omitempty"`
}

func (v fleetSite) writeText(b *strings.Builder) {
	fmt.Fprintf(b, "业务分支 %s  %s", v.Service, v.Status)
	if v.Constant != "" {
		fmt.Fprintf(b, "  %s  %s  %s  %s", v.Constant, v.Declaration, v.Anchor, v.Revision)
	}
	if v.Line > 0 {
		fmt.Fprintf(b, "  %s  %s:%d  %s", v.Kind, v.File, v.Line, v.Function)
	}
	b.WriteByte('\n')
}

type fleetSiteTarget struct {
	base            fleetSite
	location        fleetBusinessLocation
	pkg, importPath string
	hits            []fleetSite
	partial         bool
}

type fleetSiteBudget struct {
	files, bytes          int
	repo                  string
	searched, searchBytes int
}

func locateFleetSites(ctx context.Context, r fleetReport, repo string) ([]fleetSite, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	budget, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	byRevision := map[string][]*fleetSiteTarget{}
	var revisions []string
	var out []fleetSite
	for _, row := range r.Business {
		covered, verified := 0, false
		for _, l := range row.Locations {
			if (l.Status != "revision_matched" && l.Status != "local_candidate") || !fleetRevision.MatchString(l.Revision) ||
				len(l.File) > 256 || !fleetGoPath.MatchString(l.File) || l.Line <= 0 || len(l.Constant) > 128 || !token.IsIdentifier(l.Constant) || l.Constant == "_" {
				continue
			}
			covered += l.Requests
			verified = true
			if byRevision[l.Revision] == nil {
				revisions = append(revisions, l.Revision)
			}
			base := fleetSite{Service: row.Service, Constant: l.Constant, Revision: l.Revision, Anchor: l.Status, Declaration: l.File}
			byRevision[l.Revision] = append(byRevision[l.Revision], &fleetSiteTarget{base: base, location: l})
		}
		if covered < row.Rejected+row.Faults+row.Unclassified || !verified {
			out = append(out, fleetSite{Service: row.Service, Status: "no_anchor"})
		}
	}
	limits := fleetSiteBudget{repo: repo}
	for _, rev := range revisions {
		targets := byRevision[rev]
		if fleetRepoRoot(repo) && string(fleetGit(budget, repo, 32, "cat-file", "-t", rev)) == "commit\n" {
			tree := fleetGit(budget, repo, 2<<20, "ls-tree", "-r", "-l", "-z", rev)
			limits.scan(budget, tree, targets, func(hash string) []byte {
				return fleetGit(budget, repo, 1<<20, "cat-file", "blob", hash)
			})
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for _, t := range targets {
			t.partial = t.partial || budget.Err() != nil
			out = append(out, t.results()...)
		}
	}
	return out, nil
}

func (t *fleetSiteTarget) results() []fleetSite {
	v := t.base
	switch {
	case t.partial:
		v.Status = "truncated"
	case t.pkg == "":
		v.Status = "source_unavailable"
	case len(t.hits) == 0:
		v.Status = "not_found"
	default:
		return t.hits
	}
	return append(t.hits, v)
}

type fleetSiteBlob struct {
	hash string
	size int
}

// Read a bounded list of regular committed files. No path from a request is
// opened on disk. Only exact blob IDs can reach the source reader.
func (b *fleetSiteBudget) scan(ctx context.Context, tree []byte, targets []*fleetSiteTarget, load func(string) []byte) {
	files := map[string]fleetSiteBlob{}
	var paths []string
	incomplete := len(tree) == 0
	for len(tree) > 0 {
		var entry []byte
		entry, tree, _ = bytes.Cut(tree, []byte{0})
		info, raw, ok := bytes.Cut(entry, []byte{'\t'})
		name := string(raw)
		if !ok || strings.HasSuffix(name, "_test.go") || strings.Contains("/"+name, "/vendor/") {
			continue
		}
		mod := path.Base(name) == "go.mod"
		if !mod && !strings.HasSuffix(name, ".go") {
			continue
		}
		if mod {
			files[name] = fleetSiteBlob{}
		}
		m := strings.Fields(string(info))
		if len(m) != 4 || (m[0] != "100644" && m[0] != "100755") || m[1] != "blob" || !fleetRevision.MatchString(m[2]) ||
			len(name) > 256 || !mod && !fleetGoPath.MatchString(name) {
			incomplete = true
			continue
		}
		size, err := strconv.Atoi(m[3])
		if err != nil || size <= 0 || size > 1<<20 {
			incomplete = true
			continue
		}
		files[name] = fleetSiteBlob{m[2], size}
		if !mod {
			paths = append(paths, name)
		}
	}
	cache := map[string][]byte{}
	read := func(name string) []byte {
		if data, ok := cache[name]; ok {
			return data
		}
		meta, ok := files[name]
		if !ok || meta.hash == "" {
			return nil
		}
		if ctx.Err() != nil || b.files >= fleetSiteFiles || b.bytes+meta.size > fleetSiteBytes {
			incomplete = true
			return nil
		}
		b.files++
		b.bytes += meta.size
		data := load(meta.hash)
		if len(data) != meta.size {
			incomplete = true
			data = nil
		}
		cache[name] = data
		return data
	}

	// Verify the declaration before looking for references. Load anchor
	// files first, even if they occur past the normal scan cutoff.
	for _, t := range targets {
		src := read(t.location.File)
		if len(src) == 0 {
			continue
		}
		line, _ := fleetBusinessLiteral(src, t.location.Constant)
		if line != t.location.Line {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), "", src, parser.PackageClauseOnly)
		if err != nil {
			continue
		}
		t.pkg = f.Name.Name
		t.importPath = fleetSiteImport(t.location.File, files, read)
	}
	slices.Sort(paths)
	if b.repo != "" && len(paths) > 32 {
		var partial bool
		paths, partial = b.prefilter(ctx, paths, targets, files)
		incomplete = incomplete || partial
	}
	for _, name := range paths {
		src := read(name)
		if len(src) == 0 {
			continue
		}
		// Object resolution distinguishes local variables from imported
		// package qualifiers and package-level constants.
		if !slices.ContainsFunc(targets, func(t *fleetSiteTarget) bool {
			return t.pkg != "" && !t.partial && bytes.Contains(src, []byte(t.location.Constant))
		}) {
			continue
		}
		fs := token.NewFileSet()
		f, err := parser.ParseFile(fs, "", src, 0)
		if err != nil {
			incomplete = true
			continue
		}
		for _, t := range targets {
			if t.pkg != "" && !t.partial && bytes.Contains(src, []byte(t.location.Constant)) {
				t.inspect(fs, f, name)
			}
		}
	}
	for _, t := range targets {
		t.partial = t.partial || incomplete
	}
}

// Narrow a large tree to files that mention an anchor before loading ASTs.
// Only regular, size-checked paths from the pinned tree are searched. Include
// the declaration as a positive control so a failed grep never means no hits.
func (b *fleetSiteBudget) prefilter(ctx context.Context, paths []string, targets []*fleetSiteTarget, files map[string]fleetSiteBlob) ([]string, bool) {
	args := []string{"grep", "--no-textconv", "--threads=1", "-a", "-l", "-z", "-F"}
	var control, rev string
	for _, t := range targets {
		if t.pkg == "" {
			continue
		}
		args = append(args, "-e", t.location.Constant)
		control, rev = t.location.File, t.location.Revision
	}
	if control == "" {
		return nil, false
	}
	args = append(args, rev, "--")
	selected := map[string]bool{}
	partial := false
	length := 0
	for _, name := range append([]string{control}, paths...) {
		if selected[name] {
			continue
		}
		size := files[name].size
		if b.searched >= 2048 || b.searchBytes+size > 16<<20 || length+len(name)+1 > 90<<10 {
			partial = true
			continue
		}
		length += len(name) + 1
		b.searched++
		b.searchBytes += size
		selected[name] = true
		args = append(args, name)
	}
	if !selected[control] {
		return nil, true
	}
	raw := fleetGit(ctx, b.repo, 256<<10, args...)
	var hits []string
	found := false
	for _, item := range strings.Split(string(raw), "\x00") {
		if item == "" {
			continue
		}
		name, ok := strings.CutPrefix(item, rev+":")
		if !ok || !selected[name] {
			return paths, true
		}
		found = found || name == control
		hits = append(hits, name)
	}
	if !found {
		return paths, true
	}
	slices.Sort(hits)
	return hits, partial
}

// Only a matching full import path qualifies. A package's declared name may
// differ from the final component of its module path.
func fleetSiteImport(file string, files map[string]fleetSiteBlob, read func(string) []byte) string {
	dir := path.Dir(file)
	for root := dir; ; root = path.Dir(root) {
		name := path.Join(root, "go.mod")
		if _, ok := files[name]; ok {
			for _, line := range strings.Split(string(read(name)), "\n") {
				parts := strings.Fields(line)
				if len(parts) < 2 || parts[0] != "module" {
					continue
				}
				mod := parts[1]
				if s, err := strconv.Unquote(mod); err == nil {
					mod = s
				}
				if mod == "" || path.Clean(mod) != mod || strings.HasPrefix(mod, ".") || strings.HasPrefix(mod, "/") {
					return ""
				}
				if dir == root {
					return mod
				}
				return mod + "/" + strings.TrimPrefix(dir, root+"/")
			}
			return ""
		}
		if root == "." {
			return ""
		}
	}
}

func (t *fleetSiteTarget) inspect(fs *token.FileSet, f *ast.File, file string) {
	same := path.Dir(file) == path.Dir(t.location.File)
	if same && f.Name.Name != t.pkg {
		return
	}
	var alias string
	for _, imp := range f.Imports {
		if imp.Name != nil && imp.Name.Name == "." {
			return
		}
		p, err := strconv.Unquote(imp.Path.Value)
		if same || err != nil || p == "" || p != t.importPath {
			continue
		}
		if alias != "" {
			return
		}
		alias = t.pkg
		if imp.Name != nil {
			alias = imp.Name.Name
		}
	}
	if !same && (alias == "" || alias == "_" || !ast.IsExported(t.location.Constant)) {
		return
	}

	matches := func(expr ast.Expr) bool {
		if same {
			id, ok := ast.Unparen(expr).(*ast.Ident)
			if !ok || id.Name != t.location.Constant {
				return false
			}
			if id.Obj == nil {
				return true
			}
			return file == t.location.File && id.Obj.Kind == ast.Con && id.Obj == f.Scope.Lookup(id.Name)
		}
		sel, ok := ast.Unparen(expr).(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != t.location.Constant {
			return false
		}
		id, ok := ast.Unparen(sel.X).(*ast.Ident)
		return ok && id.Name == alias && id.Obj == nil
	}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil || len(fn.Name.Name) > 128 {
			continue
		}
		ast.Inspect(fn.Body, func(node ast.Node) bool {
			var args []ast.Expr
			var kind string
			switch n := node.(type) {
			case *ast.FuncLit:
				return false
			case *ast.ReturnStmt:
				kind, args = "return", n.Results
			case *ast.CallExpr:
				if !fleetSiteResponse(n.Fun) {
					return true
				}
				kind, args = "response", n.Args
			default:
				return true
			}
			for _, arg := range args {
				if !matches(arg) && !fleetSitePayload(arg, matches) {
					continue
				}
				if len(t.hits) >= fleetSiteCandidates {
					t.partial = true
					return false
				}
				v := t.base
				v.File, v.Function, v.Line = file, fn.Name.Name, fs.PositionFor(node.Pos(), false).Line
				v.Kind, v.Status = kind, "candidate"
				t.hits = append(t.hits, v)
				break
			}
			return true
		})
	}
}

func fleetSiteResponse(expr ast.Expr) bool {
	var name string
	switch f := ast.Unparen(expr).(type) {
	case *ast.Ident:
		name = f.Name
	case *ast.SelectorExpr:
		name = f.Sel.Name
	}
	switch name {
	case "JSON", "JSONP", "PureJSON", "AbortWithStatusJSON", "Fail", "Failure", "FailWithCode", "WriteError", "SendError", "Respond", "Reply", "ErrorWithCode", "ErrorWithCodeAndData":
		return true
	}
	return false
}

func fleetSitePayload(arg ast.Expr, matches func(ast.Expr) bool) bool {
	arg = ast.Unparen(arg)
	if ptr, ok := arg.(*ast.UnaryExpr); ok && ptr.Op == token.AND {
		arg = ast.Unparen(ptr.X)
	}
	lit, ok := arg.(*ast.CompositeLit)
	if !ok {
		return false
	}
	for _, elt := range lit.Elts {
		pair, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		var key string
		switch k := pair.Key.(type) {
		case *ast.Ident:
			key = k.Name
		case *ast.BasicLit:
			key, _ = strconv.Unquote(k.Value)
		}
		switch strings.ToLower(key) {
		case "code", "errcode", "errorcode", "err_code", "error_code":
			if matches(pair.Value) {
				return true
			}
		}
	}
	return false
}
