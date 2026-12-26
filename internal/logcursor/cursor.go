// Package logcursor consumes one bounded batch from an append-only local log.
package logcursor

import (
	"context"
	"errors"
)

// Options binds a checkpoint to the absolute log path and caller-defined Scope.
// MaxBytes is 1 byte through 8 MiB, including line feeds. The existing checkpoint directory
// must be readable and writable. Use a trusted directory. A nonblocking flock
// on that directory admits one consumer at a time, without a separate lock file.
// Binary checkpoints must be regular files owned by the caller with mode 0600.
type Options struct {
	Path, Checkpoint, Scope string
	MaxBytes                int
}

// Batch covers [Start, End) in the current file. Data may be empty.
// More means bytes remain past the budget. Partial means the observed EOF
// ended in an unfinished line. Neither advances End past a complete line.
// Gap is "rotated" or "truncated" when restarting at zero may have lost data.
type Batch struct {
	Data          []byte
	Start, End    int64
	More, Partial bool
	Gap           string
}

// Consume calls emit once even for an empty batch. The checkpoint advances only
// after emit succeeds. A failure after emission may cause replay on retry.
// Errors from emit propagate unchanged. Use path-free errors in callbacks.
func Consume(ctx context.Context, opts Options, emit func(Batch) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if opts.Path == "" || opts.Checkpoint == "" || opts.MaxBytes <= 0 || opts.MaxBytes > 8<<20 || emit == nil {
		return errors.New("请指定日志、检查点和有效的单批字节上限（1 字节至 8 MiB）")
	}
	return consume(ctx, opts, emit)
}
