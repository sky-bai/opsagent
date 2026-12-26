package notify

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

const (
	feishu   = "https://open.feishu.cn/open-apis/bot/v2/hook/sample-token"
	dingtalk = "https://oapi.dingtalk.com/robot/send?access_token=sample-token"
	wecom    = "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=sample-token"
	secret   = "sample-secret"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	return f(r)
}

func reply(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

func TestMessages(t *testing.T) {
	// Fixed test vectors generated independently with Python hmac.digest.
	const (
		plain     = `{"msgtype":"text","text":{"content":"告警\n\"test\""}}`
		signedURL = dingtalk + "&timestamp=1700000000123&sign=Zjpg9hyFT78QlCY80vjW2lltAWUI3SOvGXKQuvDP%2BFg%3D"
	)
	now := time.UnixMilli(1700000000123)
	for _, tc := range []struct {
		cfg                  Config
		target, body, result string
	}{
		{Config{"feishu", feishu, ""}, feishu,
			`{"content":{"text":"告警\n\"test\""},"msg_type":"text"}`, `{"StatusCode":0,"code":0,"msg":"success"}`},
		{Config{"feishu", feishu, secret}, feishu,
			`{"content":{"text":"告警\n\"test\""},"msg_type":"text","sign":"ScFYMrzoGeXxoLhCew7VNKvIFDYsyk07ebmeJUqvYkc=","timestamp":"1700000000"}`, `{"code":0}`},
		{Config{"dingtalk", dingtalk, ""}, dingtalk, plain, `{"errcode":0}`},
		{Config{"dingtalk", dingtalk, secret}, signedURL, plain, `{"errcode":"0","errmsg":"ok"}`},
		{Config{"wecom", wecom, ""}, wecom, plain, `{"errcode":0,"errmsg":"ok"}`},
	} {
		t.Run(tc.cfg.Channel, func(t *testing.T) {
			calls := 0
			tr := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" || r.URL.String() != tc.target {
					t.Errorf("unexpected request %s %s %v", r.Method, r.URL, r.Header)
				}
				if deadline, ok := r.Context().Deadline(); !ok || time.Until(deadline) > 5*time.Second {
					t.Error("missing or excessive deadline")
				}
				got, err := io.ReadAll(r.Body)
				if err != nil || string(got) != tc.body {
					t.Errorf("unexpected message %s (%v)", got, err)
				}
				return reply(200, tc.result), nil
			})
			if err := send(context.Background(), tc.cfg, "告警\n\"test\"", now, tr); err != nil || calls != 1 {
				t.Fatalf("got %d requests, err %v", calls, err)
			}
		})
	}
}

func TestInvalidConfig(t *testing.T) {
	for _, cfg := range []Config{
		{}, {"sample-channel", feishu, ""}, {"wecom", feishu, ""}, {"feishu", "", ""},
		{"feishu", strings.Replace(feishu, "https:", "http:", 1), ""},
		{"feishu", strings.Replace(feishu, "open.feishu.cn", "127.0.0.1", 1), ""},
		{"feishu", strings.Replace(feishu, "open.feishu.cn", "open.feishu.cn.example.org", 1), ""},
		{"feishu", strings.Replace(feishu, ".cn/", ".cn:443/", 1), ""},
		{"feishu", strings.Replace(feishu, "open.", "sample-user@open.", 1), ""},
		{"feishu", strings.TrimSuffix(feishu, "sample-token"), ""},
		{"feishu", feishu + "/..", ""}, {"feishu", feishu + "%2F", ""}, {"feishu", feishu + "?x", ""},
		{"dingtalk", dingtalk + "&sign=sample-signature", ""},
		{"dingtalk", dingtalk + "&access_token=sample-token", ""},
		{"dingtalk", strings.Replace(dingtalk, "/send", "/other", 1), ""},
		{"wecom", wecom + "#fragment", ""}, {"wecom", wecom + "\n", ""},
		{"wecom", wecom + strings.Repeat("x", 4096), ""}, {"wecom", wecom, secret},
		{"dingtalk", dingtalk, " "}, {"dingtalk", dingtalk, secret + "\n"},
		{"feishu", feishu, strings.Repeat("x", 1025)},
	} {
		if err := Validate(cfg); err == nil || strings.Contains(err.Error(), "sample-") {
			t.Errorf("invalid configuration accepted or leaked: %v", err)
		}
	}
}

func TestRejectBeforeSend(t *testing.T) {
	cfg := Config{"wecom", wecom, ""}
	tr := roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("unexpected delivery attempt")
		return nil, nil
	})
	if send(context.Background(), Config{}, "ok", time.Now(), tr) == nil {
		t.Error("missing configuration accepted")
	}
	for _, s := range []string{"", " \n ", "\xff", strings.Repeat("字", 683)} {
		if send(context.Background(), cfg, s, time.Now(), tr) == nil {
			t.Error("invalid message accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Send(ctx, Config{}, "ok"); !errors.Is(err, context.Canceled) {
		t.Errorf("unexpected error %v", err)
	}
}

func TestUnconfirmed(t *testing.T) {
	cfg := Config{"dingtalk", dingtalk, secret}
	for _, tc := range []struct {
		status int
		body   string
	}{
		{0, ""}, {307, `{"errcode":0}`}, {500, `{"errcode":0}`},
		{200, `{"errmsg":"sample-token","errcode":310000}`},
		{200, `{"errcode":null}`}, {200, `{"errcode":false}`}, {200, `{"code":0}`},
		{200, `{"errcode":1,"errcode":0}`}, {200, `{"errcode":0}{}`},
		{200, `{"errcode":0`}, {200, `{"errcode":`}, {200, "sample-token"},
		{200, `{"errcode":0}` + strings.Repeat(" ", maxReply)},
		{200, `{"errcode":0,"msg":"` + "\xff" + `"}`},
	} {
		calls := 0
		tr := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			if tc.status == 0 {
				return nil, errors.New(r.URL.String() + secret)
			}
			res := reply(tc.status, tc.body)
			res.Header = http.Header{"Location": {"https://example.org/sample-token"}}
			return res, nil
		})
		err := send(context.Background(), cfg, "sample-text", time.Now(), tr)
		if calls != 1 || err == nil || strings.Contains(err.Error(), "sample-") {
			t.Errorf("unexpected attempts, success or data leak: calls=%d err=%v", calls, err)
		}
	}
	if accepted("feishu", []byte(`{"StatusCode":0,"code":19021}`)) ||
		accepted("wecom", []byte(`{"errcode":"0"}`)) {
		t.Error("wrong channel status accepted")
	}
}

func TestInFlightCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tr := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		cancel()
		return nil, r.Context().Err()
	})
	err := send(ctx, Config{"wecom", wecom, ""}, strings.Repeat("x", 2048), time.Now(), tr)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("unexpected error %v", err)
	}
}

type cancelBody struct {
	cancel context.CancelFunc
	closed bool
}

func (b *cancelBody) Read([]byte) (int, error) {
	b.cancel()
	return 0, errors.New(secret)
}

func (b *cancelBody) Close() error {
	b.closed = true
	return nil
}

func TestCancelDuringResponse(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	body := &cancelBody{cancel: cancel}
	tr := roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: body}, nil
	})
	err := send(ctx, Config{"wecom", wecom, ""}, "ok", time.Now(), tr)
	if !errors.Is(err, context.Canceled) || !body.closed {
		t.Errorf("closed=%t, err=%v", body.closed, err)
	}
}
