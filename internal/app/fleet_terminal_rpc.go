package app

// Aliases belong to one service, source and window. Only the error side
// permits an unknown method. Zero microseconds is a valid observation.
type terminalRPCError struct {
	Trace  int    `json:"trace"`
	Method int    `json:"method,omitempty"`
	At     *int64 `json:"at_us"`
}

type terminalRPCReply struct {
	Trace     int    `json:"trace"`
	Method    int    `json:"method"`
	Start     *int64 `json:"start_us"`
	End       *int64 `json:"end_us"`
	Transport string `json:"transport"`
	Code      *int   `json:"code,omitempty"`
}

// UniqueTrace is a subset of Matched. All other classifications are
// disjoint. The caller classifies business codes only for returned replies.
type terminalRPCSummary struct {
	Groups         int `json:"groups"`
	Matched        int `json:"matched"`
	UniqueTrace    int `json:"unique_trace"`
	TimeOnly       int `json:"time_only"`
	Ambiguous      int `json:"ambiguous"`
	Missing        int `json:"missing"`
	TimeMismatch   int `json:"time_mismatch"`
	MethodMismatch int `json:"method_mismatch"`
}

func matchTerminalRPC(events []terminalRPCError, replies []terminalRPCReply, windowUS int64) (terminalRPCSummary, []terminalRPCReply, error) {
	if windowUS <= 0 || windowUS > 3_600_000_000 || len(events) > 2048 || len(replies) > 2048 {
		return terminalRPCSummary{}, nil, errTerminalEvidence
	}
	type key struct{ trace, method int }
	type interval struct{ first, last int64 }
	groups := make(map[key]interval)
	var order []key
	perTrace := make(map[int]int)
	for _, e := range events {
		if e.Trace < 1 || e.Trace > 65535 || e.Method < 0 || e.Method > 65535 ||
			e.At == nil || *e.At < 0 || *e.At >= windowUS {
			return terminalRPCSummary{}, nil, errTerminalEvidence
		}
		k := key{e.Trace, e.Method}
		span, seen := groups[k]
		if !seen {
			order = append(order, k)
			perTrace[k.trace]++
			span = interval{*e.At, *e.At}
		}
		groups[k] = interval{min(span.first, *e.At), max(span.last, *e.At)}
	}

	byTrace := make(map[int][]terminalRPCReply)
	for _, r := range replies {
		if r.Trace < 1 || r.Trace > 65535 || r.Method < 1 || r.Method > 65535 ||
			r.Start == nil || r.End == nil || *r.Start < 0 || *r.End < *r.Start || *r.End >= windowUS ||
			(r.Transport != "ok" && r.Transport != "failed" && r.Transport != "unknown") ||
			(r.Code != nil && int(int32(*r.Code)) != *r.Code) {
			return terminalRPCSummary{}, nil, errTerminalEvidence
		}
		byTrace[r.Trace] = append(byTrace[r.Trace], r)
	}

	summary := terminalRPCSummary{Groups: len(order)}
	var matched []terminalRPCReply
	for _, k := range order {
		span, candidates := groups[k], byTrace[k.trace]
		var selected terminalRPCReply
		compatible, covered := 0, 0
		for _, r := range candidates {
			if k.method != 0 && k.method != r.Method {
				continue
			}
			compatible++
			if *r.Start <= span.first && *r.End >= span.last {
				covered++
				selected = r
			}
		}
		switch {
		case len(candidates) == 0:
			summary.Missing++
		case compatible == 0:
			summary.MethodMismatch++
		case covered == 0:
			summary.TimeMismatch++
		case covered > 1:
			summary.Ambiguous++
		case k.method == 0 && (len(candidates) != 1 || perTrace[k.trace] != 1):
			// Timing by itself cannot select a method. In particular, a
			// missing-method group cannot consume an explicit group's reply.
			summary.TimeOnly++
		default:
			// Explicit groups have distinct (trace, method) keys. The
			// trace-only fallback requires a single group and a single reply.
			if k.method == 0 {
				summary.UniqueTrace++
			}
			summary.Matched++
			matched = append(matched, selected)
		}
	}
	return summary, matched, nil
}
