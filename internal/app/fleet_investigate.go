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
	"path/filepath"
	"slices"
	"time"
)

var errInvestigationInput = errors.New("请核对事件输入、匿名指纹、证据窗口与人工标注，文件上限 8 MiB")
var errInvestigationState = errors.New("请指定独立的已有私有目录，检查权限或调查记录")

type investigationFile struct {
	Schema  int             `json:"schema"`
	Minutes int             `json:"minutes"`
	Series  []episodeSeries `json:"series"`
	Cases   []caseInput     `json:"cases,omitempty"`
}

type caseInput struct {
	Service     string        `json:"service"`
	Source      string        `json:"source"`
	Fingerprint string        `json:"fingerprint"`
	Start       time.Time     `json:"start"`
	End         time.Time     `json:"end"`
	Evidence    blastEvidence `json:"evidence"`
	Feedback    caseFeedback  `json:"feedback,omitempty"`
}

type caseFeedback struct {
	Alert          string `json:"alert,omitempty"`
	Advice         string `json:"advice,omitempty"`
	ConfirmedCause string `json:"confirmed_cause,omitempty"`
}

func (f caseFeedback) valid() bool {
	return slices.Contains([]string{"", "actionable", "false_positive"}, f.Alert) &&
		slices.Contains([]string{"", "accepted", "rejected"}, f.Advice) &&
		slices.Contains([]string{"", "dependency", "capacity", "configuration", "deployment", "client", "application"}, f.ConfirmedCause) &&
		!(f.Alert == "false_positive" && f.ConfirmedCause != "")
}

type investigationResult struct {
	probe         *caseProbe
	Probe         *probeSummary   `json:"probe,omitempty"`
	ElapsedMS     *int64          `json:"investigation_ms"`
	ID            string          `json:"id"`
	Episode       caseEpisode     `json:"episode"`
	Impact        blastReport     `json:"impact"`
	Investigation toolRun         `json:"investigation"`
	Feedback      caseFeedback    `json:"feedback"`
	Postmortem    *casePostmortem `json:"postmortem,omitempty"`
}

type investigationReport struct {
	windows   map[time.Time][]caseAction
	Minutes   int                   `json:"minutes"`
	End       time.Time             `json:"end"`
	Cases     []investigationResult `json:"cases"`
	Decisions []caseDecision        `json:"decisions"`
	Quality   investigationQuality  `json:"quality"`
	Delivery  *fleetNotice          `json:"delivery,omitempty"`
}

// The first observation and cadence identify an occurrence, even after
// subsequent windows arrive. Never use an input-controlled path component.
func investigationCaseID(service, source, pattern string, start time.Time, minutes int) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("%s/%s/%s/%d/%d", service, source, pattern, start.Unix(), minutes)))
	return fmt.Sprintf("%x", h[:16])
}

func readInvestigation(src io.Reader) (investigationFile, error) {
	var d investigationFile
	b, err := io.ReadAll(io.LimitReader(src, (8<<20)+1))
	if err != nil || len(b) > 8<<20 || decodeLocalDocument(b, &d, 9, false) != nil || d.Schema != 1 || len(d.Cases) > 2048 {
		return d, errInvestigationInput
	}
	return d, nil
}

// Bind and validate every optional attachment before invoking even one model.
func (d investigationFile) prepare() (investigationReport, error) {
	r := investigationReport{Minutes: d.Minutes, Cases: []investigationResult{}}
	episodes, err := trackEpisodes(d.Series, d.Minutes)
	if err != nil || len(episodes) > 2048 {
		return r, errInvestigationInput
	}
	for _, s := range d.Series {
		for _, p := range s.Windows {
			if !r.End.IsZero() && (p.End.Unix()-r.End.Unix())%int64(d.Minutes*60) != 0 {
				return r, errInvestigationInput
			}
			if p.End.After(r.End) {
				r.End = p.End.UTC()
			}
		}
	}
	attachments := map[string]caseInput{}
	for _, a := range d.Cases {
		id := investigationCaseID(a.Service, a.Source, a.Fingerprint, a.Start, d.Minutes)
		if _, ok := attachments[id]; ok || !a.Feedback.valid() {
			return r, errInvestigationInput
		}
		attachments[id] = a
	}
	for _, e := range episodes {
		id := investigationCaseID(e.Service, e.Source, e.Fingerprint, e.Start, d.Minutes)
		a, ok := attachments[id]
		if ok && (a.Service != e.Service || a.Source != e.Source || a.Fingerprint != e.Fingerprint || !a.Start.Equal(e.Start) || !a.End.Equal(e.End)) {
			return r, errInvestigationInput
		}
		delete(attachments, id)
		b, err := analyzeBlast(e.Service, a.Evidence)
		if err != nil {
			return r, err
		}
		r.Cases = append(r.Cases, investigationResult{ID: id, Episode: e, Impact: b, Feedback: a.Feedback})
	}
	if len(attachments) > 0 {
		return r, errInvestigationInput
	}
	r.indexWindows(d.Series)
	return r, nil
}

