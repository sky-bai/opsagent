// Package aliyuncms reads one ECS instance's latest CPU average from Alibaba
// CloudMonitor. It uses the public regional endpoint and no credential discovery.
package aliyuncms

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Config scopes the query to one ECS instance. Set SecurityToken for STS.
type Config struct {
	Region, InstanceID, AccessKeyID, AccessKeySecret, SecurityToken string
}

// Sample retains the UTC CloudMonitor timestamp and a rounded cpu_pct metric.
type Sample struct {
	Timestamp time.Time
	Metrics   map[string]int
}

const (
	maxAge  = 5 * time.Minute
	maxBody = 64 << 10
)

var (
	instance  = regexp.MustCompile(`^i-[a-zA-Z0-9]{1,64}$`)
	keyID     = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	printable = regexp.MustCompile(`^[!-~]+$`)
	errConfig = errors.New("aliyuncms: check region, ECS instance ID and credentials")
	errRead   = errors.New("aliyuncms: CloudMonitor request failed")
	errAuth   = errors.New("aliyuncms: access denied, check credentials and cms:QueryMetricLast")
	errData   = errors.New("aliyuncms: expected one recent ECS CPU average for the configured instance")
)

// Read returns the latest 60-second CPU average as an integer percentage.
func Read(ctx context.Context, cfg Config) (map[string]int, error) {
	s, err := ReadSample(ctx, cfg)
	return s.Metrics, err
}

// ReadSample also returns the measurement time supplied by CloudMonitor.
func ReadSample(ctx context.Context, cfg Config) (Sample, error) {
	return read(ctx, cfg, &http.Transport{
		DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
	})
}

// Limit the destination to known CloudMonitor public endpoints. Never accept
// an arbitrary URL, a proxy from the environment or a redirect.
func supported(region string) bool {
	switch region {
	case "cn-beijing", "cn-zhengzhou-jva", "cn-heyuan", "cn-zhangjiakou", "cn-zhongwei", "cn-wulanchabu",
		"cn-qingdao", "cn-wuhan-lr", "cn-shanghai", "cn-hongkong", "cn-shenzhen", "cn-chengdu",
		"cn-guangzhou", "cn-huhehaote", "cn-hangzhou", "ap-northeast-1", "ap-northeast-2",
		"ap-southeast-1", "ap-southeast-3", "ap-southeast-5", "ap-southeast-6", "ap-southeast-7", "ap-southeast-8",
		"us-southeast-1", "eu-west-1", "eu-west-2", "eu-west-3", "eu-central-1", "us-east-1",
		"sa-east-1", "us-west-1", "na-south-1", "me-east-1", "me-central-1":
		return true
	}
	return false
}

