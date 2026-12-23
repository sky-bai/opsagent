package main

import (
	"cmp"
	"embed"
	"slices"
)

// 只嵌入这三条教学复盘，不扫描本机资料或用户的记忆库。
//
//go:embed examples/reviews/pool.json examples/reviews/slow-query.json examples/reviews/upstream.json
var loopExamples embed.FS

type loopReview struct {
	review  incidentReview
	signals map[string][]string
}

func (reg *Registry) loopReviews(s Snapshot) ([]loopReview, error) {
	var reviews []loopReview
	for _, file := range []string{"pool", "slow-query", "upstream"} {
		raw, err := loopExamples.ReadFile("examples/reviews/" + file + ".json")
		if err != nil {
			return nil, err
		}
		r, signals, err := reg.parseReview(raw)
		if err != nil {
			return nil, err
		}
		if r.inScope("lab", s.Service, s.Entry, s.Start) {
			reviews = append(reviews, loopReview{r, signals})
		}
	}
	return reviews, nil
}

// 每轮仅按已读异常构造教学向量。先移除冲突或没有可用动作的记录，再保留两条。
func loopSources(reviews []loopReview, h History, allowed []string) []ragSource {
	current := make(map[string][]string, len(h))
	for _, o := range h {
		if !o.Missing {
			current[o.Tool] = o.Signals
		}
	}
	q := symptomVector(current)
	step := replayStep{Observations: h, Decision: Decision{Allowed: allowed}}
	view := vectorView{Current: h, Allowed: allowed}
	for _, item := range reviews {
		score, ok := cosine(q, symptomVector(item.signals))
		if !ok || score < 0.5 {
			continue
		}
		r := item.review
		view.Hits = append(view.Hits, vectorHit{ID: r.ID, Score: score, signals: item.signals, pastCause: r.Cause,
			Evidence: evidenceState(item.signals, h), CheckTool: r.CheckTool, CheckState: checkState(step, r.CheckTool)})
	}
	slices.SortFunc(view.Hits, func(a, b vectorHit) int {
		if c := cmp.Compare(b.Score, a.Score); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	data, _ := augment(view)
	sources := slices.DeleteFunc(data.History, func(s ragSource) bool { return len(s.Options) == 0 })
	return sources[:min(2, len(sources))]
}

// Go 只标注本轮可支持该动作的来源，不声称模型一定采纳了某条历史原因。
func supportingReviews(sources []ragSource, name string) []string {
	var ids []string
	for _, s := range sources {
		if slices.Contains(s.Options, name) {
			ids = append(ids, s.ID)
		}
	}
	return ids
}

type finalReview struct {
	ID    string `json:"incident_id"`
	State string `json:"evidence_state"`
}

// 保留当轮记录，同时按最终证据复核曾出现的来源，避免把早期线索当作当前结论。
func recheckReviews(reviews []loopReview, rounds []loopRound, h History) []finalReview {
	shown := make(map[string]bool)
	for _, r := range rounds {
		for _, s := range r.Sources {
			shown[s.ID] = true
		}
	}
	var checks []finalReview
	for _, item := range reviews {
		if shown[item.review.ID] {
			checks = append(checks, finalReview{item.review.ID, evidenceState(item.signals, h)})
		}
	}
	return checks
}
