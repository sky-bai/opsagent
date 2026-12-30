package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"time"

	"github.com/sky-bai/opsagent/pkg/victorialogs"
)

var errCollectConfig = errors.New("请检查匿名采集配置，来源必须唯一，窗口必须已结束，最多 24 次查询")
var errCollectRead = errors.New("采集不完整、范围不匹配或没有观测，未生成事件输入")
var fleetProfile = regexp.MustCompile("^[A-Z][A-Z0-9_]{0,31}$")

type patternSource struct {
	victorialogs.PatternConfig
	Profile  string `json:"profile"`
	Clusters bool   `json:"clusters,omitempty"`
}

type collectionConfig struct {
	Schema  int             `json:"schema"`
	End     time.Time       `json:"end"`
	Minutes int             `json:"minutes"`
	Windows int             `json:"windows"`
	Sources []patternSource `json:"sources"`
}

type aggregateQuery struct {
	Source string    `json:"source"`
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
	Query  string    `json:"query"`
	ID     string    `json:"id"`
}

type aggregateResponse struct {
	ID       string `json:"id"`
	Complete bool   `json:"complete"`
	Body     string `json:"body"`
}

func readCollection[T any](r io.Reader) (T, error) {
	var v T
	raw, err := io.ReadAll(io.LimitReader(r, (8<<20)+1))
	if err != nil || len(raw) > 8<<20 || decodeLocalDocument(raw, &v, 6, false) != nil {
		return v, errCollectConfig
	}
	return v, nil
}

func (c collectionConfig) plan() ([]aggregateQuery, error) {
	if c.Schema != 1 || len(c.Sources) < 1 || len(c.Sources) > 8 || c.Windows < 1 || c.Windows > 12 || len(c.Sources)*c.Windows > 24 || c.Minutes < 1 || c.Minutes > 60 {
		return nil, errCollectConfig
	}
	seen := map[string]bool{}
	groups := 0
	var plan []aggregateQuery
	interval := time.Duration(c.Minutes) * time.Minute
	for i := range c.Sources {
		s := &c.Sources[i]
		if seen[s.Source] || s.Endpoint != "" || !fleetProfile.MatchString(s.Profile) {
			return nil, errCollectConfig
		}
		seen[s.Source] = true
		n := s.PatternCount()
		if s.Clusters {
			n = s.ClusterCount()
		}
		groups += len(s.Services) * n
		if groups > 1024 {
			return nil, errCollectConfig
		}
		for j := c.Windows - 1; j >= 0; j-- {
			end := c.End.UTC().Add(-time.Duration(j) * interval)
			start := end.Add(-interval)
			query := s.Query
			if s.Clusters {
				query = s.ClusterQuery
			}
			q, err := query(start, end)
			if err != nil {
				return nil, errCollectConfig
			}
			item := aggregateQuery{s.Source, start, end, q, ""}
			key, _ := json.Marshal(item)
			item.ID = fmt.Sprintf("%x", sha256.Sum256(append(append([]byte(s.Profile), 0), key...)))
			plan = append(plan, item)
		}
	}
	return plan, nil
}

// Validate all scopes before the first read and buffer the whole result. A
// failed source cannot be silently turned into a recovery in another stream.
func (c collectionConfig) collect(ctx context.Context, plan []aggregateQuery, imported []aggregateResponse) (investigationFile, error) {
	var empty investigationFile
	if imported != nil && len(imported) != len(plan) {
		return empty, errCollectRead
	}
	grouped := map[[3]string]*episodeSeries{}
	doc := investigationFile{Schema: 1, Minutes: c.Minutes}
	for i, q := range plan {
		if ctx.Err() != nil {
			return empty, ctx.Err()
		}
		s := c.Sources[i/c.Windows]
		var rows []victorialogs.PatternWindow
		var err error
		if imported == nil {
			read := s.Read
			if s.Clusters {
				read = s.ReadClusters
			}
			rows, err = read(ctx, q.Start, q.End)
		} else {
			a := imported[i]
			if a.ID != q.ID || !a.Complete {
				return empty, errCollectRead
			}
			parse := s.Parse
			if s.Clusters {
				parse = s.ParseClusters
			}
			rows, err = parse([]byte(a.Body))
		}
		if err != nil {
			return empty, errCollectRead
		}
		for _, row := range rows {
			for pattern, count := range row.Patterns {
				k := [3]string{row.Source, row.Service, pattern}
				if grouped[k] == nil {
					grouped[k] = &episodeSeries{Service: row.Service, Source: row.Source, Fingerprint: pattern}
				}
				g := grouped[k]
				g.Windows = append(g.Windows, episodePoint{End: q.End, Lines: row.Lines, Labeled: row.Labeled, Errors: count})
			}
		}
	}
	for _, g := range grouped {
		doc.Series = append(doc.Series, *g)
	}
	slices.SortFunc(doc.Series, func(a, b episodeSeries) int {
		return slices.Compare([]string{a.Source, a.Service, a.Fingerprint}, []string{b.Source, b.Service, b.Fingerprint})
	})
	if _, err := doc.prepare(); err != nil {
		return empty, errCollectRead
	}
	return doc, ctx.Err()
}

func collectCLI(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("fleet collect", flag.ContinueOnError)
	var file, responses, mode string
	singleString(fs, &file, "config", "匿名服务与完整窗口配置")
	singleString(fs, &mode, "mode", "plan 仅生成查询计划，read 只读查询，import 校验离线聚合")
	singleString(fs, &responses, "responses", "按计划顺序提供的完整聚合结果，仅 import 使用")
	if err := parseLocal(ctx, fs, args, out); err != nil {
		return err
	}
	if !slices.Contains([]string{"plan", "read", "import"}, mode) || (mode == "import") != (responses != "") {
		return errCollectConfig
	}
	c, err := readExport(file, readCollection[collectionConfig])
	if err != nil {
		return err
	}
	plan, err := c.plan()
	if err != nil {
		return err
	}
	if mode == "plan" {
		return json.NewEncoder(out).Encode(plan)
	}
	if mode == "read" {
		// A profile binds its endpoint and optional token together. Never
		// send credentials to a URL provided by a collection document.
		for i := range c.Sources {
			s := &c.Sources[i]
			prefix := "OPSAGENT_VL_" + s.Profile
			s.Endpoint = os.Getenv(prefix + "_URL")
			s.Token = os.Getenv(prefix + "_TOKEN")
			if s.Validate() != nil {
				return errCollectConfig
			}
		}
	}
	var data []aggregateResponse
	if mode == "import" {
		data, err = readExport(responses, readCollection[[]aggregateResponse])
		if err != nil || len(data) == 0 {
			return errCollectRead
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	d, err := c.collect(ctx, plan, data)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(d)
}
