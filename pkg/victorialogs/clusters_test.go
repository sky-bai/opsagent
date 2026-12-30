package victorialogs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sky-bai/opsagent/pkg/applog"
)

const clusterBody = `{"service":"api","lines":"150","labeled":130,"errors":"104","p0":1,"p1":2,"p2":3,"p3":4,"p4":5,"p5":6,"p6":7,"p7":8,"p8":9,"p9":10,"p10":11,"p11":12,"p12":13}`

func clusterCfg() PatternConfig {
	return PatternConfig{Source: "edge", Services: []string{"worker", "api"}, Namespace: "lab", NamespaceField: "space", ClassifyErrors: true}
}

func TestClusterQuery(t *testing.T) {
	c := clusterCfg()
	c.Token = "sensitive-test-token"
	c.LevelField = "severity"
	c.ServiceField = "service.name"
	for i := 0; i < 38; i++ {
		c.Services = append(c.Services, fmt.Sprintf("service-%02d", i))
	}
	q, err := c.ClusterQuery(patternStart, patternStart.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(q, c.Token) || !strings.Contains(q, `"service.name":in("worker","api",`) || !strings.Contains(q, `AND "space":="lab" | stats by ("service.name")`) || strings.Count(q, " as p") != 13 || strings.Count(q, `"severity":~`) != 15 {
		t.Fatal("bad projection or token in query")
	}
	t.Log("40-service encoded length", len(url.QueryEscape(q)))
	if len(url.QueryEscape(q)) > 12<<10 {
		t.Fatal("unexpected request growth")
	}
	for i, sig := range allSignals {
		f, err := c.ClusterFilter(sig.alias)
		if err != nil || !strings.Contains(q, " AND "+f+") as p"+strconv.Itoa(i)) {
			t.Fatal(sig.alias, err)
		}
	}
	if _, err := c.ClusterFilter("unlisted | limit 1"); err == nil {
		t.Fatal("accepted unlisted condition")
	}
}

// Execute the positive match and single exclusion from the generated filter
// against overlapping synthetic errors. Exactly one bucket must survive.
func TestClusterFilterPrecedence(t *testing.T) {
	c := clusterCfg()
	type compiled struct {
		name     string
		pos, neg *regexp.Regexp
	}
	decode := func(s string) *regexp.Regexp {
		raw, err := strconv.Unquote(strings.TrimPrefix(s, "_msg:~"))
		if err != nil {
			t.Fatal(err)
		}
		return regexp.MustCompile(raw)
	}
	var filters []compiled
	for _, sig := range allSignals {
		f, err := c.ClusterFilter(sig.alias)
		if err != nil {
			t.Fatal(err)
		}
		a, b, both := strings.Cut(f, " AND NOT ")
		item := compiled{sig.alias, decode(a), nil}
		if both {
			item.neg = decode(b)
		}
		filters = append(filters, item)
	}
	residual, err := c.ClusterFilter("other")
	if err != nil || !strings.HasPrefix(residual, "NOT ") {
		t.Fatal("missing other")
	}
	filters = append(filters, compiled{"other", nil, decode(strings.TrimPrefix(residual, "NOT "))})
	for message, want := range map[string]string{
		"context canceled before timeout": "cancelled",
		"REDIS TIMEOUT":                   "timeout", "upstream connection refused": "connection", "panic: redis": "panic",
		"deadlock detected": "db_lock", "connection pool exhausted": "pool", "redis: not found": "cache", "AMQP refused": "queue",
		"no space left on device": "resource", "参数校验失败": "validation", "record not found": "not_found",
		"permission denied upstream": "auth", "bad gateway": "upstream", "unrecognized": "other",
	} {
		var got []string
		for _, f := range filters {
			if (f.pos == nil || f.pos.MatchString(message)) && (f.neg == nil || !f.neg.MatchString(message)) {
				got = append(got, f.name)
			}
		}
		if len(got) != 1 || got[0] != want {
			t.Fatalf("%q got %v, want %s", message, got, want)
		}
	}
}

func TestClusterCounters(t *testing.T) {
	c := clusterCfg()
	d := clusterBody + "\n" + strings.Replace(clusterBody, "api", "worker", 1) + "\n"
	want, err := c.ParseClusters([]byte(d))
	if err != nil || len(want) != 2 || want[0].Service != "api" || want[1].Service != "worker" || c.ClusterCount() != 14 {
		t.Fatal(want, err)
	}
	for _, w := range want {
		if w.Errors != 104 || w.Lines != 150 || w.Labeled != 130 || len(w.Patterns) != 14 || w.Patterns["other"] != 13 {
			t.Fatal(w)
		}
		n := w.Patterns["other"]
		for j, s := range allSignals {
			if w.Patterns[s.alias] != j+1 {
				t.Fatal(w)
			}
			n += w.Patterns[s.alias]
		}
		if n != w.Errors {
			t.Fatal("inconsistent partitions")
		}
	}
	end := patternStart.Add(5 * time.Minute)
	q, err := c.ClusterQuery(patternStart, end)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v := r.URL.Query()
		if r.Method != "GET" || r.URL.Path != "/select/logsql/query" || v.Get("query") != q || v.Get("allow_partial_response") != "0" || v.Get("limit") != "3" || v.Get("start") != patternStart.Format(time.RFC3339) || v.Get("end") != end.Format(time.RFC3339) {
			t.Error("unexpected transport")
		}
		io.WriteString(w, d)
	}))
	defer srv.Close()
	c.Endpoint = srv.URL
	got, err := c.ReadClusters(context.Background(), patternStart, end)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal(got, err)
	}
}

