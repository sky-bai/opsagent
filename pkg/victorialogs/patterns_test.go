package victorialogs

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sky-bai/opsagent/pkg/applog"
)

func samplePatterns() PatternConfig {
	return PatternConfig{Source: "edge", Services: []string{"worker", "api"}, ServiceField: "service.name",
		NamespaceField: "ns", Namespace: "lab", LevelField: "severity", PatternField: "fault_class", Patterns: []string{"slow", "busy"}}
}

var patternStart = time.Date(2024, 1, 2, 3, 0, 0, 0, time.UTC)

const patternBody = `{"service.name":"worker","lines":21,"labeled":20,"errors":3,"p0":1,"p1":1}
{"service.name":"api","lines":"35","labeled":"35","errors":"2","p0":"0","p1":"2"}`

func TestPatternConfigQueryReadAndParse(t *testing.T) {
	c := samplePatterns()
	end := patternStart.Add(5 * time.Minute)
	q, err := c.Query(patternStart, end)
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{`("service.name":="worker" OR "service.name":="api") AND "ns":="lab"`, `stats by ("service.name") count() as lines`, `count() if ("severity":~`, `"fault_class":="slow") as p0`, `"fault_class":="busy") as p1`} {
		if !strings.Contains(q, fragment) {
			t.Fatalf("missing %s in %s", fragment, q)
		}
	}
	if strings.Count(q, "dpanic") != 4 {
		t.Fatal("level omitted")
	}
	if strings.Contains(q, "_msg") {
		t.Fatal("unexpected message projection")
	}
	want := []PatternWindow{{"edge", "api", 35, 35, 2, map[string]int{"slow": 0, "busy": 2, "other": 0}}, {"edge", "worker", 21, 20, 3, map[string]int{"slow": 1, "busy": 1, "other": 1}}}
	rows, err := c.Parse([]byte(patternBody))
	if err != nil || !reflect.DeepEqual(want, rows) {
		t.Fatal(rows, err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v := r.URL.Query()
		if r.Method != "GET" || r.URL.Path != "/proxy/select/logsql/query" || v.Get("query") != q ||
			v.Get("start") != patternStart.Format(time.RFC3339) || v.Get("end") != end.Format(time.RFC3339) ||
			v.Get("allow_partial_response") != "0" || v.Get("limit") != "3" || v.Get("timeout") != "10s" ||
			r.Header.Get("Authorization") != "Bearer example-token" || strings.Contains(r.URL.String(), "example-token") {
			t.Error("invalid transport")
		}
		io.WriteString(w, patternBody)
	}))
	defer server.Close()
	c.Endpoint = server.URL + "/proxy/"
	c.Token = "example-token"
	rows, err = c.Read(context.Background(), patternStart, end)
	if err != nil || !reflect.DeepEqual(want, rows) {
		t.Fatal(rows, err)
	}
}

func TestPatternConfigMissingAndDefaults(t *testing.T) {
	c := PatternConfig{Services: []string{"a", "b"}, Source: "edge"}
	q, err := c.Query(patternStart, patternStart.Add(time.Hour))
	if err != nil || !strings.Contains(q, `"service":="a"`) || !strings.Contains(q, `"level":~`) || strings.Contains(q, " as p0") {
		t.Fatal(q, err)
	}
	rows, err := c.Parse([]byte(`{"service":"b","lines":100,"labeled":97,"errors":5}`))
	if err != nil || len(rows) != 1 || rows[0].Service != "b" || rows[0].Patterns["other"] != 5 {
		t.Fatal(rows, err)
	}
	rows, err = c.Parse(nil)
	if err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if _, err := c.Read(context.Background(), patternStart, patternStart.Add(time.Minute)); err == nil {
		t.Fatal("missing endpoint")
	}
}

