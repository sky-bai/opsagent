//go:build !linux && !darwin

package logcursor

import (
	"context"
	"errors"
)

func consume(context.Context, Options, func(Batch) error) error {
	return errors.New("日志检查点仅支持 Linux 和 macOS")
}
