package victorialogs

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sky-bai/opsagent/pkg/applog"
)

// PatternConfig selects anonymous services at one source. PatternField and
// Patterns are optional together. Unknown errors share the "other" bucket.
type PatternConfig struct {
	Endpoint       string   `json:"endpoint"`
	Token          string   `json:"-" yaml:"-"`
	Source         string   `json:"source"`
	ServiceField   string   `json:"service_field,omitempty"`
	Services       []string `json:"services"`
	LevelField     string   `json:"level_field,omitempty"`
	ClassifyErrors bool     `json:"classify_errors,omitempty"`
	PatternField   string   `json:"pattern_field,omitempty"`
	Patterns       []string `json:"patterns,omitempty"`
	NamespaceField string   `json:"namespace_field,omitempty"`
	Namespace      string   `json:"namespace,omitempty"`
}

// PatternWindow contains only approved aliases and aggregate counts. Each
// observed service includes a zero count for every absent approved pattern.
type PatternWindow struct {
	Source, Service        string
	Lines, Labeled, Errors int
	Patterns               map[string]int
}

var patternAlias = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)

// The ordering defines precedence. Never place user-provided text in a
// regex or group by the message. Only the resulting counters are exported.
var fixedSignals = []struct{ alias, expression string }{
	{"cancelled", "context cancel(l)?ed|client cancel(l)?ed"},
	{"timeout", "deadline exceeded|timed out|timeout"},
	{"connection", "connection refused|connection reset|broken pipe"},
	{"panic", "panic:|runtime error:"},
}

// PatternCount includes the residual bucket.
func (c PatternConfig) PatternCount() int {
	if c.ClassifyErrors {
		return len(fixedSignals) + 1
	}
	return len(c.Patterns) + 1
}

func (c PatternConfig) normalized() PatternConfig {
	if c.ServiceField == "" {
		c.ServiceField = "service"
	}
	if c.LevelField == "" {
		c.LevelField = "level"
	}
	return c
}

func (c PatternConfig) base() Config {
	return Config{Endpoint: c.Endpoint, Token: c.Token, Field: c.ServiceField, Service: c.Services[0], NamespaceField: c.NamespaceField, Namespace: c.Namespace}
}

// Validate checks an entire source without network access. Never project a
// free-form field or group by a value outside the service allowlist.
func (c PatternConfig) Validate() error {
	c = c.normalized()
	if c.ClassifyErrors && (len(c.Patterns) != 0 || c.PatternField != "") {
		return errConfig
	}
	if !patternAlias.MatchString(c.Source) || len(c.Services) < 1 || len(c.Services) > 256 ||
		len(c.Patterns) > 32 || (c.PatternField == "") != (len(c.Patterns) == 0) || c.base().Validate() != nil {
		return errConfig
	}
	seen := map[string]bool{}
	for _, name := range []string{c.ServiceField, c.LevelField, c.NamespaceField, c.PatternField} {
		if name == "" {
			continue
		}
		k := strings.ToLower(name)
		if !fieldName.MatchString(name) || strings.HasPrefix(name, "_") || seen[k] {
			return errConfig
		}
		switch k {
		case "method", "path", "route", "message", "traceid", "trace_id", "request_id", "request", "response", "body", "headers", "lines", "labeled", "errors":
			return errConfig
		}
		seen[k] = true
	}
	services := map[string]bool{}
	for _, alias := range c.Services {
		if !patternAlias.MatchString(alias) || services[alias] {
			return errConfig
		}
		services[alias] = true
	}
	patterns := map[string]bool{"other": true}
	for i, alias := range c.Patterns {
		if !patternAlias.MatchString(alias) || patterns[alias] || seen["p"+strconv.Itoa(i)] {
			return errConfig
		}
		patterns[alias] = true
	}
	return nil
}

// Query builds one LogsQL expression, without credentials or a transport.
// The caller must pass the same [start,end) as the HTTP time parameters.
// Offline exporters may omit Endpoint, which is required by Validate and Read.
func (c PatternConfig) Query(start, end time.Time) (string, error) {
	if c.Endpoint == "" {
		c.Endpoint = "http://127.0.0.1"
	}
	c = c.normalized()
	if err := c.Validate(); err != nil {
		return "", err
	}
	start, end = start.UTC(), end.UTC()
	if start.IsZero() || start.Year() < 1 || end.Year() > 9999 || end.After(time.Now()) ||
		start != start.Truncate(time.Minute) || end != end.Truncate(time.Minute) ||
		end.Sub(start) < time.Minute || end.Sub(start) > time.Hour {
		return "", errWindow
	}
	var scopes []string
	field, level := strconv.Quote(c.ServiceField), strconv.Quote(c.LevelField)
	for _, alias := range c.Services {
		scopes = append(scopes, field+":="+strconv.Quote(alias))
	}
	filter := "(" + strings.Join(scopes, " OR ") + ")"
	if c.Namespace != "" {
		filter += " AND " + strconv.Quote(c.NamespaceField) + ":=" + strconv.Quote(c.Namespace)
	}
	labeled := level + `:~"(?i)^(trace|debug|info|notice|warn|warning|err|error|fatal|panic|dpanic|critical)$"`
	failed := level + `:~"(?i)^(err|error|fatal|panic|dpanic|critical)$"`
	// Compute the denominator and error conditions in the same aggregation.
	// Conditional counts preserve unknown error patterns without projecting
	// source pattern values, arbitrary severity labels or message text.
	q := filter + " | stats by (" + field + ") count() as lines, count() if (" + labeled + ") as labeled, count() if (" + failed + ") as errors"
	for i, alias := range c.Patterns {
		q += ", count() if (" + failed + " AND " + strconv.Quote(c.PatternField) + ":=" + strconv.Quote(alias) + ") as p" + strconv.Itoa(i)
	}
	if c.ClassifyErrors {
		prior := ""
		for i, signal := range fixedSignals {
			match := "_msg:~" + strconv.Quote("(?i)("+signal.expression+")")
			q += ", count() if (" + failed + " AND " + match + prior + ") as p" + strconv.Itoa(i)
			prior += " AND NOT " + match
		}
	}
	return q, nil
}

