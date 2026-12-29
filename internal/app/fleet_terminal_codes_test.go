package app

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

func TestTerminalCodesPartition(t *testing.T) {
	zero, code, low, high := 0, 678901, -1<<31, 1<<31-1
	rules := []terminalCodeRule{
		{1, &code, "success"}, {65535, &code, "fault"},
		{1, &low, "parameter"}, {1, &high, "rejection"},
	}
	replies := []terminalRPCReply{
		{Method: 1, Code: &code, Transport: "ok"},
		{Method: 65535, Code: &code, Transport: "ok"},
		{Method: 1, Code: &low, Transport: "ok"},
		{Method: 1, Code: &high, Transport: "ok"},
		{Method: 1, Code: &zero, Transport: "ok"},
		{Method: 2, Code: &code, Transport: "ok"},
		{Method: 2, Transport: "ok"},
		{Method: 1, Code: &code, Transport: "failed"},
		{Method: 1, Code: &code, Transport: "unknown"},
	}
	got, err := classifyTerminalCodes(rules, replies)
	want := terminalCodeSummary{Total: 9, Success: 1, Fault: 1, Parameter: 1, Rejection: 1, Unknown: 1, MissingMethod: 1, MissingCode: 1, TransportFailed: 1, TransportUnknown: 1}
	if err != nil || got != want {
		t.Fatalf("wrong classification: %+v, %v", got, err)
	}
	raw, err := json.Marshal(got)
	if err != nil || strings.Contains(string(raw), "678901") || strings.Contains(string(raw), "65535") {
		t.Fatal("method or code disclosed")
	}
	// Same local aliases in a new service have no prior codebook.
	if got, err = classifyTerminalCodes(nil, replies[:1]); err != nil || got != (terminalCodeSummary{Total: 1, MissingMethod: 1}) {
		t.Fatal("service-specific mapping escaped its scope")
	}
}

func TestTerminalCodesRejectInvalid(t *testing.T) {
	zero := 0
	rule := terminalCodeRule{1, &zero, "success"}
	reply := terminalRPCReply{Method: 1, Code: &zero, Transport: "ok"}
	reject := func(rules []terminalCodeRule, replies []terminalRPCReply) {
		t.Helper()
		got, err := classifyTerminalCodes(rules, replies)
		if err != errTerminalEvidence || got != (terminalCodeSummary{}) {
			t.Fatalf("invalid data yielded a classification: %+v, %v", got, err)
		}
	}
	for _, bad := range []terminalCodeRule{
		rule, {1, &zero, "fault"}, {1, &zero, "unknown"}, {1, nil, "success"},
		{0, &zero, "rejection"}, {65536, &zero, "fault"},
	} {
		reject([]terminalCodeRule{rule, bad}, []terminalRPCReply{reply})
	}
	for _, bad := range []terminalRPCReply{
		{Method: 0, Transport: "ok"}, {Method: 65536, Transport: "failed"},
		{Method: 1, Code: &zero, Transport: "sent"},
	} {
		reject([]terminalCodeRule{rule}, []terminalRPCReply{reply, bad})
	}
	if strconv.IntSize == 64 {
		for _, wide := range []int64{1 << 31, -1<<31 - 1} {
			code := int(wide)
			reject([]terminalCodeRule{{1, &code, "success"}}, nil)
			reject(nil, []terminalRPCReply{{Method: 1, Transport: "failed", Code: &code}})
		}
	}
}

func TestTerminalCodesLimits(t *testing.T) {
	rules := make([]terminalCodeRule, 2049)
	replies := make([]terminalRPCReply, len(rules))
	for i := range rules {
		code := i
		rules[i] = terminalCodeRule{1, &code, "success"}
		replies[i] = terminalRPCReply{Method: 1, Code: &code, Transport: "ok"}
	}
	got, err := classifyTerminalCodes(rules[:2048], replies[:2048])
	if err != nil || got != (terminalCodeSummary{Total: 2048, Success: 2048}) {
		t.Fatal("limit should be inclusive")
	}
	if _, err := classifyTerminalCodes(rules, nil); err != errTerminalEvidence {
		t.Fatal("accepted too many rules")
	}
	if _, err := classifyTerminalCodes(nil, replies); err != errTerminalEvidence {
		t.Fatal("accepted too many replies")
	}
}
