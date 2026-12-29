package victorialogs

import (
	"context"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Probe is a single scoped projection. Identifiers must remain in memory.
// No free-form query or field expression is accepted.
type Probe struct {
	Start, End             time.Time
	Service, Pattern, Kind string
	Traces                 []string
}

// Projection constructs the exact query and transport row limit for one
// diagnostic read. An extra row signals that a cap was reached.
func (c PatternConfig) Projection(p Probe) (string, int, error) {
	c = c.normalized()
	if _, err := c.Query(p.Start, p.End); err != nil || p.End.Sub(p.Start) > 5*time.Minute || !slices.Contains(c.Services, p.Service) {
		return "", 0, errConfig
	}
	filter, err := c.ClusterFilter(p.Pattern)
	if err != nil {
		return "", 0, errConfig
	}
	field := strconv.Quote(c.ServiceField)
	clause := field + ":=" + strconv.Quote(p.Service)
	if c.Namespace != "" {
		clause += " AND " + strconv.Quote(c.NamespaceField) + ":=" + strconv.Quote(c.Namespace)
	}
	const common = " | fields _time,trace_id,traceid"
	if p.Kind == "errors" && len(p.Traces) == 0 {
		return clause + " AND " + strconv.Quote(c.LevelField) + `:~"(?i)^(err|error|fatal|panic|dpanic|critical)$" AND ` + filter + common, 33, nil
	}
	if len(p.Traces) < 1 || len(p.Traces) > 32 {
		return "", 0, errConfig
	}
	ids := []string{}
	for _, id := range p.Traces {
		if !validTrace(id) || len(id) < 8 {
			return "", 0, errConfig
		}
		ids = append(ids, strconv.Quote(id))
	}
	list := strings.Join(ids, ",")
	cond := " AND (trace_id:in(" + list + ") OR traceid:in(" + list + "))"
	switch p.Kind {
	case "requests":
		return clause + cond + " AND entry_route:*" + common + ",entry_route,entry_outcome", 129, nil
	case "dependencies":
		names := []string{}
		for _, s := range c.Services {
			names = append(names, strconv.Quote(s))
		}
		scope := field + ":in(" + strings.Join(names, ",") + ")"
		if c.Namespace != "" {
			scope += " AND " + strconv.Quote(c.NamespaceField) + ":=" + strconv.Quote(c.Namespace)
		}
		return scope + cond + " AND span_id:*" + common + "," + field + ",span_id,parent_span_id,span_status", 257, nil
	}
	return "", 0, errConfig
}

// ReadProjection returns a bounded private NDJSON projection. Never write it
// to a report, audit file or model. Treat missing rows as missing coverage.
func (c PatternConfig) ReadProjection(ctx context.Context, p Probe) ([]byte, error) {
	if c.Validate() != nil {
		return nil, errConfig
	}
	q, n, err := c.Projection(p)
	if err != nil {
		return nil, err
	}
	args := url.Values{"query": {q}, "start": {p.Start.UTC().Format(time.RFC3339)}, "end": {p.End.UTC().Format(time.RFC3339)}, "limit": {strconv.Itoa(n)}, "timeout": {"7s"}, "allow_partial_response": {"0"}}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var data []byte
	err = c.base().fetch(ctx, strings.TrimSuffix(c.Endpoint, "/")+"/select/logsql/query?"+args.Encode(), func(r io.Reader) error {
		b, e := io.ReadAll(io.LimitReader(r, 262145))
		if e != nil || len(b) > 262144 {
			return errRead
		}
		data = b
		return nil
	})
	if err != nil {
		return nil, err
	}
	return data, nil
}
