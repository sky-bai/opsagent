package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	bolt "go.etcd.io/bbolt"
)

const reportRetention = 24 * time.Hour

var (
	taskBucket          = []byte("opsagent.tasks.v1")
	errStoreUnavailable = errors.New("任务存储不可用")
)

// 持久化业务数据。锁、channel、方法值和上下文都由新进程重新创建。
type storedTask struct {
	taskView
	Environment string    `json:"environment"`
	Rule        string    `json:"rule"`
	Digest      string    `json:"digest"`
	Input       *Snapshot `json:"snapshot,omitempty"`
	Finished    time.Time `json:"finished"`
}

type taskStore struct {
	db          *bolt.DB
	nextCleanup time.Time // 启动后只有持有 alertHandler.mu 的写入者更新此值
}

func openTaskStore(path string) (*taskStore, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	db, err := bolt.Open(path, 0600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return nil, fmt.Errorf("打开任务库失败，请检查路径和是否已有服务占用: %w", err)
	}
	return &taskStore{db: db}, nil
}

func decodeTask(id, data []byte) (storedTask, error) {
	var rec storedTask
	if err := json.Unmarshal(data, &rec); err != nil {
		return rec, err
	}
	raw, err := hex.DecodeString(rec.ID)
	if err != nil || len(raw) != 16 || rec.ID != string(id) || !alertLabel.MatchString(rec.Environment) || !alertLabel.MatchString(rec.Rule) {
		return rec, errors.New("无效的任务标识")
	}
	if rec.Attempts < 0 || rec.Attempts > maxAttempts || (rec.State == retryWait) != (rec.NextRetryAt != nil) {
		return rec, errors.New("重试状态无效")
	}
	if rec.State == retryWait {
		if rec.Attempts == 0 || rec.Attempts >= maxAttempts || rec.NextRetryAt.IsZero() {
			return rec, errors.New("重试计划无效")
		}
		switch rec.LastError {
		case "rate_limited", "diagnosis_timeout", "dependency_unavailable":
		default:
			return rec, errors.New("不可重试的错误类型")
		}
	}
	switch rec.State {
	case queued, running, retryWait:
		if rec.Input != nil && rec.Finished.IsZero() && rec.Report == nil && rec.Error == "" {
			return rec, nil
		}
	case succeeded, partial:
		if rec.Report == nil || (rec.State == partial) != (len(rec.Report.Unavailable) > 0) {
			return rec, errors.New("任务状态与工具缺口不匹配")
		}
		if rec.Input == nil && !rec.Finished.IsZero() && rec.Error == "" {
			rec.NeedsReview = rec.State == partial
			return rec, nil
		}
	case failed:
		// 兼容旧记录，历史查询与热索引返回相同的复核标记。
		rec.NeedsReview = rec.Error != "shutdown" && rec.Error != "storage_error"
		if rec.Input == nil && !rec.Finished.IsZero() && rec.Report == nil && rec.Error != "" {
			return rec, nil
		}
	}
	return rec, errors.New("任务状态与内容不匹配")
}

// 每次提交只覆盖一个任务。终态与结果一起提交，终态不再保留原始快照。
func (s *taskStore) save(job *alertTask, now time.Time) error {
	rec := storedTask{
		taskView:    job.view(),
		Environment: job.key.environment,
		Rule:        job.key.rule,
		Digest:      hex.EncodeToString(job.key.snapshot[:]),
	}
	if job.state == queued || job.state == running || job.state == retryWait {
		rec.Input = &job.snapshot
	} else {
		rec.Finished = now
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	cleanup := !now.Before(s.nextCleanup)
	err = s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(taskBucket)
		if cleanup {
			if err := scanTasks(b, now, nil); err != nil {
				return err
			}
		}
		return b.Put([]byte(job.id), data)
	})
	if err == nil && cleanup {
		s.nextCleanup = now.Add(time.Hour)
	}
	return err
}

