package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

var errFleetEvidence = errors.New("无法取得有效的分诊补证，请核对采集器、窗口、服务和统计字段")

// The collector gets only approved aliases and one half-open UTC window.
type fleetEvidenceRequest struct {
	Schema   int       `json:"schema"`
	Start    time.Time `json:"start"`
	End      time.Time `json:"end"`
	Services []string  `json:"services"`
}

// A line may mention more than one dependency. Never sum these counts.
type fleetEvidence struct {
	Service string `json:"service"`
	Errors  int    `json:"errors"`
	MySQL   int    `json:"mysql"`
	Redis   int    `json:"redis"`
	MQ      int    `json:"mq"`
}

func (e *fleetEvidence) UnmarshalJSON(raw []byte) error {
	type row fleetEvidence
	v := row{Errors: -1, MySQL: -1, Redis: -1, MQ: -1}
	if decodePolicy(raw, &v) != nil || !servicePattern.MatchString(v.Service) ||
		v.Errors > 1_000_000_000 || min(v.MySQL, v.Redis, v.MQ) < 0 ||
		max(v.MySQL, v.Redis, v.MQ) > v.Errors {
		return errFleetEvidence
	}
	*e = fleetEvidence(v)
	return nil
}

func loadFleetEvidence(ctx context.Context, req fleetEvidenceRequest, file, command string) ([]fleetEvidence, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	req.Start, req.End = req.Start.UTC(), req.End.UTC()
	if (file == "") == (command == "") || req.Schema != 1 ||
		len(req.Services) == 0 || len(req.Services) > 256 ||
		req.Start.IsZero() || req.Start.Year() < 1 || req.End.Year() > 9999 ||
		!req.Start.Equal(req.Start.Truncate(time.Minute)) || !req.End.Equal(req.End.Truncate(time.Minute)) ||
		!req.Start.Before(req.End) || req.End.Sub(req.Start) > time.Hour {
		return nil, errFleetEvidence
	}
	wanted := make(map[string]bool, len(req.Services))
	for _, name := range req.Services {
		if !servicePattern.MatchString(name) || wanted[name] {
			return nil, errFleetEvidence
		}
		wanted[name] = true
	}

	parse := func(r io.Reader) ([]fleetEvidence, error) {
		var data struct {
			Schema int             `json:"schema"`
			Start  time.Time       `json:"start"`
			End    time.Time       `json:"end"`
			Rows   []fleetEvidence `json:"rows"`
		}
		raw, err := io.ReadAll(io.LimitReader(r, fleetMaxBytes+1))
		if err != nil || len(raw) > fleetMaxBytes || decodePolicy(raw, &data) != nil ||
			data.Schema != req.Schema || !data.Start.Equal(req.Start) || !data.End.Equal(req.End) ||
			data.Rows == nil || len(data.Rows) > 256 {
			return nil, errFleetEvidence
		}
		seen := make(map[string]bool, len(data.Rows))
		rows := make([]fleetEvidence, 0, len(data.Rows))
		for _, row := range data.Rows {
			if seen[row.Service] || command != "" && !wanted[row.Service] {
				return nil, errFleetEvidence
			}
			seen[row.Service] = true
			if wanted[row.Service] {
				rows = append(rows, row)
			}
		}
		// Missing rows stay absent. They are not observations of zero errors.
		slices.SortFunc(rows, func(a, b fleetEvidence) int { return strings.Compare(a.Service, b.Service) })
		return rows, ctx.Err()
	}
	if file != "" {
		return readExport(file, parse)
	}
	raw, err := runFleetCollector(ctx, command, req)
	if err != nil {
		return nil, err
	}
	return parse(bytes.NewReader(raw))
}

// A non-embedded buffer avoids io.Copy bypassing Write via bytes.Buffer.ReadFrom.
type fleetCollectorOutput struct {
	buf    bytes.Buffer
	cancel context.CancelFunc
}

func (w *fleetCollectorOutput) Write(p []byte) (int, error) {
	if len(p) > fleetMaxBytes-w.buf.Len() {
		w.cancel()
		return 0, errFleetEvidence
	}
	return w.buf.Write(p)
}

func validFleetCollector(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0
}

func runFleetCollector[T fleetEvidenceRequest | terminalRequest | probeRequest](ctx context.Context, path string, req T) ([]byte, error) {
	if !validFleetCollector(path) {
		return nil, errFleetEvidence
	}
	input, err := json.Marshal(req)
	if err != nil {
		return nil, errFleetEvidence
	}
	child, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(child, path)
	cmd.WaitDelay = time.Second
	// Execute only a user-selected trusted program. No shell, model arguments
	// or inherited API keys. This restricts data flow, not OS permissions.
	cmd.Env = []string{}
	for _, key := range []string{"PATH", "HOME", "SSH_AUTH_SOCK"} {
		if v, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+v)
		}
	}
	out := fleetCollectorOutput{cancel: cancel}
	cmd.Stdin = bytes.NewReader(append(input, '\n'))
	cmd.Stdout = &out
	// Leave stderr nil to discard diagnostics, including names and credentials.
	if err := cmd.Run(); err != nil || child.Err() != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errFleetEvidence
	}
	return out.buf.Bytes(), nil
}
