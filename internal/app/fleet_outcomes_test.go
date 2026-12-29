package app

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

func fleetOutcomeInput(policies, requests, events string) string {
	return strings.Replace(fleetRequestInput(requests, events), `"requests":`, `"policies":[`+policies+`],"requests":`, 1)
}

func TestFleetOutcomesClassify(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("a", fleetCleanWindow, fleetErrorWindow), fleetServiceInput("b", fleetCleanWindow, fleetErrorWindow))
	const policy = `{"service":"a","success_codes":[0,-1]}`
	const failure = `{"service":"a","id":"hidden-id","start_ms":0,"end_ms":20,"http_status":200,"business_code":86753}`
	requests := strings.Join([]string{
		failure, failure,
		`{"service":"b","id":"hidden-id","start_ms":0,"end_ms":20,"http_status":200,"business_code":86753}`,
		`{"service":"b","id":"missing","start_ms":0,"end_ms":20,"http_status":200}`,
		`{"service":"b","id":"failed","start_ms":0,"end_ms":20,"http_status":599}`,
		`{"service":"a","id":"ok","start_ms":0,"end_ms":20,"http_status":201,"business_code":-1,"outcome":"ok"}`,
		`{"service":"a","id":"zero","start_ms":0,"end_ms":20,"http_status":200,"business_code":0}`,
		`{"service":"a","id":"missing","start_ms":0,"end_ms":20,"http_status":204}`,
		`{"service":"a","id":"rejected","start_ms":0,"end_ms":20,"http_status":404,"business_code":0}`,
		`{"service":"a","id":"redirect","start_ms":0,"end_ms":20,"http_status":302,"business_code":0}`,
		`{"service":"a","id":"pending","start_ms":0,"end_ms":20,"http_status":100}`,
		`{"service":"a","id":"legacy","start_ms":0,"end_ms":20,"outcome":"failed"}`,
	}, ",")
	const event = `{"service":"a","id":"hidden-id","start_ms":1,"end_ms":9,"kind":"mysql","signal":"error"}`
	var got []fleetOutcomeSummary
	checks, err := readFleetSamples(r, fleetFile(t, fleetOutcomeInput(policy, requests, event)), &got)
	want := []fleetOutcomeSummary{
		{Service: "a", Requests: 8, Successful: 2, Failed: 3, Unknown: 3, HTTPFailures: 1, BusinessFailures2xx: 1, MissingCode: 1, Manual: 1},
		{Service: "b", Requests: 3, Failed: 1, Unknown: 2, MissingPolicy: 2, HTTPFailures: 1},
	}
	if err != nil || !slices.Equal(got, want) || len(checks) != 6 {
		t.Fatal(got, checks, err)
	}
	if c := checks[0]; c.FailedMatched != 1 || c.Errors != 1 || c.DuplicateRequests != 1 || c.Unknown != 3 || c.Successful != 2 || c.Failed != 3 {
		t.Fatal(c)
	}
	raw, err := json.Marshal(got)
	if err != nil || strings.Contains(string(raw), "hidden-id") || strings.Contains(string(raw), "86753") {
		t.Fatal("unexpected identifiers or codes", err)
	}
}

func TestFleetOutcomesQuietService(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("quiet", fleetCleanWindow, fleetCleanWindow))
	const policy = `{"service":"quiet","success_codes":[1]}`
	const req = `{"service":"quiet","id":"q","start_ms":0,"end_ms":300000,"http_status":200,"business_code":0}`
	var got []fleetOutcomeSummary
	checks, err := readFleetSamples(r, fleetFile(t, fleetOutcomeInput(policy, req, "")), &got)
	want := []fleetOutcomeSummary{{Service: "quiet", Requests: 1, Failed: 1, BusinessFailures2xx: 1}}
	if err != nil || !slices.Equal(got, want) || len(checks) != 0 {
		t.Fatal(got, checks, err)
	}
}

