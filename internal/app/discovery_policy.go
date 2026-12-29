package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/sky-bai/opsagent/pkg/outcomes"
)

// Thresholds are resolved before evaluation and copied into the report, so
// historical evidence stays interpretable even if a local policy is replaced.
type routeThresholds struct {
	MinRequests     int `json:"min_requests"`
	APIP95MS        int `json:"api_p95_ms"`
	SlowMS          int `json:"slow_ms"`
	SlowPercent     int `json:"slow_percent"`
	ExtremeMS       int `json:"extreme_ms"`
	BusinessPercent int `json:"business_percent"`
}

type routePolicy struct {
	routeThresholds
	BusinessEnabled bool `json:"business_enabled"`
	Custom          bool `json:"custom"`
}

type thresholdOverrides struct {
	Min      *int `json:"min_requests"`
	Absolute *int `json:"api_p95_ms"`
	Slow     *int `json:"slow_ms"`
	Percent  *int `json:"slow_percent"`
	Extreme  *int `json:"extreme_ms"`
	Business *int `json:"business_percent"`
}

type discoveryRules struct {
	business *outcomes.BusinessRule
	defaults thresholdOverrides
	routes   map[string]thresholdOverrides
	binding  string
}

var errPolicy = errors.New("请检查接口发现策略 JSON，确认字段、成功码、路由、阈值和 64 KiB 文件上限")

func (o thresholdOverrides) apply(t *routeThresholds) {
	if o.Min != nil {
		t.MinRequests = *o.Min
	}
	if o.Absolute != nil {
		t.APIP95MS = *o.Absolute
	}
	if o.Slow != nil {
		t.SlowMS = *o.Slow
	}
	if o.Percent != nil {
		t.SlowPercent = *o.Percent
	}
	if o.Extreme != nil {
		t.ExtremeMS = *o.Extreme
	}
	if o.Business != nil {
		t.BusinessPercent = *o.Business
	}
}

func (r discoveryRules) resolve(id string, minimum, absolute int) routePolicy {
	t := routeThresholds{MinRequests: minimum, APIP95MS: absolute, SlowMS: 1000, SlowPercent: 20, ExtremeMS: 5000, BusinessPercent: 1}
	r.defaults.apply(&t)
	o, custom := r.routes[id]
	if custom {
		o.apply(&t)
	}
	return routePolicy{t, r.business != nil, custom}
}

func (c *monitorConfig) loadDiscoveryPolicy() error {
	if c.policyFile == "" {
		return nil
	}
	if !c.stream.discover && !c.vl.enabled {
		return errPolicy
	}
	info, err := os.Lstat(c.policyFile)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxSnapshotBytes {
		return errPolicy
	}
	f, err := os.Open(c.policyFile)
	if err != nil {
		return errPolicy
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxSnapshotBytes+1))
	var file struct {
		Business *outcomes.BusinessRule `json:"business_result"`
		Defaults thresholdOverrides     `json:"defaults"`
		Routes   []struct {
			Method string `json:"method"`
			Route  string `json:"route"`
			thresholdOverrides
		} `json:"routes"`
	}
	if err != nil || len(raw) > maxSnapshotBytes || decodePolicy(raw, &file) != nil || len(file.Routes) > maxDiscovered ||
		(file.Business != nil && file.Business.Validate() != nil) || (file.Business == nil && file.Defaults == (thresholdOverrides{}) && len(file.Routes) == 0) {
		return errPolicy
	}
	r := discoveryRules{business: file.Business, defaults: file.Defaults, routes: make(map[string]thresholdOverrides), binding: fmt.Sprintf("/policy-v1=%x", sha256.Sum256(raw))}
	for _, entry := range file.Routes {
		id, err := outcomes.DiscoveryRouteID(entry.Method, entry.Route)
		if err != nil || strings.Contains(entry.Route, "?") || entry.thresholdOverrides == (thresholdOverrides{}) {
			return errPolicy
		}
		if _, dup := r.routes[id]; dup {
			return errPolicy
		}
		r.routes[id] = entry.thresholdOverrides
	}
	validate := func(id string) bool {
		p := r.resolve(id, 20, c.apiP95MS)
		return p.MinRequests > 0 && p.MinRequests <= 20_000_000 && p.APIP95MS >= 0 && p.APIP95MS <= 86_400_000 &&
			p.SlowMS > 0 && p.ExtremeMS >= p.SlowMS && p.ExtremeMS <= 86_400_000 &&
			p.SlowPercent > 0 && p.SlowPercent <= 100 && p.BusinessPercent > 0 && p.BusinessPercent <= 100
	}
	if !validate("") || (r.business == nil && r.defaults.Business != nil) {
		return errPolicy
	}
	for id, o := range r.routes {
		if !validate(id) || (r.business == nil && o.Business != nil) {
			return errPolicy
		}
	}
	c.rules = r
	return nil
}

// Unlike the snapshot format, policy files allow arrays for routes and codes.
// Reject null, duplicate keys and case aliases before decoding typed fields.
func decodePolicy(raw []byte, dst any) error {
	return decodeLocalDocument(raw, dst, 4, false)
}

// A caller permitting null must validate required fields in its typed schema.
func decodeLocalDocument(raw []byte, dst any, maxDepth int, allowNull bool) error {
	if !json.Valid(raw) || !utf8.Valid(raw) {
		return errPolicy
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	var walk func(int) error
	walk = func(depth int) error {
		if depth > maxDepth {
			return errPolicy
		}
		t, err := d.Token()
		if err != nil || t == nil && !allowNull {
			return errPolicy
		}
		if t != json.Delim('{') && t != json.Delim('[') {
			return nil
		}
		keys := map[string]bool{}
		for d.More() {
			if t == json.Delim('{') {
				k, err := d.Token()
				key, ok := k.(string)
				if err != nil || !ok || key != strings.ToLower(key) || keys[key] {
					return errPolicy
				}
				keys[key] = true
			}
			if err := walk(depth + 1); err != nil {
				return err
			}
		}
		_, err = d.Token()
		return err
	}
	if err := walk(0); err != nil {
		return err
	}
	d = json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(dst)
}
