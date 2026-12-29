package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFleetIncidentMemory(t *testing.T) {
	path := "../../examples/fleet-verify/memory.json"
	book, err := loadIncidentMemory(path, "lab")
	if err != nil || len(book.records) != 1 {
		t.Fatal(err)
	}
	base := book.records[0]
	find := func(m *incidentMemory, at time.Time) []incidentMatch {
		return m.recall("orders", "app", "error_lines", at)
	}
	hits := find(book, base.ReviewedAt)
	if len(hits) != 1 || hits[0].ID != "KB-1401" || hits[0].PastCause != "repeated_logging" || hits[0].Resolution != "deduplicate_logging" || hits[0].Check != "compare_request_counts" {
		t.Fatal(hits)
	}
	t0 := base.ReviewedAt
	empty, err := loadIncidentMemory("", "")
	if err != nil || empty != nil || find(empty, t0) != nil {
		t.Fatal(err)
	}
	other, err := loadIncidentMemory(path, "another")
	if err != nil || len(find(other, t0)) != 0 {
		t.Fatal(err)
	}
	if len(find(book, t0.Add(-time.Second))) != 0 || len(find(book, base.ValidUntil)) != 0 || len(find(book, time.Time{})) != 0 ||
		len(book.recall("orders", "gateway", "error_lines", t0)) != 0 || len(book.recall("catalog", "app", "error_lines", t0)) != 0 || len(book.recall("orders", "app", "timeout", t0)) != 0 {
		t.Fatal("matched outside scope")
	}
	if _, err := loadIncidentMemory(path, ""); err == nil {
		t.Fatal("missing environment")
	}
	if _, err := loadIncidentMemory("", "lab"); err == nil {
		t.Fatal("missing memory file")
	}

	temp := filepath.Join(t.TempDir(), "records.json")
	write := func(data string) {
		if err := os.WriteFile(temp, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	encode := func(records ...incidentRecord) string {
		raw, err := json.Marshal(map[string]any{"schema": 1, "cases": records})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	var cases []incidentRecord
	for i, id := range []string{"KB-1403", "KB-1402", "KB-1404", "KB-1405", "KB-1406", "KB-1407"} {
		r := base
		r.ID = id
		if i == 2 {
			r.ReviewedAt = t0.Add(time.Minute)
		}
		if i == 4 {
			r.Status = "revoked"
		}
		if i == 5 {
			r.Status = "draft"
		}
		cases = append(cases, r)
	}
	write(encode(cases...))
	memory, err := loadIncidentMemory(temp, "lab")
	if err != nil || len(memory.records) != 4 {
		t.Fatal(err)
	}
	found := find(memory, t0.Add(time.Hour))
	if len(found) != 3 || found[0].ID != "KB-1404" || found[1].ID != "KB-1402" || found[2].ID != "KB-1403" {
		t.Fatal(found)
	}
	for _, bad := range []string{
		encode(base, base), strings.Replace(encode(base), "error_lines", "timeout", 1),
		strings.Replace(encode(base), "deduplicate_logging", "rebalance_load", 1),
		strings.Replace(encode(base), "repeated_logging", "untrusted", 1),
		strings.Replace(encode(base), "confirmed", "other", 1),
		strings.Replace(encode(base), "{", `{"schema":1,`, 1),
		strings.Replace(encode(base), "{", `{"raw":"untrusted",`, 1),
		strings.Repeat(" ", maxSnapshotBytes+1), `{"schema":1,"cases":null}`,
	} {
		write(bad)
		if _, err := loadIncidentMemory(temp, "lab"); err == nil || strings.Contains(err.Error(), "untrusted") {
			t.Fatal(err)
		}
	}
	link := temp + ".link"
	if err := os.Symlink(temp, link); err == nil {
		if _, err := loadIncidentMemory(link, "lab"); err == nil {
			t.Fatal("accepted symlink")
		}
	}
}
