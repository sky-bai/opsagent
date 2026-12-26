package main

import (
	"bytes"
	"context"
	"embed"
	"errors"
)

//go:embed testdata/*.json
var files embed.FS

// Exact archived request keys. Only these two windows are available.
type archive struct{ scenario string }

const startSec = 1767873600 // 2026-01-08 12:00 UTC

func (a archive) metric(ctx context.Context, q metricQuery, token string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if q.Namespace != "acs_ecs_dashboard" || q.MetricName != "VPC_PublicIP_InternetOutRate" || q.Instance != instance || q.IP != address ||
		q.Period != 60 || q.EndMS-q.StartMS != 300000 {
		return nil, errInvalidEvidence
	}
	switch {
	case q.StartMS == (startSec-300)*1000-1 && token == "":
		return files.ReadFile("testdata/baseline-cms.json")
	case q.StartMS == startSec*1000-1 && token == "":
		return files.ReadFile("testdata/current-cms-1.json")
	case q.StartMS == startSec*1000-1 && token == "page-2":
		data, err := files.ReadFile("testdata/current-cms-2.json")
		switch a.scenario {
		case "foreign":
			data = bytes.ReplaceAll(data, []byte(instance), []byte("i-other"))
		case "gap":
			return []byte(`{"Success":true,"Code":"200","Period":"60","Datapoints":"[]"}`), nil
		case "denied":
			return nil, errors.New("simulated permission denial")
		}
		return data, err
	default:
		return nil, errInvalidEvidence
	}
}

func (a archive) logs(ctx context.Context, q logQuery) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if q.Project != "demo-project" || q.Store != "summary" || q.Service != service || q.To-q.From != 300 {
		return nil, errInvalidEvidence
	}
	switch q.From {
	case startSec - 300:
		if a.scenario == "baseline" {
			return nil, errInvalidEvidence
		}
		return files.ReadFile("testdata/baseline-sls.json")
	case startSec:
		data, err := files.ReadFile("testdata/current-sls.json")
		switch a.scenario {
		case "partial":
			data = bytes.ReplaceAll(data, []byte("Complete"), []byte("Incomplete"))
		case "stale":
			return files.ReadFile("testdata/baseline-sls.json")
		}
		return data, err
	default:
		return nil, errInvalidEvidence
	}
}
