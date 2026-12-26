"use strict";

const byID = id => document.getElementById(id);
const query = byID("query");
const source = byID("source");
const statusFilter = byID("status");
const detail = byID("detail");
const events = byID("events");
const refresh = byID("refresh");
const reset = byID("reset");
let historyRows = [];
let selectedID;

const sources = {
  mysql: "MySQL", redis: "Redis", rabbitmq: "RabbitMQ", aliyun: "阿里云",
  api: "API", db: "连接池", sql: "慢 SQL", host: "主机", logs: "应用日志", network: "网络"
};
const metrics = {
  oldest_trx_ms: "最老活跃事务时长", lock_waiters: "等锁事务数", max_lock_wait_ms: "最长锁等待",
  hit_rate_pct: "缓存命中率", connected_clients: "客户端连接数", memory_pct: "内存使用率",
  previous_lag: "期初积压", lag: "期末积压", in_per_s: "发布速率", out_per_s: "确认速率",
  cpu_pct: "CPU 使用率", previous_p95_ms: "前窗 P95", p95_ms: "当前 P95", requests: "请求数",
  errors_5xx: "5xx 错误数", pool_timeouts: "等待连接超时", upstream_errors: "上游错误",
  consumer_errors: "消费失败", in_use: "占用连接数", capacity: "连接上限", wait_ms: "获取连接 P95",
  previous_count: "前窗慢 SQL 数", count: "当前慢 SQL 数", max_ms: "最慢耗时",
  egress_mbps: "出口带宽", limit_mbps: "出口上限", loss_pct: "丢包率", rtt_ms: "往返时延"
};
const units = { ms: " ms", pct: "%", mbps: " Mbps", s: " 条/秒" };
const states = { alert: "告警", recovered: "已恢复", incomplete: "数据不全", ok: "正常" };
const aiStates = {
  disabled: "未启用", selected: "已采用", fallback: "已回退到规则", budget: "预算受限", skipped: "已跳过"
};
const notifyStates = { disabled: "未启用", sent: "已发送", failed: "发送失败", skipped: "已跳过" };

function label(map, key) {
  return Object.hasOwn(map, key) ? map[key] : key || "未知";
}

function node(tag, value, className) {
  const element = document.createElement(tag);
  if (value != null) element.textContent = value;
  if (className) element.className = className;
  return element;
}

function sourceNames(keys) {
  return (keys || []).map(key => label(sources, key)).join("、");
}

function state(value) {
  return node("span", label(states, value), "state " + (Object.hasOwn(states, value) ? value : ""));
}

// Group dates and compare sample intervals in UTC, retaining fractional precision.
function timestamp(raw) {
  const date = new Date(raw);
  if (!raw || !Number.isFinite(date.getTime())) return "时间未知";
  const fraction = raw.match(/\.\d+/);
  return date.toISOString().slice(0, 19).replace("T", " ") + (fraction ? fraction[0] : "");
}

function instant(raw) {
  const time = node("time", timestamp(raw) + " UTC");
  if (raw) time.dateTime = raw;
  return time;
}

function showLatest(latest) {
  const bar = byID("latest");
  const summary = bar.querySelector("summary");
  const evidence = byID("evidence");
  bar.hidden = !latest;
  summary.replaceChildren();
  evidence.replaceChildren();
  if (!latest) return;
  summary.append(node("strong", "最近检查"), state(latest.status), node("span", latest.service),
    instant(latest.at), node("span", "本轮采样", "toggle"));
  showSignals(evidence, latest);
  evidence.append(sampleBlock(latest.samples || []));
}

function showSignals(container, record) {
  if (record.signals?.length) {
    const signals = node("ul");
    for (const signal of record.signals) signals.append(node("li", signal));
    container.append(signals);
  }
  if (record.missing?.length) container.append(node("p", "缺少证据　" + sourceNames(record.missing), "missing"));
}

