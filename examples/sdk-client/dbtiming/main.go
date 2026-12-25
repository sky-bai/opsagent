// Command dbtiming measures one read per isolated, offline scenario.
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
	"time"
)

var scenarios = []string{"pool", "connect", "query", "rows", "timeout"}

type sample struct {
	Case string `json:"case"`
	measurement
	WaitCount      int64  `json:"pool_wait_count_delta"`
	NewConnections int64  `json:"driver_opens_delta"`
	Outcome        string `json:"outcome"`
}

// Hold the only slot until the pool has actually registered a waiter.
// Observe counters only in this isolated experiment with a single borrower.
func releaseAfterWait(ctx context.Context, db *sql.DB, held *sql.Conn, pause time.Duration) <-chan error {
	done := make(chan error, 1)
	go func() {
		for db.Stats().WaitCount == 0 {
			if delay(ctx, time.Millisecond) != nil {
				break
			}
		}
		_ = delay(ctx, pause)
		done <- held.Close()
	}()
	return done
}

func experiment(parent context.Context, name string, pause time.Duration) (sample, error) {
	s := sample{Case: name, Outcome: "ok"}
	c := &connector{}
	switch name {
	case "connect":
		c.connectDelay = pause
	case "query":
		c.queryDelay = pause
	case "rows":
		c.readDelay = pause
	case "pool", "timeout":
	default:
		return s, errors.New("unknown scenario")
	}
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	db := sql.OpenDB(c)
	defer db.Close()
	db.SetMaxOpenConns(1)
	var held *sql.Conn
	if name != "connect" {
		conn, err := db.Conn(ctx)
		if err != nil {
			return s, err
		}
		if name == "pool" || name == "timeout" {
			held = conn
		} else if err := conn.Close(); err != nil {
			return s, err
		}
	}

	before, opens := db.Stats(), c.opens.Load()
	var done <-chan error
	if name == "pool" {
		done = releaseAfterWait(ctx, db, held, pause)
	}
	if name == "timeout" {
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(ctx, pause)
		defer stop()
		defer held.Close()
	}

	var err error
	s.measurement, err = measure(ctx, db)
	s.WaitCount = db.Stats().WaitCount - before.WaitCount
	s.NewConnections = c.opens.Load() - opens
	if done != nil {
		cancel()
		if closeErr := <-done; closeErr != nil {
			return s, closeErr
		}
	}
	if name == "timeout" && errors.Is(err, context.DeadlineExceeded) && s.FailedAt == "acquire" && parent.Err() == nil {
		s.Outcome = "deadline_exceeded"
		return s, nil
	}
	return s, err
}

func main() {
	name := flag.String("case", "all", "all, pool, connect, query, rows or timeout")
	flag.Parse()
	if flag.NArg() != 0 || (*name != "all" && !slices.Contains(scenarios, *name)) {
		fmt.Fprintln(os.Stderr, "use -case all, pool, connect, query, rows or timeout")
		os.Exit(2)
	}
	enc := json.NewEncoder(os.Stdout)
	for _, scenario := range scenarios {
		if *name != "all" && *name != scenario {
			continue
		}
		s, err := experiment(context.Background(), scenario, 80*time.Millisecond)
		if err != nil || enc.Encode(s) != nil {
			fmt.Fprintln(os.Stderr, "experiment failed:", scenario)
			os.Exit(1)
		}
	}
}
