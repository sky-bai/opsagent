package app

import (
	"bytes"
	"context"
	"errors"
)

// ErrInvalidSnapshot hides input values and parser details from library callers.
var ErrInvalidSnapshot = errors.New("invalid snapshot")

// DiagnoseSnapshot validates one snapshot and runs the offline rules without CLI or HTTP setup.
func DiagnoseSnapshot(ctx context.Context, raw []byte, apiP95MS int) (Report, error) {
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	snapshot, err := builtins.withAPIP95(apiP95MS).load(bytes.NewReader(raw))
	if err != nil {
		return Report{}, ErrInvalidSnapshot
	}
	return diagnose(ctx, snapshot, nil)
}
