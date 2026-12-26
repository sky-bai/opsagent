//go:build linux || darwin

package logcursor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

var (
	errSource     = errors.New("请提供可读的普通日志文件，不接受符号链接或设备")
	errChanged    = errors.New("读取期间日志被替换、截断或改写，检查点未更新，请重试")
	errCheckpoint = errors.New("请检查检查点文件的完整性、来源、私有权限及目录是否可写")
)

// Never expose OS errors containing a caller's paths.
func openRegular(path string, info os.FileInfo) (*os.File, os.FileInfo, error) {
	if !info.Mode().IsRegular() {
		return nil, nil, errSource
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, errSource
	}
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		f.Close()
		return nil, nil, errSource
	}
	return f, opened, nil
}

func consume(ctx context.Context, opts Options, emit func(Batch) error) error {
	dir, err := os.OpenFile(filepath.Dir(opts.Checkpoint), os.O_RDONLY|syscall.O_DIRECTORY, 0)
	if err != nil {
		return errCheckpoint
	}
	defer dir.Close()
	// The checkpoint inode changes on rename. Lock its stable parent instead.
	if syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return errors.New("检查点目录已被占用或不支持文件锁")
	}
	path, err := filepath.Abs(opts.Path)
	if err != nil {
		return errSource
	}
	info, err := os.Lstat(opts.Path)
	if err != nil {
		return errSource
	}
	f, info, err := openRegular(opts.Path, info)
	if err != nil {
		return err
	}
	defer f.Close()

	binding := sha256.Sum256([]byte(path + "\x00" + opts.Scope))
	prev, err := load(opts.Checkpoint, binding, info)
	if err != nil {
		return err
	}
	batch, next, err := readBatch(f, info, prev, binding, opts.MaxBytes)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := emit(batch); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return commit(ctx, dir, opts.Checkpoint, prev, next, func() bool {
		current, err := os.Lstat(opts.Path)
		if err != nil || !os.SameFile(info, current) || current.Size() < info.Size() {
			return false
		}
		return matches(f, next) && (batch.Gap != "" || prev.Offset == 0 || matches(f, prev))
	})
}

const tailBytes = 256

// A bounded sample immediately before the cursor also detects most
// copy-truncations that have already grown back beyond the saved offset.
func tail(f *os.File, offset int64) ([]byte, error) {
	p := make([]byte, min(offset, tailBytes))
	if _, err := f.ReadAt(p, offset-int64(len(p))); err != nil {
		return nil, errChanged
	}
	return p, nil
}

func matches(f *os.File, c checkpoint) bool {
	p, err := tail(f, c.Offset)
	return err == nil && sha256.Sum256(p) == c.Tail
}

func readBatch(f *os.File, info os.FileInfo, prev checkpoint, binding [32]byte, limit int) (Batch, checkpoint, error) {
	stat := info.Sys().(*syscall.Stat_t)
	next := checkpoint{Version: 1, Source: binding, Device: uint64(stat.Dev), Inode: uint64(stat.Ino)}
	var batch Batch
	var prefix []byte
	switch {
	case prev.Version == 0:
	case prev.Device != next.Device || prev.Inode != next.Inode:
		batch.Gap = "rotated"
	case prev.Offset > info.Size():
		batch.Gap = "truncated"
	default:
		p, err := tail(f, prev.Offset)
		if err != nil {
			return Batch{}, checkpoint{}, err
		}
		if sha256.Sum256(p) != prev.Tail {
			batch.Gap = "truncated"
		} else {
			batch.Start, prefix = prev.Offset, p
		}
	}

	remaining := info.Size() - batch.Start
	buf := make([]byte, min(remaining, int64(limit)))
	if _, err := f.ReadAt(buf, batch.Start); err != nil {
		return Batch{}, checkpoint{}, errChanged
	}
	n := bytes.LastIndexByte(buf, '\n') + 1
	batch.More = remaining > int64(limit)
	batch.Partial = !batch.More && n < len(buf)
	if n == 0 && batch.More {
		return Batch{}, checkpoint{}, errors.New("单条日志超过本批字节上限（含换行符），检查点未推进")
	}
	batch.Data = buf[:n:n]
	batch.End = batch.Start + int64(n)
	next.Offset = batch.End
	// Derive the digest from the bytes actually offered, before the callback.
	sample := append(prefix, buf[max(0, n-tailBytes):n]...)
	next.Tail = sha256.Sum256(sample[max(0, len(sample)-tailBytes):])
	return batch, next, nil
}
