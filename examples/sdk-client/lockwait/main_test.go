package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func replay(t *testing.T, name string, complete bool, input string) report {
	t.Helper()
	var out bytes.Buffer
	if err := run(name, complete, strings.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	var r report
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestChain(t *testing.T) {
	r := replay(t, "chain", false, "")
	if !r.Complete || r.Rows != 5 || r.Waiters != 4 || len(r.Edges) != 4 || len(r.Cycles) != 0 || r.Next != "inspect_transaction_history" ||
		!reflect.DeepEqual(r.Terminals, []candidate{{"T101", 2, 4, []string{"T104", "T102", "T101"}}}) {
		t.Fatal(r)
	}
	input := "waiter,blocker\nT102,T101\nT105,T101\nT104,T102\nT102,T101\nT103,T102\n"
	if !reflect.DeepEqual(r, replay(t, "stdin", true, input)) {
		t.Fatal("row order changed result")
	}
}

func TestMulti(t *testing.T) {
	r := replay(t, "multi", false, "")
	if r.Waiters != 3 || len(r.Terminals) != 2 || r.Terminals[0].Transaction != "T101" || r.Terminals[0].Reachable != 3 || r.Terminals[1].Transaction != "T105" || r.Terminals[1].Reachable != 2 {
		t.Fatal(r)
	}
}

func TestCycles(t *testing.T) {
	for _, name := range []string{"cycle", "mixed"} {
		r := replay(t, name, false, "")
		if !reflect.DeepEqual(r.Cycles, [][]string{{"T102", "T103"}}) || r.Next != "verify_deadlock_evidence" {
			t.Fatal(r)
		}
		if name == "cycle" && len(r.Terminals) != 0 || name == "mixed" && (len(r.Terminals) != 1 || r.Terminals[0].Transaction != "T101") {
			t.Fatal(r)
		}
	}
}

func TestIncompleteAndEmpty(t *testing.T) {
	if r := replay(t, "partial", false, ""); r.Complete || r.Next != "resample_waits" || len(r.Edges) != 2 || len(r.Terminals) != 0 {
		t.Fatal(r)
	}
	if r := replay(t, "quiet", false, ""); r.Next != "no_observed_waits" || r.Waiters != 0 {
		t.Fatal(r)
	}
	for _, input := range []string{"waiter,blocker\n", "waiter,blocker\nT1,T2\n", "waiter,blocker\nT1,T2\nT2,T1\n"} {
		if r := replay(t, "stdin", false, input); r.Complete || r.Next != "resample_waits" || len(r.Terminals) != 0 {
			t.Fatal(r)
		}
	}
}

func TestReject(t *testing.T) {
	var nodes strings.Builder
	for i := 1; i <= maxNodes; i++ {
		fmt.Fprintf(&nodes, "T%d,T%d\n", i, i+1)
	}
	for _, test := range []struct {
		name     string
		complete bool
		data     string
	}{
		{"stdin", true, "T1,T2\n"},
		{"stdin", true, "blocker,waiter\nT1,T2\n"},
		{"stdin", true, "waiter,blocker\nT1,T2\nT2,PRIVATE\n"},
		{"stdin", true, "waiter,blocker\nT1,T1\n"},
		{"stdin", true, "waiter,blocker\nT0,T1\n"},
		{"stdin", true, "waiter,blocker\nT2,\n"},
		{"stdin", true, "waiter,blocker\nT2\n"},
		{"stdin", true, "waiter,blocker\nT1,T2,PRIVATE\n"},
		{"stdin", true, "waiter,blocker\n" + strings.Repeat("T1,T2\n", maxRows+1)},
		{"stdin", true, "waiter,blocker\n" + nodes.String()},
		{"stdin", true, "waiter,blocker\n" + strings.Repeat("\n", maxBytes)},
		{"partial", true, ""}, {"../chain", false, ""},
	} {
		var out bytes.Buffer
		err := run(test.name, test.complete, strings.NewReader(test.data), &out)
		if err == nil || out.Len() != 0 || strings.Contains(err.Error(), "PRIVATE") {
			t.Fatal("expected redacted rejection without partial report")
		}
	}
}

// Independently check every directed graph on four labeled vertices without
// self edges. Transitive closure provides the expected reachability matrix.
func TestFourVertices(t *testing.T) {
	ids := []string{"T1", "T2", "T3", "T4"}
	for mask := 0; mask < 1<<12; mask++ {
		var links []edge
		var reach [4][4]bool
		var out, in [4]int
		bit := 1
		for i, a := range ids {
			for j, b := range ids {
				if i == j {
					continue
				}
				if mask&bit != 0 {
					links = append(links, edge{a, b})
					reach[i][j] = true
					out[i]++
					in[j]++
				}
				bit <<= 1
			}
		}
		for k := range ids {
			for i := range ids {
				for j := range ids {
					reach[i][j] = reach[i][j] || reach[i][k] && reach[k][j]
				}
			}
		}
		r := analyze(links, true)
		actual := map[string]candidate{}
		for _, c := range r.Terminals {
			actual[c.Transaction] = c
			if len(c.Path) < 2 || c.Path[len(c.Path)-1] != c.Transaction {
				t.Fatal(mask, c)
			}
			for j := 1; j < len(c.Path); j++ {
				if !slices.Contains(links, edge{c.Path[j-1], c.Path[j]}) {
					t.Fatal(mask, c)
				}
			}
		}
		for i, a := range ids {
			c, found := actual[a]
			if found != (in[i] > 0 && out[i] == 0) {
				t.Fatal(mask, r)
			}
			n := 0
			var group []string
			for j, b := range ids {
				if reach[j][i] {
					n++
				}
				if reach[i][j] && reach[j][i] {
					group = append(group, b)
				}
			}
			if found && (c.Direct != in[i] || c.Reachable != n) {
				t.Fatal(mask, c)
			}
			var got []string
			for _, g := range r.Cycles {
				if slices.Contains(g, a) {
					got = g
				}
			}
			if !slices.Equal(got, group) {
				t.Fatal(mask, r.Cycles, group)
			}
		}
	}
}
