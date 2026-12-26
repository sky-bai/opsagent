package aliyuncms

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func settings() Config {
	return Config{Region: "cn-hangzhou", InstanceID: "i-example123", AccessKeyID: "testKeyID", AccessKeySecret: "fakeSecret", SecurityToken: "fakeToken+/="}
}

// Alibaba Cloud SDK's published ACS3 verification vector. Nothing is sent.
func TestSignature(t *testing.T) {
	req, err := http.NewRequest(http.MethodPost, "https://ecs.cn-shanghai.aliyuncs.com/?ImageId=win2019_1809_x64_dtc_zh-cn_40G_alibase_20230811.vhd&RegionId=cn-shanghai", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("x-acs-action", "RunInstances")
	req.Header.Set("x-acs-version", "2014-05-26")
	req.Header.Set("x-acs-date", "2023-10-26T10:22:32Z")
	req.Header.Set("x-acs-signature-nonce", "3156853299f313e23d1673dc12e1703d")
	sign(req, Config{AccessKeyID: "YourAccessKeyId", AccessKeySecret: "YourAccessKeySecret"})
	const want = "ACS3-HMAC-SHA256 Credential=YourAccessKeyId,SignedHeaders=host;x-acs-action;x-acs-content-sha256;x-acs-date;x-acs-signature-nonce;x-acs-version,Signature=06563a9e1b43f5dfe96b81484da74bceab24a1d853912eee15083a6f0f3283c0"
	if req.Header.Get("Authorization") != want || req.Header.Get("x-acs-security-token") != "" {
		t.Fatal("signature does not match Alibaba Cloud's example")
	}
}

// Preserve the requested host and query, but dial only the local TLS fixture.
func fixture(t *testing.T, handler http.HandlerFunc) http.RoundTripper {
	t.Helper()
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.TLSClientConfig.ServerName = "127.0.0.1"
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != "metrics.cn-hangzhou.aliyuncs.com:443" {
			t.Errorf("unexpected destination")
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}
	t.Cleanup(tr.CloseIdleConnections)
	return tr
}

func response(points string) string {
	return fmt.Sprintf(`{"RequestId":"example","Success":true,"Code":"200","Period":"60","Datapoints":%q}`, points)
}

func point(ms int64, average string) string {
	return fmt.Sprintf(`{"timestamp":%d,"userId":"1234","instanceId":"i-example123","Minimum":0,"Maximum":100,"Average":%s}`, ms, average)
}

func TestReadSampleTLS(t *testing.T) {
	cfg := settings()
	observed := time.Now().UTC().Truncate(time.Minute).Add(-time.Minute)
	nonces := make(chan string, 2)
	tr := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		start, e1 := strconv.ParseInt(q.Get("StartTime"), 10, 64)
		end, e2 := strconv.ParseInt(q.Get("EndTime"), 10, 64)
		if r.Method != "POST" || r.URL.Path != "/" || r.Host != "metrics.cn-hangzhou.aliyuncs.com" || r.ContentLength != 0 ||
			len(q) != 6 || q.Get("Namespace") != "acs_ecs_dashboard" || q.Get("MetricName") != "CPUUtilization" || q.Get("Period") != "60" ||
			q.Get("Dimensions") != `[{"instanceId":"i-example123"}]` || e1 != nil || e2 != nil || end-start != 300000 ||
			r.URL.RawQuery != q.Encode() || time.Since(time.UnixMilli(end)).Abs() > 5*time.Second {
			t.Error("unexpected request scope")
		}
		h := r.Header
		nonce := h.Get("x-acs-signature-nonce")
		const auth = "ACS3-HMAC-SHA256 Credential=testKeyID,SignedHeaders=host;x-acs-action;x-acs-content-sha256;x-acs-date;x-acs-security-token;x-acs-signature-nonce;x-acs-version,Signature="
		if h.Get("x-acs-action") != "DescribeMetricLast" || h.Get("x-acs-version") != "2019-01-01" ||
			h.Get("x-acs-security-token") != cfg.SecurityToken || h.Get("x-acs-date") != time.UnixMilli(end).UTC().Format(time.RFC3339) ||
			len(nonce) != 32 || !strings.HasPrefix(h.Get("Authorization"), auth) || len(h.Get("Authorization")) != len(auth)+64 ||
			strings.Contains(fmt.Sprint(h), cfg.AccessKeySecret) {
			t.Error("unexpected authentication")
		}
		nonces <- nonce
		fmt.Fprint(w, response("["+point(observed.UnixMilli(), "99.52")+"]"))
	})
	for i := 0; i < 2; i++ {
		s, err := read(context.Background(), cfg, tr)
		if err != nil || s.Timestamp != observed || len(s.Metrics) != 1 || s.Metrics["cpu_pct"] != 100 {
			t.Fatalf("got %v, %v", s, err)
		}
	}
	first, second := <-nonces, <-nonces
	if first == second {
		t.Error("nonce reused")
	}
}

