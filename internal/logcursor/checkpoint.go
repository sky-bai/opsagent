//go:build linux || darwin

package logcursor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// Fixed-width fields keep reads bounded and exclude raw paths and log contents.
// Version zero is reserved for a missing checkpoint.
type checkpoint struct {
	Version       uint8
	Device, Inode uint64
	Offset        int64
	Source, Tail  [sha256.Size]byte
}

func (c checkpoint) encode() []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, c)
	sum := sha256.Sum256(b.Bytes())
	return append(b.Bytes(), sum[:]...)
}

func load(path string, binding [32]byte, source os.FileInfo) (checkpoint, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return checkpoint{}, nil
	}
	if err != nil || (source != nil && os.SameFile(info, source)) {
		return checkpoint{}, errCheckpoint
	}
	f, info, err := openRegular(path, info)
	if err != nil {
		return checkpoint{}, errCheckpoint
	}
	defer f.Close()
	stat := info.Sys().(*syscall.Stat_t)
	var c checkpoint
	size := binary.Size(c) + sha256.Size
	if info.Mode().Perm() != 0600 || stat.Uid != uint32(os.Geteuid()) || stat.Nlink != 1 || info.Size() != int64(size) {
		return checkpoint{}, errCheckpoint
	}
	b, err := io.ReadAll(io.LimitReader(f, int64(size+1)))
	if err != nil || binary.Read(bytes.NewReader(b), binary.BigEndian, &c) != nil ||
		c.Version != 1 || c.Offset < 0 || c.Source != binding || !bytes.Equal(b, c.encode()) {
		return checkpoint{}, errCheckpoint
	}
	return c, nil
}

func commit(ctx context.Context, dir *os.File, path string, prev, next checkpoint, stable func() bool) error {
	// An idle poll must still validate its inputs but need not sync a new file.
	var temp string
	if prev != next {
		tmp, err := os.CreateTemp(filepath.Dir(path), ".logcursor-*")
		if err != nil {
			return errCheckpoint
		}
		temp = tmp.Name()
		defer os.Remove(temp)
		if err = tmp.Chmod(0600); err == nil {
			_, err = tmp.Write(next.encode())
		}
		if err == nil {
			err = tmp.Sync()
		}
		if closeErr := tmp.Close(); err != nil || closeErr != nil {
			return errCheckpoint
		}
	}

	// Recheck the directory and saved state even if another writer ignored flock.
	locked, err := dir.Stat()
	if err != nil {
		return errCheckpoint
	}
	current, err := os.Stat(filepath.Dir(path))
	if err != nil || !os.SameFile(locked, current) {
		return errCheckpoint
	}
	saved, err := load(path, next.Source, nil)
	if err != nil || saved != prev {
		return errCheckpoint
	}
	if !stable() {
		return errChanged
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if temp != "" && os.Rename(temp, path) != nil {
		return errCheckpoint
	}
	return nil
}
