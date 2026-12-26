//go:build linux || darwin

package logcursor

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T, data string) Options {
	t.Helper()
	dir := t.TempDir()
	o := Options{
		Path:       filepath.Join(dir, "private-input"),
		Checkpoint: filepath.Join(dir, "private-state"),
		Scope:      "private-service", MaxBytes: 1024,
	}
	check(t, os.WriteFile(o.Path, []byte(data), 0600))
	return o
}

func appendLog(t *testing.T, o Options, data string) {
	t.Helper()
	f, err := os.OpenFile(o.Path, os.O_APPEND|os.O_WRONLY, 0)
	check(t, err)
	_, err = f.WriteString(data)
	check(t, err)
	check(t, f.Close())
}

func contents(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	check(t, err)
	return b
}

func expect(t *testing.T, o Options, data string, start int64, more, partial bool, gap string) {
	t.Helper()
	calls := 0
	check(t, Consume(context.Background(), o, func(b Batch) error {
		calls++
		if string(b.Data) != data || b.Start != start || b.End != start+int64(len(data)) ||
			b.More != more || b.Partial != partial || b.Gap != gap {
			t.Fatalf("unexpected batch: start=%d end=%d more=%t partial=%t gap=%q data length=%d",
				b.Start, b.End, b.More, b.Partial, b.Gap, len(b.Data))
		}
		return nil
	}))
	if calls != 1 {
		t.Fatalf("got %d callbacks", calls)
	}
}

func reject(t *testing.T, o Options) error {
	t.Helper()
	err := Consume(context.Background(), o, func(Batch) error {
		t.Fatal("unexpected callback")
		return nil
	})
	if err == nil || strings.Contains(err.Error(), "private-") {
		t.Fatalf("expected a path-free error, got %v", err)
	}
	return err
}

func TestBoundariesAndRestart(t *testing.T) {
	o := fixture(t, "")
	o.MaxBytes = 5
	expect(t, o, "", 0, false, false, "")
	appendLog(t, o, "a\n界\n\r\nxy")
	expect(t, o, "a\n", 0, true, false, "")
	expect(t, o, "界\n", 2, true, false, "")
	expect(t, o, "\r\n", 6, false, true, "")
	expect(t, o, "", 8, false, true, "")
	appendLog(t, o, "zz\n")
	expect(t, o, "xyzz\n", 8, false, false, "")
	expect(t, o, "", 13, false, false, "")

	// A new copy of the persisted state is sufficient to resume.
	saved := contents(t, o.Checkpoint)
	o.Checkpoint += ".restored"
	check(t, os.WriteFile(o.Checkpoint, saved, 0600))
	appendLog(t, o, "\n\n")
	o.MaxBytes = 1
	expect(t, o, "\n", 13, true, false, "")
	expect(t, o, "\n", 14, false, false, "")
}

func TestLimitsAndOversizeRecord(t *testing.T) {
	o := fixture(t, "a\n1234")
	for _, n := range []int{-1, 0, (8 << 20) + 1} {
		o.MaxBytes = n
		reject(t, o)
	}
	o.MaxBytes = 4
	expect(t, o, "a\n", 0, true, false, "")
	expect(t, o, "", 2, false, true, "")
	saved := contents(t, o.Checkpoint)
	appendLog(t, o, "\n")
	if err := reject(t, o); !strings.Contains(err.Error(), "上限") || !bytes.Equal(saved, contents(t, o.Checkpoint)) {
		t.Fatal("oversized record did not preserve the cursor")
	}
	o.MaxBytes = 8 << 20
	expect(t, o, "1234\n", 2, false, false, "")
	large := strings.Repeat("x", o.MaxBytes-1) + "\n"
	appendLog(t, o, large+"x\n")
	expect(t, o, large, 7, true, false, "")
	expect(t, o, "x\n", 7+int64(len(large)), false, false, "")
	expect(t, o, "", 9+int64(len(large)), false, false, "")
}

func TestRotationAndTruncation(t *testing.T) {
	o := fixture(t, "old\npending")
	expect(t, o, "old\n", 0, false, true, "")
	check(t, os.Rename(o.Path, o.Path+".1"))
	reject(t, o)
	check(t, os.WriteFile(o.Path, []byte("start\n"), 0600))
	expect(t, o, "start\n", 0, false, false, "rotated")
	check(t, os.WriteFile(o.Path, []byte("a\n"), 0600))
	expect(t, o, "a\n", 0, false, false, "truncated")
	check(t, os.WriteFile(o.Path, []byte("new-longer\n"), 0600))
	expect(t, o, "new-longer\n", 0, false, false, "truncated")
	expect(t, o, "", 11, false, false, "")
	check(t, os.Rename(o.Path, o.Path+".2"))
	check(t, os.WriteFile(o.Path, []byte("pending"), 0600))
	expect(t, o, "", 0, false, true, "rotated")
	appendLog(t, o, "\n")
	expect(t, o, "pending\n", 0, false, false, "")
}

