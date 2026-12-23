package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

func openLab(t *testing.T, reg *Registry, path string, now func() time.Time) *apiHandler {
	t.Helper()
	h, err := reg.persistentHandler(path, now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopLab(t, h) })
	return h
}

func stopLab(t *testing.T, h *apiHandler) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := h.alerts.shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}

// 子进程只跑本测试，由父进程持有并终止。第一份订单正常完成，其余卡在入口工具。
func TestPersistenceCrash(t *testing.T) {
	const childDB = "OPSAGENT_TEST_CHILD_DB"
	if path := os.Getenv(childDB); path != "" {
		var calls atomic.Int32
		reg := instrumentAPI(func() {
			if calls.Add(1) > 1 {
				select {}
			}
		})
		if err := reg.cli(context.Background(), []string{"-serve", "-port", "0", "-db", path}, os.Stdout); err != nil {
			t.Fatal(err)
		}
		return
	}
	path := filepath.Join(t.TempDir(), "demo.db")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestPersistenceCrash$")
	cmd.Env = append(os.Environ(), childDB+"="+path)
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			_ = cmd.Wait()
		}
	}()
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	base := strings.TrimPrefix(strings.TrimSpace(line), "OpsAgent ")
	if !strings.HasPrefix(base, "http://127.0.0.1:") {
		t.Fatal(line)
	}
	client := &http.Client{Timeout: 4 * time.Second}
	defer client.CloseIdleConnections()
	raw := slowBody(t)
	submit := func(name string, status int) string {
		t.Helper()
		req, err := http.NewRequest("POST", base+"/v1/alerts/async", strings.NewReader(strings.Replace(raw, "orders-api", name, 1)))
		if err != nil {
			t.Fatal(err)
		}
		req.Header = alertRequest("", name).Header
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != status {
			t.Fatal(name, res.StatusCode)
		}
		if status == 503 {
			return ""
		}
		var r taskReceipt
		if err := json.NewDecoder(res.Body).Decode(&r); err != nil || r.Duplicate || r.TaskID == "" {
			t.Fatal(err, r)
		}
		return r.TaskID
	}
	read := func(id, state string) taskView {
		t.Helper()
		for {
			res, err := client.Get(base + "/v1/tasks/" + id)
			if err != nil {
				t.Fatal(err)
			}
			var v taskView
			err = json.NewDecoder(res.Body).Decode(&v)
			res.Body.Close()
			if err != nil || res.StatusCode != 200 || v.ID != id || v.State == failed {
				t.Fatal(err, res.StatusCode, v)
			}
			if v.State == state {
				return v
			}
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(time.Millisecond):
			}
		}
	}
	first := submit("orders-api", 202)
	before := read(first, succeeded)
	jobs := map[string]string{}
	for i := 0; i < maxActiveAlerts+queueCapacity; i++ {
		name := fmt.Sprintf("orders-%02d", i)
		id := submit(name, 202)
		jobs[id] = name
		if i < maxActiveAlerts {
			read(id, running)
		} else {
			read(id, queued)
		}
	}
	submit("overflow", 503)
	t.Log("中断前已核对 1 个 succeeded、8 个 running、32 个 queued，另 1 条返回 503")
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("预期子进程异常退出")
	}
	var runs atomic.Int32
	h := openLab(t, countEntries(&runs), path, time.Now)
	after := taskStatus(t, h, first, succeeded)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("终态报告发生变化")
	}
	for id, name := range jobs {
		waitTask(t, h.alerts, id)
		got := taskStatus(t, h, id, succeeded)
		if got.Report.Service != name {
			t.Fatal(id, name, got.Report.Service)
		}
	}
	if runs.Load() != int32(len(jobs)) || len(h.alerts.tasks) != len(jobs)+1 {
		t.Fatal(runs.Load(), len(h.alerts.tasks))
	}
	if got := receipt(t, asyncAlert(h, raw, "replay"), 200, true); got.TaskID != first {
		t.Fatal("丢失成功任务的去重关系")
	}
	t.Logf("重新打开原库，%d 条未完成任务沿用原 ID 成功，已完成报告一致，拒绝的任务未恢复", runs.Load())
}

func TestPersistenceRetention(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "tasks.db")
	start := time.Date(2026, 1, 8, 10, 0, 0, 0, time.UTC)
	now := start
	clock := func() time.Time { return now }
	h := openLab(t, builtins, path, clock)
	raw := slowBody(t)
	first := receipt(t, asyncAlert(h, raw, "one"), 202, false).TaskID
	waitTask(t, h.alerts, first)
	stopLab(t, h)
	now = start.Add(59 * time.Second)
	h = openLab(t, builtins, path, clock)
	if got := receipt(t, asyncAlert(h, raw, "two"), 200, true); got.TaskID != first {
		t.Fatal(got)
	}
	now = start.Add(alertTTL)
	second := receipt(t, asyncAlert(h, raw, "three"), 202, false).TaskID
	if second == first {
		t.Fatal("重启错误地延长了去重期")
	}
	waitTask(t, h.alerts, second)
	stopLab(t, h)
	now = start.Add(23 * time.Hour)
	h = openLab(t, builtins, path, clock)
	taskStatus(t, h, first, succeeded)
	now = start.Add(reportRetention)
	notFound := func() {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/v1/tasks/"+first, nil))
		if w.Code != 404 {
			t.Fatal(w.Code, w.Body)
		}
	}
	notFound()
	taskStatus(t, h, second, succeeded)
	stopLab(t, h)
	h = openLab(t, builtins, path, clock)
	notFound()
	if err := h.alerts.store.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(taskBucket)
		if b.Get([]byte(first)) != nil || b.Get([]byte(second)) == nil {
			return fmt.Errorf("过期回收范围不正确")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	t.Log("模拟时钟：59 秒复用，60 秒新建，23 小时原报告可查，24 小时原 ID 返回 404")
}

