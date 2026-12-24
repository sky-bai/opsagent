// Package config resolves the collect command's non-secret settings.
package config

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

const maxBytes = 16 << 10

// Collection contains only validated settings. The application resolves the
// case against its embedded catalog and fills the omitted window from it.
type Collection struct {
	Provider      string
	Case          string
	WindowMinutes int
	Timeout       time.Duration
	Sources       map[string]string
}

var defaults = map[string]string{
	"provider": "http", "case": "slow", "window_minutes": "", "timeout": "1s",
}

// Resolve keeps absence distinct from an explicit empty value. Structure is
// checked on input and values are validated after applying all overrides.
func Resolve(path string, lookup func(string) (string, bool), flags map[string]string) (Collection, error) {
	var file map[string]string
	if path != "" {
		var err error
		file, err = readFile(path)
		if err != nil {
			return Collection{}, err
		}
	}
	values := make(map[string]string)
	sources := make(map[string]string)
	for key, fallback := range defaults {
		value, source := fallback, "default"
		if s, ok := file[key]; ok {
			value, source = s, "yaml"
		}
		if s, ok := lookup("OPSAGENT_COLLECT_" + strings.ToUpper(key)); ok {
			value, source = s, "env"
		}
		if s, ok := flags[key]; ok {
			value, source = s, "flag"
		}
		values[key], sources[key] = value, source
	}
	cfg := Collection{Provider: values["provider"], Case: values["case"], Sources: sources}
	if cfg.Provider != "http" && cfg.Provider != "memory" {
		return Collection{}, errors.New("collection.provider 必须为 http 或 memory")
	}
	if cfg.Case == "" {
		return Collection{}, errors.New("collection.case 不能为空")
	}
	if sources["window_minutes"] == "default" {
		sources["window_minutes"] = "case"
	} else {
		n, err := strconv.Atoi(values["window_minutes"])
		if err != nil || n < 1 || n > 1440 || strconv.Itoa(n) != values["window_minutes"] {
			return Collection{}, errors.New("collection.window_minutes 必须为 1 到 1440 的十进制整数")
		}
		cfg.WindowMinutes = n
	}
	d, err := time.ParseDuration(values["timeout"])
	if err != nil || d < time.Millisecond || d > time.Minute {
		return Collection{}, errors.New("collection.timeout 必须为 1ms 到 1m 的时长，例如 2s")
	}
	cfg.Timeout = d
	return cfg, nil
}

var errYAML = errors.New("配置文件需为单个 YAML 文档，仅支持 collection 下的 provider、case、window_minutes、timeout")

func readFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("无法打开采集配置文件")
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || len(raw) > maxBytes {
		return nil, errors.New("采集配置读取失败或超过 16 KiB")
	}
	return parse(raw)
}

// Inspect nodes before conversion so aliases, nulls and repeated keys cannot
// silently change the configuration. Never forward parser text or input paths.
func parse(raw []byte) (map[string]string, error) {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var doc yaml.Node
	if dec.Decode(&doc) != nil || len(doc.Content) != 1 || dec.Decode(new(yaml.Node)) != io.EOF {
		return nil, errYAML
	}
	root := doc.Content[0]
	if !plain(root, yaml.MappingNode) || len(root.Content) != 2 {
		return nil, errYAML
	}
	key, group := root.Content[0], root.Content[1]
	if !plain(key, yaml.ScalarNode) || key.Value != "collection" || !plain(group, yaml.MappingNode) || len(group.Content) == 0 {
		return nil, errYAML
	}
	out := make(map[string]string)
	for i := 0; i < len(group.Content); i += 2 {
		k, v := group.Content[i], group.Content[i+1]
		_, known := defaults[k.Value]
		_, repeated := out[k.Value]
		if !known || repeated || !plain(k, yaml.ScalarNode) || !plain(v, yaml.ScalarNode) {
			return nil, errYAML
		}
		if v.ShortTag() != "!!str" && !(k.Value == "window_minutes" && v.ShortTag() == "!!int") {
			return nil, errYAML
		}
		out[k.Value] = v.Value
	}
	return out, nil
}

func plain(n *yaml.Node, kind yaml.Kind) bool {
	return n.Kind == kind && n.Anchor == "" && n.Style&yaml.TaggedStyle == 0
}
