package app

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

func episode17Point(index, lines, errors int, failed ...int) episodePoint {
	p := episodePoint{End: time.Date(2026, 1, 1, 0, index*5, 0, 0, time.UTC), Lines: lines, Labeled: lines, Errors: errors}
	if len(failed) > 0 {
		p.Failed = &failed[0]
	}
	return p
}

func episode17Series(points ...episodePoint) episodeSeries {
	return episodeSeries{Service: "api", Source: "edge", Fingerprint: "timeout", Windows: points}
}

func TestEpisode17ScopeAndDuplicates(t *testing.T) {
	p := episode17Point
	a := episode17Series(p(2, 100, 10, 1), p(1, 100, 5, 0))
	b := episode17Series(p(2, 100, 10, 1))
	b.Windows[0].End = b.Windows[0].End.In(time.FixedZone("other", 8*3600))
	c := episode17Series(p(2, 100, 6))
	c.Fingerprint = "reset"
	d := episode17Series(p(2, 100, 1))
	d.Source = "app"
	e := episode17Series(p(2, 100, 0))
	e.Service = "worker"
	r, err := trackEpisodes([]episodeSeries{a, b, c, d, e}, 5)
	if err != nil || len(r) != 3 || r[0].Source != "app" || r[1].Fingerprint != "reset" || r[2].Errors != 15 || len(r[2].Steps) != 2 || r[2].Start != p(1, 100, 5).End || r[2].End != p(2, 100, 10).End || a.Windows[0].Errors != 10 {
		t.Fatal(r, err)
	}
	reversed, err := trackEpisodes([]episodeSeries{e, d, c, b, a}, 5)
	if err != nil || !reflect.DeepEqual(r, reversed) {
		t.Fatal(reversed, err)
	}
	for _, v := range []episodePoint{p(2, 100, 11, 1), p(2, 100, 10, 2), p(2, 100, 10), p(2, 101, 10, 1)} {
		if _, err := trackEpisodes([]episodeSeries{a, episode17Series(v)}, 5); err == nil {
			t.Fatalf("conflict %+v", v)
		}
	}
}
func TestEpisode17States(t *testing.T) {
	p := episode17Point
	rows := []episodePoint{p(1, 200, 7), p(2, 200, 8), p(4, 200, 21), p(5, 200, 0), p(7, 200, 0), p(8, 200, 0), p(9, 200, 0), p(10, 200, 0), p(11, 200, 7)}
	r, err := trackEpisodes([]episodeSeries{episode17Series(rows...)}, 5)
	if err != nil || len(r) != 2 || !r[0].Recovered || r[0].Errors != 36 || r[0].End != rows[6].End || r[1].Start != rows[8].End || r[1].Steps[0].State != "recurred" {
		t.Fatal(r, err)
	}
	want := []string{"opened", "sustained", "resumed", "clearing", "clearing", "clearing", "recovered"}
	if len(r[0].Steps) != len(want) {
		t.Fatal(r)
	}
	for i, x := range r[0].Steps {
		if x.State != want[i] || x.Gap != (i == 2 || i == 4) || x.Escalated {
			t.Fatal(x)
		}
	}
	rows[8] = p(12, 200, 7)
	r, err = trackEpisodes([]episodeSeries{episode17Series(rows...)}, 5)
	if err != nil || r[1].Steps[0].State != "opened" || !r[1].Steps[0].Gap {
		t.Fatal(r, err)
	}
}
func TestEpisode17RecoveryRequiresCoverage(t *testing.T) {
	p := episode17Point
	partial := p(3, 100, 0)
	partial.Labeled--
	for _, bad := range []episodePoint{p(3, 0, 0), p(3, 19, 0), p(3, 20, 0), partial} {
		r, err := trackEpisodes([]episodeSeries{episode17Series(p(1, 100, 30), p(2, 100, 0), bad, p(4, 100, 0), p(5, 100, 0))}, 5)
		if err != nil || len(r) != 1 || r[0].Recovered || r[0].Steps[2].State != "interrupted" {
			t.Fatal(r, err)
		}
	}
	r, err := trackEpisodes([]episodeSeries{episode17Series(p(1, 100, 30), p(2, 20, 0), p(3, 20, 0), p(4, 20, 0), p(5, 20, 0))}, 5)
	if err != nil || r[0].Recovered {
		t.Fatal(r, err)
	}
}
func TestEpisode17Escalation(t *testing.T) {
	p := episode17Point
	partial := p(3, 200, 30)
	partial.Labeled--
	for _, tc := range []struct {
		name                string
		windows             []episodePoint
		eligible, escalated bool
	}{
		{"baseline", []episodePoint{p(1, 200, 6, 1), p(2, 200, 8, 2), p(3, 200, 30, 4)}, true, true},
		{"spike", []episodePoint{p(1, 200, 1), p(2, 200, 2), p(3, 200, 7)}, true, true},
		{"incomplete-history", []episodePoint{p(2, 200, 8), p(3, 200, 30)}, true, false},
		{"no-degradation", []episodePoint{p(1, 200, 5), p(2, 200, 6), p(3, 200, 7)}, true, false},
		{"flat-rate", []episodePoint{p(1, 200, 5), p(2, 200, 10), p(3, 600, 30)}, true, false},
		{"rebound", []episodePoint{p(1, 200, 100), p(2, 200, 5), p(3, 200, 30)}, true, false},
		{"low-volume", []episodePoint{p(1, 200, 2), p(2, 200, 3), p(3, 19, 15)}, false, false},
		{"load-drop", []episodePoint{p(1, 200, 2), p(2, 200, 3), p(3, 40, 35)}, true, false},
		{"partial", []episodePoint{p(1, 200, 6), p(2, 200, 8), partial}, true, false},
		{"confirmed-zero", []episodePoint{p(1, 200, 6), p(2, 200, 8), p(3, 200, 30, 0)}, true, false},
		{"business-flat", []episodePoint{p(1, 200, 6), p(2, 200, 8, 3), p(3, 200, 30, 3)}, true, false},
		{"lost-coverage", []episodePoint{p(1, 200, 6), p(2, 200, 8, 3), p(3, 200, 30)}, true, false},
		{"gap", []episodePoint{p(1, 200, 6), p(2, 200, 8), p(4, 200, 30)}, true, false},
		{"large", []episodePoint{p(1, 1e9, 1e8), p(2, 1e9, 5e8), p(3, 1e9, 1e9)}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := trackEpisodes([]episodeSeries{episode17Series(tc.windows...)}, 5)
			if err != nil || len(r) != 1 {
				t.Fatal(r, err)
			}
			step := r[0].Steps[len(r[0].Steps)-1]
			if step.Eligible != tc.eligible || step.Escalated != tc.escalated {
				t.Fatal(step)
			}
		})
	}
}
func TestEpisode17Validation(t *testing.T) {
	p := episode17Point
	offGrid := p(2, 100, 2)
	offGrid.End = offGrid.End.Add(time.Minute)
	fraction := p(2, 100, 2)
	fraction.End = fraction.End.Add(time.Second)
	for _, s := range []episodeSeries{
		{}, episode17Series(), episode17Series(p(1, 100, 2), offGrid), episode17Series(fraction), episode17Series(episodePoint{}), episode17Series(p(1, 1e9+1, 0)), episode17Series(p(1, 100, -1)), episode17Series(p(1, 100, 2, -1)), episode17Series(p(1, 100, 2, 3)), episode17Series(p(1, 100, 101)),
		{Service: "api", Source: "edge", Fingerprint: "raw/private", Windows: []episodePoint{p(1, 100, 1)}},
	} {
		if _, err := trackEpisodes([]episodeSeries{s}, 5); err == nil {
			t.Fatal(s)
		}
	}
	for _, minutes := range []int{0, 61} {
		if _, err := trackEpisodes([]episodeSeries{episode17Series(p(1, 100, 2))}, minutes); err == nil {
			t.Fatal(minutes)
		}
	}
	for _, s := range []string{
		`{"end":"2026-01-01T00:00:00Z","lines":100,"labeled":100}`,
		`{"end":"2026-01-01T00:00:00Z","lines":100,"labeled":100,"errors":0,"errors":5}`,
		`{"end":"2026-01-01T00:00:00Z","lines":100,"labeled":100,"errors":0,"failed":null}`,
		`{"end":"2026-01-01T00:00:00Z","lines":100,"labeled":100,"errors":0,"text":"private"}`,
	} {
		if json.Unmarshal([]byte(s), &episodePoint{}) == nil {
			t.Fatal(s)
		}
	}
}
