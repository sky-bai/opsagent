package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

const fleetProofRow = `{"service":"a","errors":5,"mysql":5,"redis":5,"mq":0}`

func fleetProofRequest() fleetEvidenceRequest {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	return fleetEvidenceRequest{1, start, start.Add(5 * time.Minute), []string{"b", "a", "missing"}}
}

func fleetProofResponse(rows ...string) string {
	return `{"schema":1,"start":"2026-01-01T00:00:00Z","end":"2026-01-01T00:05:00Z","rows":[` + strings.Join(rows, ",") + `]}`
}

func TestFleetEvidenceExport(t *testing.T) {
	req := fleetProofRequest()
	const b = `{"service":"b","errors":0,"mysql":0,"redis":0,"mq":0}`
	extra := strings.Replace(b, `"b"`, `"extra"`, 1)
	raw := fleetProofResponse(b, extra, fleetProofRow)
	got, err := loadFleetEvidence(context.Background(), req, fleetFile(t, raw), "")
	if err != nil || !slices.Equal(got, []fleetEvidence{{"a", 5, 5, 5, 0}, {"b", 0, 0, 0, 0}}) {
		t.Fatal(got, err)
	}
	got, err = loadFleetEvidence(context.Background(), req, fleetFile(t, fleetProofResponse()), "")
	if err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	rows := make([]string, 257)
	for i := range rows {
		rows[i] = strings.Replace(b, `"b"`, fmt.Sprintf(`"s%d"`, i), 1)
	}
	if _, err := loadFleetEvidence(context.Background(), req, fleetFile(t, fleetProofResponse(rows[:256]...)), ""); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		fleetProofResponse(rows...), fleetProofResponse(b, b), fleetProofResponse(extra, extra), fleetProofResponse("null"),
		strings.Replace(raw, `"a"`, `"bad name"`, 1),
		strings.Replace(raw, `"schema":1`, `"schema":2`, 1),
		strings.Replace(raw, `"errors":5`, `"errors":-1`, 1),
		strings.Replace(raw, `"errors":5`, `"errors":1000000001`, 1),
		strings.Replace(raw, `"mysql":5`, `"mysql":6`, 1),
		strings.Replace(raw, `"redis":5`, `"redis":-1`, 1),
		strings.Replace(raw, `"mq":0`, `"mq":0,"mq":0`, 1),
		strings.Replace(raw, `"mq":0`, `"MQ":0`, 1),
		strings.Replace(raw, `"mq":0`, `"mq":null`, 1),
		strings.Replace(raw, `"mq":0`, `"mq":0,"private-marker":0`, 1),
		strings.Replace(raw, `"errors":0,`, "", 1),
		strings.Replace(raw, `"mysql":0,`, "", 1),
		strings.Replace(raw, `"redis":0,`, "", 1),
		strings.Replace(raw, `,"mq":0`, "", 1),
		strings.Replace(raw, "00:00:00", "00:01:00", 1), strings.Replace(raw, "00:05:00", "00:04:00", 1),
		strings.Replace(fleetProofResponse(), `,"rows":[]`, "", 1), raw + "{}", raw + strings.Repeat(" ", fleetMaxBytes),
	} {
		got, err := loadFleetEvidence(context.Background(), req, fleetFile(t, bad), "")
		if err == nil || strings.Contains(err.Error(), "private-marker") || got != nil {
			t.Fatalf("bad input accepted or leaked: %.128s", bad)
		}
	}
}

func TestFleetEvidenceScope(t *testing.T) {
	req := fleetProofRequest()
	path := fleetFile(t, fleetProofResponse(fleetProofRow))
	for _, tc := range []struct {
		req           fleetEvidenceRequest
		file, command string
	}{
		{req, "", ""}, {req, path, path}, {req, "", "relative"}, {req, "", path}, {req, "", t.TempDir()},
		{fleetEvidenceRequest{2, req.Start, req.End, req.Services}, path, ""},
		{fleetEvidenceRequest{1, req.Start, req.End, nil}, path, ""},
		{fleetEvidenceRequest{1, req.Start, req.End, []string{"a", "a"}}, path, ""},
		{fleetEvidenceRequest{1, req.Start, req.End, []string{"a/b"}}, path, ""},
		{fleetEvidenceRequest{1, req.Start.Add(time.Second), req.End, req.Services}, path, ""},
		{fleetEvidenceRequest{1, req.Start, req.Start, req.Services}, path, ""},
		{fleetEvidenceRequest{1, req.Start, req.Start.Add(61 * time.Minute), req.Services}, path, ""},
	} {
		if got, err := loadFleetEvidence(context.Background(), tc.req, tc.file, tc.command); got != nil || err == nil || strings.Contains(err.Error(), "private-marker") {
			t.Fatal("bad request accepted or leaked")
		}
	}
}

func fleetProofProgram(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	path := filepath.Join(t.TempDir(), "private-marker with spaces")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nset -eu\n"+script+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFleetEvidenceCollector(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", "private-marker")
	t.Setenv("UNRELATED_SECRET", "private-marker")
	req := fleetProofRequest()
	input, _ := json.Marshal(req)
	req.Start = req.Start.In(time.FixedZone("east", 8*60*60))
	raw := fleetProofResponse(fleetProofRow)
	script := `test "$#" = 0
test -z "${OLLAMA_API_KEY-}"
test -z "${UNRELATED_SECRET-}"
IFS= read -r request
test "$request" = '` + string(input) + `'
echo private-marker >&2
echo '` + raw + `'`
	path := fleetProofProgram(t, script)
	rows, err := loadFleetEvidence(context.Background(), req, "", path)
	if err != nil || !slices.Equal(rows, []fleetEvidence{{"a", 5, 5, 5, 0}}) {
		t.Fatal(rows, err)
	}
	link := path + ".link"
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	extra := strings.Replace(raw, `"a"`, `"extra"`, 1)
	for _, bad := range []string{
		link, path + ".absent", fleetProofProgram(t, "echo private-marker >&2;exit 2"),
		fleetProofProgram(t, "echo '"+raw+"';exit 1"),
		fleetProofProgram(t, "echo '"+extra+"'"),
		fleetProofProgram(t, "exec head -c 262145 /dev/zero"),
	} {
		rows, err := loadFleetEvidence(context.Background(), req, "", bad)
		if rows != nil || !errors.Is(err, errFleetEvidence) || strings.Contains(err.Error(), "private-marker") {
			t.Fatal("collector error leaked or wrong output")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	rows, err = loadFleetEvidence(ctx, req, "", fleetProofProgram(t, "exec sleep 10"))
	if rows != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(rows, err)
	}
}
