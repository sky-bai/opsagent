package nginxlog_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/sky-bai/opsagent/pkg/nginxlog"
)

func TestProjectReplay(t *testing.T) {
	ctx := context.Background()
	const want = `{"time_iso8601":"2026-01-08T16:00:00Z","request_method":"GET","uri":"/redacted","status":200,"request_time":0.120}
{"time_iso8601":"2026-01-08T16:01:59Z","request_method":"GET","uri":"/redacted","status":503,"request_time":1.001}
`
	extra := strings.TrimSuffix(before, "}") + `,"email":"user@example.org","authorization":"Bearer secret","cookie":"secret","sql":"secret"}`
	for _, pair := range [][2]string{{extra, after}, {first, last}} {
		src := strings.Join([]string{
			pair[0], strings.Replace(pair[1], "GET", "POST", 1),
			strings.Replace(pair[1], "/orders/", "/private/", 1), pair[1],
		}, "\r\n")
		o := options()
		original, err := nginxlog.Read(ctx, strings.NewReader(src), o)
		if err != nil || original.Filtered != 2 {
			t.Fatalf("original: %+v, %v", original, err)
		}

		var data bytes.Buffer
		// Only selection options matter to Project.
		o.Duration, o.Service, o.End = 0, "secret value", time.Unix(1, 1)
		err = nginxlog.Project(ctx, iotest.OneByteReader(strings.NewReader(src)), o, &data)
		if err != nil || data.String() != want {
			t.Fatalf("unexpected projection, error=%v", err)
		}
		replay, err := nginxlog.Read(ctx, &data, nginxlog.Options{Service: "service", Duration: time.Minute})
		if err != nil || replay.Previous != original.Previous || replay.Current != original.Current {
			t.Fatalf("replay: %+v, %v", replay, err)
		}
	}
}

func TestProjectFailsClosed(t *testing.T) {
	ctx := context.Background()
	var out bytes.Buffer
	prefix := before + "\n"
	for _, r := range []io.Reader{
		nil,
		strings.NewReader(""),
		strings.NewReader(prefix + "secret"),
		strings.NewReader(prefix + last),
		strings.NewReader(prefix + strings.Repeat("x", nginxlog.MaxLineBytes)),
		strings.NewReader(prefix + strings.Replace(after, "GET", "SECRET", 1)),
		strings.NewReader(prefix + strings.Replace(after, "503", "secret", 1)),
		io.MultiReader(strings.NewReader(prefix), iotest.ErrReader(errors.New("secret"))),
	} {
		err := nginxlog.Project(ctx, r, nginxlog.Options{}, &out)
		if err == nil || strings.Contains(strings.ToLower(err.Error()), "secret") || out.Len() != 0 {
			t.Fatal("invalid projection must fail without output or raw error")
		}
	}
	for _, opts := range []nginxlog.Options{{Method: "POST"}, {Format: "unknown"}, {Route: "bad"}} {
		if err := nginxlog.Project(ctx, strings.NewReader(prefix), opts, &out); err == nil || out.Len() != 0 {
			t.Fatal("expected failure without output")
		}
	}
	for _, w := range []io.Writer{nil, failingWriter{}} {
		err := nginxlog.Project(ctx, strings.NewReader(prefix), options(), w)
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("missing or failed output must not expose raw errors")
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := nginxlog.Project(ctx, strings.NewReader(prefix), options(), &out); !errors.Is(err, context.Canceled) || out.Len() != 0 {
		t.Fatal("cancelled projection wrote data or returned wrong error")
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("secret") }

func TestProjectBoundsExpandedOutput(t *testing.T) {
	// Compact combined input can expand past the JSON replay limit.
	const row = `a - - [08/Jan/2026:16:01:59 +0000] "GET / HTTP/1.1" 200 0 "" "" 0` + "\n"
	var out bytes.Buffer
	src := strings.Repeat(row, nginxlog.MaxBytes/len(row))
	err := nginxlog.Project(context.Background(), strings.NewReader(src), nginxlog.Options{}, &out)
	if err == nil || !strings.Contains(err.Error(), "projection exceeds") || out.Len() != 0 {
		t.Fatalf("expected bounded output, got %d bytes, err=%v", out.Len(), err)
	}
}