func TestClustersRejectInvalidInput(t *testing.T) {
	c := clusterCfg()
	for _, bad := range []string{clusterBody, strings.Replace(clusterBody, `"104"`, `"90"`, 1), strings.Replace(clusterBody, `"p5":6`, `"p4":6`, 1), strings.Replace(clusterBody, `"p6":7`, `"_msg":"private-data"`, 1), strings.Replace(clusterBody, `"p12":13`, `"p12":null`, 1), strings.Replace(clusterBody, `,"p1":2`, "", 1), "{"} {
		if bad != clusterBody {
			bad = strings.Replace(bad, "api", "worker", 1)
		}
		a, err := c.ParseClusters([]byte(clusterBody + "\n" + bad))
		if a != nil || err == nil || strings.Contains(err.Error(), "private-data") {
			t.Fatal("partial or malformed input accepted")
		}
	}
	for _, mutate := range []func(*PatternConfig){
		func(c *PatternConfig) { c.ClassifyErrors = false },
		func(c *PatternConfig) { c.ServiceField = "P12" },
		func(c *PatternConfig) { c.PatternField = "raw" },
		func(c *PatternConfig) { c.Services = nil },
		func(c *PatternConfig) { c.Endpoint = "http://example.invalid" },
	} {
		z := clusterCfg()
		mutate(&z)
		if _, err := z.ClusterQuery(patternStart, patternStart.Add(time.Minute)); err == nil {
			t.Fatal("invalid scope accepted")
		}
		if _, err := z.ParseClusters([]byte(clusterBody)); err == nil {
			t.Fatal("invalid scope parsed")
		}
	}
	if _, err := c.ClusterQuery(patternStart, patternStart); !errors.Is(err, errWindow) {
		t.Fatal(err)
	}
	if _, err := c.ParseClusters(make([]byte, applog.MaxBytes+1)); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
	if _, err := c.ReadClusters(context.Background(), patternStart, patternStart.Add(time.Minute)); !errors.Is(err, errConfig) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.ReadClusters(ctx, patternStart, patternStart.Add(time.Minute)); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("VL-Partial-Response", "true")
		io.WriteString(w, clusterBody)
	}))
	defer srv.Close()
	c.Endpoint = srv.URL
	if rows, err := c.ReadClusters(context.Background(), patternStart, patternStart.Add(time.Minute)); err == nil || rows != nil {
		t.Fatal("partial transport accepted")
	}
}
