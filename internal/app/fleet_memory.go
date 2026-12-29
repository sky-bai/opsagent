package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"time"
)

// Historical hints are local. Never serialize the operator's narrative or
// promote an earlier incident's cause into current evidence.
type fleetRecall struct {
	Service   string   `json:"service"`
	ID        string   `json:"id"`
	Revision  int      `json:"revision"`
	Signals   []string `json:"matched_signals"`
	Check     string   `json:"check"`
	NextCheck string   `json:"next_check"`
}

func matchFleetCases(r fleetReport, book *casebook, environment string) []fleetRecall {
	if book == nil || !alertLabel.MatchString(environment) || r.End.IsZero() {
		return nil
	}
	// Rows were reconciled against the same service and final window.
	// A topology declaration or a model choice alone supplies no signals.
	byService := make(map[string]fleetEvidence)
	if r.Investigation != nil {
		for _, row := range r.Investigation.Rows {
			byService[row.Service] = row
		}
	}
	hits := []fleetRecall{}
	for _, s := range r.Services {
		n := s.latestErrors()
		if n == 0 {
			continue
		}
		signals := []string{"application"}
		if v, ok := byService[s.Service]; ok && v.Errors == n {
			if v.MySQL > 0 {
				signals = append(signals, "mysql")
			}
			if v.Redis > 0 {
				signals = append(signals, "redis")
			}
			// A generic MQ keyword cannot identify RabbitMQ.
		}
		for _, c := range book.find(environment, s.Service, r.End, signals) {
			ref := c.reference()
			hits = append(hits, fleetRecall{Service: s.Service, ID: c.ID, Revision: c.Revision, Signals: ref.Matched, Check: c.Check, NextCheck: ref.NextCheck})
		}
	}
	return hits
}

var errLearn = errors.New("请提供单条已人工确认的案例、与编号相同的 --confirm 值和新的 --out 路径。可选 --base 旧库，编号不可重复")

func learnCasebookCLI(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("casebook learn", flag.ContinueOnError)
	var file, base, confirm, destination string
	singleString(fs, &file, "file", "人工审核并脱敏的单条案例库 JSON")
	singleString(fs, &base, "base", "可选旧案例库，保留全部条目")
	singleString(fs, &confirm, "confirm", "输入已人工确认的案例编号，例如 KB-7101")
	singleString(fs, &destination, "out", "新案例库路径，不覆盖已有文件")
	if err := parseLocal(ctx, fs, args, out); err != nil {
		return err
	}
	if destination == "" || !caseID.MatchString(confirm) {
		return errLearn
	}
	delta, err := readCasebook(file)
	if err != nil || len(delta.Cases) != 1 {
		return errLearn
	}
	c := delta.Cases[0]
	if c.ID != confirm || c.Status != "confirmed" || c.ReviewedAt.After(time.Now()) {
		return errLearn
	}
	if base != "" {
		book, err := readCasebook(base)
		if err != nil {
			return errLearn
		}
		delta.Cases = append(book.Cases, c)
	}
	raw, err := json.Marshal(delta)
	if err != nil || len(raw) >= maxSnapshotBytes {
		return errLearn
	}
	if err := publishCasebook(ctx, destination, append(raw, '\n')); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(map[string]int{"schema": 1, "cases": len(delta.Cases)})
}

// A same-directory hard link publishes the complete 0600 snapshot without
// overwriting any existing name, even if another writer wins the race.
func publishCasebook(ctx context.Context, path string, raw []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".casebook-*")
	if err != nil {
		return errLearn
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.Write(raw)
	if err := tmp.Close(); err != nil || writeErr != nil {
		return errLearn
	}
	// Apply the existing validation and limits to the combined snapshot.
	// This also rejects ID collisions with revoked or expired cases.
	if _, err := readCasebook(tmp.Name()); err != nil {
		return errLearn
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Link(tmp.Name(), path); err != nil {
		return errLearn
	}
	return nil
}
