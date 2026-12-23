package main

import (
	"context"
	"errors"
	"sync"
	"time"
)

const (
	failureThreshold = 3
	breakerCooldown  = 10 * time.Second
)

type circuitState uint8

const (
	closedCircuit circuitState = iota // 零值允许正常请求
	openCircuit
	halfOpenCircuit
)

// 每个告警服务按注册工具共享状态。工具调用期间不持锁。
type circuitBreaker struct {
	mu         sync.Mutex
	state      circuitState
	failures   int
	until      time.Time
	generation uint64
}

type circuitOpenError struct{ tool string }

func (circuitOpenError) Error() string { return "取证工具暂时熔断" }

// 返回本次调用所属的代次。冷却期过后由第一个请求负责探测。
func (b *circuitBreaker) allow(now time.Time) (uint64, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch b.state {
	case openCircuit:
		if now.Before(b.until) {
			return 0, false
		}
		b.state = halfOpenCircuit
		b.generation++
	case halfOpenCircuit:
		return 0, false
	}
	return b.generation, true
}

func (b *circuitBreaker) record(generation uint64, now time.Time, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	// 较早放行的慢请求可能在熔断甚至恢复后才返回。
	if generation != b.generation {
		return
	}

	if err == nil {
		b.failures = 0
		if b.state == halfOpenCircuit {
			b.state = closedCircuit
			b.generation++
		}
		return
	}

	code, _, minimum := classify(err)
	switch code {
	case "dependency_unavailable", "diagnosis_timeout", "rate_limited":
		b.failures++
	}
	// 未能确认恢复的探测一律重新冷却。正常阶段的取消、参数错误等不计入故障。
	if b.state != halfOpenCircuit && b.failures < failureThreshold {
		return
	}
	b.state = openCircuit
	b.until = now.Add(max(breakerCooldown, minimum))
	b.generation++
}

var errInconclusive = errors.New("未取得有效的工具结果")

type toolReadFunc func(context.Context, Snapshot, string) (Observation, error)

func (b *circuitBreaker) read(ctx context.Context, s Snapshot, name string, now func() time.Time, read toolReadFunc) (Observation, error) {
	if err := ctx.Err(); err != nil {
		return Observation{}, err
	}
	generation, ok := b.allow(now())
	if !ok {
		return Observation{}, circuitOpenError{tool: name}
	}

	// 即使工具 panic，也必须释放半开探测资格。异常仍由工作池统一捕获。
	outcome := errInconclusive
	defer func() { b.record(generation, now(), outcome) }()
	obs, err := read(ctx, s, name)
	if err == nil {
		err = ctx.Err()
	}
	if err == nil && (obs.Missing || obs.Tool != name) {
		// 没有可用结果，不能据此认定依赖已经恢复。
		return obs, nil
	}
	outcome = err
	return obs, err
}

// 告警共用一组熔断器，手动重放快照不影响它们。名称只来自注册中心。
func guardedDiagnosis(reg *Registry, now func() time.Time, read toolReadFunc) diagnosisFunc {
	return guardedPlanner(reg, now, read, nil)
}

func guardedPlanner(reg *Registry, now func() time.Time, read toolReadFunc, planner *alertPlanner) diagnosisFunc {
	breakers := make(map[string]*circuitBreaker, len(reg.order))
	for _, name := range reg.order {
		breakers[name] = &circuitBreaker{}
	}
	return func(ctx context.Context, s Snapshot, attempt int) (Report, error) {
		return diagnosePlannedAlert(ctx, s, attempt, func(name string) (Observation, error) {
			// 未提供指标时沿用 Missing 语义，不占用探测名额。
			if _, present := s.Signals[name]; !present || breakers[name] == nil {
				return s.read(name)
			}
			return breakers[name].read(ctx, s, name, now, read)
		}, planner)
	}
}