func TestCancellationAndCallbackRetry(t *testing.T) {
	o := fixture(t, "a\n")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Consume(ctx, o, func(Batch) error { t.Fatal("called after cancellation"); return nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	failed := errors.New("output failed")
	if err := Consume(context.Background(), o, func(Batch) error { return failed }); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	if _, err := os.Lstat(o.Checkpoint); !os.IsNotExist(err) {
		t.Fatal("unexpected initial checkpoint")
	}
	expect(t, o, "a\n", 0, false, false, "")
	appendLog(t, o, "b\n")
	before := contents(t, o.Checkpoint)
	for _, want := range []error{failed, context.Canceled} {
		ctx, cancel := context.WithCancel(context.Background())
		err := Consume(ctx, o, func(b Batch) error {
			if string(b.Data) != "b\n" {
				t.Fatal("lost data on retry")
			}
			if want == context.Canceled {
				cancel()
				return nil
			}
			return failed
		})
		cancel()
		if !errors.Is(err, want) || !bytes.Equal(before, contents(t, o.Checkpoint)) {
			t.Fatalf("wanted %v without commit, got %v", want, err)
		}
	}
	expect(t, o, "b\n", 2, false, false, "")
}

func TestInputChangesDuringEmission(t *testing.T) {
	for _, action := range []string{"replace", "rewrite", "truncate", "append"} {
		t.Run(action, func(t *testing.T) {
			o := fixture(t, "first\n")
			expect(t, o, "first\n", 0, false, false, "")
			before := contents(t, o.Checkpoint)
			appendLog(t, o, "next\n")
			err := Consume(context.Background(), o, func(b Batch) error {
				switch action {
				case "replace":
					check(t, os.Rename(o.Path, o.Path+".old"))
					return os.WriteFile(o.Path, []byte("first\nnext\n"), 0600)
				case "rewrite":
					return os.WriteFile(o.Path, []byte("other\nitem\n"), 0600)
				case "truncate":
					return os.Truncate(o.Path, 0)
				default:
					appendLog(t, o, "after\n")
					return nil
				}
			})
			if action == "append" {
				check(t, err)
				expect(t, o, "after\n", 11, false, false, "")
			} else if !errors.Is(err, errChanged) || !bytes.Equal(before, contents(t, o.Checkpoint)) {
				t.Fatalf("unsafe commit: %v", err)
			}
		})
	}
}

func TestPrivateBoundCheckpoint(t *testing.T) {
	o := fixture(t, "private-token\n")
	expect(t, o, "private-token\n", 0, false, false, "")
	info, err := os.Stat(o.Checkpoint)
	check(t, err)
	saved := contents(t, o.Checkpoint)
	if info.Mode().Perm() != 0600 || bytes.Contains(saved, []byte("private-")) {
		t.Fatal("checkpoint leaks private data")
	}
	other := o
	other.Scope += "-2"
	reject(t, other)
	other = o
	other.Path += "-2"
	check(t, os.Link(o.Path, other.Path))
	reject(t, other)
	check(t, os.Chmod(o.Checkpoint, 0640))
	reject(t, o)
	check(t, os.Chmod(o.Checkpoint, 0600))
	corrupt := bytes.Clone(saved)
	corrupt[20] ^= 1
	for _, b := range [][]byte{nil, []byte("private-invalid"), saved[:len(saved)-1], corrupt, append(saved, 0)} {
		check(t, os.WriteFile(o.Checkpoint, b, 0600))
		reject(t, o)
		if !bytes.Equal(b, contents(t, o.Checkpoint)) {
			t.Fatal("overwrote invalid state")
		}
	}
}

func TestRejectUnsafeFiles(t *testing.T) {
	o := fixture(t, "private-token\n")
	alias := o
	alias.Checkpoint = o.Path
	reject(t, alias)
	check(t, os.Link(o.Path, o.Checkpoint))
	reject(t, o)
	check(t, os.Remove(o.Checkpoint))
	check(t, os.Symlink(o.Path, o.Checkpoint))
	reject(t, o)
	check(t, os.Remove(o.Checkpoint))
	check(t, os.Rename(o.Path, o.Path+".real"))
	check(t, os.Symlink(o.Path+".real", o.Path))
	reject(t, o)
	check(t, os.Remove(o.Path))
	check(t, syscall.Mkfifo(o.Path, 0600))
	reject(t, o)
	if string(contents(t, o.Path+".real")) != "private-token\n" {
		t.Fatal("modified input")
	}
}

func TestExclusiveAndAtomicCommit(t *testing.T) {
	o := fixture(t, "a\n")
	check(t, Consume(context.Background(), o, func(Batch) error {
		reject(t, o)
		return nil
	}))
	original, err := os.Stat(o.Checkpoint)
	check(t, err)
	appendLog(t, o, "b\n")
	check(t, Consume(context.Background(), o, func(Batch) error {
		reject(t, o)
		return nil
	}))
	updated, err := os.Stat(o.Checkpoint)
	check(t, err)
	if os.SameFile(original, updated) {
		t.Fatal("state updated in place")
	}
	appendLog(t, o, "c\n")
	err = Consume(context.Background(), o, func(Batch) error {
		return os.WriteFile(o.Checkpoint, []byte("private-conflicting-writer"), 0600)
	})
	if !errors.Is(err, errCheckpoint) || string(contents(t, o.Checkpoint)) != "private-conflicting-writer" {
		t.Fatal("overwrote competing checkpoint")
	}
	entries, err := os.ReadDir(filepath.Dir(o.Checkpoint))
	check(t, err)
	if len(entries) != 2 {
		t.Fatalf("temporary files left behind: %v", entries)
	}
}

func TestConcurrentConsumerCannotEmitBeforeCommit(t *testing.T) {
	o := fixture(t, "a\n")
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- Consume(context.Background(), o, func(Batch) error {
			close(entered)
			<-release
			return nil
		})
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("first consumer failed before emission: %v", err)
	}
	called := false
	err := Consume(context.Background(), o, func(Batch) error { called = true; return nil })
	close(release)
	check(t, <-done)
	if err == nil || called {
		t.Fatal("overlapping consumer entered a locked batch")
	}
	expect(t, o, "", 2, false, false, "")
}
