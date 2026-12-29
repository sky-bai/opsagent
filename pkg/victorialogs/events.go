package victorialogs

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sky-bai/opsagent/pkg/applog"
)

const (
	maxEventBytes = 2 << 20
	maxEventRows  = 10_000
	eventTimeout  = 5 * time.Second
)

// ErrScope indicates an event whose timestamp, service or namespace did not
// match the requested scope or could not be verified.
var ErrScope = errors.New("victorialogs: event outside requested scope")

type event struct {
	at         time.Time
	key, level string
}

// Dependency contains only canonical dependency kinds and bounded metrics.
// A nil metric is unavailable or invalid. A measured zero is distinct.
type Dependency struct {
	Kind                                            string
	DurationMS, WaitMS, MemoryPct, PreviousLag, Lag *int
}

var dependencyFields = []string{"dependency", "duration_ms", "wait_ms", "memory_pct", "previous_lag", "lag"}

type eventRow struct {
	event
	dep Dependency
}

// ValidateDependencies also keeps the service and namespace filters distinct
// from every field projected for dependency evidence.
func (c Config) ValidateDependencies(field string) error {
	if err := c.ValidateTracking(field); err != nil {
		return err
	}
	for _, name := range dependencyFields {
		if strings.EqualFold(c.Field, name) || strings.EqualFold(c.NamespaceField, name) {
			return errConfig
		}
	}
	return nil
}

// ReadEvents visits non-request events in response order for one aligned
// 1–60 minute window [start,end). Keys are transient and empty when unusable.
// Only visit events after validating the full response. Discard results on
// any error, including cancellation or a visitor failure.
func (c Config) ReadEvents(ctx context.Context, start, end time.Time, field string, visit func(time.Time, string, string) error) (Stats, error) {
	var apply func(time.Time, string, string, Dependency) error
	if visit != nil {
		apply = func(at time.Time, key, level string, _ Dependency) error {
			return visit(at, key, level)
		}
	}
	return c.readEvents(ctx, start, end, field, applicationEvents, apply)
}

// ReadDependencyEvents is ReadEvents with additional top-level dependency
// fields in the same query. Events without a recognized dependency still
// arrive, with an empty Dependency. Keys are transient. Discard results on error.
func (c Config) ReadDependencyEvents(ctx context.Context, start, end time.Time, field string, visit func(time.Time, string, string, Dependency) error) (Stats, error) {
	return c.readEvents(ctx, start, end, field, allEventsWithDependencies, visit)
}

// ReadDependencies reads only recognized dependency kinds. The query never
// includes a request identifier. Correlation must happen locally.
func (c Config) ReadDependencies(ctx context.Context, start, end time.Time, field string, visit func(time.Time, string, string, Dependency) error) (Stats, error) {
	return c.readEvents(ctx, start, end, field, dependencyEventsOnly, visit)
}

type eventMode uint8

const (
	applicationEvents eventMode = iota
	allEventsWithDependencies
	dependencyEventsOnly
)

func (c Config) readEvents(ctx context.Context, start, end time.Time, field string, mode eventMode, visit func(time.Time, string, string, Dependency) error) (Stats, error) {
	var stats Stats
	if err := ctx.Err(); err != nil {
		return stats, err
	}
	dependencies := mode != applicationEvents
	validate := c.ValidateTracking
	if dependencies {
		validate = c.ValidateDependencies
	}
	if err := validate(field); err != nil {
		return stats, err
	}
	start, end = start.UTC(), end.UTC()
	if visit == nil || start.IsZero() || start.Year() < 1 || end.Year() > 9999 ||
		start != start.Truncate(time.Minute) || end != end.Truncate(time.Minute) ||
		end.Sub(start) < time.Minute || end.Sub(start) > time.Hour {
		return stats, errWindow
	}
	if c.Field == "" {
		c.Field = "service"
	}
	ctx, cancel := context.WithTimeout(ctx, eventTimeout)
	defer cancel()
	var events []eventRow
	err := c.fetch(ctx, c.eventQuery(start, end, field, mode), func(body io.Reader) error {
		limited := &io.LimitedReader{R: body, N: maxEventBytes + 1}
		defer func() { stats.Bytes = maxEventBytes + 1 - limited.N }()
		r := bufio.NewReaderSize(limited, applog.MaxLineBytes)
		for {
			line, err := r.ReadSlice('\n')
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if limited.N == 0 || err == bufio.ErrBufferFull {
				return ErrLimit
			}
			if err != nil && err != io.EOF {
				return errRead
			}
			if len(line) == 0 {
				return nil
			}
			stats.Rows++
			if stats.Rows > maxEventRows {
				return ErrLimit
			}
			e, err := c.decodeEvent(line, field, start, end, dependencies)
			if err != nil {
				return err
			}
			events = append(events, e)
		}
	})
	if err != nil {
		return stats, err
	}
	for _, e := range events {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		if err := visit(e.at, e.key, e.level, e.dep); err != nil {
			return stats, eventVisitError{err}
		}
	}
	return stats, ctx.Err()
}