function findingBlock(title, findings) {
  const block = node("section");
  block.append(node("h3", title));
  for (const finding of findings) {
    const item = node("div", null, "finding");
    item.append(node("p", finding.hypothesis));
    if (finding.verify) {
      const verify = node("p");
      verify.append(node("strong", "验证建议"), finding.verify);
      item.append(verify);
    }
    if (finding.sources?.length) item.append(node("small", "依据　" + sourceNames(finding.sources)));
    block.append(item);
  }
  if (!findings.length) block.append(node("p", "没有记录排查假设。", "muted"));
  return block;
}

function sampleBlock(samples) {
  const block = node("section");
  block.append(node("h3", "采样证据"));
  if (!samples.length) block.append(node("p", "没有可用的采样指标。", "muted"));
  for (const sample of samples) {
    const row = node("div", null, "sample");
    const start = timestamp(sample.start);
    let end = timestamp(sample.end);
    if (start.slice(0, 10) === end.slice(0, 10) && end.length > 10) end = end.slice(11);
    const heading = node("div", null, "line");
    heading.append(node("h4", label(sources, sample.source)), node("time", start + " 至 " + end + " UTC"));
    row.append(heading);
    const values = node("dl");
    for (const [key, value] of Object.entries(sample.metrics || {})) {
      const pair = node("div");
      const term = node("dt", label(metrics, key));
      const suffix = key.split("_").pop();
      let unit = "";
      if (Object.hasOwn(metrics, key)) {
        term.append(node("code", key));
        unit = units[suffix] || "";
      }
      pair.append(term, node("dd", value + unit));
      values.append(pair);
    }
    row.append(values.childElementCount ? values : node("p", "未记录指标", "muted"));
    block.append(row);
  }
  return block;
}

function showDetail(record) {
  detail.replaceChildren();
  if (!record) {
    detail.append(node("p", "试试其他服务名称、事件状态或数据来源。", "muted"));
    return;
  }
  const title = node("div", null, "title");
  title.append(node("h2", record.service), state(record.status));
  const meta = node("div", null, "meta");
  meta.append(instant(record.at), node("code", "ID " + record.id));
  const summary = node("div", null, "meta");
  summary.append(
    node("span", sourceNames(record.sources) || "未记录来源"),
    node("span", "AI 排序　" + label(aiStates, record.ai_status)),
    node("span", "通知　" + label(notifyStates, record.notify_status), record.notify_status === "failed" ? "alert" : "")
  );
  detail.append(title, meta, summary);
  if (record.pending) detail.append(node("p", "事件发生时仍在冷却期，已暂缓处理。", "missing"));
  showSignals(detail, record);
  if (record.ai) {
    const ranking = node("section", null, "ranking");
    ranking.append(node("h3", "AI 排查顺序"), node("p", "优先核实　" + record.ai.hypothesis));
    if (record.ai.verify && !record.findings?.some(f => f.verify === record.ai.verify)) {
      ranking.append(node("p", "验证建议　" + record.ai.verify));
    }
    if (record.alternative) ranking.append(node("p", "备选方向　" + record.alternative.hypothesis));
    if (record.usage) ranking.append(node("small", "模型用量　" + record.usage.total_tokens + " 个词元"));
    detail.append(ranking);
  }
  detail.append(findingBlock("规则分析", record.findings || []));
  detail.append(sampleBlock(record.samples || []));
  const back = node("button", "返回事件列表");
  back.addEventListener("click", () => events.querySelector('[aria-current="true"]').focus());
  detail.append(back);
}

