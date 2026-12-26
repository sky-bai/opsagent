package app

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"

	bolt "go.etcd.io/bbolt"
)

const historyLimit = 100

var errJournal = errors.New("请使用独立、私有且未被占用的监控历史库，检查文件权限、版本、服务、数据源、业务映射与延迟阈值")

// One writer owns the monitor. Readers obtain a consistent snapshot; once
// published, incidents and their nested evidence are never mutated.
type incidentView struct {
	Demo      bool       `json:"demo"`
	Latest    *incident  `json:"latest,omitempty"`
	Incidents []incident `json:"incidents"`
}

type journal struct {
	mu   sync.RWMutex
	db   *bolt.DB
	view incidentView
}

func openJournal(path, scope string, demo, readOnly bool) (*journal, error) {
	j := &journal{view: incidentView{Demo: demo, Incidents: []incident{}}}
	if path == "" {
		if readOnly {
			return nil, errJournal
		}
		return j, nil
	}
	info, err := os.Lstat(path)
	fresh := os.IsNotExist(err)
	if (!fresh && (err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() == 0)) || (fresh && readOnly) {
		return nil, errJournal
	}
	db, err := bolt.Open(path, 0600, &bolt.Options{Timeout: time.Second, ReadOnly: readOnly})
	if err != nil {
		return nil, errJournal
	}
	j.db = db
	if fresh {
		err = db.Update(func(tx *bolt.Tx) error {
			b, err := tx.CreateBucket([]byte("opsagent.monitor.v1"))
			if err != nil {
				return err
			}
			return b.Put([]byte("scope"), []byte(scope))
		})
	}
	if err == nil {
		err = db.View(func(tx *bolt.Tx) error {
			b := tx.Bucket([]byte("opsagent.monitor.v1"))
			if b == nil {
				return errJournal
			}
			saved := string(b.Get([]byte("scope")))
			if saved == "" || (!readOnly && scope != saved) {
				return errJournal
			}
			j.view.Demo = saved == "demo"
			c := b.Cursor()
			for key, val := c.Last(); key != nil; key, val = c.Prev() {
				if string(key) == "scope" {
					continue
				}
				var e incident
				if len(key) != 8 || len(val) > maxSnapshotBytes || len(j.view.Incidents) >= historyLimit || json.Unmarshal(val, &e) != nil || e.ID == "" || e.At.IsZero() || !servicePattern.MatchString(e.Service) {
					return errJournal
				}
				j.view.Incidents = append(j.view.Incidents, e)
			}
			return nil
		})
	}
	if err != nil {
		_ = db.Close()
		return nil, errJournal
	}
	return j, nil
}

func (j *journal) close() {
	if j.db != nil {
		_ = j.db.Close()
	}
}

func (j *journal) snapshot() incidentView {
	j.mu.RLock()
	defer j.mu.RUnlock()
	return j.view
}

func (j *journal) record(e incident) error {
	v := j.snapshot()
	v.Latest = &e
	if e.Changed {
		if j.db != nil {
			raw, err := json.Marshal(e)
			if err != nil || len(raw) > maxSnapshotBytes {
				return errJournal
			}
			err = j.db.Update(func(tx *bolt.Tx) error {
				b := tx.Bucket([]byte("opsagent.monitor.v1"))
				n, err := b.NextSequence()
				if err != nil {
					return err
				}
				key := func(i uint64) []byte { return binary.BigEndian.AppendUint64(nil, i) }
				if n > historyLimit {
					if err := b.Delete(key(n - historyLimit)); err != nil {
						return err
					}
				}
				return b.Put(key(n), raw)
			})
			if err != nil {
				return errJournal
			}
		}
		v.Incidents = append([]incident{e}, v.Incidents...)
		if len(v.Incidents) > historyLimit {
			v.Incidents = v.Incidents[:historyLimit]
		}
	}
	j.mu.Lock()
	j.view = v
	j.mu.Unlock()
	return nil
}
