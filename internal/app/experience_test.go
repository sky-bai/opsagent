package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

func TestExperienceLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "experience.db")
	now := time.Date(2026, 1, 7, 0, 0, 0, 0, time.UTC)
	run := func(args, want string) experienceResult {
		t.Helper()
		var buf bytes.Buffer
		var r experienceResult
		err := runExperience(context.Background(), append([]string{"-store", path}, strings.Fields(args)...), &buf, func() time.Time { return now })
		if err != nil || json.Unmarshal(buf.Bytes(), &r) != nil || r.Status != want {
			t.Fatalf("%q: %s %v", args, buf.String(), err)
		}
		if want != "hit" && want != "stored" && (r.Past != nil || r.Next != "") {
			t.Fatal("leaked old case", r)
		}
		return r
	}
	run("-budget 3", "skipped")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("skipped retrieval opened store")
	}
	run("-action save -confirmed -ttl 1h", "stored")
	run("-scope other", "miss")
	run("-action save -scope other -confirmed", "stored")
	run("-action save -topic database -confirmed", "stored")
	for _, tc := range []struct{ args, topic, evidence string }{
		{"-case cache", "cache", "60%"},
		{"-case cache -budget 7", "cache", "60%"},
		{"-case normal-hit", "database", "1450 ms"},
		{"-case control", "database", "1450 ms"},
		{"-case missing", "database", "1450 ms"},
	} {
		r := run(tc.args, "hit")
		if r.Topic != tc.topic || r.Past == nil || r.Past.ID != tc.topic+"-01" || !strings.Contains(r.Next, tc.evidence) || !strings.Contains(r.Next, r.Past.Check) || len(r.Current) == 0 {
			t.Fatal(r)
		}
	}
	run("-case missing -budget 4", "skipped")
	now = now.Add(time.Hour)
	run("", "expired")
	run("-scope other", "hit")
	run("-action save -confirmed", "stored")
	run("-action forget -confirmed", "deleted")
	run("-action forget -confirmed", "absent")
	run("", "miss")
	run("-case control", "hit")
	run("-scope other", "hit")
}

func TestExperienceRejectsInvalidInput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "experience.db")
	call := func(args string) error {
		return experienceCLI(context.Background(), append([]string{"-store", path}, strings.Fields(args)...), io.Discard)
	}
	for _, args := range []string{"", "-action save", "-action forget", "-action save -confirmed -ttl 0s", "-action save -confirmed -scope prod", "-action save -confirmed -topic other", "-action save -confirmed -case control", "-case unknown", "-budget 8", "-topic database", "-action unknown"} {
		if call(args) == nil {
			t.Fatal("accepted", args)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("invalid command created store")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if experienceCLI(ctx, []string{"-store", path, "-action", "save", "-confirmed"}, io.Discard) != context.Canceled {
		t.Fatal("ignored cancellation")
	}
	if call("-action save -confirmed") != nil || call("-action save -confirmed") == nil {
		t.Fatal("active record overwritten")
	}
}

func TestExperienceStoreIsolation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "foreign.db")
	db, err := bolt.Open(path, 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = db.Update(func(tx *bolt.Tx) error { _, e := tx.CreateBucket(memoryBucket); return e })
	if closeErr := db.Close(); err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{raw, {}, []byte("other data")} {
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		for _, action := range []string{"save", "forget"} {
			if experienceCLI(context.Background(), []string{"-store", path, "-action", action, "-confirmed"}, io.Discard) == nil {
				t.Fatal("accepted foreign file")
			}
		}
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, data) {
			t.Fatal("changed foreign file")
		}
	}
}
