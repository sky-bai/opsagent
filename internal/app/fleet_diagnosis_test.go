package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func diagnosisFixture(t *testing.T, rows ...string) fleetReport {
	t.Helper()
	data, err := readFleet(strings.NewReader(fleetInput(rows...)))
	if err != nil {
		t.Fatal(err)
	}
	return data.analyze()
}

func TestFleetGlobalReview(t *testing.T) {
	ctx := context.Background()
	a := fleetServiceInput("secret-alpha", fleetErrorWindow, fleetCleanWindow, fleetErrorWindow)
	b := fleetServiceInput("secret-beta", fleetErrorWindow, fleetCleanWindow, fleetErrorWindow)
	c := fleetServiceInput("secret-gap", fleetCleanWindow, fleetCleanWindow, "null")
	r := diagnosisFixture(t, strings.Replace(a, "app", "private-origin", 1), b, c)
	if err := r.diagnose(ctx, "preview", nil); err != nil {
		t.Fatal(err)
	}
	preview := r.Diagnosis.Preview
	if len(preview) != 2 || !slices.Equal(r.Diagnosis.PriorOverlap, []int{2, 0}) || !strings.Contains(r.Diagnosis.Summary, "第 1 窗和末窗有 2 个相同服务报错") || len(r.Diagnosis.Checks) != 4 || r.Diagnosis.Checks[0].ID != "compare_changes" {
		t.Fatal(r.Diagnosis)
	}
	body := preview[1].Content
	for _, s := range []string{"secret-", "private-origin", "2026", "lines", "windows", "source", "100"} {
		if strings.Contains(body, s) {
			t.Fatal("private data or per-service counts in model request")
		}
	}
	if !strings.Contains(body, `"prior_overlap":[2,0]`) {
		t.Fatal(body)
	}
	calls := 0
	err := r.diagnose(ctx, "ollama-cloud", func(_ context.Context, m []chatMessage) (string, *cloudUsage, string) {
		calls++
		if !slices.Equal(m, preview) {
			t.Fatal("preview mismatch")
		}
		return `{"first":"verify_coverage","second":"compare_traces"}`, &cloudUsage{10, 5, 15}, ""
	})
	d := r.Diagnosis
	if err != nil || calls != 1 || r.RootCause != "unknown" || d.Source != "model" || d.Fallback != "" || d.Usage.Total != 15 || len(d.Preview) > 0 || len(d.Checks) != 4 {
		t.Fatal(err, d)
	}
	for i, id := range []string{"verify_coverage", "compare_traces", "compare_changes", "inspect_service"} {
		if d.Checks[i].ID != id {
			t.Fatal(d)
		}
	}
	if !slices.Equal(d.Checks[0].Services, []string{"secret-gap"}) || r.Priorities[0].Service != "secret-alpha" {
		t.Fatal("model changed evidence or service queue")
	}
	var text bytes.Buffer
	if r.text(&text) != nil || !strings.Contains(text.String(), "1. verify_coverage") || !strings.Contains(text.String(), "15 tokens") {
		t.Fatal(text.String())
	}
}

func TestFleetGlobalDistinctGroups(t *testing.T) {
	r := diagnosisFixture(t,
		fleetServiceInput("a", fleetErrorWindow, fleetCleanWindow, fleetErrorWindow),
		fleetServiceInput("b", fleetCleanWindow, fleetErrorWindow, fleetErrorWindow),
		fleetServiceInput("c", fleetErrorWindow, fleetErrorWindow, fleetCleanWindow))
	if err := r.diagnose(context.Background(), "off", nil); err != nil {
		t.Fatal(err)
	}
	if len(r.Correlations) != 3 || !slices.Equal(r.Diagnosis.PriorOverlap, []int{1, 1}) || strings.Contains(r.Diagnosis.Summary, "相同服务") || r.Diagnosis.Checks[0].ID != "compare_traces" {
		t.Fatal(r.Diagnosis)
	}
	for _, tc := range []struct{ win, check string }{
		{fleetCleanWindow, "check_baseline"}, {"null", "verify_coverage"}, {fleetErrorWindow, "inspect_service"},
	} {
		single := diagnosisFixture(t, fleetServiceInput("solo", fleetCleanWindow, tc.win))
		if err := single.diagnose(context.Background(), "ollama-cloud", nil); err != nil || single.Diagnosis.Fallback != "single_check" || single.Diagnosis.Checks[0].ID != tc.check {
			t.Fatal(err, single.Diagnosis)
		}
	}
}

