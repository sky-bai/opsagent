package main

import "time"

// 固定演示时间，和订单连接池快照的开始时间一致。
func lessonTime(day int) time.Time {
	return time.Date(2026, 1, day, 18, 0, 0, 0, time.FixedZone("UTC+8", 8*60*60))
}

func demoKnowledgeScope(name string) (knowledgeScope, bool) {
	scope := knowledgeScope{Tenant: "shop", Environment: "prod", Service: "orders-api", AsOf: lessonTime(8), groups: []string{"oncall"}}
	switch name {
	case "prod":
	case "test":
		scope.Environment = "test"
	case "payments":
		scope.Service = "payments-api"
	case "guest":
		scope.groups = nil
	case "earlier":
		scope.AsOf = lessonTime(7)
	default:
		return knowledgeScope{}, false
	}
	return scope, true
}

func demoRunbooks() []runbook {
	current := runbookMeta{ID: "orders-guide", Version: "v2", Tenant: "shop", Environment: "prod", Service: "orders-api",
		ReadGroup: "oncall", Status: "published", From: lessonTime(8), Until: lessonTime(15)}
	// 干扰样例刻意让关键词出现四次，避免把词频误当成适用性。
	sample := func(m runbookMeta, title string) runbook {
		return runbook{m, "## " + title + "连接池排查\n适用：连接池出现等待。\n核查：核对连接池等待和连接池占用。\n限制：只适用于本手册注明的范围。"}
	}
	old, future := current, current
	old.Version, old.From, old.Until = "v1", lessonTime(1), lessonTime(8)
	future.Version, future.From, future.Until = "v3", lessonTime(15), lessonTime(22)
	test, payments, other, restricted, withdrawn := current, current, current, current, current
	test.ID, test.Environment = "lab-guide", "test"
	payments.ID, payments.Service = "payments-guide", "payments-api"
	other.ID, other.Tenant = "other-guide", "other"
	restricted.ID, restricted.ReadGroup = "dba-guide", "dba"
	withdrawn.ID, withdrawn.Status = "retired-guide", "withdrawn"
	return []runbook{
		sample(test, "测试环境"), sample(payments, "支付服务"), sample(other, "其他租户"),
		sample(old, "旧版订单"), sample(future, "新版订单"), sample(withdrawn, "已撤销"),
		sample(restricted, "数据库专用"), {current, demoRunbook},
	}
}
