package main

// The capture adapter must scope identifiers to one server incarnation
// and one observation. All IDs in this example are fictional aliases.
type scope struct {
	server, boot, capture string
}

type wait struct {
	scope
	waiter, blocker, thread, event string
}

type transaction struct {
	scope
	id, connection, currentEvent string
	start, observed              int // milliseconds on a normalized local timeline
}

type thread struct {
	scope
	id, connection string
}

type statement struct {
	scope
	thread, event, operation, tag string
	at                            int
}

// The tag is an extra per-execution link from trusted instrumentation.
// It is not a built-in MySQL field. Times alone never create a match.
type appCall struct {
	scope
	connection, tag, trace, span, route string
	attempt, from, until                int // the execution window is [from, until)
}

type capture struct {
	target       wait
	transactions []transaction
	threads      []thread
	history      []statement
	calls        []appCall
}

type request struct {
	Trace   string `json:"trace"`
	Span    string `json:"span"`
	Attempt int    `json:"attempt"`
	Route   string `json:"route_template"`
}

type report struct {
	Waiter     string   `json:"waiter"`
	Blocker    string   `json:"blocker"`
	Connection string   `json:"connection,omitempty"`
	Thread     string   `json:"thread,omitempty"`
	Current    string   `json:"current_event,omitempty"`
	Event      string   `json:"blocking_event,omitempty"`
	Operation  string   `json:"operation,omitempty"`
	Request    *request `json:"request"`
	Status     string   `json:"status"`
	Next       string   `json:"next_check"`
}

func unique[T any](rows []T, match func(T) bool) (T, int) {
	var found T
	n := 0
	for _, row := range rows {
		if match(row) {
			found = row
			n++
		}
	}
	return found, n
}

// Resolve one blocking event from one wait row. A transaction may be
// referenced by several wait rows, each with its own blocking event.
func correlate(c capture) report {
	w := c.target
	r := report{Waiter: w.waiter, Blocker: w.blocker}
	stop := func(status, next string) report {
		r.Status, r.Next = status, next
		return r
	}
	if w.server == "" || w.boot == "" || w.capture == "" || w.waiter == "" || w.blocker == "" || w.waiter == w.blocker || w.thread == "" || w.event == "" {
		return stop("incomplete_wait", "resample_waits")
	}
	tx, n := unique(c.transactions, func(t transaction) bool { return t.scope == w.scope && t.id == w.blocker })
	if n != 1 || tx.connection == "" || tx.start > tx.observed {
		return stop("unresolved_transaction", "resample_transactions")
	}
	r.Connection = tx.connection
	th, n := unique(c.threads, func(t thread) bool {
		return t.scope == w.scope && (t.id == w.thread || t.connection == tx.connection)
	})
	if n != 1 || th.id != w.thread || th.connection != tx.connection {
		return stop("session_conflict", "resample_threads")
	}
	r.Thread, r.Current = th.id, tx.currentEvent
	s, n := unique(c.history, func(s statement) bool {
		return s.scope == w.scope && s.thread == th.id && s.event == w.event
	})
	if n == 0 {
		return stop("event_unavailable", "check_event_history")
	}
	if n != 1 || s.operation == "" || s.at < tx.start || s.at > tx.observed {
		return stop("event_conflict", "verify_event_scope")
	}
	r.Event, r.Operation = s.event, s.operation
	if s.tag == "" {
		return stop("missing_link", "check_instrumentation")
	}
	// A reused tag is ambiguous even if one candidate looks closer in time.
	_, tags := unique(c.history, func(other statement) bool {
		return other.scope == w.scope && other.tag == s.tag
	})
	if tags != 1 {
		return stop("ambiguous_link", "verify_operation_tag")
	}
	a, n := unique(c.calls, func(a appCall) bool { return a.scope == w.scope && a.tag == s.tag })
	if n == 0 {
		return stop("request_unavailable", "check_application_events")
	}
	if n > 1 {
		return stop("ambiguous_link", "verify_operation_tag")
	}
	if a.connection != tx.connection || a.from > s.at || s.at >= a.until || a.trace == "" || a.span == "" || a.attempt < 1 || a.route == "" {
		return stop("request_conflict", "verify_application_event")
	}
	r.Request = &request{a.trace, a.span, a.attempt, a.route}
	return stop("matched", "inspect_transaction_boundary")
}
