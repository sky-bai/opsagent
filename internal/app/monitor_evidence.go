package app

import (
	"encoding/json"
	"errors"
	"fmt"
)

var errMonitorEvidence = errors.New("监控证据不适合模型排序，保留规则诊断")

// Keep the network boundary independent of local tool registration. A new
// collector or metric needs explicit review before it can leave the process.
var monitorModelFields = map[string][]string{
	"api":      {"previous_p95_ms", "p95_ms", "requests", "errors_5xx"},
	"logs":     {"pool_timeouts", "upstream_errors", "consumer_errors"},
	"mysql":    {"oldest_trx_ms", "lock_waiters", "max_lock_wait_ms"},
	"redis":    {"memory_pct", "hit_rate_pct", "connected_clients"},
	"rabbitmq": {"previous_lag", "lag", "in_per_s", "out_per_s"},
	"aliyun":   {"cpu_pct"},
	"outcomes": {"matched", "success", "failure", "cancelled", "unknown", "decidable", "http_200_failures", "errors_5xx"},
	"cri":      {"matched", "success", "failure", "cancelled", "unknown", "decidable", "http_200_failures", "errors_5xx", "stdout", "stderr", "p50_ms", "p95_ms", "p99_ms"},
}

// A finding is local display text. Never forward it, even if a future rule
// includes a route, an instance label or an operator-supplied instruction.
// Logs can produce three distinct findings with the same source.
func monitorQuestion(source, lead string) string {
	switch source {
	case "api":
		return "接口 P95 延迟或 5xx 比例异常"
	case "mysql":
		return "MySQL 长事务或锁等待"
	case "redis":
		return "Redis 内存压力或缓存命中率低"
	case "rabbitmq":
		return "队列积压增长或发布速率高于确认速率"
	case "aliyun":
		return "ECS 实例 CPU 使用率高"
	case "outcomes":
		return "存在业务失败或 5xx 比例偏高"
	case "cri":
		return "容器请求的 P95 延迟、业务失败或 5xx 比例异常"
	case "logs":
		switch lead {
		case "存在连接等待压力":
			return "应用获取连接超时"
		case "上游依赖可能影响当前请求":
			return "上游请求失败"
		case "消费失败可能拖慢处理":
			return "消息消费失败"
		}
	}
	return ""
}

// All current monitor findings cite one observed source. Fail closed on
// unknown references rather than renumbering candidates or losing evidence.
func (e incident) modelEvidence() (rcaInput, error) {
	if len(e.Findings) == 0 {
		return rcaInput{}, errMonitorEvidence
	}
	in := rcaInput{Entry: "monitor", Facts: make(map[string]string)}
	for _, s := range e.Samples {
		if _, exists := in.Facts[s.Source]; exists {
			return rcaInput{}, errMonitorEvidence
		}
		values := make(map[string]int)
		for _, field := range monitorModelFields[s.Source] {
			if n, ok := s.Metrics[field]; ok {
				values[field] = n
			}
		}
		if len(values) == 0 {
			return rcaInput{}, errMonitorEvidence
		}
		metrics, err := json.Marshal(values)
		if err != nil {
			return rcaInput{}, errMonitorEvidence
		}
		in.Facts[s.Source] = fmt.Sprintf("age_ms=%d span_ms=%d metrics=%s", e.At.Sub(s.End).Milliseconds(), s.End.Sub(s.Start).Milliseconds(), metrics)
	}
	for _, source := range e.Missing {
		if _, ok := monitorModelFields[source]; !ok {
			return rcaInput{}, errMonitorEvidence
		}
		in.Missing = append(in.Missing, source)
	}
	for i, f := range e.Findings {
		if len(f.Sources) != 1 {
			return rcaInput{}, errMonitorEvidence
		}
		source := f.Sources[0]
		question := monitorQuestion(source, f.Hypothesis)
		if _, observed := in.Facts[source]; !observed || question == "" {
			return rcaInput{}, errMonitorEvidence
		}
		in.Candidates = append(in.Candidates, hypothesis{
			ID: fmt.Sprintf("c%d", i+1), Question: question, Support: []string{source},
			Limit: "时间覆盖可能不同，需核对请求归属与时间。",
		})
	}
	return in, nil
}
