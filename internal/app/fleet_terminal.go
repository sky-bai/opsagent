package app

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

var errTerminalEvidence = errors.New("请检查末窗业务结果证据的时间、服务、来源、匿名编号、方法规则和事件类型，文件上限 256 KiB")

type terminalDocument struct {
	summaries []terminalReport
	Schema    int              `json:"schema"`
	Start     time.Time        `json:"start"`
	End       time.Time        `json:"end"`
	Streams   []terminalStream `json:"streams"`
}

type terminalStream struct {
	Link           string             `json:"link,omitempty"`
	Service        string             `json:"service"`
	Source         string             `json:"source"`
	Scope          string             `json:"scope"`
	Errors         []terminalRPCError `json:"errors,omitempty"`
	Replies        []terminalRPCReply `json:"replies,omitempty"`
	Rules          []terminalCodeRule `json:"rules,omitempty"`
	Events         []terminalEvent    `json:"events,omitempty"`
	ReceiptService string             `json:"receipt_service,omitempty"`
	ReceiptSource  string             `json:"receipt_source,omitempty"`
}

type terminalSample struct {
	WindowErrors int `json:"window_errors"`
	ErrorRows    int `json:"error_rows"`
	WithMethod   int `json:"with_method"`
	ReplyRows    int `json:"reply_rows"`
}

type terminalReport struct {
	Sample         *terminalSample      `json:"sample,omitempty"`
	Service        string               `json:"service"`
	Scope          string               `json:"scope"`
	ReceiptService string               `json:"receipt_service,omitempty"`
	RPC            *terminalRPCSummary  `json:"rpc,omitempty"`
	Codes          *terminalCodeSummary `json:"codes,omitempty"`
	Lifecycle      *terminalLifecycle   `json:"lifecycle,omitempty"`
}

func (r fleetReport) readTerminals(path string) (terminalDocument, error) {
	return readExport(path, func(src io.Reader) (terminalDocument, error) {
		raw, err := io.ReadAll(io.LimitReader(src, fleetMaxBytes+1))
		if err != nil {
			return terminalDocument{}, errTerminalEvidence
		}
		return r.parseTerminalDocument(raw)
	})
}

func (r fleetReport) parseTerminalDocument(raw []byte) (terminalDocument, error) {
	var doc terminalDocument
	if len(raw) > fleetMaxBytes || decodeLocalDocument(raw, &doc, 7, false) != nil || doc.Schema != 1 || len(doc.Streams) < 1 || len(doc.Streams) > 256 ||
		!doc.End.Equal(r.End) || !doc.Start.Equal(r.End.Add(-time.Duration(r.Minutes)*time.Minute)) {
		return terminalDocument{}, errTerminalEvidence
	}
	summaries, err := r.summarizeTerminals(doc)
	if err != nil {
		return terminalDocument{}, err
	}
	doc.summaries = summaries
	return doc, nil
}

func (r fleetReport) summarizeTerminals(doc terminalDocument) ([]terminalReport, error) {
	type identity struct{ service, source string }
	active := map[identity]*fleetWindow{}
	for _, s := range r.Services {
		last := s.Windows[len(s.Windows)-1]
		if last != nil && last.Lines > 0 {
			active[identity{s.Service, s.Source}] = last
		}
	}
	window := doc.End.Sub(doc.Start).Microseconds()
	seen := map[[2]string]bool{}
	result := make([]terminalReport, 0, len(doc.Streams))
	for _, s := range doc.Streams {
		w := active[identity{s.Service, s.Source}]
		key := [2]string{s.Service, s.Scope}
		if w == nil || seen[key] || (s.Link != "" && (s.Scope == "rpc" || !terminalLinkPattern.MatchString(s.Link))) {
			return nil, errTerminalEvidence
		}
		seen[key] = true
		item := terminalReport{Service: s.Service, Scope: s.Scope}
		peer := s.ReceiptService != "" || s.ReceiptSource != ""
		switch s.Scope {
		case "rpc":
			if len(s.Errors) == 0 || len(s.Errors) > w.Errors || s.Replies == nil || s.Events != nil || peer {
				return nil, errTerminalEvidence
			}
			rpc, matched, err := matchTerminalRPC(s.Errors, s.Replies, window)
			if err != nil {
				return nil, err
			}
			codes, err := classifyTerminalCodes(s.Rules, matched)
			if err != nil {
				return nil, err
			}
			item.RPC, item.Codes = &rpc, &codes
			sample := terminalSample{WindowErrors: w.Errors, ErrorRows: len(s.Errors), ReplyRows: len(s.Replies)}
			for _, e := range s.Errors {
				if e.Method != 0 {
					sample.WithMethod++
				}
			}
			item.Sample = &sample
		case "device", "job":
			if s.Events == nil || len(s.Events) == 0 && s.Link == "" || s.Errors != nil || s.Replies != nil || s.Rules != nil {
				return nil, errTerminalEvidence
			}
			if peer {
				if s.Scope != "device" || active[identity{s.ReceiptService, s.ReceiptSource}] == nil {
					return nil, errTerminalEvidence
				}
				item.ReceiptService = s.ReceiptService
			}
			life, err := analyzeTerminalEvents(s.Scope, s.Events, window)
			if err != nil {
				return nil, err
			}
			item.Lifecycle = &life
		default:
			return nil, errTerminalEvidence
		}
		result = append(result, item)
	}
	return result, nil
}

func writeTerminalReports(b *strings.Builder, items []terminalReport) {
	for _, v := range items {
		if a := v.RPC; a != nil {
			c := v.Codes
			fmt.Fprintf(b, "RPC %s 取样 · 窗口 %d 行错误，纳入 %d 行，其中带方法 %d 行，候选回复 %d 条。\n", v.Service, v.Sample.WindowErrors, v.Sample.ErrorRows, v.Sample.WithMethod, v.Sample.ReplyRows)
			fmt.Fprintf(b, "RPC %s · %d 组，匹配 %d（其中唯一跟踪 %d），仅时间吻合 %d，多候选 %d，缺回复 %d，时间不符 %d，方法不符 %d。\n", v.Service, a.Groups, a.Matched, a.UniqueTrace, a.TimeOnly, a.Ambiguous, a.Missing, a.TimeMismatch, a.MethodMismatch)
			fmt.Fprintf(b, "业务码 · 成功 %d，预期拒绝 %d，参数错误 %d，系统异常 %d，未知码 %d，缺码 %d，未配置方法 %d，传输失败 %d，传输未知 %d。\n", c.Success, c.Rejection, c.Parameter, c.Fault, c.Unknown, c.MissingCode, c.MissingMethod, c.TransportFailed, c.TransportUnknown)
			continue
		}
		name := "异步任务"
		if v.Scope == "device" {
			name = "设备指令"
		}
		if v.ReceiptService != "" {
			name += "（回执来源 " + v.ReceiptService + "）"
		}
		a := v.Lifecycle
		fmt.Fprintf(b, "%s %s · %d 次尝试，成功 %d，失败 %d，取消 %d，明确超时 %d，待确认 %d，逾期未确认 %d，缺起点 %d，冲突 %d。迟到 %d，重试 %d，重复事件 %d。\n", name, v.Service, a.Attempts, a.Success, a.Failure, a.Cancelled, a.TimedOut, a.Pending, a.Overdue, a.Orphan, a.Conflict, a.Late, a.Retries, a.Duplicates)
	}
}