func TestPersistenceFailedTask(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	raw := slowBody(t)
	h := openLab(t, instrumentAPI(func() { panic("模拟失败") }), path, time.Now)
	id := receipt(t, asyncAlert(h, raw, "failure"), 202, false).TaskID
	waitTask(t, h.alerts, id)
	stopLab(t, h)
	h = openLab(t, builtins, path, time.Now)
	if v := taskStatus(t, h, id, failed); v.Error != "diagnosis_failed" {
		t.Fatal(v)
	}
	retry := receipt(t, asyncAlert(h, raw, "retry"), 202, false)
	waitTask(t, h.alerts, retry.TaskID)
	taskStatus(t, h, retry.TaskID, succeeded)
	stopLab(t, h)
	h = openLab(t, builtins, path, time.Now)
	taskStatus(t, h, id, failed)
	if got := receipt(t, asyncAlert(h, raw, "retry-again"), 200, true); got.TaskID != retry.TaskID {
		t.Fatal(got)
	}
}

func TestPersistenceWriteFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	h := openLab(t, builtins, path, time.Now)
	if err := h.alerts.store.db.Close(); err != nil {
		t.Fatal(err)
	}
	w := asyncAlert(h, slowBody(t), "fail")
	if w.Code != 503 || w.Header().Get("Location") != "" || len(h.alerts.tasks) != 0 || !strings.Contains(w.Body.String(), "storage_unavailable") {
		t.Fatal(w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/healthz", nil))
	if w.Code != 503 {
		t.Fatal(w.Code)
	}
	t.Log("写入失败返回 503，没有任务 ID，也没有创建内存任务")
}

func TestPersistenceInvalid(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	h := openLab(t, builtins, path, time.Now)
	if err := h.alerts.store.db.Update(func(tx *bolt.Tx) error { return tx.Bucket(taskBucket).Put([]byte("invalid"), []byte("{}")) }); err != nil {
		t.Fatal(err)
	}
	stopLab(t, h)
	if api, err := builtins.persistentHandler(path, time.Now); err == nil {
		stopLab(t, api)
		t.Fatal("损坏的记录应阻止启动")
	}
	for _, args := range [][]string{{"-db", path}, {"-serve", "-db", ""}, {"-serve", "-db", path, "-file", "a"}} {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := cli(ctx, args, new(bytes.Buffer)); err == nil {
			t.Fatal(args)
		}
	}
}

// 模拟工具已开始、写终态前数据库不可用。不能把尚未落盘的结果当作成功返回。
func TestPersistenceCommitBoundary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	raw := slowBody(t)
	entered := make(chan struct{})
	resume := make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	h := openLab(t, instrumentAPI(func() { close(entered); <-resume }), path, time.Now)
	id := receipt(t, asyncAlert(h, raw, "accepted"), 202, false).TaskID
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("没有开始执行")
	}
	if err := h.alerts.store.db.Close(); err != nil {
		t.Fatal(err)
	}
	release()
	waitTask(t, h.alerts, id)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/v1/tasks/"+id, nil))
	if w.Code != 503 || strings.Contains(w.Body.String(), "succeeded") {
		t.Fatal(w.Code, w.Body)
	}
	if asyncAlert(h, raw, "no-new-work").Code != 503 {
		t.Fatal("写库失败时应暂停接收")
	}
	stopLab(t, h)
	var runs atomic.Int32
	h = openLab(t, countEntries(&runs), path, time.Now)
	waitTask(t, h.alerts, id)
	taskStatus(t, h, id, succeeded)
	if runs.Load() != 1 {
		t.Fatal(runs.Load())
	}
	t.Log("提交结果失败，查询返回 503。重开任务库后按原 ID 重新排查并保存报告")
}

// 已提交但未进通道的窗口不能仅靠关停时导出内存来覆盖。
func TestPersistenceBeforePublish(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	h := openLab(t, builtins, path, time.Now)
	s := sample(t, "slow")
	k, err := makeAlertKey("lab", "api-slow", s)
	if err != nil {
		t.Fatal(err)
	}
	j := &alertTask{id: strings.Repeat("1", 32), state: queued, key: k, snapshot: s}
	if err := h.alerts.store.save(j, time.Now()); err != nil {
		t.Fatal(err)
	}
	stopLab(t, h)
	h = openLab(t, builtins, path, time.Now)
	waitTask(t, h.alerts, j.id)
	taskStatus(t, h, j.id, succeeded)
	if got := receipt(t, asyncAlert(h, slowBody(t), "redelivered"), 200, true); got.TaskID != j.id {
		t.Fatal(got)
	}
}
