package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

type fleetFrame struct {
	Service  string `json:"service"`
	File     string `json:"file"`
	Line     int    `json:"line"`
	Revision string `json:"revision,omitempty"`
}

type fleetLocation struct {
	fleetFrame
	Status   string `json:"status"`
	Function string `json:"function,omitempty"`
	Commit   string `json:"commit,omitempty"`
}

var (
	errFleetCode  = errors.New("请检查末窗报错服务的 Go 栈帧、相对路径、行号及版本，最多 32 帧")
	fleetGoPath   = regexp.MustCompile(`^([a-zA-Z0-9_][a-zA-Z0-9_.-]*/)*[a-zA-Z0-9_][a-zA-Z0-9_.-]*\.go$`)
	fleetRevision = regexp.MustCompile(`^[a-f0-9]{40}$`)
)

// Read only the pinned, committed tree. Never build the repository or open
// stack paths from the working directory, including symlinks and dirty files.
func locateFleetCode(ctx context.Context, r fleetReport, path, repo string) ([]fleetLocation, error) {
	return locateVersionedFleetCode(ctx, r, path, repo, nil)
}

func locateVersionedFleetCode(ctx context.Context, r fleetReport, path, repo string, versions []fleetVersion) ([]fleetLocation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	frames, err := readExport(path, func(rd io.Reader) ([]fleetFrame, error) {
		var doc struct {
			Schema int          `json:"schema"`
			Start  time.Time    `json:"start"`
			End    time.Time    `json:"end"`
			Frames []fleetFrame `json:"frames"`
		}
		b, err := io.ReadAll(io.LimitReader(rd, fleetMaxBytes+1))
		if err != nil || len(b) > fleetMaxBytes || decodePolicy(b, &doc) != nil || doc.Schema != 1 || !doc.End.Equal(r.End) || !doc.Start.Equal(r.End.Add(-time.Duration(r.Minutes)*time.Minute)) || len(doc.Frames) == 0 || len(doc.Frames) > 32 {
			return nil, errFleetCode
		}
		active := map[string]bool{}
		for _, s := range r.Services {
			active[s.Service] = s.latestErrors() > 0
		}
		for _, f := range doc.Frames {
			if !active[f.Service] || len(f.File) > 256 || !fleetGoPath.MatchString(f.File) || f.Line < 1 || f.Line > 1_000_000 || f.Revision != "" && !fleetRevision.MatchString(f.Revision) {
				return nil, errFleetCode
			}
		}
		return doc.Frames, nil
	})
	if err != nil {
		return nil, err
	}
	budget, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var head string
	var full bool
	if fleetRepoRoot(repo) {
		parts := strings.Split(string(fleetGit(budget, repo, 256, "rev-parse", "--is-shallow-repository", "HEAD")), "\n")
		if len(parts) == 3 && fleetRevision.MatchString(parts[1]) {
			head = parts[1]
			full = parts[0] == "false"
		}
	}
	index := map[string]fleetVersion{}
	for _, v := range versions {
		index[v.Service] = v
	}
	out := make([]fleetLocation, 0, len(frames))
	for _, f := range frames {
		l := fleetLocation{fleetFrame: f}
		v, found := index[f.Service]
		switch {
		case versions != nil && (!found || v.Status == "unknown"):
			l.Status = "version_unknown"
		case v.Status == "ambiguous" || v.Status == "conflict":
			l.Status = v.Status
		case versions != nil && f.Revision != "" && v.Revision != f.Revision:
			l.Status = "revision_mismatch"
		case repo == "":
			l.Status = "frame_only"
		case head == "":
			l.Status = "source_unavailable"
		case versions != nil:
			// A build mapping can point to an object other than HEAD. Never
			// fall back to the working copy if that exact commit is absent.
			if !fleetRevision.MatchString(v.Revision) || string(fleetGit(budget, repo, 32, "cat-file", "-t", v.Revision)) != "commit\n" {
				l.Status = "source_unavailable"
				break
			}
			l.Revision = v.Revision
			l.resolve(budget, repo, v.Revision, full)
			if l.Status == "revision_matched" && v.Status == "tag_candidate" {
				l.Status = "tag_candidate"
			}
		case f.Revision != "" && f.Revision != head:
			l.Status = "revision_mismatch"
		default:
			l.resolve(budget, repo, head, full)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, nil
}

// The commit is the last change to the reported line, not a regression verdict.
// In shallow clones the history boundary could be mistaken for that change.
func (l *fleetLocation) resolve(ctx context.Context, repo, head string, full bool) {
	l.Status = "source_unavailable"
	meta := strings.Fields(string(fleetGit(ctx, repo, 512, "ls-tree", head, "--", l.File)))
	if len(meta) != 4 || meta[0] != "100644" && meta[0] != "100755" || meta[1] != "blob" || !fleetRevision.MatchString(meta[2]) || meta[3] != l.File {
		return
	}
	src := fleetGit(ctx, repo, 1<<20, "cat-file", "blob", meta[2])
	if len(src) == 0 {
		return
	}
	fs := token.NewFileSet()
	file, err := parser.ParseFile(fs, "", src, parser.SkipObjectResolution)
	if err != nil {
		return
	}
	l.Status = "unresolved"
	// An adjusted filename or line could map a frame to unrelated code.
	if bytes.Contains(src, []byte("//line ")) || bytes.Contains(src, []byte("/*line ")) {
		return
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil || l.Line < fs.Position(fn.Body.Pos()).Line || l.Line > fs.Position(fn.Body.End()).Line {
			continue
		}
		if l.Function != "" || len(fn.Name.Name) > 128 {
			l.Function = ""
			return
		}
		l.Function = fn.Name.Name
	}
	if l.Function == "" {
		return
	}
	l.Status = "revision_matched"
	if l.Revision == "" {
		l.Status = "local_candidate"
	}
	if full {
		rng := fmt.Sprintf("%d,%d:%s", l.Line, l.Line, l.File)
		sha := strings.TrimSpace(string(fleetGit(ctx, repo, 128, "log", "-1", "--format=%H", "--no-patch", "--no-ext-diff", "--no-textconv", "--no-show-signature", "--no-notes", "-L", rng, head)))
		if fleetRevision.MatchString(sha) {
			l.Commit = sha
		}
	}
}

func fleetGit(ctx context.Context, repo string, limit int64, args ...string) []byte {
	if ctx.Err() != nil {
		return nil
	}
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-pager", "--no-replace-objects", "-c", "core.fsmonitor=false"}, args...)...)
	cmd.Dir = repo
	cmd.Env = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=", "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C"}
	stdout, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(stdout, limit+1))
	stdout.Close()
	if cmd.Wait() != nil || err != nil || int64(len(b)) > limit {
		return nil
	}
	return b
}