func privateCaseDir(dir string) bool {
	f, err := os.Lstat(dir)
	return err == nil && f.IsDir() && f.Mode().Perm()&0077 == 0
}

// One durable claim per episode. A crash, malformed reply or timeout consumes
// this slot. Two concurrent invocations cannot both start a billable loop.
func claimCase(dir, id string) (bool, error) {
	if !privateCaseDir(dir) {
		return false, errInvestigationState
	}
	f, err := os.OpenFile(filepath.Join(dir, id+".claim"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if os.IsExist(err) {
		return false, nil
	}
	if err != nil {
		return false, errInvestigationState
	}
	syncErr := f.Sync()
	if f.Close() != nil || syncErr != nil {
		return false, errInvestigationState
	}
	return true, nil
}

func (c investigationResult) tools(prior int) map[string]func() toolObservation {
	b := c.Impact
	e := c.Episode
	sample := func(count, failed, unknown int) toolObservation {
		status := "observed"
		if count == 0 {
			status = "missing"
		} else if unknown > 0 {
			status = "partial"
		}
		return toolObservation{Status: status, Count: count, Failures: failed, Unknown: unknown}
	}
	tools := map[string]func() toolObservation{
		"signal": func() toolObservation {
			failed, unknown := 0, 0
			for _, p := range e.Steps {
				if p.Failed == nil {
					unknown += p.Errors
				} else {
					failed += *p.Failed
				}
			}
			return sample(e.Errors, failed, unknown)
		},
		"requests": func() toolObservation { return sample(b.Requests, b.Failed, b.Unknown) },
		"dependencies": func() toolObservation {
			failed := 0
			for _, edge := range b.Edges {
				failed += edge.Failed
			}
			return sample(b.Calls, failed, b.Gaps)
		},
		"baseline": func() toolObservation {
			elevated, gaps := 0, 0
			for _, s := range e.Steps {
				if s.Escalated {
					elevated++
				}
				if s.Gap || s.State == "interrupted" {
					gaps++
				}
			}
			return sample(len(e.Steps), elevated, gaps)
		},
	}
	if prior > 0 {
		tools["history"] = func() toolObservation { return sample(prior, 0, 0) }
	}
	return tools
}

type investigationOptions struct {
	probeConfig, collector                                       string
	file, format, review, focus, reviewDir, notice, state, audit string
	budget                                                       int
}

func (r *investigationReport) investigate(ctx context.Context, o investigationOptions, query fleetQuery) error {
	if o.focus != "" && !slices.ContainsFunc(r.Cases, func(c investigationResult) bool { return c.ID == o.focus }) {
		return errInvestigationInput
	}
	history := map[[3]string]int{}
	for i := range r.Cases {
		if err := ctx.Err(); err != nil {
			return err
		}
		c := &r.Cases[i]
		e := c.Episode
		key := [3]string{e.Service, e.Source, e.Fingerprint}
		tools := c.tools(history[key])
		// Cloud selection cannot make an absent local attachment appear.
		// Preserve the exhaustive rules replay for coverage diagnostics.
		selectTools := o.review == "ollama-cloud" || o.review == "preview"
		if selectTools {
			if c.Impact.Requests == 0 && c.probe == nil {
				delete(tools, "requests")
			}
			if c.Impact.Calls == 0 {
				delete(tools, "dependencies")
			}
		}
		if c.probe != nil {
			delete(tools, "dependencies")
		}
		if e.Recovered {
			history[key]++
		}
		switch {
		case o.focus != "" && c.ID != o.focus:
			c.Investigation.Stop = "not_selected"
		case selectTools && len(tools) == 2: // Initial signal and baseline only.
			c.Investigation = toolRun{Stop: "only_baseline"}
			if o.review == "ollama-cloud" {
				c.Investigation.Steps = []toolStep{{Tool: "baseline", Observation: tools["baseline"]()}}
			}
		case o.review == "ollama-cloud":
			if query == nil {
				return errors.New("云端调查需要有效的模型凭据")
			}
			ok, err := claimCase(o.reviewDir, c.ID)
			if err != nil {
				return err
			}
			if !ok {
				c.Investigation.Stop = "already_claimed"
				break
			}
			started := time.Now()
			c.Investigation = investigateWithProbe(ctx, o.review, o.budget, tools, query, c.probe)
			elapsed := time.Since(started).Milliseconds()
			c.ElapsedMS = &elapsed
		default:
			c.Investigation = investigateWithProbe(ctx, o.review, o.budget, tools, query, c.probe)
		}
		c.probe = nil
		c.Postmortem = c.postmortem(r.Minutes)
	}
	r.Quality = evaluateInvestigations(r.Cases)
	return ctx.Err()
}

func investigateCLI(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("fleet investigate", flag.ContinueOnError)
	o := investigationOptions{format: "json", review: "rules"}
	budget := "3"
	singleString(fs, &o.probeConfig, "probe-config", "允许单事件按需读取短窗口，使用启用 clusters 的采集配置")
	singleString(fs, &o.collector, "probe-collector", "可选的可信只读网关程序绝对路径")
	singleString(fs, &o.file, "file", "固定匿名事件导出，schema 1")
	singleString(fs, &o.format, "format", "json 或 markdown")
	singleString(fs, &o.review, "review", "rules（离线）、preview（预览模型输入）或 ollama-cloud（单事件付费）")
	singleString(fs, &o.focus, "case", "本次调查的事件 ID，云端模式必填")
	singleString(fs, &o.reviewDir, "review-dir", "云端调查去重目录，需提前创建且仅当前用户可访问")
	singleString(fs, &budget, "budget", "单事件付费请求上限 1–3，默认 3")
	singleString(fs, &o.notice, "notify", "preview 离线回放或 dingtalk 发送最新窗口")
	singleString(fs, &o.state, "notify-state", "钉钉群专用状态文件")
	singleString(fs, &o.audit, "audit-dir", "保存实际投递决策的专用私有目录")
	if err := parseLocal(ctx, fs, args, out); err != nil {
		return err
	}
	live := o.notice == "dingtalk"
	cloud := o.review == "ollama-cloud"
	if o.file == "" || !slices.Contains([]string{"rules", "preview", "ollama-cloud"}, o.review) ||
		!slices.Contains([]string{"json", "markdown"}, o.format) || !slices.Contains([]string{"1", "2", "3"}, budget) ||
		(cloud && (o.focus == "" || o.reviewDir == "" || o.notice != "")) || (!cloud && o.reviewDir != "") ||
		(live && (o.review != "rules" || o.audit == "")) || (!live && o.audit != "") || (o.audit != "" && !privateCaseDir(o.audit)) {
		return errors.New("请检查 fleet investigate 参数，付费调查需 --case 和 --review-dir 且关闭通知，真实通知需本地规则及独立 --audit-dir")
	}
	o.budget = int(budget[0] - '0')
	send, err := fleetNoticeSender(o.notice, o.state, "off", fleetInputs{})
	if err != nil {
		return err
	}
	d, err := readExport(o.file, readInvestigation)
	if err != nil {
		return err
	}
	r, err := d.prepare()
	if err != nil {
		return err
	}
	if err := r.bindProbe(o, d); err != nil {
		return err
	}
	var query fleetQuery
	if cloud && validRankKey(os.Getenv(ollamaCloud.keyEnv)) {
		query = queryFleetCloud
	}
	if err := r.investigate(ctx, o, query); err != nil {
		return err
	}
	r.replay(o.notice == "preview")
	var deliveryErr error
	if live {
		deliveryErr = r.deliver(ctx, o, send, time.Now().UTC())
	}
	if o.format == "markdown" {
		err = r.markdown(out)
	} else {
		err = json.NewEncoder(out).Encode(r)
	}
	return errors.Join(deliveryErr, err)
}