func TestPatternConfigRejectsAmbiguity(t *testing.T) {
	for _, change := range []func(*PatternConfig){
		func(c *PatternConfig) { c.Endpoint = "http://example.invalid" },
		func(c *PatternConfig) { c.Token = "invalid token" },
		func(c *PatternConfig) { c.Source = "" },
		func(c *PatternConfig) { c.NamespaceField = "" },
		func(c *PatternConfig) { c.LevelField = "_msg" },
		func(c *PatternConfig) { c.PatternField = "message" },
		func(c *PatternConfig) { c.PatternField = "" },
		func(c *PatternConfig) { c.Patterns = nil },
		func(c *PatternConfig) { c.ServiceField = "p0" },
		func(c *PatternConfig) { c.LevelField = "SERVICE.NAME" },
		func(c *PatternConfig) { c.Services = nil },
		func(c *PatternConfig) { c.Services = make([]string, 257) },
		func(c *PatternConfig) { c.Patterns = make([]string, 33) },
		func(c *PatternConfig) { c.Patterns[1] = "other" },
		func(c *PatternConfig) { c.Patterns[1] = "slow" },
		func(c *PatternConfig) { c.Services[0] = "api" },
		func(c *PatternConfig) { c.Services[0] = `a" | limit 1` },
		func(c *PatternConfig) { c.PatternField = "fault | unpack_json" },
	} {
		c := samplePatterns()
		c.Endpoint = "https://example.invalid"
		change(&c)
		if c.Validate() == nil {
			t.Fatal("invalid config accepted")
		}
	}
	for _, end := range []time.Time{patternStart, patternStart.Add(time.Second), patternStart.Add(61 * time.Minute), time.Now().Add(time.Hour).Truncate(time.Minute)} {
		if _, err := samplePatterns().Query(patternStart, end); err == nil {
			t.Fatal("invalid window accepted")
		}
	}
}

func TestPatternConfigRejectsWholeBatch(t *testing.T) {
	c := samplePatterns()
	valid := strings.Split(patternBody, "\n")[0]
	for _, bad := range []string{
		valid, strings.Replace(valid, "worker", "unlisted", 1), strings.Replace(valid, `"worker"`, `"api","service.name":"api"`, 1),
		strings.Replace(valid, `"p1":1`, `"p0":1`, 1), strings.Replace(valid, `"p1":1`, `"x":1`, 1),
		strings.Replace(valid, `"p1":1`, `"p1":4`, 1), strings.Replace(valid, `"p1":1`, `"p1":null`, 1),
		strings.Replace(valid, `"p1":1`, `"p1":"-1"`, 1), strings.Replace(valid, `"p1":1`, `"p1":1.0`, 1),
		strings.Replace(valid, `"labeled":20`, `"labeled":22`, 1), strings.Replace(valid, "21", "1000000001", 1),
		strings.Replace(valid, `"errors":3`, `"errors":21`, 1), strings.Replace(valid, `"p1":1`, `"p1":1,"_msg":"hidden"`, 1),
		valid + " {}", valid[:len(valid)-1], "[]", string([]byte{255}), strings.Repeat("a", applog.MaxLineBytes),
	} {
		if bad != valid {
			bad = strings.ReplaceAll(bad, "worker", "api")
		}
		rows, err := c.Parse([]byte(valid + "\n" + bad))
		if err == nil || rows != nil || strings.Contains(err.Error(), "hidden") {
			t.Fatalf("bad row accepted: %v %v", rows, err)
		}
	}
	if _, err := c.Parse(make([]byte, applog.MaxBytes+1)); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
	if _, err := c.Parse([]byte(patternBody + "\n" + valid)); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
}

func TestPatternConfigRejectsPartialOrRedirect(t *testing.T) {
	c := samplePatterns()
	for _, status := range []int{http.StatusOK, http.StatusBadGateway, http.StatusFound} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("VL-Partial-Response", "true")
			w.Header().Set("Location", "/forbidden")
			w.WriteHeader(status)
			io.WriteString(w, patternBody)
		}))
		c.Endpoint = server.URL
		rows, err := c.Read(context.Background(), patternStart, patternStart.Add(time.Minute))
		server.Close()
		if !errors.Is(err, errRead) || rows != nil {
			t.Fatal(rows, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Read(ctx, patternStart, patternStart.Add(time.Minute)); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestPatternFixedSignals(t *testing.T) {
	c := PatternConfig{Source: "edge", Services: []string{"api"}, ClassifyErrors: true}
	q, err := c.Query(patternStart, patternStart.Add(time.Minute))
	if err != nil || strings.Count(q, " AND NOT ") != 6 || !strings.Contains(q, "deadline exceeded") || !strings.Contains(q, "broken pipe") {
		t.Fatal(err, q)
	}
	const data = `{"service":"api","lines":"100","labeled":"99","errors":"12","p0":"3","p1":"4","p2":"2","p3":"1"}`
	rows, err := c.Parse([]byte(data))
	if err != nil || len(rows) != 1 || !reflect.DeepEqual(rows[0].Patterns, map[string]int{"cancelled": 3, "timeout": 4, "connection": 2, "panic": 1, "other": 2}) {
		t.Fatal(rows, err)
	}
	if _, err = c.Parse([]byte(strings.Replace(data, `"12"`, `"9"`, 1))); err == nil {
		t.Fatal("overlapping categories")
	}
	c.Patterns = []string{"overlap"}
	c.PatternField = "class"
	if _, err = c.Query(patternStart, patternStart.Add(time.Minute)); err == nil {
		t.Fatal("ambiguous configuration")
	}
}