func read(ctx context.Context, cfg Config, tr http.RoundTripper) (Sample, error) {
	if err := ctx.Err(); err != nil {
		return Sample{}, err
	}
	if !supported(cfg.Region) || !instance.MatchString(cfg.InstanceID) || !keyID.MatchString(cfg.AccessKeyID) ||
		len(cfg.AccessKeySecret) > 256 || !printable.MatchString(cfg.AccessKeySecret) ||
		len(cfg.SecurityToken) > 16384 || (cfg.SecurityToken != "" && !printable.MatchString(cfg.SecurityToken)) {
		return Sample{}, errConfig
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	now := time.Now().UTC()
	// The SDK uses an empty-body RPC POST with the parameters in the URL.
	// None of these constrained values contain spaces, so Encode is RFC 3986.
	params := url.Values{
		"Namespace": {"acs_ecs_dashboard"}, "MetricName": {"CPUUtilization"}, "Period": {"60"},
		"Dimensions": {`[{"instanceId":"` + cfg.InstanceID + `"}]`},
		"StartTime":  {strconv.FormatInt(now.Add(-maxAge).UnixMilli(), 10)},
		"EndTime":    {strconv.FormatInt(now.UnixMilli(), 10)},
	}
	endpoint := "https://metrics." + cfg.Region + ".aliyuncs.com/?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return Sample{}, errConfig
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return Sample{}, errRead
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("x-acs-action", "DescribeMetricLast")
	req.Header.Set("x-acs-version", "2019-01-01")
	req.Header.Set("x-acs-date", now.Format(time.RFC3339))
	req.Header.Set("x-acs-signature-nonce", hex.EncodeToString(nonce[:]))
	sign(req, cfg)
	client := &http.Client{
		Transport:     tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return Sample{}, ctx.Err()
		}
		return Sample{}, errRead
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusForbidden, http.StatusUnauthorized:
		return Sample{}, errAuth
	default:
		return Sample{}, errRead
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if ctx.Err() != nil {
		return Sample{}, ctx.Err()
	}
	if err != nil || len(body) > maxBody {
		return Sample{}, errRead
	}
	return decode(body, cfg.InstanceID, now, time.Now())
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// sign implements ACS3 for this empty-body RPC. Include every x-acs-* header
// in lexical order, with the required empty line before SignedHeaders.
func sign(req *http.Request, cfg Config) {
	const algorithm = "ACS3-HMAC-SHA256"
	payload := digest(nil)
	req.Header.Set("x-acs-content-sha256", payload)
	names := []string{"host", "x-acs-action", "x-acs-content-sha256", "x-acs-date"}
	if cfg.SecurityToken != "" {
		req.Header.Set("x-acs-security-token", cfg.SecurityToken)
		names = append(names, "x-acs-security-token")
	}
	names = append(names, "x-acs-signature-nonce", "x-acs-version")
	signed := strings.Join(names, ";")
	var headers strings.Builder
	headers.WriteString("host:" + req.URL.Host + "\n")
	for _, name := range names[1:] {
		headers.WriteString(name + ":" + req.Header.Get(name) + "\n")
	}
	canonical := strings.Join([]string{req.Method, "/", req.URL.RawQuery, headers.String(), signed, payload}, "\n")
	mac := hmac.New(sha256.New, []byte(cfg.AccessKeySecret))
	mac.Write([]byte(algorithm + "\n" + digest([]byte(canonical))))
	req.Header.Set("Authorization", algorithm+" Credential="+cfg.AccessKeyID+",SignedHeaders="+signed+",Signature="+hex.EncodeToString(mac.Sum(nil)))
}

// Keep the original key spelling and reject duplicates, including escaped keys.
// CloudMonitor includes additional statistics and request metadata.
func object(b []byte) map[string]json.RawMessage {
	dec := json.NewDecoder(bytes.NewReader(b))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil
	}
	fields := make(map[string]json.RawMessage)
	for dec.More() {
		token, err := dec.Token()
		name, ok := token.(string)
		var raw json.RawMessage
		if err != nil || !ok || fields[name] != nil || dec.Decode(&raw) != nil {
			return nil
		}
		fields[name] = raw
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return nil
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil
	}
	return fields
}

func decode(body []byte, id string, end, received time.Time) (Sample, error) {
	if !utf8.Valid(body) {
		return Sample{}, errData
	}
	fields := object(body)
	var points string
	var rows []json.RawMessage
	var next string
	if string(fields["Success"]) != "true" || string(fields["Code"]) != `"200"` || string(fields["Period"]) != `"60"` ||
		(fields["NextToken"] != nil && (json.Unmarshal(fields["NextToken"], &next) != nil || next != "")) ||
		json.Unmarshal(fields["Datapoints"], &points) != nil || json.Unmarshal([]byte(points), &rows) != nil || len(rows) != 1 {
		return Sample{}, errData
	}
	p := object(rows[0])
	var instanceID string
	var timestamp int64
	var average *float64
	if json.Unmarshal(p["instanceId"], &instanceID) != nil || instanceID != id ||
		json.Unmarshal(p["timestamp"], &timestamp) != nil || timestamp <= received.Add(-maxAge).UnixMilli() || timestamp > end.UnixMilli() ||
		json.Unmarshal(p["Average"], &average) != nil || average == nil || *average < 0 || *average > 100 {
		return Sample{}, errData
	}
	return Sample{Timestamp: time.UnixMilli(timestamp).UTC(), Metrics: map[string]int{"cpu_pct": int(math.Round(*average))}}, nil
}
