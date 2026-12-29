package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"time"
)

const fleetCloudModel = ollamaPinnedModel

// Only the explicit cloud path may read credentials. Use a dedicated transport
// with no ambient proxy, redirects, connection reuse or retry on another model.
func queryFleetCloud(ctx context.Context, messages []chatMessage) (string, *cloudUsage, string) {
	tr := &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10}
	defer tr.CloseIdleConnections()
	return requestFleetCloud(ctx, messages, os.Getenv(ollamaCloud.keyEnv), tr)
}

// As in monitor, the Max generation budget includes thinking. The caller must
// validate the JSON against local candidates before using any returned value.
func requestFleetCloud(ctx context.Context, messages []chatMessage, key string, rt http.RoundTripper) (string, *cloudUsage, string) {
	if ctx.Err() == context.Canceled {
		return "", nil, "cancelled"
	}
	if ctx.Err() == context.DeadlineExceeded {
		return "", nil, "timeout"
	}
	if !validRankKey(key) {
		return "", nil, "auth"
	}
	body, err := ollamaRankBody(fleetCloudModel, messages, maxRankOutputTokens, "max")
	if err != nil || len(messages) == 0 {
		return "", nil, "bad_request"
	}
	var run cloudRun
	raw, err := postCloudWithTimeout(ctx, ollamaCloud, key, body, rt, &run, 60*time.Second)
	switch {
	case ctx.Err() == context.Canceled || errors.Is(err, context.Canceled):
		return "", nil, "cancelled"
	case ctx.Err() == context.DeadlineExceeded || errors.Is(err, context.DeadlineExceeded):
		return "", nil, "timeout"
	case err != nil:
		return "", nil, cloudFailure(run.Status)
	}
	text, reason := rankAnswer(ollamaCloud, raw, &run)
	switch {
	case reason != "":
		return "", run.Usage, reason
	case run.Usage != nil && run.Usage.Completion > maxRankOutputTokens:
		return "", run.Usage, "output_limit"
	case !json.Valid([]byte(text)):
		return "", run.Usage, "invalid"
	}
	return text, run.Usage, ""
}
