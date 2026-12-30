package app

import (
	"context"
	"time"
)

// The source identifies where to instrument a stage, not proof that a
// particular request executed it. Never include a fragment of source text.
type stageSource struct {
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
	Function string `json:"function,omitempty"`
	Status   string `json:"status"`
	Change   string `json:"change,omitempty"`
}

func stageChange(id string) string {
	switch id {
	case "pool":
		return "在现有连接获取钩子中记录等待时间、超时和池占用量，避免为计时额外借用连接。"
	case "begin":
		return "记录开启事务前后的耗时和剩余预算。若开启事务包含取连接，单独采集连接等待，避免重复计时。"
	case "lock":
		return "分别记录申请锁和获得锁的时间，区分等待超时与死锁，并核对持锁事务的持续时间。"
	case "read":
		return "分别记录查询执行和结果读取耗时，同时记录返回行数，省略语句原文和参数。"
	case "write":
		return "记录写入耗时、影响行数和重试次数，分开统计单次执行和重试等待。"
	case "commit":
		return "单独记录事务提交耗时、提交前剩余预算及结果。提交超时时先核实最终状态，避免重复写入。"
	case "rollback":
		return "记录回滚耗时及结果，保留触发回滚的原始错误类别，分别统计清理和业务处理耗时。"
	case "other":
		return "在该阶段入口和退出时记录耗时与剩余预算，覆盖失败和取消路径。"
	default:
		return ""
	}
}

func resolveStageSources(ctx context.Context, repo string, versions []fleetVersion, service string, stages []stageSpec) []stageSource {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	frames := make([]fleetFrame, len(stages))
	exact := make(map[burstPathKey]string)
	for i, s := range stages {
		frames[i] = fleetFrame{Service: service, File: s.File, Line: s.Line}
		// A reviewed stage path is repository-relative, never a log suffix.
		exact[burstPathKey{service, s.File}] = s.File
	}
	out := make([]stageSource, len(stages))
	// Stage specs contain unqualified function names. Different receivers can
	// declare the same method name in a file, even on separate lines.
	counts := make(map[string]map[string]int)
	for i, l := range resolveBurstFrames(ctx, frames, repo, versions, exact) {
		s := stages[i]
		out[i].Status = l.Status
		switch {
		case s.File == "" && s.Line == 0 && s.Function == "":
			out[i].Status = "not_configured"
			continue
		case l.Status != "revision_matched" && l.Status != "tag_candidate":
			continue
		case l.File != s.File || l.Line != s.Line || l.Function != s.Function || s.Function == "":
			out[i].Status = "source_mismatch"
			continue
		}
		// The entire batch belongs to one service and one resolved revision.
		names, seen := counts[l.File]
		if !seen {
			names = map[string]int{}
			src := fleetGit(ctx, repo, 1<<20, "cat-file", "blob", l.Revision+":"+l.File)
			for _, fn := range fleetDiffFunctions(src, 0) {
				names[fn.name]++
			}
			counts[l.File] = names
		}
		switch {
		case ctx.Err() != nil:
			out[i].Status = "truncated"
		case names[l.Function] == 0:
			out[i].Status = "source_unavailable"
		case names[l.Function] > 1:
			out[i].Status = "ambiguous_function"
		default:
			change := stageChange(s.ID)
			if change != "" && l.Status == "tag_candidate" {
				change = "候选版本需先核实。" + change
			}
			out[i] = stageSource{File: l.File, Line: l.Line, Function: l.Function, Status: l.Status, Change: change}
		}
	}
	return out
}
