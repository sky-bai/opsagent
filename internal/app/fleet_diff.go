package app

import (
	"bytes"
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"strconv"
	"strings"
)

type fleetDiff struct {
	Status   string `json:"status"`
	Function string `json:"function,omitempty"`
}

// Both revisions have already passed the release-range checks. Resolve exact
// tree entries so a missing path, a symlink and a failed lookup stay distinct.
func fleetDiffBlob(ctx context.Context, repo, rev, file string) (string, bool) {
	raw := fleetGit(ctx, repo, 512, "ls-tree", rev, "--", file)
	if raw == nil {
		return "", false
	}
	if len(raw) == 0 {
		return "", true
	}
	v := strings.Fields(string(raw))
	if len(v) != 4 || (v[0] != "100644" && v[0] != "100755") || v[1] != "blob" || !fleetRevision.MatchString(v[2]) || v[3] != file {
		return "", false
	}
	return v[2], true
}

type diffFunction struct {
	name string
	body []byte
}

// Include signatures so that a resolved direct call can use the declaration
// line as its anchor. Use physical lines only, just as for stack frames.
func fleetDiffFunctions(src []byte, line int) []diffFunction {
	if len(src) == 0 || bytes.Contains(src, []byte("//line ")) || bytes.Contains(src, []byte("/*line ")) {
		return nil
	}
	fs := token.NewFileSet()
	file, err := parser.ParseFile(fs, "", src, parser.SkipObjectResolution)
	if err != nil {
		return nil
	}
	out := []diffFunction{}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		a, b := fs.PositionFor(fn.Pos(), false), fs.PositionFor(fn.End(), false)
		if line == 0 || (a.Line <= line && line <= b.Line) {
			out = append(out, diffFunction{fn.Name.Name, src[a.Offset:b.Offset]})
		}
	}
	return out
}

var fleetDiffHunk = regexp.MustCompile(`^@@ -[0-9]+(,[0-9]+)? \+([0-9]+)(,([0-9]+))? @@`)

// With zero context only additions and replacements occupy lines in the
// target. "+n,0" locates a deletion after n, not a change to the surviving n.
func fleetLineEdited(patch []byte, line int) (bool, bool) {
	seen := false
	for len(patch) > 0 {
		var row []byte
		row, patch, _ = bytes.Cut(patch, []byte{'\n'})
		if !bytes.HasPrefix(row, []byte("@@")) {
			continue
		}
		m := fleetDiffHunk.FindSubmatch(row)
		if m == nil {
			return false, false
		}
		seen = true
		start, err := strconv.Atoi(string(m[2]))
		if err != nil {
			return false, false
		}
		count := 1
		if len(m[4]) != 0 {
			count, err = strconv.Atoi(string(m[4]))
			if err != nil {
				return false, false
			}
		}
		if line >= start && line-start < count {
			return true, true
		}
	}
	return false, seen
}

func compareFleetAnchor(ctx context.Context, repo, base, head, file string, line int) fleetDiff {
	result := fleetDiff{Status: "unavailable"}
	if ctx.Err() != nil || !fleetRepoRoot(repo) || !fleetRevision.MatchString(base) || !fleetRevision.MatchString(head) ||
		!fleetGoPath.MatchString(file) || len(file) > 256 || line < 1 || line > 1_000_000 {
		return result
	}
	to, ok := fleetDiffBlob(ctx, repo, head, file)
	if !ok || to == "" {
		return result
	}
	target := fleetDiffFunctions(fleetGit(ctx, repo, 1<<20, "cat-file", "blob", to), line)
	if len(target) != 1 || len(target[0].name) > 128 {
		return result
	}
	result.Function = target[0].name
	from, ok := fleetDiffBlob(ctx, repo, base, file)
	switch {
	case !ok:
		return result
	case from == "":
		result.Status = "file_added"
		return result
	case from == to:
		result.Status = "unchanged"
		return result
	}
	old := fleetDiffFunctions(fleetGit(ctx, repo, 1<<20, "cat-file", "blob", from), 0)
	if old == nil {
		return result
	}
	// Match the full declaration, including any receiver. Moving a function
	// or removing a sibling need not change a single byte of this function.
	for _, fn := range old {
		if fn.name == result.Function && bytes.Equal(fn.body, target[0].body) {
			result.Status = "file_changed"
			return result
		}
	}
	patch := fleetGit(ctx, repo, 2<<20, "diff", "--no-ext-diff", "--no-textconv", "--no-color",
		"--text", "--diff-algorithm=myers", "--no-indent-heuristic", "--unified=0", "--inter-hunk-context=0", from, to, "--")
	if changed, valid := fleetLineEdited(patch, line); valid {
		result.Status = "function_changed"
		if changed {
			result.Status = "line_changed"
		}
	}
	return result
}
