package main

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// A nil phase was never entered. A measured phase may round to zero.
type measurement struct {
	AcquireUS     int64  `json:"acquire_us"`
	QueryReturnUS *int64 `json:"query_return_us"`
	ConsumeUS     *int64 `json:"consume_us"`
	ReleaseUS     *int64 `json:"release_us"`
	TotalUS       int64  `json:"total_us"`
	RowsRead      int    `json:"rows_read"`
	FailedAt      string `json:"failed_at,omitempty"`
}

// measure follows one fixed read on one reserved connection. Subtract
// cumulative timestamps so the reported microseconds add up exactly.
func measure(ctx context.Context, db *sql.DB) (m measurement, err error) {
	start := time.Now()
	mark := func() *int64 {
		end := time.Since(start).Microseconds()
		elapsed := end - m.TotalUS
		m.TotalUS = end
		return &elapsed
	}

	conn, err := db.Conn(ctx)
	m.AcquireUS = *mark()
	if err != nil {
		m.FailedAt = "acquire"
		return m, err
	}
	defer func() {
		closeErr := conn.Close()
		m.ReleaseUS = mark()
		if closeErr != nil && err == nil {
			m.FailedAt = "release"
			err = closeErr
		}
	}()

	rows, err := conn.QueryContext(ctx, "SELECT 1")
	m.QueryReturnUS = mark()
	if err != nil {
		m.FailedAt = "query_return"
		return m, err
	}

	err = consume(rows, &m)
	m.ConsumeUS = mark()
	if err != nil {
		m.FailedAt = "consume"
	}
	return m, err
}

// Include the final Next and Close in the read phase, also on Scan errors.
func consume(rows *sql.Rows, m *measurement) (err error) {
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var value int64
		if err := rows.Scan(&value); err != nil {
			return err
		}
		m.RowsRead++
	}
	return rows.Err()
}
