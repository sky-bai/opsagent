package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const cloudTimeout = 15 * time.Second

// 每个平台的地址、密钥来源和编解码方式绑定在一起，不允许从请求参数覆盖。
type cloudProvider struct {
	command, endpoint, keyEnv, model string
	encode                           func(string, []chatMessage) ([]byte, error)
	parse                            func([]byte, *cloudRun) (modelChoice, error)
}

type cloudUsage struct {
	Prompt     int `json:"prompt_tokens"`
	Completion int `json:"completion_tokens"`
	Total      int `json:"total_tokens"`
}

type cloudRun struct {
	Provider string          `json:"provider"`
	Mode     string          `json:"mode"`
	Model    string          `json:"model"`
	Requests int             `json:"request_attempts"`
	Status   int             `json:"http_status,omitempty"`
	Usage    *cloudUsage     `json:"usage,omitempty"`
	Preview  json.RawMessage `json:"request_preview,omitempty"`
	Step     replayStep      `json:"step"`
}

// 同一个构造器生成预览与实发的请求体。凭据只出现在 HTTP 头。
func (reg *Registry) cloudBody(provider cloudProvider, h History, allowed []string) ([]byte, error) {
	messages, err := reg.messages("A", h, allowed)
	if err != nil {
		return nil, err
	}
	messages[0].Content += " 请只返回一个 JSON 对象，不加解释或额外字段。"
	return provider.encode(provider.model, messages)
}

var errCloudUnavailable = errors.New("云端模型不可用")

// 每次回放独立创建，复用 modelQuery 与 planner.decide 的动作白名单和超时回退。
func (reg *Registry) cloudQuery(provider cloudProvider, key string, transport http.RoundTripper, run *cloudRun) modelQuery {
	return func(ctx context.Context, h History, allowed []string) (modelChoice, error) {
		body, err := reg.cloudBody(provider, h, allowed)
		if err != nil {
			return modelChoice{}, err
		}
		raw, err := postCloud(ctx, provider, key, body, transport, run)
		if err != nil {
			return modelChoice{}, err
		}
		return provider.parse(raw, run)
	}
}

// 文本决策与原生工具调用共用传输限制，不跟随重定向。
func postCloud(ctx context.Context, provider cloudProvider, key string, body []byte, transport http.RoundTripper, run *cloudRun) ([]byte, error) {
	return postCloudWithTimeout(ctx, provider, key, body, transport, run, cloudTimeout)
}

func postCloudWithTimeout(ctx context.Context, provider cloudProvider, key string, body []byte, transport http.RoundTripper, run *cloudRun, timeout time.Duration) ([]byte, error) {
	client := &http.Client{
		Timeout: timeout, Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, provider.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, errCloudUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	run.Requests++
	res, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, context.DeadlineExceeded
		}
		return nil, errCloudUnavailable
	}
	defer res.Body.Close()
	run.Status = res.StatusCode
	if res.StatusCode != http.StatusOK {
		return nil, errCloudUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, context.DeadlineExceeded
		}
		return nil, errCloudUnavailable
	}
	return raw, nil
}

func cloudAction(content string, choice modelChoice) (modelChoice, error) {
	var action map[string]string
	if strictJSON([]byte(content), &action) != nil || len(action) != 1 || action["next"] == "" {
		return choice, errModelOutput
	}
	choice.Next = action["next"]
	return choice, nil
}

func cloudFailure(status int) string {
	switch status {
	case 401, 403:
		return "auth"
	case 402:
		return "balance"
	case 429:
		return "rate_limit"
	case 404:
		return "not_found"
	case 400, 413, 422:
		return "bad_request"
	default:
		return "unavailable"
	}
}

// 显式子命令只允许内置样例单步选工具。没有接入 -file、服务模式或自动重试。
func (reg *Registry) cloudCLI(ctx context.Context, provider cloudProvider, args []string, out io.Writer, transport http.RoundTripper) error {
	fs := flag.NewFlagSet(provider.command, flag.ContinueOnError)
	fs.SetOutput(out)
	name := fs.String("case", "mysql-pool", "内置虚构场景")
	after := fs.String("after", "api,logs", "已读工具顺序")
	live := fs.Bool("live", false, "用 "+provider.keyEnv+" 发起至多一次可能计费的请求，仅发送内置虚构观测和候选")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *after == "" {
		return errors.New("请使用 " + provider.command + " -h 查看单步实验参数")
	}
	s, err := reg.example(*name)
	if err != nil {
		return err
	}
	step, err := replayNext(ctx, s, strings.Split(*after, ","), nil)
	if err != nil {
		return err
	}
	run := cloudRun{Provider: provider.command, Mode: "offline_preview", Model: provider.model, Step: step}
	if len(step.Allowed) < 2 {
		run.Mode = "rules_only"
	} else if !*live {
		run.Preview, err = reg.cloudBody(provider, step.Observations, step.Allowed)
		if err != nil {
			return err
		}
	} else {
		key := os.Getenv(provider.keyEnv)
		if key == "" || strings.ContainsAny(key, " \t\r\n") {
			return errors.New("请在本机设置有效的 " + provider.keyEnv + "，不要在命令参数或聊天中填写密钥")
		}
		run.Mode = "live"
		p := newAlertPlanner(reg.cloudQuery(provider, key, transport, &run))
		p.timeout = cloudTimeout
		run.Step.Decision = p.decide(ctx, step.Observations, step.Allowed)
		if err := ctx.Err(); err != nil {
			return err
		}
		if run.Step.Fallback == "unavailable" {
			run.Step.Fallback = cloudFailure(run.Status)
		}
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(run)
}