func TestFleetReviewValidation(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("a", "null", fleetErrorWindow), fleetServiceInput("b", fleetCleanWindow, fleetErrorWindow))
	ctx := context.Background()
	if err := r.diagnose(ctx, "off", nil); err != nil {
		t.Fatal(err)
	}
	base := r.Diagnosis.Checks
	for _, bad := range []string{
		`{"first":"compare_traces","second":"compare_traces"}`,
		`{"first":"inspect_service","second":"compare_changes"}`,
		`{"first":"compare_traces","second":"inspect_service","root_cause":"private"}`,
		`{"first":"private","first":"inspect_service","second":"compare_traces"}`,
		`{"First":"inspect_service","second":"compare_traces"}`,
		`{"first":"inspect_service"}`, `null`, `{} {}`,
	} {
		err := r.diagnose(ctx, "ollama-cloud", func(context.Context, []chatMessage) (string, *cloudUsage, string) {
			return bad, &cloudUsage{2, 3, 5}, ""
		})
		d := r.Diagnosis
		raw, _ := json.Marshal(r)
		if err != nil || d.Fallback != "invalid" || d.Source != "rules" || !reflect.DeepEqual(d.Checks, base) || d.Usage.Total != 5 || bytes.Contains(raw, []byte("private")) {
			t.Fatal(err, d)
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	err := r.diagnose(ctx, "ollama-cloud", func(context.Context, []chatMessage) (string, *cloudUsage, string) {
		cancel()
		return "", nil, "cancelled"
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestFleetReviewCLI(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", "")
	args := []string{"fleet", "--file", fleetFile(t, fleetInput(fleetServiceInput("a", "null", fleetErrorWindow), fleetServiceInput("b", "null", "null")))}
	for _, mode := range []string{"off", "preview", "ollama-cloud", "invalid", "duplicate"} {
		var buf bytes.Buffer
		a := append(slices.Clone(args), "--review", mode)
		if mode == "duplicate" {
			a = append(slices.Clone(args), "--review", "preview", "--review", "ollama-cloud")
		}
		err := Run(context.Background(), a, &buf)
		if mode == "invalid" || mode == "duplicate" {
			if err == nil || buf.Len() > 0 {
				t.Fatal("invalid flags accepted")
			}
			continue
		}
		var out fleetReport
		if err != nil || json.Unmarshal(buf.Bytes(), &out) != nil || out.Diagnosis.Source != "rules" || (out.Diagnosis.Fallback == "auth") != (mode == "ollama-cloud") || (len(out.Diagnosis.Preview) > 0) != (mode == "preview") {
			t.Fatal(err, buf.String())
		}
	}
}

func TestFleetReviewTransportToReport(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("sensitive-id", fleetCleanWindow, fleetErrorWindow), fleetServiceInput("private-alias", fleetCleanWindow, fleetErrorWindow))
	calls := 0
	query := func(ctx context.Context, m []chatMessage) (string, *cloudUsage, string) {
		return requestFleetCloud(ctx, m, lessonFakeKey, cloudTransport(func(req *http.Request) (*http.Response, error) {
			calls++
			sent, err := io.ReadAll(req.Body)
			if err != nil || bytes.Contains(sent, []byte("sensitive-id")) || bytes.Contains(sent, []byte("private-alias")) || !bytes.Contains(sent, []byte("compare_changes")) {
				t.Fatal("unexpected wire payload")
			}
			return cloudResponse(200, ollamaFixture(`{"first":"inspect_service","second":"compare_changes"}`)), nil
		}))
	}
	if err := r.diagnose(context.Background(), "ollama-cloud", query); err != nil {
		t.Fatal(err)
	}
	d := r.Diagnosis
	if calls != 1 || d.Source != "model" || d.Usage.Total != 189 || d.Checks[0].ID != "inspect_service" || d.Checks[1].ID != "compare_changes" || d.Checks[2].ID != "compare_traces" || r.RootCause != "unknown" {
		t.Fatal(d)
	}
}
