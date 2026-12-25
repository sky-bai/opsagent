// Command pooldiag runs bounded contention experiments in isolated Go SQL pools.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"sync"
	"time"
)

var cases = []string{"full", "burst", "tx", "retained", "lock", "wide", "unknown"}

type result struct {
	acquireUS int64
	workUS    *int64
	err       error
}

func borrow(ctx context.Context, db *sql.DB) result {
	start := time.Now()
	conn, err := db.Conn(ctx)
	r := result{acquireUS: time.Since(start).Microseconds(), err: err}
	if err != nil {
		return r
	}
	workStart := time.Now()
	_, err = conn.ExecContext(ctx, "SELECT 1")
	work := time.Since(workStart).Microseconds()
	r.workUS = &work
	r.err = errors.Join(err, conn.Close())
	return r
}

// In the retained case the handler returns without releasing the connection.
// The harness keeps the handle solely for cleanup after the second snapshot.
func unfinishedHandler(ctx context.Context, db *sql.DB) (*sql.Conn, error) {
	return db.Conn(ctx)
}

func await(ctx context.Context, ready func() bool) error {
	t := time.NewTicker(time.Millisecond)
	defer t.Stop()
	for !ready() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
	return ctx.Err()
}

func experiment(parent context.Context, name string, hold time.Duration) (report, error) {
	r := report{Case: name, Requests: 6}
	if !slices.Contains(cases, name) {
		return r, errors.New("unknown scenario")
	}
	limit := 2
	if name == "wide" {
		limit = 6
	}
	if name == "full" {
		r.Requests = 2
	}

	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	b := &backend{gate: make(chan struct{}), simulateLock: name == "lock" || name == "wide" || name == "unknown"}
	db := sql.OpenDB(b)
	defer db.Close()
	db.SetMaxOpenConns(limit)
	db.SetMaxIdleConns(limit)
	base := db.Stats()
	var txs []*sql.Tx
	var kept []*sql.Conn
	workers, stop := context.WithCancel(ctx)
	results := make([]result, r.Requests)
	// Each goroutine owns its result slot. Join before reading results and
	// before closing the pool, even if the caller canceled the experiment.
	var group sync.WaitGroup
	defer func() {
		stop()
		group.Wait()
		for _, tx := range txs {
			_ = tx.Rollback()
		}
		for _, conn := range kept {
			_ = conn.Close()
		}
	}()
	start := time.Now()
	launch := func(i int) {
		group.Add(1)
		go func() {
			defer group.Done()
			results[i] = borrow(workers, db)
		}()
	}
	// First pin two connections. Only then admit the remaining borrowers,
	// so the last request is a known probe without relying on FIFO order.
	for i := 0; i < 2; i++ {
		switch name {
		case "tx":
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				return r, err
			}
			txs = append(txs, tx)
		case "retained":
			conn, err := unfinishedHandler(ctx, db)
			if err != nil {
				return r, err
			}
			kept = append(kept, conn)
		default:
			launch(i)
		}
	}
	pinned := len(txs) + len(kept)
	if err := await(ctx, func() bool { return int(b.inside.Load())+pinned == 2 }); err != nil {
		return r, err
	}
	for i := 2; i < r.Requests; i++ {
		launch(i)
	}
	if err := await(ctx, func() bool {
		return int(b.inside.Load())+pinned == limit && db.Stats().WaitCount-base.WaitCount == int64(r.Requests-limit)
	}); err != nil {
		return r, err
	}
	select {
	case <-ctx.Done():
		return r, ctx.Err()
	case <-time.After(hold):
	}
	r.Pressure = sample(base, db.Stats())
	r.Observed = evidence{Transactions: b.transactions.Load(), ReturnedWithConn: len(kept)}
	if name != "unknown" {
		n := b.lockWaiters.Load()
		r.Observed.LockWaiters = &n
	}

	if len(kept) > 0 {
		stop()
	}
	close(b.gate)
	for _, tx := range txs {
		if err := tx.Rollback(); err != nil {
			return r, err
		}
	}
	txs = nil
	group.Wait()
	r.ElapsedUS = time.Since(start).Microseconds()
	if err := ctx.Err(); err != nil {
		return r, err
	}
	for _, res := range results[pinned:] {
		if len(kept) > 0 && errors.Is(res.err, context.Canceled) {
			r.Canceled++
			continue
		}
		if res.err != nil {
			return r, res.err
		}
	}
	probe := results[len(results)-1]
	r.ProbeAcquireUS = &probe.acquireUS
	r.ProbeWorkUS = probe.workUS
	r.Settled = sample(base, db.Stats())
	r.Next = nextCheck(r.Pressure, r.Settled, r.Observed)
	for _, conn := range kept {
		if err := conn.Close(); err != nil {
			return r, err
		}
	}
	kept = nil
	r.AfterCleanup = db.Stats().InUse
	return r, nil
}

func main() {
	name := flag.String("case", "all", "all, full, burst, tx, retained, lock, wide or unknown")
	flag.Parse()
	if flag.NArg() != 0 || (*name != "all" && !slices.Contains(cases, *name)) {
		fmt.Fprintln(os.Stderr, "use -h for the supported cases")
		os.Exit(2)
	}
	enc := json.NewEncoder(os.Stdout)
	for _, label := range cases {
		if *name != "all" && label != *name {
			continue
		}
		r, err := experiment(context.Background(), label, 50*time.Millisecond)
		if err != nil || enc.Encode(r) != nil {
			fmt.Fprintln(os.Stderr, "experiment failed:", label)
			os.Exit(1)
		}
	}
}