type eventVisitError struct{ cause error }

func (eventVisitError) Error() string   { return "victorialogs: event visitor failed" }
func (e eventVisitError) Unwrap() error { return e.cause }

func (c Config) eventQuery(start, end time.Time, field string, mode eventMode) string {
	q := strconv.Quote(c.Field) + ":=" + strconv.Quote(c.Service)
	projection := "_time," + field + ",level," + c.Field
	if c.Namespace != "" {
		q += " AND " + strconv.Quote(c.NamespaceField) + ":=" + strconv.Quote(c.Namespace)
		projection += "," + c.NamespaceField
	}
	if mode == dependencyEventsOnly {
		q += ` AND dependency:in("mysql","sql","db","redis","cache","rabbitmq","mq")`
	}
	if mode != applicationEvents {
		projection += "," + strings.Join(dependencyFields, ",")
	}
	q += " AND NOT message:=" + strconv.Quote(c.Message) + " | fields " + projection
	// Probe one extra row so a capped response cannot look complete.
	args := url.Values{
		"query": {q}, "start": {start.Format(time.RFC3339)}, "end": {end.Format(time.RFC3339)},
		"limit": {strconv.Itoa(maxEventRows + 1)}, "timeout": {eventTimeout.String()}, "allow_partial_response": {"0"},
	}
	return strings.TrimSuffix(c.Endpoint, "/") + "/select/logsql/query?" + args.Encode()
}

func (c Config) decodeEvent(line []byte, field string, start, end time.Time, dependencies bool) (eventRow, error) {
	if !utf8.Valid(line) {
		return eventRow{}, errData
	}
	d := json.NewDecoder(bytes.NewReader(line))
	d.UseNumber()
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return eventRow{}, errData
	}
	fields := make(map[string]string, 5)
	for d.More() {
		tok, err := d.Token()
		name, ok := tok.(string)
		if _, seen := fields[name]; err != nil || !ok || seen || name == "" {
			return eventRow{}, errData
		}
		switch name {
		case "_time", field, "level", c.Field, c.NamespaceField:
		default:
			if !dependencies || !slices.Contains(dependencyFields, name) {
				return eventRow{}, errData
			}
		}
		// Consume the whole value. Nested keys cannot supply top-level fields,
		// and non-string values cannot masquerade as correlation keys.
		var value any
		if d.Decode(&value) != nil {
			return eventRow{}, errData
		}
		fields[name], _ = value.(string)
		if n, ok := value.(json.Number); ok && dependencies && slices.Contains(dependencyFields, name) {
			fields[name] = n.String()
		}
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') {
		return eventRow{}, errData
	}
	if _, err := d.Token(); err != io.EOF {
		return eventRow{}, errData
	}
	at, err := time.Parse(time.RFC3339Nano, fields["_time"])
	if err != nil || at.Before(start) || !at.Before(end) ||
		fields[c.Field] != c.Service || fields[c.NamespaceField] != c.Namespace {
		return eventRow{}, ErrScope
	}
	key := fields[field]
	if !validTrace(key) {
		key = ""
	}
	level := strings.ToLower(fields["level"])
	switch level {
	case "error", "warn", "info":
	default:
		level = "other"
	}
	row := eventRow{event: event{at.UTC(), key, level}}
	if dependencies {
		row.dep = decodeDependency(fields)
	}
	return row, nil
}

func decodeDependency(fields map[string]string) Dependency {
	const maxMS = 86_400_000
	const maxLag = 2_147_483_647
	var dep Dependency
	switch fields["dependency"] {
	case "mysql", "sql", "db":
		dep.Kind = "mysql"
		dep.WaitMS = dependencyInt(fields["wait_ms"], maxMS)
	case "redis", "cache":
		dep.Kind = "redis"
		dep.MemoryPct = dependencyInt(fields["memory_pct"], 100)
	case "rabbitmq", "mq":
		dep.Kind = "rabbitmq"
		dep.PreviousLag = dependencyInt(fields["previous_lag"], maxLag)
		dep.Lag = dependencyInt(fields["lag"], maxLag)
	default:
		return Dependency{}
	}
	dep.DurationMS = dependencyInt(fields["duration_ms"], maxMS)
	return dep
}

func dependencyInt(raw string, max int) *int {
	n, err := strconv.ParseUint(raw, 10, 31)
	if err != nil || n > uint64(max) {
		return nil
	}
	v := int(n)
	return &v
}