func TestFleetOutcomesReject(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("a", fleetCleanWindow, fleetErrorWindow), fleetServiceInput("quiet", fleetCleanWindow, fleetCleanWindow), fleetServiceInput("gap", fleetCleanWindow, "null"), fleetServiceInput("empty", fleetCleanWindow, fleetZeroWindow))
	const policy = `{"service":"a","success_codes":[0]}`
	const row = `{"service":"a","id":"q","start_ms":0,"end_ms":5,`
	const data = `"http_status":200,"business_code":1}`
	const quiet = `{"service":"quiet","id":"q","start_ms":0,"end_ms":5,`
	bad := []string{
		fleetOutcomeInput(policy+","+policy, row+data, ""),
		fleetOutcomeInput("", row+`"http_status":200,"outcome":"ok"}`, ""),
		fleetOutcomeInput(policy, quiet+`"outcome":"failed"}`, ""),
		fleetOutcomeInput(policy, quiet+`"precision_ms":1001,`+data, ""),
		fleetOutcomeInput(policy, quiet+data+","+quiet+`"precision_ms":1,`+data, ""),
		fleetOutcomeInput(policy, strings.Replace(quiet, "5,", "300001,", 1)+data, ""),
		fleetOutcomeInput(policy, row+data+","+row+`"http_status":200,"business_code":2}`, ""),
		fleetOutcomeInput(policy, row+`"http_status":404},`+row+`"http_status":500}`, ""),
	}
	for _, name := range []string{"gap", "empty", "absent"} {
		bad = append(bad, fleetOutcomeInput(strings.Replace(policy, `"a"`, `"`+name+`"`, 1), row+data, ""),
			fleetOutcomeInput(policy, strings.Replace(row, `"a"`, `"`+name+`"`, 1)+data, ""))
	}
	for _, codes := range []string{"[]", "null", "[1,1]", "[2147483648]", "[null]"} {
		bad = append(bad, fleetOutcomeInput(strings.Replace(policy, "[0]", codes, 1), row+data, ""))
	}
	for _, fields := range []string{
		`"http_status":99`, `"http_status":600`, `"http_status":null`, `"http_status":400,"http_status":200`,
		`"business_code":0`, `"outcome":"failed","business_code":1`, `"http_status":500,"business_code":-2147483649`,
		`"outcome":"ok","http_status":400`, `"outcome":"failed","http_status":204`,
		`"outcome":"unknown","http_status":200,"business_code":1`, `"outcome":"ok","http_status":200,"business_code":1`,
	} {
		bad = append(bad, fleetOutcomeInput(policy, row+fields+"}", ""))
	}
	for i, raw := range bad {
		var got []fleetOutcomeSummary
		if checks, err := readFleetSamples(r, fleetFile(t, raw), &got); err == nil || got != nil || checks != nil {
			t.Fatalf("accepted case %d or returned partial data: %s", i, raw)
		}
	}
}

func TestFleetOutcomesGuide(t *testing.T) {
	guide, err := os.ReadFile("../../docs/fleet-outcomes.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(guide), "```json\n")
	raw, _, closed := strings.Cut(rest, "\n```")
	if !ok || !closed {
		t.Fatal("missing request example")
	}
	windows, err := readExport("../../examples/fleet/windows.json", readFleet)
	if err != nil {
		t.Fatal(err)
	}
	var got []fleetOutcomeSummary
	checks, err := readFleetSamples(windows.analyze(), fleetFile(t, raw), &got)
	want := []fleetOutcomeSummary{
		{Service: "catalog", Requests: 1, Failed: 1, BusinessFailures2xx: 1},
		{Service: "orders", Requests: 3, Successful: 1, Failed: 1, Unknown: 1, BusinessFailures2xx: 1, MissingCode: 1},
		{Service: "payments", Requests: 2, Failed: 1, Unknown: 1, HTTPFailures: 1, MissingPolicy: 1},
	}
	if err != nil || !slices.Equal(got, want) || len(checks) != 6 || checks[0].Service != "orders" || checks[3].Service != "payments" {
		t.Fatal(got, checks, err)
	}
}
