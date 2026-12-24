package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Discard paths, identifiers and query strings before aggregating.
type event struct {
	at         time.Time
	target     bool
	status, ms int
}

var (
	errLine    = errors.New("invalid access log record")
	orderPath  = regexp.MustCompile(`^/orders/[0-9]+$`)
	seconds    = regexp.MustCompile(`^[0-9]+(\.[0-9]{1,3})?$`)
	timestamp  = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)
	methodName = regexp.MustCompile(`^[A-Z]+(-[A-Z]+)*$`)
)

// Fail closed without returning a parser error that could contain the input.
func parseLine(format string, line []byte) (event, error) {
	if !utf8.Valid(line) || bytes.ContainsAny(line, "\r\n") {
		return event{}, errLine
	}
	var at, method, route, code, elapsed string
	var target bool
	switch format {
	case "app":
		fields, ok := appFields(line)
		if !ok {
			return event{}, errLine
		}
		at, _ = fields["at"].(string)
		method, _ = fields["method"].(string)
		route, _ = fields["route"].(string)
		status, _ := fields["status"].(json.Number)
		ms, _ := fields["elapsed_ms"].(json.Number)
		code, elapsed = status.String(), ms.String()
		if !strings.HasPrefix(route, "/") || strings.ContainsAny(route, "?# \t\r\n") {
			return event{}, errLine
		}
		target = route == "/orders/:id"
	case "gateway":
		f := strings.Fields(string(line))
		if len(f) != 5 || !strings.HasPrefix(f[2], "/") || strings.Contains(f[2], "#") || !seconds.MatchString(f[4]) {
			return event{}, errLine
		}
		if _, err := url.ParseRequestURI(f[2]); err != nil {
			return event{}, errLine
		}
		at, method, code = f[0], f[1], f[3]
		route, _, _ = strings.Cut(f[2], "?")
		target = orderPath.MatchString(route)
		// Scale decimal seconds exactly by right-padding the fractional part.
		whole, fraction, _ := strings.Cut(f[4], ".")
		elapsed = whole + (fraction + "000")[:3]
	default:
		return event{}, errLine
	}

	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil || !timestamp.MatchString(at) || !methodName.MatchString(method) || len(code) != 3 {
		return event{}, errLine
	}
	status, err := strconv.ParseUint(code, 10, 16)
	if err != nil || status < 100 || status > 599 {
		return event{}, errLine
	}
	ms, err := strconv.ParseUint(elapsed, 10, 32)
	if err != nil || ms > 86_400_000 {
		return event{}, errLine
	}
	return event{at: t.UTC(), target: method == "GET" && target, status: int(status), ms: int(ms)}, nil
}

// Read exactly five distinct scalar fields. The type checks in parseLine
// reject a missing, unknown or wrongly typed field.
func appFields(line []byte) (map[string]any, bool) {
	d := json.NewDecoder(bytes.NewReader(line))
	d.UseNumber()
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return nil, false
	}
	fields := make(map[string]any, 5)
	for i := 0; i < 5; i++ {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok || fields[key] != nil {
			return nil, false
		}
		value, err := d.Token()
		if _, nested := value.(json.Delim); err != nil || nested || value == nil {
			return nil, false
		}
		fields[key] = value
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') {
		return nil, false
	}
	_, err := d.Token()
	return fields, err == io.EOF
}
