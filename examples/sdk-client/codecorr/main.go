// Command codecorr resolves one fictional request against a local Git history.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
)

var cases = map[string]func(*sample){
	"matched":      func(*sample) {},
	"other-span":   func(s *sample) { s.event.Span = "S8" },
	"unstamped":    func(s *sample) { s.event.Revision = "" },
	"dirty":        func(s *sample) { s.event.Modified = "true" },
	"conflict":     func(s *sample) { s.event.Revision = s.head },
	"missing":      func(s *sample) { s.source = nil },
	"no-stack":     func(s *sample) { s.event.Callers = nil },
	"wrong-source": func(s *sample) { s.source, _ = fixture.ReadFile("testdata/v2/orders.go") },
}

func main() {
	name := flag.String("case", "matched", "matched, other-span, unstamped, dirty, conflict, missing, no-stack or wrong-source")
	flag.Parse()
	change, ok := cases[*name]
	if !ok || flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "use -h for supported cases")
		os.Exit(2)
	}
	s, err := replay()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	change(&s)
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(correlate(s)); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
