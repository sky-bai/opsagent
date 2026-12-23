package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"reflect"
	"strings"
	"testing"
)

// 只改变入口参数，用同一份虚构指标观察来源、查询范围和输出。
func TestMainWalkthroughModes(t *testing.T) {
	readReport := func(args ...string) Report {
		t.Helper()
		var out bytes.Buffer
		if err := Run(context.Background(), append(args, "-json"), &out); err != nil {
			t.Fatal(err)
		}
		var r Report
		if err := json.Unmarshal(out.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		var route []string
		for _, o := range r.Evidence {
			route = append(route, o.Tool)
		}
		t.Logf("参数 %v → %s / %s → %v，线索 %d 条", args, r.Source, r.Planner, route, len(r.Findings))
		return r
	}
	full := readReport()
	if full.Source != "模拟数据 slow" || full.Planner != "离线规则" || len(full.Evidence) != 5 || len(full.Findings) != 1 {
		t.Fatal(full.String())
	}
	if explicit := readReport("-case", "slow"); !reflect.DeepEqual(full, explicit) {
		t.Fatal("默认场景应与显式 slow 一致")
	}
	local := readReport("-file", exampleDir+"slow.json")
	if local.Source != "本地快照" {
		t.Fatal(local.Source)
	}
	local.Source = full.Source
	if !reflect.DeepEqual(local, full) {
		t.Fatal("同一份样例从文件加载，除来源外报告应一致")
	}
	single := readReport("-case", "slow", "-tool", "db")
	if single.Planner != "单工具" || single.Status != "仅查询单项指标" || len(single.Findings) != 0 ||
		!reflect.DeepEqual(single.Evidence, History{full.Evidence.get("db")}) {
		t.Fatal(single.String())
	}
	missing := readReport("-case", "missing", "-tool", "db")
	if missing.Status != "仅查询单项指标" || !reflect.DeepEqual(missing.Missing, []string{"db"}) ||
		!reflect.DeepEqual(missing.Evidence, History{{Tool: "db", Missing: true}}) {
		t.Fatal(missing.String())
	}
}

// 用不存在的文件验证冲突会在打开文件前返回。没有请求模型。
func TestMainWalkthroughFlags(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"slow"}, "请使用 -h"},
		{[]string{"-file", "absent.json", "-case", "slow"}, "-file 仅供离线分析"},
		{[]string{"-file", "absent.json", "-model", "demo"}, "-file 仅供离线分析"},
		{[]string{"-tool", "db", "-model", "demo"}, "单工具查询无需模型"},
	} {
		var out bytes.Buffer
		err := Run(context.Background(), tc.args, &out)
		if err == nil || !strings.Contains(err.Error(), tc.want) || out.Len() != 0 {
			t.Fatalf("%v → err=%v out=%q", tc.args, err, out.String())
		}
		t.Logf("%v → %v", tc.args, err)
	}
	var out bytes.Buffer
	if err := Run(context.Background(), []string{"-h"}, &out); !errors.Is(err, flag.ErrHelp) || !strings.Contains(out.String(), "-case") {
		t.Fatalf("帮助输出 %q，err=%v", out.String(), err)
	}
	out.Reset()
	if err := Run(context.Background(), []string{"-list", "-file", "absent.json", "-json"}, &out); err != nil || out.String() != strings.Join(cases(), "\n")+"\n" {
		t.Fatalf("列表应在文件读取和报告编码前返回，out=%q err=%v", out.String(), err)
	}
}

// 无需等待 90 秒，提前取消父上下文即可验证完整排查的错误返回路径。
func TestMainWalkthroughCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out bytes.Buffer
	err := Run(ctx, []string{"-case", "slow"}, &out)
	if !errors.Is(err, context.Canceled) || out.Len() != 0 {
		t.Fatalf("err=%v out=%q", err, out.String())
	}
	t.Logf("父上下文已取消 → %v，输出 %d 字节", err, out.Len())
}