func TestResponseBounds(t *testing.T) {
	now := time.Now()
	ms := now.Add(-time.Minute).UnixMilli()
	id := settings().InstanceID
	for raw, want := range map[string]int{"0": 0, "23.49": 23, "23.5": 24, "100": 100} {
		got, err := decode([]byte(response("["+point(ms, raw)+"]")), id, now, now)
		if got.Metrics["cpu_pct"] != want || err != nil {
			t.Fatalf("average %s: %v %v", raw, got, err)
		}
	}
	p := point(ms, "20")
	good := response("[" + p + "]")
	invalid := []string{
		"", good + "{}", response("[]"), response("not json"), response("[" + p + "," + p + "]"),
		strings.Replace(good, "true", "false", 1), strings.Replace(good, `"200"`, `"403"`, 1),
		strings.Replace(good, `"60"`, `"300"`, 1), strings.Replace(good, `"Code"`, `"NextToken":"more","Code"`, 1),
		strings.Replace(good, `"Success"`, `"Success":false,"Success"`, 1),
		strings.Replace(good, id, "i-other", 1), strings.Replace(good, "Average", "average", 1),
		response(`[{"instanceId":"wrong",` + p[1:] + "]"),
		response("[" + point(now.Add(-maxAge).UnixMilli(), "20") + "]"),
		response("[" + point(now.UnixMilli()+1, "20") + "]"),
		response("[" + point(now.Unix(), "20") + "]"),
	}
	for _, v := range []string{"-0.01", "100.01", "null", "NaN", "1e999", `"20"`} {
		invalid = append(invalid, response("["+point(ms, v)+"]"))
	}
	for i, body := range invalid {
		if s, err := decode([]byte(body), id, now, now); err != errData || s.Metrics != nil || !s.Timestamp.IsZero() {
			t.Errorf("invalid response %d returned %v %v", i, s, err)
		}
	}
}

func TestFailuresAndRedaction(t *testing.T) {
	cfg := settings()
	for _, tc := range []struct {
		status int
		body   string
		want   error
	}{
		{302, "", errRead}, {401, "", errAuth}, {403, "", errAuth}, {429, "", errRead}, {500, "", errRead},
		{200, `{"Success":false,"Message":"fakeSecret"}`, errData}, {200, strings.Repeat(" ", maxBody+1), errRead},
	} {
		var calls atomic.Int32
		tr := fixture(t, func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) > 1 {
				t.Error("redirect or retry")
				return
			}
			w.Header().Set("Location", "/elsewhere")
			w.WriteHeader(tc.status)
			fmt.Fprint(w, tc.body, cfg.AccessKeySecret, cfg.SecurityToken)
		})
		s, err := read(context.Background(), cfg, tr)
		if err != tc.want || calls.Load() != 1 || s.Metrics != nil {
			t.Errorf("status %d returned %v %v", tc.status, s, err)
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTimeoutAndTransportErrors(t *testing.T) {
	cfg := settings()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if m, err := Read(ctx, cfg); m != nil || !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	tr := roundTrip(func(r *http.Request) (*http.Response, error) {
		deadline, ok := r.Context().Deadline()
		if !ok || time.Until(deadline) > 5*time.Second {
			t.Error("no timeout bound")
		}
		return nil, errors.New(cfg.AccessKeySecret + cfg.SecurityToken)
	})
	if _, err := read(context.Background(), cfg, tr); err != errRead {
		t.Fatalf("unexpected transport error: %v", err)
	}
	short, stop := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer stop()
	slow := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	if _, err := read(short, cfg, slow); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

func TestRejectConfigBeforeNetwork(t *testing.T) {
	fail := roundTrip(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected network access"); return nil, nil })
	for _, modify := range []func(*Config){
		func(c *Config) { c.Region = "cn-hangzhou.evil.example/" },
		func(c *Config) { c.Region = "unknown" },
		func(c *Config) { c.InstanceID = "" },
		func(c *Config) { c.InstanceID = `i-xyz"},{"instanceId":"i-other` },
		func(c *Config) { c.AccessKeyID = "id,Credential=other" },
		func(c *Config) { c.AccessKeySecret = "" },
		func(c *Config) { c.SecurityToken = "bad\r\nheader" },
	} {
		cfg := settings()
		modify(&cfg)
		if _, err := read(context.Background(), cfg, fail); err != errConfig {
			t.Fatal(err)
		}
	}
}
