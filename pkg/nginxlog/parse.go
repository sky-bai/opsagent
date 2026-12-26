package nginxlog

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

var (
	errMalformed = errors.New("invalid Nginx access log record")
	errNoTime    = errors.New("missing request_time, log $request_time in seconds (standard combined has no timing)")
	errBadTime   = errors.New("invalid request_time, expected seconds with at most three decimal places")
	// The standard Nginx combined format, followed by a single $request_time.
	// Match the full line so a numeric tail in a different format isn't mistaken for timing.
	combined = regexp.MustCompile(`^\S+ - \S+ \[([0-9]{2}/[A-Za-z]{3}/[0-9]{4}:[0-9]{2}:[0-9]{2}:[0-9]{2} [+-](?:[01][0-9]|2[0-3])[0-5][0-9])\] "([A-Z-]+) ([^ "]+) HTTP/[0-9]+\.[0-9]+" ([0-9]{3}) (?:[0-9]+|-) "[^"]*" "[^"]*"(?: (\S+))?$`)
	isoTime  = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(Z|[+-](?:[01][0-9]|2[0-3]):[0-5][0-9])$`)
	seconds  = regexp.MustCompile(`^[0-9]+(\.[0-9]{1,3})?$`)
)

type fields struct {
	stamp, method, uri, code, elapsed string
}

// Only the per-line visitor needs the method and exact status. Read keeps
// just the reduced sample so it never retains references to whole lines.
type record struct {
	sample
	method string
	status int
}

func parseRecord(line []byte, format string, match filter) (record, bool, error) {
	if !utf8.Valid(line) || bytes.ContainsAny(line, "\r\n") {
		return record{}, false, errMalformed
	}
	var f fields
	layout := time.RFC3339
	if format == "json" {
		var ok bool
		f, ok = jsonFields(line)
		if !ok || !isoTime.MatchString(f.stamp) {
			return record{}, false, errMalformed
		}
	} else {
		m := combined.FindStringSubmatch(string(line))
		if m == nil {
			return record{}, false, errMalformed
		}
		f = fields{m[1], m[2], m[3], m[4], m[5]}
		layout = "02/Jan/2006:15:04:05 -0700"
	}
	if f.elapsed == "" || f.elapsed == "-" {
		return record{}, false, errNoTime
	}
	at, err := time.Parse(layout, f.stamp)
	if err != nil || at.UTC().Year() < 1 || at.UTC().Year() > 9999 || !methodName.MatchString(f.method) || !strings.HasPrefix(f.uri, "/") || strings.ContainsAny(f.uri, " #\t\n\r\\") {
		return record{}, false, errMalformed
	}
	if _, err := url.ParseRequestURI(f.uri); err != nil {
		return record{}, false, errMalformed
	}
	// Match on the logged path. Don't unescape %2F into new path segments.
	path, _, _ := strings.Cut(f.uri, "?")
	status, err := strconv.ParseUint(f.code, 10, 16)
	if err != nil || len(f.code) != 3 || status < 100 || status > 599 {
		return record{}, false, errMalformed
	}
	if !seconds.MatchString(f.elapsed) {
		return record{}, false, errBadTime
	}
	// Integer conversion avoids rounding 1.001 seconds down to 1000 ms.
	whole, frac, _ := strings.Cut(f.elapsed, ".")
	ms, err := strconv.ParseUint(whole+(frac + "000")[:3], 10, 32)
	if err != nil || ms > 86_400_000 {
		return record{}, false, errBadTime
	}
	rec := record{sample{at.UTC(), int(ms), status >= 500}, f.method, int(status)}
	return rec, match.matches(f.method, path), nil
}

// Decode a flat Nginx log_format escape=json projection. Never pass a decoder
// error back to the caller. It may include bytes from a sensitive log record.
func jsonFields(line []byte) (fields, bool) {
	d := json.NewDecoder(bytes.NewReader(line))
	d.UseNumber()
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return fields{}, false
	}
	seen := make(map[string]bool, 5)
	var f fields
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		if err != nil || !ok || seen[key] {
			return fields{}, false
		}
		seen[key] = true
		value, err := d.Token()
		if _, nested := value.(json.Delim); err != nil || nested {
			return fields{}, false
		}
		switch key {
		case "time_iso8601":
			f.stamp, _ = value.(string)
		case "request_method":
			f.method, _ = value.(string)
		case "uri":
			f.uri, _ = value.(string)
		case "status":
			f.code = decimal(value)
		case "request_time":
			f.elapsed = decimal(value)
		}
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') {
		return fields{}, false
	}
	_, err := d.Token()
	return f, err == io.EOF
}

// Nginx configurations may quote $request_time and $status or emit JSON numbers.
func decimal(value any) string {
	switch n := value.(type) {
	case string:
		return n
	case json.Number:
		return n.String()
	default:
		return ""
	}
}
