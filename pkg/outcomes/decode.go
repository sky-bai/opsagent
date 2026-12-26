package outcomes

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"time"
	"unicode/utf8"
)

var (
	serviceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)
	timestamp   = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)
	codeName    = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9_.-]{0,63}|-[0-9]{1,63})$`)
	integer     = regexp.MustCompile(`^-?[0-9]+$`)
)

// Mapping binds exact result codes to business outcomes for a single service.
// Use ReadMapping to construct it.
type Mapping struct {
	service string
	codes   map[string]string
}

// ReadMapping accepts one JSON object of up to 64 KiB with only service and
// a nonempty codes object. Codes are 1 to 64 ASCII letters, digits, dots,
// underscores or hyphens starting with a letter or digit, or negative integers.
// Numeric JSON integers match their exact textual spelling. The only outcomes
// are success, failure, cancelled and unknown.
func ReadMapping(r io.Reader, service string) (*Mapping, error) {
	const limit = 64 << 10
	if r == nil || !serviceName.MatchString(service) {
		return nil, errors.New("outcomes: need mapping input and valid service")
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || len(data) > limit {
		return nil, errors.New("outcomes: mapping read failed or exceeds 64 KiB")
	}
	obj := object(data)
	codes, _ := obj["codes"].(map[string]any)
	if len(obj) != 2 || obj["service"] != service || len(codes) == 0 {
		return nil, errors.New("outcomes: expected a mapping with matching service and nonempty codes")
	}
	m := &Mapping{service: service, codes: make(map[string]string, len(codes))}
	for key, value := range codes {
		outcome, _ := value.(string)
		if !codeName.MatchString(key) || !validOutcome(outcome) {
			return nil, errors.New("outcomes: invalid code or outcome in mapping")
		}
		m.codes[key] = outcome
	}
	return m, nil
}

func validOutcome(s string) bool {
	return s == "success" || s == "failure" || s == "cancelled" || s == "unknown"
}

func (opts Options) parse(line []byte) (record, bool, error) {
	obj := object(line)
	ts, _ := obj["time"].(string)
	rec, ok := opts.classify(ts, obj)
	if !ok {
		return record{}, false, errors.New("invalid JSON, time, service, status or business result")
	}
	return rec, true, nil
}

// The caller chooses the authoritative time source for the input format.
func (opts Options) classify(ts string, obj map[string]any) (record, bool) {
	number, _ := obj["status"].(json.Number)
	status, err := number.Int64()
	if obj["service"] != opts.Service || !timestamp.MatchString(ts) || err != nil || status < 100 || status > 599 {
		return record{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, ts)
	at = at.UTC()
	if err != nil || at.IsZero() || at.Year() < 1 || at.Year() > 9999 {
		return record{}, false
	}
	rec := record{at: at, status: int16(status), outcome: "unknown"}
	value, explicit := obj["outcome"]
	raw, coded := obj["result_code"]
	if explicit {
		rec.outcome, _ = value.(string)
		return rec, !coded && validOutcome(rec.outcome)
	}
	if coded {
		code, _ := raw.(string)
		if n, ok := raw.(json.Number); ok && integer.MatchString(n.String()) {
			code = n.String()
		}
		if !codeName.MatchString(code) {
			return record{}, false
		}
		if opts.Mapping != nil {
			if mapped, ok := opts.Mapping.codes[code]; ok {
				rec.outcome = mapped
			}
		}
	}
	return rec, true
}

// Use tokens to preserve integer spellings and catch duplicate keys even
// inside discarded fields. Decoder errors can quote input, so keep them local.
func object(data []byte) map[string]any {
	if !utf8.Valid(data) {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	value, ok := readValue(d, 0)
	if !ok {
		return nil
	}
	if _, err := d.Token(); err != io.EOF {
		return nil
	}
	obj, _ := value.(map[string]any)
	return obj
}

func readValue(d *json.Decoder, depth int) (any, bool) {
	tok, err := d.Token()
	if err != nil {
		return nil, false
	}
	open, nested := tok.(json.Delim)
	if !nested {
		return tok, true
	}
	if depth >= 32 {
		return nil, false
	}
	if open == '[' {
		for d.More() {
			if _, ok := readValue(d, depth+1); !ok {
				return nil, false
			}
		}
		_, err = d.Token()
		return nil, err == nil
	}
	fields := make(map[string]any)
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if _, duplicate := fields[name]; err != nil || !ok || duplicate {
			return nil, false
		}
		value, ok := readValue(d, depth+1)
		if !ok {
			return nil, false
		}
		fields[name] = value
	}
	_, err = d.Token()
	return fields, err == nil
}
