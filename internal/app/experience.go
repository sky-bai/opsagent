package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Only reviewed teaching cases can enter this separate store. The case
// selector never sees a fixture name, an unread metric or a prior conclusion.
type experience struct {
	ID        string    `json:"id"`
	Cause     string    `json:"past_cause"`
	Check     string    `json:"check"`
	Confirmed time.Time `json:"confirmed_at"`
	Expires   time.Time `json:"expires_at"`
}

type experienceResult struct {
	Scope   string      `json:"scope"`
	Status  string      `json:"status"`
	Topic   string      `json:"topic,omitempty"`
	Current History     `json:"current_observations,omitempty"`
	Reason  string      `json:"reason,omitempty"`
	Past    *experience `json:"historical_case,omitempty"`
	Next    string      `json:"verify_next,omitempty"`
}

func teachingCase(topic string) experience {
	if topic == "cache" {
		return experience{ID: "cache-01", Cause: "旧案中缓存键集中到期，回源查询激增", Check: "按请求对齐缓存未命中、键到期和回源 SQL，并与正常时段比较。"}
	}
	return experience{ID: "database-01", Cause: "旧案中长事务持续占用连接", Check: "对照慢请求获取连接的时间段与事务持有连接的区间。"}
}

func experienceQuery(h History) (topic, reason string) {
	switch {
	case h.has("logs", "Redis 请求超时") && h.has("redis", "Redis 缓存命中率低"):
		return "cache", fmt.Sprintf("本次出现 Redis 超时，缓存命中率为 %d%%", h.get("redis").Values["hit_rate_pct"])
	case h.has("db", "连接池等待"):
		return "database", fmt.Sprintf("本次获取连接 P95 为 %d ms", h.get("db").Values["wait_ms"])
	default:
		return "", "尚未读到缓存低命中或连接池等待的直接证据，跳过检索"
	}
}

// Avoid opening an existing empty file as a new database. Only save may
// create a file. NoFreelistSync prevents a write on open before scope checks.
func openExperience(path, action string) (*bolt.DB, bool, error) {
	info, err := os.Lstat(path)
	create := os.IsNotExist(err) && action == "save"
	if !create {
		if err != nil {
			return nil, false, err
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			return nil, false, errors.New("需要独立的经验库文件")
		}
	}
	db, err := bolt.Open(path, 0600, &bolt.Options{
		ReadOnly: action == "recall", Timeout: time.Second, NoFreelistSync: true,
		OpenFile: func(path string, flag int, mode os.FileMode) (*os.File, error) {
			if create {
				flag |= os.O_EXCL
			} else {
				flag &^= os.O_CREATE
			}
			return os.OpenFile(path, flag, mode)
		},
	})
	return db, create, err
}

func experienceCLI(ctx context.Context, args []string, out io.Writer) error {
	return runExperience(ctx, args, out, time.Now)
}

func runExperience(ctx context.Context, args []string, out io.Writer, clock func() time.Time) error {
	fs := flag.NewFlagSet("experience", flag.ContinueOnError)
	fs.SetOutput(out)
	path := fs.String("store", "", "专用虚构经验库路径（必填）")
	action := fs.String("action", "recall", "save、recall 或 forget")
	scope := fs.String("scope", "lab", "lab 或 other（教学范围）")
	var topic, name string
	var confirmed bool
	var budget int
	var ttl time.Duration
	fs.StringVar(&topic, "topic", "cache", "写入或删除的案例主题，cache 或 database")
	fs.BoolVar(&confirmed, "confirmed", false, "明确确认写入或删除本范围的虚构案例")
	fs.DurationVar(&ttl, "ttl", 24*time.Hour, "写入有效期，最长 30 天")
	fs.StringVar(&name, "case", "cache", "召回时的虚构样例，cache、control、normal-hit、missing")
	fs.IntVar(&budget, "budget", 5, "召回前的读取上限，1 到 7")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if fs.NArg() != 0 || *path == "" || (*scope != "lab" && *scope != "other") {
		return errors.New("请指定 -store 与有效的 -scope，不能有多余参数")
	}
	var invalid bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "case", "budget":
			invalid = invalid || *action != "recall"
		case "topic", "confirmed":
			invalid = invalid || *action == "recall"
		case "ttl":
			invalid = invalid || *action != "save"
		}
	})
	if invalid || ttl <= 0 || ttl > 30*24*time.Hour || budget < 1 || budget > 7 {
		return errors.New("操作与参数不匹配，请核对 experience -h")
	}
	result := experienceResult{Scope: *scope, Topic: topic}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	switch *action {
	case "recall":
		s, read, err := builtins.planFixture(name)
		if err != nil {
			return err
		}
		run := planRun{Mode: "offline", Budget: budget}
		if err := run.execute(ctx, s, read, "", nil); err != nil {
			return err
		}
		result.Current = run.Report.Evidence
		result.Topic, result.Reason = experienceQuery(result.Current)
		if result.Topic == "" {
			result.Status = "skipped"
			return enc.Encode(result)
		}
	case "save", "forget":
		if !confirmed || (topic != "cache" && topic != "database") {
			return errors.New("仅允许 -confirmed 确认写入或删除内置 cache、database 案例")
		}
	default:
		return errors.New("操作应为 save、recall 或 forget")
	}

	db, create, err := openExperience(*path, *action)
	if err != nil {
		return err
	}
	defer db.Close()
	tx := db.Update
	if *action == "recall" {
		tx = db.View
	}
	err = tx(func(t *bolt.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		marker := []byte("opsagent.orders.experience.v1")
		if create {
			if _, err := t.CreateBucket(marker); err != nil {
				return err
			}
		}
		b := t.Bucket(marker)
		if b == nil {
			return errors.New("文件不是独立经验库")
		}
		cur := t.Cursor()
		cur.First()
		if k, _ := cur.Next(); k != nil {
			return errors.New("经验库中存在其他数据集合")
		}
		key := []byte(result.Scope + "/" + result.Topic)
		raw := b.Get(key)
		now := clock().UTC()
		example := teachingCase(result.Topic)
		if *action == "forget" {
			result.Status = "absent"
			if raw == nil {
				return nil
			}
			result.Status = "deleted"
			return b.Delete(key)
		}
		if raw != nil {
			var old experience
			if strictJSON(raw, &old) != nil || old.ID != example.ID || old.Cause != example.Cause || old.Check != example.Check ||
				old.Confirmed.IsZero() || old.Confirmed.After(now) || !old.Expires.After(old.Confirmed) || old.Expires.Sub(old.Confirmed) > 30*24*time.Hour {
				return errors.New("历史案例内容或确认时间无效")
			}
			if now.Before(old.Expires) {
				if *action == "save" {
					return errors.New("已有有效案例，拒绝覆盖")
				}
				result.Status, result.Past = "hit", &old
				result.Next = result.Reason + "。参考旧案 " + old.ID + "，当前根因仍待验证。" + old.Check
				return nil
			}
		}
		if *action == "recall" {
			result.Status = "miss"
			if raw != nil {
				result.Status = "expired"
			}
			return nil
		}
		example.Confirmed, example.Expires = now, now.Add(ttl)
		data, err := json.Marshal(example)
		if err != nil {
			return err
		}
		result.Status, result.Past = "stored", &example
		return b.Put(key, data)
	})
	if err != nil {
		return err
	}
	return enc.Encode(result)
}
