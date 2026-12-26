package main

import (
	"context"
	"database/sql/driver"
	"errors"
	"sync/atomic"
)

// The gate stands in for unfinished work. In the lock experiments the
// simulated driver also exposes a separate, correlated lock-wait signal.
type backend struct {
	gate         chan struct{}
	inside       atomic.Int64
	lockWaiters  atomic.Int64
	transactions atomic.Int64
	simulateLock bool
}

func (b *backend) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &connection{b}, nil
}
func (*backend) Driver() driver.Driver { return offlineDriver{} }

type offlineDriver struct{}

var errUnsupported = errors.New("unsupported operation")

func (offlineDriver) Open(string) (driver.Conn, error) { return nil, errUnsupported }

type connection struct{ b *backend }

func (*connection) Close() error                        { return nil }
func (*connection) Prepare(string) (driver.Stmt, error) { return nil, errUnsupported }
func (c *connection) Begin() (driver.Tx, error) {
	c.b.transactions.Add(1)
	return transaction{c.b}, nil
}

type transaction struct{ b *backend }

func (tx transaction) Commit() error   { tx.b.transactions.Add(-1); return nil }
func (tx transaction) Rollback() error { tx.b.transactions.Add(-1); return nil }

func (c *connection) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	if q != "SELECT 1" || len(args) != 0 {
		return nil, errUnsupported
	}
	if c.b.simulateLock {
		c.b.lockWaiters.Add(1)
		defer c.b.lockWaiters.Add(-1)
	}
	c.b.inside.Add(1)
	defer c.b.inside.Add(-1)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.b.gate:
		return driver.RowsAffected(0), nil
	}
}
