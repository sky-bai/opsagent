package main

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/sky-bai/opsagent/pkg/provider"
)

// Single fictional binding. A live implementation must resolve authorized
// workload identity before it constructs either query.
const (
	service  = "media-api"
	instance = "i-demo"
	account  = "demo"
	address  = "192.0.2.10"
	capMbps  = 1000
	period   = 60
	minutes  = 5
)

type metricQuery struct {
	Namespace  string
	MetricName string
	Instance   string
	IP         string
	StartMS    int64
	EndMS      int64
	Period     int
}

type logQuery struct {
	Project string
	Store   string
	Service string
	From    int64
	To      int64
}

type reader interface {
	metric(context.Context, metricQuery, string) ([]byte, error)
	logs(context.Context, logQuery) ([]byte, error)
}

type adapter struct{ source reader }

var _ provider.Provider = adapter{}

var errInvalidEvidence = errors.New("incomplete or mismatched cloud evidence")

// This fixture labels each minute by its start. Select exactly those
// millisecond timestamps with an API whose interval is (start, end].
func queries(q provider.Query) (metricQuery, logQuery, error) {
	if q.Service != service || q.Start.IsZero() || !q.Start.Equal(q.Start.Truncate(time.Minute)) || !q.End.Equal(q.Start.Add(minutes*time.Minute)) {
		return metricQuery{}, logQuery{}, errInvalidEvidence
	}
	m := metricQuery{"acs_ecs_dashboard", "VPC_PublicIP_InternetOutRate", instance, address, q.Start.UnixMilli() - 1, q.End.UnixMilli() - 1, period}
	l := logQuery{"demo-project", "summary", service, q.Start.Unix(), q.End.Unix()}
	return m, l, nil
}

type metricPage struct {
	Success    bool
	Code       string
	Period     string
	NextToken  string
	Datapoints string
}
type point struct {
	Time     int64  `json:"timestamp"`
	Account  string `json:"userId"`
	Instance string `json:"instanceId"`
	IP       string `json:"ip"`
	Average  *int64
}

func (a adapter) egress(ctx context.Context, q metricQuery) (int, error) {
	var sum int64
	seen := map[int64]bool{}
	tokens := map[string]bool{}
	for token := ""; ; {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if tokens[token] || len(tokens) >= minutes {
			return 0, errInvalidEvidence
		}
		tokens[token] = true
		data, err := a.source.metric(ctx, q, token)
		if err != nil {
			return 0, err
		}
		var page metricPage
		if json.Unmarshal(data, &page) != nil || !page.Success || page.Code != "200" || page.Period != strconv.Itoa(q.Period) {
			return 0, errInvalidEvidence
		}
		var rows []point
		if json.Unmarshal([]byte(page.Datapoints), &rows) != nil || len(rows) == 0 || len(rows) > minutes {
			return 0, errInvalidEvidence
		}
		for _, p := range rows {
			if p.Account != account || p.Instance != q.Instance || p.IP != q.IP ||
				p.Time <= q.StartMS || p.Time > q.EndMS || p.Time%(period*1000) != 0 || seen[p.Time] ||
				p.Average == nil || *p.Average < 0 || *p.Average > 1_000_000_000_000 {
				return 0, errInvalidEvidence
			}
			seen[p.Time] = true
			sum += *p.Average
		}
		token = page.NextToken
		if token == "" {
			break
		}
	}
	// Equal-duration bucket averages in bits/s. Keep exact integer Mbps
	// for this example rather than rounding across a diagnostic threshold.
	const divisor = minutes * 1_000_000
	if len(seen) != minutes || sum%divisor != 0 {
		return 0, errInvalidEvidence
	}
	return int(sum / divisor), nil
}

type logResult struct {
	Meta struct {
		Progress string
		Count    int
	}
	Data []map[string]string
}

// Custom fields from one pre-aggregated application and path-probe record.
// The API does not provide these fields automatically.
func summary(data []byte, q logQuery) (map[string]int, error) {
	var page logResult
	if json.Unmarshal(data, &page) != nil || page.Meta.Progress != "Complete" || page.Meta.Count != 1 || len(page.Data) != 1 {
		return nil, errInvalidEvidence
	}
	row := page.Data[0]
	if row["service"] != q.Service || row["instance"] != instance || row["ip"] != address ||
		row["from_s"] != strconv.FormatInt(q.From, 10) || row["to_s"] != strconv.FormatInt(q.To, 10) {
		return nil, errInvalidEvidence
	}
	values := map[string]int{}
	for _, key := range []string{"p95_ms", "requests", "errors_5xx", "pool_timeouts", "upstream_errors", "consumer_errors", "loss_pct", "rtt_ms"} {
		n, err := strconv.ParseInt(row[key], 10, 32)
		if err != nil || n < 0 {
			return nil, errInvalidEvidence
		}
		values[key] = int(n)
	}
	if values["requests"] == 0 || values["errors_5xx"] > values["requests"] || values["loss_pct"] > 100 {
		return nil, errInvalidEvidence
	}
	return values, nil
}

func (a adapter) Fetch(ctx context.Context, q provider.Query) (provider.Window, error) {
	if err := ctx.Err(); err != nil {
		return provider.Window{}, err
	}
	m, l, err := queries(q)
	if err != nil {
		return provider.Window{}, err
	}
	mbps, err := a.egress(ctx, m)
	if err != nil {
		return provider.Window{}, err
	}
	if err := ctx.Err(); err != nil {
		return provider.Window{}, err
	}
	data, err := a.source.logs(ctx, l)
	if err != nil {
		return provider.Window{}, err
	}
	if err := ctx.Err(); err != nil {
		return provider.Window{}, err
	}
	v, err := summary(data, l)
	if err != nil {
		return provider.Window{}, err
	}
	return provider.Window{
		Query: provider.Query{Service: l.Service, Start: time.Unix(l.From, 0).UTC(), End: time.Unix(l.To, 0).UTC()},
		Metrics: map[string]map[string]int{
			"api":     {"p95_ms": v["p95_ms"], "requests": v["requests"], "errors_5xx": v["errors_5xx"]},
			"logs":    {"pool_timeouts": v["pool_timeouts"], "upstream_errors": v["upstream_errors"], "consumer_errors": v["consumer_errors"]},
			"network": {"egress_mbps": mbps, "limit_mbps": capMbps, "rtt_ms": v["rtt_ms"], "loss_pct": v["loss_pct"]},
		},
	}, nil
}