function render() {
  const term = query.value.trim().toLowerCase();
  const rows = historyRows.filter(row =>
    (!source.value || row.sources?.includes(source.value)) &&
    (!statusFilter.value || row.status === statusFilter.value) &&
    [row.service, row.id].some(text => text.toLowerCase().includes(term))
  );
  const current = rows.find(row => row.id === selectedID) || rows[0];
  selectedID = current?.id;
  byID("count").textContent = rows.length + " / " + historyRows.length + " 条";
  byID("empty").hidden = historyRows.length !== 0;
  document.querySelector(".workspace").hidden = historyRows.length === 0;
  reset.hidden = rows.length !== 0;
  events.replaceChildren();
  if (!rows.length) events.append(node("p", "没有匹配的事件。", "muted"));
  let day;
  for (const row of rows) {
    const at = timestamp(row.at);
    if (day !== at.slice(0, 10)) {
      day = at.slice(0, 10);
      events.append(node("h2", day + " UTC"));
    }
    const button = node("button");
    const line = node("span", null, "line");
    line.append(node("strong", row.service), state(row.status));
    const meta = node("span", null, "meta");
    meta.append(node("time", at.slice(11, 19)), node("span", sourceNames(row.sources)));
    button.append(line, meta);
    const hint = row.signals?.[0] || (row.missing?.length && "缺少 " + sourceNames(row.missing));
    if (hint) button.append(node("span", hint, "hint"));
    if (row === current) button.setAttribute("aria-current", "true");
    button.addEventListener("click", () => {
      events.querySelector('[aria-current="true"]')?.removeAttribute("aria-current");
      button.setAttribute("aria-current", "true");
      selectedID = row.id;
      showDetail(row);
      detail.focus({preventScroll: true});
      const box = detail.getBoundingClientRect();
      if (box.top < 0 || box.top > window.innerHeight / 3) detail.scrollIntoView();
    });
    events.append(button);
  }
  showDetail(current);
  const active = events.querySelector('[aria-current="true"]');
  events.scrollTop = active ? Math.max(0, active.offsetTop + active.offsetHeight - events.clientHeight) : 0;
}

async function load(background = false) {
  if (refresh.disabled) return;
  refresh.disabled = true;
  const updated = byID("updated");
  const previous = updated.textContent;
  if (!background) updated.textContent = "正在读取…";
  const error = byID("error");
  error.textContent = "";
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), 10000);
  try {
    const response = await fetch("/api/incidents", {
      mode: "same-origin", redirect: "error", cache: "no-store", signal: controller.signal
    });
    if (!response.ok) throw new Error();
    const data = await response.json();
    if (!Array.isArray(data.incidents) || data.incidents.some(row =>
      !row || typeof row.service !== "string" || typeof row.id !== "string"
    )) throw new Error();
    byID("demo").hidden = !data.demo;
    if (background && data.incidents[0]?.id === historyRows[0]?.id) {
      showLatest(data.latest);
      updated.textContent = "刷新于 " + new Date().toISOString().slice(11, 19) + " UTC";
      return;
    }
    if (selectedID === historyRows[0]?.id) selectedID = undefined;
    historyRows = data.incidents;
    const filter = source.value;
    source.length = 1;
    for (const key of new Set(historyRows.flatMap(row => row.sources || []))) {
      source.add(new Option(label(sources, key), key));
    }
    if ([...source.options].some(option => option.value === filter)) source.value = filter;
    showLatest(data.latest);
    render();
    updated.textContent = "刷新于 " + new Date().toISOString().slice(11, 19) + " UTC";
  } catch {
    updated.textContent = previous;
    error.textContent = "无法读取事件记录。请确认本机服务正在运行，然后刷新。" + (previous ? "当前仍显示上次读取的数据。" : "");
  } finally {
    clearTimeout(timer);
    refresh.disabled = false;
  }
}

query.addEventListener("input", render);
source.addEventListener("change", render);
statusFilter.addEventListener("change", render);
reset.addEventListener("click", () => {
  query.value = source.value = statusFilter.value = "";
  render();
  query.focus();
});
refresh.addEventListener("click", () => load());
setInterval(() => {
  if (!document.hidden && !events.contains(document.activeElement)) load(true);
}, 5000);
load();
