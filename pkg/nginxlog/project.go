package nginxlog

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"time"
)

// Project validates a complete export, then writes selected requests as JSON
// Lines. Only Format, Route and Method apply. Each line preserves the UTC time,
// standard method, status and timing. The URI is always /redacted. Replay the
// projection with Read using JSON and no original route filter.
//
// The input and output each have an independent MaxBytes limit. Invalid input,
// cancellation before writing or no matching requests leave out untouched.
// An output device failure may leave a partial write. Review timing and status
// metadata before sharing a projection.
func Project(ctx context.Context, r io.Reader, opts Options, out io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r == nil || out == nil {
		return errors.New("nginx: missing input or output")
	}
	match, err := opts.selection()
	if err != nil {
		return err
	}

	var buf bytes.Buffer
	var line []byte
	_, _, err = scan(ctx, r, opts.Format, match, func(rec record) error {
		// An arbitrary method token can carry sensitive data.
		switch rec.method {
		case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "TRACE", "CONNECT":
		default:
			return errors.New("unsupported method for projection")
		}
		const format = `{"time_iso8601":%q,"request_method":%q,"uri":"/redacted","status":%d,"request_time":%d.%03d}` + "\n"
		line = fmt.Appendf(line[:0], format,
			rec.at.Format(time.RFC3339), rec.method, rec.status, rec.ms/1000, rec.ms%1000)
		if len(line) > MaxBytes-buf.Len() {
			return errors.New("projection exceeds 8 MiB")
		}
		buf.Write(line)
		return nil
	})
	if err != nil {
		return err
	}
	if n, err := out.Write(buf.Bytes()); err != nil || n != buf.Len() {
		return errors.New("nginx: cannot write projection")
	}
	return nil
}
