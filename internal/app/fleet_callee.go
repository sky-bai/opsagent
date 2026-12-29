package app

import (
	"bytes"
	"cmp"
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"slices"
	"strconv"
	"strings"
)

type fleetCallees struct {
	Status  string        `json:"status"`
	Targets []fleetCallee `json:"targets"`
}

type fleetCallee struct {
	File     string `json:"file"`
	Line     int    `json:"line"`
	Function string `json:"function"`
}

const fleetCalleeTargets = 4

// Work only from the pinned directory. Even a single unreadable sibling
// may hide a second declaration, so never infer uniqueness from a partial scan.
func findFleetCallees(ctx context.Context, repo, revision, file string, line int) fleetCallees {
	out := fleetCallees{Status: "unavailable", Targets: []fleetCallee{}}
	if ctx.Err() != nil || !fleetRepoRoot(repo) || !fleetRevision.MatchString(revision) ||
		line < 1 || line > 1_000_000 || len(file) > 256 || !fleetGoPath.MatchString(file) ||
		strings.HasSuffix(file, "_test.go") || strings.Contains("/"+file, "/vendor/") {
		return out
	}
	if string(fleetGit(ctx, repo, 32, "cat-file", "-t", revision)) != "commit\n" {
		return out
	}
	tree := revision
	dir := path.Dir(file)
	if dir != "." {
		tree += ":" + dir
	}
	raw := fleetGit(ctx, repo, 1<<20, "ls-tree", "-l", "-z", tree)
	files := map[string]fleetSiteBlob{}
	total := 0
	for len(raw) > 0 {
		var entry []byte
		entry, raw, _ = bytes.Cut(raw, []byte{0})
		meta, rawName, ok := bytes.Cut(entry, []byte{'\t'})
		if !ok {
			return out
		}
		base := string(rawName)
		if !strings.HasSuffix(base, ".go") || strings.HasSuffix(base, "_test.go") ||
			strings.HasPrefix(base, ".") || strings.HasPrefix(base, "_") {
			continue
		}
		m := strings.Fields(string(meta))
		if len(m) != 4 || (m[0] != "100644" && m[0] != "100755") || m[1] != "blob" || !fleetRevision.MatchString(m[2]) {
			return out
		}
		size, err := strconv.Atoi(m[3])
		name := path.Join(dir, base)
		if err != nil || size <= 0 || len(name) > 256 || !fleetGoPath.MatchString(name) {
			return out
		}
		if size > 1<<20 || total+size > fleetSiteBytes || len(files) >= fleetSiteFiles {
			out.Status = "truncated"
			return out
		}
		files[name] = fleetSiteBlob{m[2], size}
		total += size
	}
	fs := token.NewFileSet()
	read := func(name string) *ast.File {
		m, ok := files[name]
		if !ok {
			return nil
		}
		b := fleetGit(ctx, repo, int64(m.size), "cat-file", "blob", m.hash)
		if len(b) != m.size || bytes.Contains(b, []byte("//line ")) || bytes.Contains(b, []byte("/*line ")) {
			return nil
		}
		f, err := parser.ParseFile(fs, name, b, 0)
		if err != nil {
			return nil
		}
		return f
	}
	anchor := read(file)
	if anchor == nil {
		return out
	}
	calls, ok := fleetDirectCalls(fs, anchor, line)
	if !ok {
		out.Status = "ambiguous"
		return out
	}
	if len(calls) == 0 {
		out.Status = "no_calls"
		return out
	}

	// Declaration order and lexical shadowing matter. A selector or function
	// value does not identify a direct same-package declaration.
	bindings := map[string][]fleetCallee{}
	nonFunctions := map[string]bool{}
	for name := range files {
		f := anchor
		if name != file {
			f = read(name)
		}
		if f == nil {
			return out
		}
		if f.Name.Name != anchor.Name.Name {
			continue
		}
		// Alternate builds can expose a type conversion or function variable
		// with the same spelling as a function in a different file.
		for key, obj := range f.Scope.Objects {
			if calls[key] && obj.Kind != ast.Fun {
				nonFunctions[key] = true
			}
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !calls[fn.Name.Name] {
				continue
			}
			key := fn.Name.Name
			target := fleetCallee{name, fs.PositionFor(fn.Pos(), false).Line, key}
			if fn.Body == nil {
				target.Line = 0
			}
			bindings[key] = append(bindings[key], target)
		}
	}
	out.Status = "no_calls"
	for key, found := range bindings {
		if nonFunctions[key] || len(found) != 1 || found[0].Line == 0 {
			out.Status = "ambiguous"
			continue
		}
		out.Targets = append(out.Targets, found[0])
	}
	slices.SortFunc(out.Targets, func(a, b fleetCallee) int {
		return cmp.Or(strings.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line), strings.Compare(a.Function, b.Function))
	})
	if len(out.Targets) > fleetCalleeTargets {
		out.Status = "truncated"
		out.Targets = out.Targets[:fleetCalleeTargets]
	} else if len(out.Targets) > 0 && out.Status != "ambiguous" {
		out.Status = "matched"
	}
	return out
}

func fleetDirectCalls(fs *token.FileSet, f *ast.File, line int) (map[string]bool, bool) {
	covers := func(n ast.Node) bool {
		return fs.PositionFor(n.Pos(), false).Line <= line && line <= fs.PositionFor(n.End(), false).Line
	}
	var anchor *ast.FuncDecl
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Body == nil || !covers(fn) {
			continue
		}
		if anchor != nil {
			return nil, false
		}
		anchor = fn
	}
	if anchor == nil {
		return nil, false
	}
	for _, im := range f.Imports {
		if im.Name != nil && im.Name.Name == "." {
			return nil, false
		}
	}
	calls := map[string]bool{}
	ambiguous := false
	ast.Inspect(anchor.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncLit:
			if covers(x) {
				ambiguous = true
			}
			return false
		case *ast.CallExpr:
			id, ok := ast.Unparen(x.Fun).(*ast.Ident)
			if !ok || id.Name == "_" || id.Name == "init" || len(id.Name) > 128 || (anchor.Recv == nil && anchor.Name.Name == id.Name) {
				return true
			}
			if id.Obj == nil || (id.Obj.Kind == ast.Fun && id.Obj == f.Scope.Lookup(id.Name)) {
				calls[id.Name] = true
			}
		}
		return true
	})
	return calls, !ambiguous
}
