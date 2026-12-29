package app

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestMatchTerminalRPCMethods(t *testing.T) {
	at := func(n int64) *int64 { return &n }
	code := 44999
	events := []terminalRPCError{
		{60000, 40009, at(50)}, {60000, 40009, at(20)}, {60000, 40009, at(20)},
		{60000, 2, at(70)}, {2, 0, at(99)}, {3, 0, at(90)},
		{4, 1, at(40)}, {5, 1, at(40)}, {6, 1, at(60)}, {7, 1, at(60)},
	}
	replies := []terminalRPCReply{
		{60000, 40009, at(20), at(50), "ok", &code},
		{60000, 2, at(0), at(99), "failed", nil},
		{60000, 40009, at(21), at(50), "ok", nil}, // misses the first line
		{2, 1, at(99), at(99), "unknown", nil},    // whole-trace fallback
		{3, 1, at(0), at(89), "ok", nil}, {3, 2, at(90), at(99), "ok", nil},
		{4, 1, at(0), at(40), "ok", nil}, {4, 1, at(0), at(40), "ok", nil},
		{5, 2, at(0), at(99), "ok", nil},
		{6, 1, at(0), at(59), "ok", nil},
	}
	want := terminalRPCSummary{Groups: 8, Matched: 3, UniqueTrace: 1, TimeOnly: 1,
		Ambiguous: 1, MethodMismatch: 1, TimeMismatch: 1, Missing: 1}
	wantReplies := []terminalRPCReply{replies[0], replies[1], replies[3]}
	for range 2 {
		got, matched, err := matchTerminalRPC(events, replies, 100)
		if err != nil || got != want || !slices.Equal(matched, wantReplies) {
			t.Fatalf("summary=%+v returned=%d err=%v", got, len(matched), err)
		}
		raw, err := json.Marshal(got)
		if err != nil || strings.Contains(string(raw), "44999") || strings.Contains(string(raw), "60000") || strings.Contains(string(raw), "40009") {
			t.Fatal("summary must omit aliases and codes")
		}
		slices.Reverse(replies)
	}
}

func TestMatchTerminalRPCNoReuse(t *testing.T) {
	var zero int64
	replies := []terminalRPCReply{{1, 1, &zero, &zero, "ok", nil}}
	events := []terminalRPCError{{1, 0, &zero}, {1, 1, &zero}}
	for range 2 {
		got, paired, err := matchTerminalRPC(events, replies, 1)
		if err != nil || got != (terminalRPCSummary{Groups: 2, Matched: 1, TimeOnly: 1}) || !slices.Equal(paired, replies) {
			t.Fatalf("reply reused or lost: %+v", got)
		}
		slices.Reverse(events)
	}
}

func TestMatchTerminalRPCRejectsInvalidBatch(t *testing.T) {
	zero, last, end, negative := int64(0), int64(99), int64(100), int64(-1)
	e := terminalRPCError{65535, 65535, &last}
	r := terminalRPCReply{65535, 65535, &zero, &last, "ok", nil}
	reject := func(events []terminalRPCError, replies []terminalRPCReply, window int64) {
		t.Helper()
		got, matched, err := matchTerminalRPC(events, replies, window)
		if err != errTerminalEvidence || got != (terminalRPCSummary{}) || matched != nil {
			t.Fatal("invalid batch produced usable evidence")
		}
	}
	for _, bad := range []terminalRPCError{
		{0, 1, &zero}, {65536, 0, &zero}, {1, -1, &zero}, {1, 65536, &zero},
		{1, 1, nil}, {1, 1, &end}, {1, 1, &negative},
	} {
		reject([]terminalRPCError{e, bad}, []terminalRPCReply{r}, 100)
	}
	for _, bad := range []terminalRPCReply{
		{0, 1, &zero, &last, "ok", nil}, {1, 0, &zero, &last, "ok", nil},
		{1, 1, nil, &last, "ok", nil}, {1, 1, &zero, nil, "ok", nil},
		{1, 1, &negative, &last, "ok", nil}, {1, 1, &last, &zero, "ok", nil},
		{1, 1, &zero, &end, "ok", nil}, {1, 1, &zero, &last, "private-marker", nil},
	} {
		reject([]terminalRPCError{e}, []terminalRPCReply{r, bad}, 100)
	}
	if strconv.IntSize > 32 {
		n := int64(1 << 31)
		invalid := int(n)
		bad := r
		bad.Code = &invalid
		reject([]terminalRPCError{e}, []terminalRPCReply{bad}, 100)
	}
	reject(nil, nil, 0)
	reject(nil, nil, 3_600_000_001)
	events, replies := make([]terminalRPCError, 2048), make([]terminalRPCReply, 2048)
	for i := range events {
		events[i], replies[i] = e, r
	}
	got, _, err := matchTerminalRPC(events, replies, 100)
	if err != nil || got != (terminalRPCSummary{Groups: 1, Ambiguous: 1}) {
		t.Fatal("maximal batch should be ambiguous")
	}
	reject(append(events, e), replies, 100)
	reject(events, append(replies, r), 100)
}
