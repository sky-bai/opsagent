package main

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

// 存人审复盘，不能从 Report.Findings 自动生成。
type incidentReview struct {
	ID           string                    `json:"incident_id"`
	Environment  string                    `json:"environment"`
	Service      string                    `json:"service"`
	Entry        string                    `json:"entry"`
	Status       string                    `json:"status"`
	ReviewedAt   time.Time                 `json:"reviewed_at"`
	ValidUntil   time.Time                 `json:"valid_until"`
	Symptoms     map[string]map[string]int `json:"symptoms"`
	Cause        string                    `json:"confirmed_cause"`
	Verification string                    `json:"verified_by"`
	CheckTool    string                    `json:"check_tool"`
	Check        string                    `json:"check"`
}

// 取证范围由复盘人选定，信号名由项目的工具规则计算。
func (reg *Registry) parseReview(data []byte) (incidentReview, map[string][]string, error) {
	var r incidentReview
	if len(data) > maxSnapshotBytes || strictJSON(data, &r) != nil {
		return r, nil, errors.New("复盘文件应为不超过 64 KiB 的合法复盘 JSON")
	}
	if r.Status != "confirmed" || !alertLabel.MatchString(r.ID) ||
		!alertLabel.MatchString(r.Environment) || !alertLabel.MatchString(r.Service) ||
		!reg.byName[r.Entry].Entry || reg.byName[r.CheckTool].Name == "" || len(r.Symptoms) == 0 ||
		r.ReviewedAt.IsZero() || !r.ValidUntil.After(r.ReviewedAt) {
		return r, nil, errors.New("请核对确认状态、编号、环境、服务、入口、症状、复核工具与有效期")
	}
	for _, field := range []string{r.Cause, r.Verification, r.Check} {
		if strings.TrimSpace(field) == "" || len(field) > 1024 {
			return r, nil, errors.New("历史原因、核实依据和复核方法均须填写，单项不超过 1024 字节")
		}
	}
	s := Snapshot{registry: reg, Signals: r.Symptoms}
	signals := make(map[string][]string)
	for name := range r.Symptoms {
		o, err := s.read(name)
		if err != nil || len(o.Signals) == 0 {
			return r, nil, fmt.Errorf("历史症状 %q 无效或没有异常信号", name)
		}
		signals[name] = o.Signals
	}
	return r, signals, nil
}

var memoryBucket = []byte("opsagent.incidents.v1")

// 独立文件。只读查询不创建空库，拒绝把任务库当成记忆库。
func openMemory(path string, readOnly bool) (*bolt.DB, error) {
	if readOnly {
		if _, err := os.Stat(path); err != nil {
			return nil, err
		}
	} else if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	return bolt.Open(path, 0600, &bolt.Options{ReadOnly: readOnly, Timeout: time.Second})
}

func (reg *Registry) saveReview(path string, input io.Reader) (string, error) {
	raw, err := io.ReadAll(io.LimitReader(input, maxSnapshotBytes+1))
	if err != nil {
		return "", err
	}
	r, _, err := reg.parseReview(raw)
	if err != nil {
		return "", err
	}
	db, err := openMemory(path, false)
	if err != nil {
		return "", err
	}
	defer db.Close()
	err = db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(memoryBucket)
		if b == nil {
			if k, _ := tx.Cursor().First(); k != nil {
				return errors.New("文件不是 OpsAgent 记忆库")
			}
			var e error
			b, e = tx.CreateBucket(memoryBucket)
			if e != nil {
				return e
			}
		}
		key := []byte(r.ID)
		if old := b.Get(key); old != nil {
			if bytes.Equal(old, raw) {
				return nil
			}
			return errors.New("事故编号已存在且内容不同，拒绝覆盖")
		}
		return b.Put(key, raw)
	})
	return r.ID, err
}

type historicalLead struct {
	ID               string              `json:"incident_id"`
	ReviewedAt       time.Time           `json:"reviewed_at"`
	Matched          map[string][]string `json:"matched_signals"`
	PastCause        string              `json:"past_cause"`
	PastVerification string              `json:"past_verification"`
	CheckTool        string              `json:"check_tool"`
	CheckState       string              `json:"check_state"`
	Check            string              `json:"check"`
}

func (r incidentReview) inScope(env, service, entry string, at time.Time) bool {
	return r.Environment == env && r.Service == service && r.Entry == entry &&
		r.ReviewedAt.Before(at) && at.Before(r.ValidUntil)
}

// 只要有工具成功读取但未出现某个旧信号，就不能把整组标为待查。
func evidenceState(signals map[string][]string, h History) string {
	state := "matched"
	for tool, labels := range signals {
		if o := h.get(tool); o.Tool == "" || o.Missing {
			state = "pending"
			continue
		}
		for _, label := range labels {
			if !h.has(tool, label) {
				return "not_observed"
			}
		}
	}
	return state
}

func (r incidentReview) matches(env, service, entry string, at time.Time, signals map[string][]string, h History) bool {
	return r.inScope(env, service, entry, at) && evidenceState(signals, h) == "matched"
}

// 两种检索都先遍历完整的本地复盘库。数量限制在各自排序之后生效。
func (reg *Registry) visitReviews(path string, visit func(incidentReview, map[string][]string)) error {
	db, err := openMemory(path, true)
	if err != nil {
		return err
	}
	defer db.Close()
	return db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(memoryBucket)
		if b == nil {
			return errors.New("文件不是 OpsAgent 记忆库")
		}
		return b.ForEach(func(k, v []byte) error {
			r, signals, err := reg.parseReview(v)
			if err != nil || r.ID != string(k) {
				return errors.New("复盘记录校验失败")
			}
			visit(r, signals)
			return nil
		})
	})
}

func checkState(step replayStep, tool string) string {
	state := "not_allowed"
	if o := step.Observations.get(tool); o.Tool != "" {
		state = "already_read"
		if o.Missing {
			state = "missing"
		}
	} else if slices.Contains(step.Allowed, tool) {
		state = "available"
	}
	return state
}

func (reg *Registry) recall(path, env, service, entry string, at time.Time, step replayStep) ([]historicalLead, error) {
	hits := []historicalLead{}
	err := reg.visitReviews(path, func(r incidentReview, signals map[string][]string) {
		if !r.matches(env, service, entry, at, signals, step.Observations) {
			return
		}
		state := checkState(step, r.CheckTool)
		hits = append(hits, historicalLead{
			ID: r.ID, ReviewedAt: r.ReviewedAt, Matched: signals,
			PastCause: r.Cause, PastVerification: r.Verification,
			CheckTool: r.CheckTool, CheckState: state, Check: r.Check,
		})
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(hits, func(a, b historicalLead) int {
		if c := b.ReviewedAt.Compare(a.ReviewedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return hits[:min(3, len(hits))], nil
}
