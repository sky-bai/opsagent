package main

import (
	"context"
	"database/sql/driver"
	"errors"
	"io"
	"sync/atomic"
	"time"
)

// All I/O is simulated. The pool, context handling and Rows lifecycle are
// provided by database/sql. No driver is registered globally.
type connector struct {
	connectDelay, queryDelay, readDelay time.Duration
	opens                               atomic.Int64
}

func (c *connector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := delay(ctx, c.connectDelay); err != nil {
		return nil, err
	}
	c.opens.Add(1)
	return &localConn{c}, nil
}

func (c *connector) Driver() driver.Driver { return localDriver{} }

type localDriver struct{}

var errUnsupported = errors.New("unsupported operation")

func (localDriver) Open(string) (driver.Conn, error) { return nil, errUnsupported }

type localConn struct{ c *connector }

func (*localConn) Prepare(string) (driver.Stmt, error) { return nil, errUnsupported }
func (*localConn) Begin() (driver.Tx, error)           { return nil, errUnsupported }
func (*localConn) Close() error                        { return nil }

func (c *localConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	if q != "SELECT 1" || len(args) != 0 {
		return nil, errUnsupported
	}
	if err := delay(ctx, c.c.queryDelay); err != nil {
		return nil, err
	}
	return &localRows{ctx: ctx, readDelay: c.c.readDelay}, nil
}

type localRows struct {
	ctx       context.Context
	readDelay time.Duration
	done      bool
}

func (*localRows) Columns() []string { return []string{"value"} }
func (*localRows) Close() error      { return nil }
func (r *localRows) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	if err := delay(r.ctx, r.readDelay); err != nil {
		return err
	}
	dest[0] = int64(1)
	r.done = true
	return nil
}

func delay(ctx context.Context, d time.Duration) error {
	if d == 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}
