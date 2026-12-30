package app

import (
	"fmt"
	"strings"
)

// Counts are symptom lines, not independent transactions. A missing set of
// counters in a legacy replay must remain distinguishable from measured zero.
type burstDBSignals struct {
	QueryTimeouts    int `json:"query_timeouts"`
	HealthTimeouts   int `json:"health_timeouts"`
	PoolTimeouts     int `json:"pool_timeouts"`
	ConnectionLimits int `json:"connection_limits"`
	LockErrors       int `json:"lock_errors"`
}

const (
	dbQueryTimeout    = `_msg:="query error" AND (sql:* OR caller:~"(^|/)database[.]go:" OR db.system:*) AND error:~"(?i)(deadline exceeded|statement timeout)"`
	dbHealthTimeout   = `_msg:="database health check failed" AND error:~"(?i)(deadline exceeded|timed out|timeout)"`
	dbPoolTimeout     = `error:~"(?i)(timeout (while )?waiting for (a )?(database|db|sql) connection|database connection pool timeout|timed out (while )?acquiring (a )?database connection|等待数据库连接超时|数据库连接池获取连接超时)"`
	dbConnectionLimit = `error:~"(?i)(SQLSTATE[ =:]*(53300)|remaining connection slots are reserved|sorry, too many clients already|too many connections for (role|database))"`
	dbLockError       = `error:~"(?i)(SQLSTATE[ =:]*(40P01|55P03)|deadlock detected|canceling statement due to lock timeout|lock wait timeout exceeded)"`
	dbWaitSignal      = "(" + dbQueryTimeout + ") OR " + dbPoolTimeout + " OR " + dbConnectionLimit + " OR " + dbLockError
)

type burstDBPlan struct {
	Evidence string `json:"evidence"`
	Coverage string `json:"coverage,omitempty"`
	Change   string `json:"change"`
	Verify   string `json:"verify"`
}

func (b burstReport) databaseFinding() string {
	if v := b.databasePlan(); v != nil {
		return v.Evidence
	}
	return ""
}

func (b burstReport) databasePlan() *burstDBPlan {
	// Pick one observed symptom group for a short notice. Retain all counts
	// in the report and never turn a same-window match into a root cause.
	var best *burstDBPlan
	priority := 0
	for _, d := range b.Dependencies {
		rank := 0
		var facts []string
		if v := d.DB; v != nil {
			if v.PoolTimeouts > 0 {
				facts = append(facts, fmt.Sprintf("等待数据库连接超时 %d 条", v.PoolTimeouts))
			}
			if v.ConnectionLimits > 0 {
				facts = append(facts, fmt.Sprintf("数据库连接数限制报错 %d 条", v.ConnectionLimits))
			}
			if v.LockErrors > 0 {
				facts = append(facts, fmt.Sprintf("数据库锁相关报错 %d 条", v.LockErrors))
			}
			if len(facts) > 0 {
				rank = 3
			} else {
				if v.QueryTimeouts > 0 {
					facts = append(facts, fmt.Sprintf("数据库查询超时 %d 条", v.QueryTimeouts))
				}
				if v.HealthTimeouts > 0 {
					facts = append(facts, fmt.Sprintf("数据库健康检查超时 %d 条", v.HealthTimeouts))
				}
				if len(facts) > 0 {
					rank = 2
				}
			}
		}
		if rank == 0 && d.HealthFailures > 0 {
			rank = 1
			facts = append(facts, fmt.Sprintf("数据库健康检查失败 %d 条", d.HealthFailures))
		}
		if rank > priority {
			priority = rank
			best = &burstDBPlan{
				Evidence: d.Service + " · " + strings.Join(facts, "，"),
				Change:   "分别记录调用剩余时间、取连接耗时和 SQL 执行耗时，暂不调整池容量。",
				Verify:   "按同一请求对齐各段耗时，比较同负载下的慢请求占比、超时率和业务失败率。",
			}
			if v := d.DB; v != nil {
				switch {
				case v.LockErrors > 0:
					best.Change = "定位阻塞事务后缩短持锁区间，统一并发更新的加锁顺序。"
					best.Verify = "回放同一组并发事务，确认锁等待下降且写入结果一致。"
				case v.ConnectionLimits > 0:
					best.Change = "核对各副本总连接预算与数据库可用连接数，超额时下调单副本上限并限制并发。"
					best.Verify = "在相同并发下核对连接拒绝、排队耗时和业务成功率。"
				case v.PoolTimeouts > 0:
					best.Change = "按调用路径检查连接持有时间，修复未释放的连接或跨外部调用持有的事务。"
					best.Verify = "在相同负载下核对连接归还、取连接等待和请求超时率。"
				}
			}
		}
	}
	if best != nil {
		best.Coverage = "缺少完整的请求关联，暂不能判断因果。"
		if l := b.Links; l != nil && l.DatabaseErrors != nil && l.Distinct > 0 {
			best.Coverage = fmt.Sprintf("全组 %d 个慢请求追踪中，%d 个同时出现数据库查询超时、取连接超时、连接上限或锁错误。关联不能证明因果。", l.Distinct, *l.DatabaseErrors)
		}
	}
	return best
}
