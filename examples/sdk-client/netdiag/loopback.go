package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"sync"
	"time"
)

// One fresh client for two sequential GETs to a disposable loopback server.
// Inject the same delay either before headers or after flushing headers.
func measure() ([]timeline, error) {
	const pause = 80 * time.Millisecond
	// Gate each response on the write hook. HTTP callbacks can run on
	// different goroutines even for these two-byte local responses.
	written := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-written:
		case <-r.Context().Done():
			return
		}
		if r.URL.Path == "/headers" {
			time.Sleep(pause)
		}
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		if r.URL.Path == "/body" {
			time.Sleep(pause)
		}
		io.WriteString(w, "ok")
	}))
	defer server.Close()
	tr := &http.Transport{Proxy: nil}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 5 * time.Second}
	var calls []timeline
	for _, path := range []string{"/headers", "/body"} {
		req, err := http.NewRequest(http.MethodGet, server.URL+path, nil)
		if err != nil {
			return nil, err
		}
		t, err := measureOne(client, req, written)
		if err != nil {
			return nil, err
		}
		calls = append(calls, t)
	}
	return calls, nil
}

func measureOne(client *http.Client, req *http.Request, written chan<- struct{}) (timeline, error) {
	var mu sync.Mutex
	var got, wrote, first time.Time
	var reused, duplicate bool
	record := func(dest *time.Time) {
		if !dest.IsZero() {
			duplicate = true
		}
		*dest = time.Now()
	}
	hooks := &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			mu.Lock()
			defer mu.Unlock()
			record(&got)
			reused = info.Reused
		},
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			mu.Lock()
			defer mu.Unlock()
			record(&wrote)
			select {
			case written <- struct{}{}:
			default:
				duplicate = true
			}
			if info.Err != nil {
				duplicate = true
			}
		},
		GotFirstResponseByte: func() {
			mu.Lock()
			defer mu.Unlock()
			record(&first)
		},
	}
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), hooks))
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return timeline{}, err
	}
	defer resp.Body.Close()
	n, err := io.Copy(io.Discard, resp.Body)
	end := time.Now()
	if err != nil || n != 2 || resp.StatusCode != http.StatusOK {
		return timeline{}, errors.New("unexpected local response")
	}
	mu.Lock()
	defer mu.Unlock()
	if duplicate || got.IsZero() || wrote.IsZero() || first.IsZero() || wrote.Before(got) || first.Before(wrote) {
		return timeline{}, errors.New("expected one ordered GET trace")
	}
	return timeline{got.Sub(start).Microseconds(), wrote.Sub(start).Microseconds(), first.Sub(start).Microseconds(), end.Sub(start).Microseconds(), reused}, nil
}

func loopback(out io.Writer) error {
	calls, err := measure()
	if err != nil {
		return err
	}
	results := make(map[string]report)
	labels := []string{"before_headers", "after_headers"}
	for i, t := range calls {
		r, err := analyze(sample{Call: &t})
		if err != nil {
			return err
		}
		results[labels[i]] = r
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(results)
}
