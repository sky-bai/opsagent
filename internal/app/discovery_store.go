package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"slices"
	"time"

	"github.com/sky-bai/opsagent/pkg/outcomes"
	bolt "go.etcd.io/bbolt"
)

const (
	discoveryBucket  = "opsagent.discovery.v1"
	maxDiscovered    = 512
	maxDiscoveryBins = 16384
	discoveryDays    = 7
)

// Each closed or in-progress slot has its own value. Retaining exact bins lets
// us merge late records across restarts without ever averaging percentiles.
type discoveryHistogram struct {
	HTTPJoint                  *httpJoint `json:",omitempty"`
	Method                     string
	Template                   string `json:",omitempty"`
	Counts                     map[int]int
	Requests, Errors           int
	Known, Failures, Failed200 int
	Joint                      *slowBusinessCounts `json:",omitempty"`
	Samples                    []requestEvidence   `json:",omitempty"`
}

type discoverySlot struct {
	Investigation *investigation    `json:",omitempty"`
	Dependencies  *dependencyWindow `json:",omitempty"`

	Coverage *eventCoverage         `json:",omitempty"`
	Links    map[string][]eventLink `json:",omitempty"`
	Routes   map[string]*discoveryHistogram
	Bins     int
	Capacity bool
}

func (s *discoverySlot) add(id, method, template string, ms, n, errors int) {
	if s.Capacity {
		return
	}
	if s.Routes == nil {
		s.Routes = make(map[string]*discoveryHistogram)
	}
	h := s.Routes[id]
	if h == nil {
		h = &discoveryHistogram{Method: method, Template: template, Counts: make(map[int]int)}
		s.Routes[id] = h
	}
	if h.Counts[ms] == 0 {
		s.Bins++
	}
	if len(s.Routes) > maxDiscovered || s.Bins > maxDiscoveryBins || h.Requests > 20_000_000-n || h.Method != method || h.Template != template {
		*s = discoverySlot{Capacity: true}
		return
	}
	h.Counts[ms] += n
	h.Requests += n
	h.Errors += errors
}

func (h *discoveryHistogram) sample() discoverySample {
	ms := make([]int, 0, len(h.Counts))
	for x := range h.Counts {
		ms = append(ms, x)
	}
	slices.Sort(ms)
	rank := h.Requests - h.Requests/20
	for _, x := range ms {
		rank -= h.Counts[x]
		if rank <= 0 {
			return discoverySample{h.Requests, x, h.Errors}
		}
	}
	return discoverySample{}
}

type discoveryStore struct {
	investigate bool
	traces      *traceWindow
	rules       discoveryRules
	db          *bolt.DB
	end         time.Time
	width       time.Duration
	show        bool
	rca         bool
	absolute    int
	delta       map[int64]*discoverySlot
}

func (s *discoveryStore) earliest() time.Time {
	return s.end.Add(-s.width - discoveryDays*24*time.Hour)
}

func (s *discoveryStore) visit(r outcomes.CRIRequestSample) error {
	if r.At.Before(s.earliest()) {
		return nil
	}
	if !r.At.Before(s.end.Add(s.width)) {
		return errJournal
	}
	// An explicit replay may end between the regular UTC boundaries.
	anchor := s.earliest()
	k := anchor.Add(r.At.Sub(anchor).Truncate(s.width)).Unix()
	if s.delta == nil {
		s.delta = make(map[int64]*discoverySlot)
	}
	if s.delta[k] == nil {
		s.delta[k] = &discoverySlot{}
	}
	template := ""
	if s.show && len(r.Template) <= 80 {
		template = r.Template
	}
	failures := 0
	if r.Status >= 500 {
		failures = 1
	}
	slot := s.delta[k]
	slot.add(r.ID, r.Method, template, r.DurationMS, 1, failures)
	if slot.Capacity {
		return nil
	}
	h := slot.Routes[r.ID]
	if s.rca {
		h.keepSample(projectRequest(r))
		if s.investigate {
			if h.Requests == 1 {
				h.HTTPJoint = &httpJoint{ThresholdMS: s.rules.resolve(r.ID, 1, s.absolute).overlapThreshold()}
			}
			if x := h.HTTPJoint; x != nil && r.DurationMS >= x.ThresholdMS {
				x.Slow++
				x.Failed += failures
			}
		}
		if s.rules.business != nil {
			if h.Requests == 1 {
				p := s.rules.resolve(r.ID, 1, s.absolute)
				h.Joint = &slowBusinessCounts{ThresholdMS: p.overlapThreshold()}
			}
			h.Joint.record(r)
		}
	}
	if r.BusinessKnown {
		h.Known++
		if r.BusinessFailed {
			h.Failures++
			if r.Status == 200 {
				h.Failed200++
			}
		}
	}
	return nil
}

