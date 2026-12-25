package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

//go:embed testdata/main.go testdata/v1/orders.go testdata/v2/orders.go
var fixture embed.FS

// Use a disposable local repository. Only the embedded v1 program is built.
// Never select a command, revision or path from an incoming stack frame.
func replay() (sample, error) {
	var s sample
	dir, err := os.MkdirTemp("", "codecorr-")
	if err != nil {
		return s, err
	}
	defer os.RemoveAll(dir)
	repo := filepath.Join(dir, "orders")
	if err := os.Mkdir(repo, 0700); err != nil {
		return s, err
	}
	bin := filepath.Join(dir, "orders-v1.exe")
	var env []string
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "GIT_") && !strings.HasPrefix(v, "GOFLAGS=") {
			env = append(env, v)
		}
	}
	env = append(env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_AUTHOR_NAME=Example", "GIT_AUTHOR_EMAIL=demo@example.invalid",
		"GIT_COMMITTER_NAME=Example", "GIT_COMMITTER_EMAIL=demo@example.invalid",
		"GIT_AUTHOR_DATE=2025-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2025-01-01T00:00:00Z",
		"GOWORK=off", "GOENV=off", "GOTOOLCHAIN=local", "CGO_ENABLED=0", "GOPROXY=off")
	run := func(name string, args ...string) ([]byte, error) {
		cmd := exec.Command(name, args...)
		cmd.Dir, cmd.Env = repo, env
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("%s failed: %w", filepath.Base(name), err)
		}
		return out, nil
	}
	if _, err := run("git", "init", "-q", "--template="); err != nil {
		return s, err
	}
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/orders\n\ngo 1.22\n"), 0600); err != nil {
		return s, err
	}
	copyFile := func(src, dst string) error {
		data, err := fixture.ReadFile("testdata/" + src)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(repo, dst), data, 0600)
	}
	if err := copyFile("main.go", "main.go"); err != nil {
		return s, err
	}
	commit := func(version string) (string, error) {
		if err := copyFile(version+"/orders.go", "orders.go"); err != nil {
			return "", err
		}
		if _, err := run("git", "add", "go.mod", "main.go", "orders.go"); err != nil {
			return "", err
		}
		if _, err := run("git", "commit", "-qm", version); err != nil {
			return "", err
		}
		sha, err := run("git", "rev-parse", "HEAD")
		return strings.TrimSpace(string(sha)), err
	}
	s.deployed, err = commit("v1")
	if err != nil {
		return s, err
	}
	if _, err := run("go", "build", "-trimpath", "-buildvcs=true", "-o", bin, "."); err != nil {
		return s, err
	}
	s.head, err = commit("v2")
	if err != nil {
		return s, err
	}
	out, err := run(bin)
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(out, &s.event); err != nil {
		return s, err
	}
	s.source, err = run("git", "show", s.deployed+":orders.go")
	return s, err
}
