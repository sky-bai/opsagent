package main

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"strings"
	"time"
)

// 仅打包仓库的虚构样例，防止意外嵌入其他本地快照。
//
//go:embed examples/slow.json examples/errors.json examples/mq.json examples/network.json examples/quiet.json examples/missing.json examples/redis.json
//go:embed examples/mysql-pool.json examples/mysql-lock.json
//go:embed examples/linux-disk.json examples/linux-net.json
var examples embed.FS

// 一个快照对应一个服务的两个相邻、等长窗口。可选指标组必须整组提供。
type Snapshot struct {
	registry *Registry
	Service  string                    `json:"service"`
	Start    time.Time                 `json:"start"`
	Minutes  int                       `json:"minutes"`
	Entry    string                    `json:"entry"`
	Signals  map[string]map[string]int `json:"signals"`
}

func cases() []string {
	files, _ := fs.Glob(examples, "examples/*.json")
	for i, f := range files {
		files[i] = strings.TrimSuffix(strings.TrimPrefix(f, "examples/"), ".json")
	}
	return files
}

func example(name string) (Snapshot, error) { return builtins.example(name) }

func (reg *Registry) example(name string) (Snapshot, error) {
	if !regexp.MustCompile(`^[a-z-]+$`).MatchString(name) {
		return Snapshot{}, errors.New("无效场景名")
	}
	b, err := examples.ReadFile("examples/" + name + ".json")
	if err != nil {
		return Snapshot{}, fmt.Errorf("没有该场景，可选 %s", strings.Join(cases(), ", "))
	}
	return reg.load(bytes.NewReader(b))
}

func strictJSON(b []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := checkValue(json.NewDecoder(bytes.NewReader(b)), 0); err != nil {
		return err
	}
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return errors.New("只允许一个 JSON 对象")
	}
	return nil
}

var servicePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)

const maxSnapshotBytes = 64 << 10

var errSnapshotTooLarge = errors.New("快照超过 64 KiB")

func load(r io.Reader) (Snapshot, error) {
	return builtins.load(r)
}

func (reg *Registry) load(r io.Reader) (Snapshot, error) {
	s := Snapshot{registry: reg}
	b, err := io.ReadAll(io.LimitReader(r, maxSnapshotBytes+1))
	if err != nil {
		return s, err
	}
	if len(b) > maxSnapshotBytes {
		return s, errSnapshotTooLarge
	}
	if err := strictJSON(b, &s); err != nil {
		return s, err
	}
	if !servicePattern.MatchString(s.Service) || s.Start.IsZero() || s.Minutes < 1 || s.Minutes > 1440 || s.Signals == nil {
		return s, errors.New("请检查服务名、带时区的开始时间、窗口分钟数和 signals")
	}
	if !reg.byName[s.Entry].Entry {
		return s, fmt.Errorf("entry 只支持 %s", strings.Join(reg.entries(), "、"))
	}
	for name, v := range s.Signals {
		tool, ok := reg.byName[name]
		if !ok {
			return s, fmt.Errorf("未知或不完整的指标组 %q", name)
		}
		if err := tool.validate(v); err != nil {
			return s, err
		}
	}
	return s, nil
}

// 只接受浅层对象与字符串、数字。避免 null 被当作零和同名字段被静默覆盖。
func checkValue(d *json.Decoder, depth int) error {
	if depth > 3 {
		return errors.New("JSON 嵌套过深")
	}
	token, err := d.Token()
	if err != nil {
		return err
	}
	if token != json.Delim('{') {
		switch token.(type) {
		case string, float64:
			return nil
		}
		return errors.New("仅接受对象、字符串和数字，缺少数据请省略整个指标组")
	}
	keys := map[string]bool{}
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return err
		}
		k, ok := t.(string)
		if !ok || k != strings.ToLower(k) || keys[k] {
			return errors.New("字段名需小写且不能重复")
		}
		keys[k] = true
		if err := checkValue(d, depth+1); err != nil {
			return err
		}
	}
	_, err = d.Token()
	return err
}
