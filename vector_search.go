package main

import (
	"cmp"
	"errors"
	"math"
	"slices"
	"time"
)

// 教学坐标依次表示连接池等待、慢 SQL 增多和上游错误。不能编码任意文本。
type demoVector [3]float64

type demoQuery struct {
	Text   string     `json:"text"`
	Vector demoVector `json:"vector"`
}

var demoQueries = map[string]demoQuery{
	"wait":     {"订单请求卡在从池里借连接，执行 SQL 前就已经很慢", demoVector{1, 0.1, 0}},
	"upstream": {"调用外部服务时建立连接超时", demoVector{0, 0, 1}},
	"timeout":  {"连接超时了", demoVector{1, 0, 1}},
}

// 同一方向的多个信号只记一次。已确认的原因和复核建议不参与打分。
func symptomVector(signals map[string][]string) demoVector {
	var v demoVector
	if slices.Contains(signals["logs"], "等待连接超时") || slices.Contains(signals["db"], "连接池等待") {
		v[0] = 1
	}
	if slices.Contains(signals["sql"], "慢 SQL 增多") {
		v[1] = 1
	}
	if slices.Contains(signals["logs"], "上游请求报错") {
		v[2] = 1
	}
	return v
}

func cosine(a, b [3]float64) (float64, bool) {
	var dot, aa, bb float64
	for i := range a {
		dot += a[i] * b[i]
		aa += a[i] * a[i]
		bb += b[i] * b[i]
	}
	if aa == 0 || bb == 0 {
		return 0, false
	}
	score := dot / math.Sqrt(aa*bb)
	if math.IsNaN(score) || math.IsInf(score, 0) {
		return 0, false
	}
	return max(-1, min(1, score)), true
}

type searchOptions struct {
	query    string
	minScore float64
	top      int
}

type vectorHit struct {
	// 与打分取自同一条已校验记录，原有 search 输出不暴露复盘正文。
	signals    map[string][]string
	pastCause  string
	ID         string     `json:"incident_id"`
	Vector     demoVector `json:"vector"`
	Score      float64    `json:"score"`
	Evidence   string     `json:"evidence_state"`
	CheckTool  string     `json:"check_tool"`
	CheckState string     `json:"check_state"`
}

type vectorView struct {
	Environment string      `json:"environment"`
	Service     string      `json:"service"`
	AsOf        time.Time   `json:"as_of"`
	Space       string      `json:"space"`
	Query       demoQuery   `json:"query"`
	Current     History     `json:"current_observations"`
	Allowed     []string    `json:"allowed"`
	Hits        []vectorHit `json:"candidates"`
}

func (reg *Registry) search(path, env string, s Snapshot, step replayStep, opts searchOptions) (vectorView, error) {
	query, ok := demoQueries[opts.query]
	if !ok || !(opts.minScore >= 0 && opts.minScore <= 1) || opts.top < 1 || opts.top > 3 {
		return vectorView{}, errors.New("请指定 -query wait|upstream|timeout，-min-score 须在 0 到 1，-top 须在 1 到 3")
	}
	hits := []vectorHit{}
	err := reg.visitReviews(path, func(r incidentReview, signals map[string][]string) {
		if !r.inScope(env, s.Service, s.Entry, s.Start) {
			return
		}
		v := symptomVector(signals)
		score, ok := cosine(query.Vector, v)
		if !ok || score < opts.minScore {
			return
		}
		hits = append(hits, vectorHit{
			signals: signals, pastCause: r.Cause,
			ID: r.ID, Vector: v, Score: score, Evidence: evidenceState(signals, step.Observations),
			CheckTool: r.CheckTool, CheckState: checkState(step, r.CheckTool),
		})
	})
	if err != nil {
		return vectorView{}, err
	}
	slices.SortFunc(hits, func(a, b vectorHit) int {
		if c := cmp.Compare(b.Score, a.Score); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return vectorView{Environment: env, Service: s.Service, AsOf: s.Start, Space: "manual-demo-v1",
		Query: query, Current: step.Observations, Allowed: step.Allowed, Hits: hits[:min(opts.top, len(hits))]}, nil
}