// 遍历期间先收集要删除的键，避免修改游标正在遍历的数据。
func scanTasks(b *bolt.Bucket, now time.Time, visit func(storedTask) error) error {
	var expired []string
	err := b.ForEach(func(k, v []byte) error {
		rec, err := decodeTask(k, v)
		if err != nil {
			return fmt.Errorf("无法恢复任务 %q: %w", k, err)
		}
		if !rec.Finished.IsZero() && !now.Before(rec.Finished.Add(reportRetention)) {
			expired = append(expired, rec.ID)
			return nil
		}
		if visit != nil {
			return visit(rec)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, id := range expired {
		if err := b.Delete([]byte(id)); err != nil {
			return err
		}
	}
	return nil
}

// 先校验所有记录，恢复两个索引，再启动工作协程。无效记录使启动失败。
func (s *taskStore) restore(a *alertHandler) ([]*alertTask, error) {
	now := a.now()
	var pending []*alertTask
	err := s.db.Update(func(tx *bolt.Tx) error {
		if tx.Bucket(taskBucket) == nil {
			if k, _ := tx.Cursor().First(); k != nil {
				return errors.New("文件不是支持的 OpsAgent 任务库")
			}
			if _, err := tx.CreateBucket(taskBucket); err != nil {
				return err
			}
		}
		return scanTasks(tx.Bucket(taskBucket), now, func(rec storedTask) error {
			if !rec.Finished.IsZero() && !now.Before(rec.Finished.Add(alertTTL)) {
				return nil
			}
			key := alertKey{environment: rec.Environment, rule: rec.Rule}
			digest, err := hex.DecodeString(rec.Digest)
			if err != nil || len(digest) != len(key.snapshot) {
				return errors.New("快照摘要格式错误")
			}
			copy(key.snapshot[:], digest)
			job := &alertTask{blockedTool: rec.BlockedTool, attempts: rec.Attempts, lastError: rec.LastError, nextRetryAt: rec.NextRetryAt,
				id: rec.ID, key: key, state: rec.State, done: make(chan struct{}), report: rec.Report, failure: rec.Error}
			if rec.Input != nil {
				// 旧进程的 running 也要重投。重新绑定当前注册中心并复用快照校验。
				data, err := json.Marshal(rec.Input)
				if err != nil {
					return err
				}
				snap, err := a.reg.load(bytes.NewReader(data))
				if err != nil {
					return fmt.Errorf("任务 %s 的快照不兼容: %w", rec.ID, err)
				}
				expected, err := makeAlertKey(rec.Environment, rec.Rule, snap)
				if err != nil || expected != key {
					return errors.New("任务快照与去重键不匹配")
				}
				job.snapshot = snap
				if rec.State == retryWait {
					a.waiting[job] = struct{}{}
				} else {
					// 第十三课的 running 没有 attempts，保守按已领取一次处理。
					if rec.State == running && job.attempts == 0 {
						job.attempts = 1
					}
					job.state = queued
					pending = append(pending, job)
				}
			} else {
				job.expires = rec.Finished.Add(alertTTL)
				close(job.done)
			}
			if job.state != failed && job.state != partial {
				if a.records[key] != nil {
					return errors.New("任务库存在冲突的去重键")
				}
				a.records[key] = job
			}
			a.tasks[job.id] = job
			if len(a.tasks) > maxAlertKeys || len(pending)+len(a.waiting) > maxActiveAlerts+queueCapacity {
				return errors.New("恢复任务超出当前工作池容量")
			}
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	s.nextCleanup = now.Add(time.Hour)
	return pending, nil
}

// 热索引过期后仍可按 ID 读取历史结果，读取不延长去重期。
func (s *taskStore) history(id string, now time.Time) (taskView, bool, error) {
	var view taskView
	err := s.db.View(func(tx *bolt.Tx) error {
		data := tx.Bucket(taskBucket).Get([]byte(id))
		if data == nil {
			return nil
		}
		rec, err := decodeTask([]byte(id), data)
		if err != nil {
			return err
		}
		if !rec.Finished.IsZero() && now.Before(rec.Finished.Add(reportRetention)) {
			view = rec.taskView
		}
		return nil
	})
	return view, view.ID != "", err
}
