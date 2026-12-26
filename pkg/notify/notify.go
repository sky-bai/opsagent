// Package notify sends a single text message to an explicitly configured
// Feishu, DingTalk or WeCom group robot. It does not read the environment.
package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Config holds credentials for a single robot. Keep both Webhook and Secret
// out of logs. Set Secret only for Feishu or DingTalk with signing enabled.
type Config struct {
	Channel string
	Webhook string `json:"-"`
	Secret  string `json:"-"`
}

const (
	maxText  = 2048 // bytes, the WeCom text limit
	maxReply = 16 << 10
	timeout  = 5 * time.Second
)

var token = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// Validate checks the channel and canonical webhook format without a network call.
func Validate(cfg Config) error {
	var prefix string
	switch cfg.Channel {
	case "feishu":
		prefix = "https://open.feishu.cn/open-apis/bot/v2/hook/"
	case "dingtalk":
		prefix = "https://oapi.dingtalk.com/robot/send?access_token="
	case "wecom":
		prefix = "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key="
		if cfg.Secret != "" {
			return errors.New("notify: wecom does not support a signing secret")
		}
	default:
		return errors.New("notify: channel must be feishu, dingtalk or wecom")
	}
	// The only variable component is the token. No alternate authority,
	// encoded separators, extra query parameters or precomputed signatures.
	value, ok := strings.CutPrefix(cfg.Webhook, prefix)
	if !ok || len(cfg.Webhook) > 4096 || !token.MatchString(value) {
		return errors.New("notify: check the official HTTPS webhook for this channel")
	}
	if len(cfg.Secret) > 1024 || !utf8.ValidString(cfg.Secret) ||
		strings.TrimSpace(cfg.Secret) != cfg.Secret || strings.ContainsAny(cfg.Secret, "\r\n\x00") {
		return errors.New("notify: invalid signing secret")
	}
	return nil
}

// Send posts one nonblank UTF-8 message (at most 2048 bytes) with a five-second
// deadline or the caller's earlier deadline. The caller must sanitize the text.
// A failure may occur after delivery. Send never retries automatically.
func Send(ctx context.Context, cfg Config, text string) error {
	tr := &http.Transport{
		Proxy:                  nil,
		DialContext:            (&net.Dialer{Timeout: timeout}).DialContext,
		TLSHandshakeTimeout:    timeout,
		DisableCompression:     true,
		DisableKeepAlives:      true,
		MaxResponseHeaderBytes: 64 << 10,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
	}
	return send(ctx, cfg, text, time.Now(), tr)
}

func send(ctx context.Context, cfg Config, text string, now time.Time, tr http.RoundTripper) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := Validate(cfg); err != nil {
		return err
	}
	if len(text) > maxText || !utf8.ValidString(text) || strings.TrimSpace(text) == "" {
		return errors.New("notify: expected nonblank UTF-8 text of at most 2048 bytes")
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	target, payload := message(cfg, text, now)
	body, err := json.Marshal(payload)
	if err != nil {
		return errors.New("notify: cannot encode message")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return errors.New("notify: cannot build request")
	}
	req.Header.Set("Content-Type", "application/json")

	// RoundTrip performs a single exchange without following redirects.
	// Treat errors, response headers and response bodies as sensitive.
	resp, err := tr.RoundTrip(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("notify: webhook request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New("notify: unexpected webhook HTTP status")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxReply+1))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || len(data) > maxReply || !utf8.Valid(data) || !accepted(cfg.Channel, data) {
		return errors.New("notify: webhook did not confirm delivery")
	}
	return nil
}

func message(cfg Config, text string, now time.Time) (string, map[string]any) {
	target := cfg.Webhook
	if cfg.Channel == "feishu" {
		payload := map[string]any{"msg_type": "text", "content": map[string]string{"text": text}}
		if cfg.Secret != "" {
			ts := strconv.FormatInt(now.Unix(), 10)
			payload["timestamp"] = ts
			// Feishu uses the timestamp and secret as the key for an empty message.
			payload["sign"] = sign(ts+"\n"+cfg.Secret, "")
		}
		return target, payload
	}
	if cfg.Channel == "dingtalk" && cfg.Secret != "" {
		ts := strconv.FormatInt(now.UnixMilli(), 10)
		sig := sign(cfg.Secret, ts+"\n"+cfg.Secret)
		target += "&timestamp=" + ts + "&sign=" + url.QueryEscape(sig)
	}
	return target, map[string]any{"msgtype": "text", "text": map[string]string{"content": text}}
}

func sign(key, data string) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(data))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// Require a single explicit success code. DingTalk documents the field as a
// number but also shows a quoted zero in its successful response example.
func accepted(channel string, data []byte) bool {
	field := "errcode"
	if channel == "feishu" {
		field = "code"
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	found := false
	for d.More() {
		key, err := d.Token()
		var value json.RawMessage
		if err != nil || d.Decode(&value) != nil {
			return false
		}
		if key == field {
			success := string(value) == "0" || (channel == "dingtalk" && string(value) == `"0"`)
			if found || !success {
				return false
			}
			found = true
		}
	}
	if tok, err := d.Token(); !found || err != nil || tok != json.Delim('}') {
		return false
	}
	_, err := d.Token()
	return err == io.EOF
}