// Read queries a single completed window [start,end). A missing service
// produces no row. Discard all results on error.
func (c PatternConfig) Read(ctx context.Context, start, end time.Time) ([]PatternWindow, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.Endpoint == "" {
		return nil, errConfig
	}
	c = c.normalized()
	q, err := c.Query(start, end)
	if err != nil {
		return nil, err
	}
	args := url.Values{
		"query": {q}, "start": {start.UTC().Format(time.RFC3339)}, "end": {end.UTC().Format(time.RFC3339)},
		"limit": {strconv.Itoa(len(c.Services) + 1)}, "timeout": {timeout.String()}, "allow_partial_response": {"0"},
	}
	endpoint := strings.TrimSuffix(c.Endpoint, "/") + "/select/logsql/query?" + args.Encode()

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var rows []PatternWindow
	err = c.base().fetch(ctx, endpoint, func(body io.Reader) error {
		var scanErr error
		rows, scanErr = c.scanPatterns(ctx, body)
		return scanErr
	})
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// Parse validates a complete NDJSON body from Query. Offline exporters must
// reject partial, failed or truncated responses before calling Parse. Preserve
// the same config (including the order of Patterns) used to build the query.
func (c PatternConfig) Parse(body []byte) ([]PatternWindow, error) {
	if c.Endpoint == "" {
		c.Endpoint = "http://127.0.0.1"
	}
	c = c.normalized()
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if len(body) > applog.MaxBytes {
		return nil, ErrLimit
	}
	return c.scanPatterns(context.Background(), bytes.NewReader(body))
}

func (c PatternConfig) scanPatterns(ctx context.Context, body io.Reader) ([]PatternWindow, error) {
	var rows []PatternWindow
	r := bufio.NewReaderSize(body, applog.MaxLineBytes)
	seen := map[string]bool{}
	for {
		line, err := r.ReadSlice('\n')
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err == bufio.ErrBufferFull {
			return nil, ErrLimit
		}
		if err != nil && err != io.EOF {
			return nil, errRead
		}
		if len(line) == 0 {
			break
		}
		if len(rows) >= len(c.Services) {
			return nil, ErrLimit
		}
		row, ok := c.parsePatternRow(line)
		if !ok || seen[row.Service] {
			return nil, errData
		}
		seen[row.Service] = true
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(a, b PatternWindow) int { return strings.Compare(a.Service, b.Service) })
	return rows, nil
}

func (c PatternConfig) parsePatternRow(line []byte) (PatternWindow, bool) {
	var empty PatternWindow
	if !utf8.Valid(line) {
		return empty, false
	}
	d := json.NewDecoder(bytes.NewReader(line))
	d.UseNumber()
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return empty, false
	}
	counts := map[string]int{}
	row := PatternWindow{Source: c.Source, Patterns: map[string]int{}}
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		if err != nil || !ok || key == "" {
			return empty, false
		}
		val, err := d.Token()
		if err != nil {
			return empty, false
		}
		if key == c.ServiceField {
			service, _ := val.(string)
			if row.Service != "" || !slices.Contains(c.Services, service) {
				return empty, false
			}
			row.Service = service
			continue
		}
		if _, dup := counts[key]; dup || len(counts) >= 2+c.PatternCount() {
			return empty, false
		}
		number, _ := val.(string)
		if num, ok := val.(json.Number); ok {
			number = num.String()
		}
		n, err := strconv.Atoi(number)
		if err != nil || n < 0 || n > 1_000_000_000 || strconv.Itoa(n) != number {
			return empty, false
		}
		counts[key] = n
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') || row.Service == "" || len(counts) != 2+c.PatternCount() {
		return empty, false
	}
	if _, err := d.Token(); err != io.EOF {
		return empty, false
	}
	var a, b, f bool
	row.Lines, a = counts["lines"]
	row.Labeled, b = counts["labeled"]
	row.Errors, f = counts["errors"]
	if !a || !b || !f || row.Lines == 0 || row.Errors > row.Labeled || row.Labeled > row.Lines {
		return empty, false
	}
	other := row.Errors
	aliases := c.Patterns
	if c.ClassifyErrors {
		for _, sig := range fixedSignals {
			aliases = append(aliases, sig.alias)
		}
	}
	for i, alias := range aliases {
		n, ok := counts["p"+strconv.Itoa(i)]
		if !ok || n > other {
			return empty, false
		}
		row.Patterns[alias] = n
		other -= n
	}
	row.Patterns["other"] = other
	return row, true
}