func slotKey(start int64) []byte { return binary.BigEndian.AppendUint64(nil, uint64(start)) }

func loadSlot(b *bolt.Bucket, start int64) (*discoverySlot, error) {
	if b == nil {
		return nil, nil
	}
	raw := b.Get(slotKey(start))
	if raw == nil {
		return nil, nil
	}
	if len(raw) <= sha256.Size || len(raw) > 1<<20 {
		return nil, errJournal
	}
	data := raw[sha256.Size:]
	sum := sha256.Sum256(data)
	var slot discoverySlot
	if !bytes.Equal(raw[:sha256.Size], sum[:]) || json.Unmarshal(data, &slot) != nil ||
		len(slot.Routes) > maxDiscovered || slot.Bins > maxDiscoveryBins {
		return nil, errJournal
	}
	for _, h := range slot.Routes {
		if h == nil || !h.validSamples() {
			return nil, errJournal
		}
	}
	return &slot, nil
}

func (s *discoveryStore) Load() ([]byte, error) {
	var p []byte
	err := s.db.View(func(tx *bolt.Tx) error {
		if b := tx.Bucket([]byte(discoveryBucket)); b != nil {
			p = bytes.Clone(b.Get([]byte("cursor")))
			if len(p) == 0 || len(p) > 16<<10 {
				return errJournal
			}
		}
		return nil
	})
	return p, err
}

// CRI cursor and histogram updates are atomic. Remote queries instead replace
// entire closed windows, never adding a repeated HTTP response to itself.
func (s *discoveryStore) Commit(previous, next []byte) error {
	if len(next) == 0 || len(next) > 16<<10 {
		return errJournal
	}
	return s.save(previous, next)
}

func (s *discoveryStore) save(previous, next []byte) error {
	err := s.db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists([]byte(discoveryBucket))
		if err != nil || !bytes.Equal(b.Get([]byte("cursor")), previous) {
			return errJournal
		}
		first := slotKey(s.earliest().Unix())
		c := b.Cursor()
		for k, _ := c.First(); k != nil && bytes.Compare(k, first) < 0; k, _ = c.First() {
			if err := c.Delete(); err != nil {
				return err
			}
		}
		for k, delta := range s.delta {
			old, err := loadSlot(b, k)
			if err != nil {
				return err
			}
			if next != nil && old != nil && !delta.Capacity {
				for id, h := range delta.Routes {
					failures := h.Errors
					for ms, n := range h.Counts {
						old.add(id, h.Method, h.Template, ms, n, failures)
						failures = 0
					}
					if !old.Capacity {
						total := old.Routes[id]
						total.mergeBusiness(h)
						total.mergeHTTP(h)
						total.Known += h.Known
						total.Failures += h.Failures
						total.Failed200 += h.Failed200
						for _, sample := range h.Samples {
							total.keepSample(sample)
						}
					}
				}
				delta = old
			}
			data, err := json.Marshal(delta)
			if err != nil || len(data)+sha256.Size > 1<<20 {
				return errJournal
			}
			sum := sha256.Sum256(data)
			if err := b.Put(slotKey(k), append(sum[:], data...)); err != nil {
				return err
			}
		}
		if next != nil && !bytes.Equal(next, previous) {
			return b.Put([]byte("cursor"), next)
		}
		return nil
	})
	s.delta = nil
	return err
}
