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
  api: "API", db: "连接池", sql: "慢 SQL", host: "主机", logs: "应用日志", network: "网络",
  cri: "CRI", outcomes: "业务结果", victorialogs: "VictoriaLogs", discovery: "接口发现"
};
const metrics = {
  oldest_trx_ms: "最老活跃事务时长", lock_waiters: "等锁事务数", max_lock_wait_ms: "最长锁等待",
  hit_rate_pct: "缓存命中率", connected_clients: "客户端连接数", memory_pct: "内存使用率",
  previous_lag: "期初积压", lag: "期末积压", in_per_s: "发布速率", out_per_s: "确认速率",
  cpu_pct: "CPU 使用率", previous_p95_ms: "前窗 P95", p95_ms: "当前 P95", requests: "请求数",
  p50_ms: "当前 P50", p99_ms: "当前 P99", matched: "匹配请求数",
  stdout: "标准输出行数", stderr: "标准错误行数", success: "业务成功数", failure: "业务失败数",
  cancelled: "已取消数", unknown: "结果未知数", decidable: "可判定请求数",
  http_200_failures: "HTTP 200 业务失败数",
  errors_5xx: "5xx 错误数", pool_timeouts: "等待连接超时", upstream_errors: "上游错误",
  consumer_errors: "消费失败", in_use: "占用连接数", capacity: "连接上限", wait_ms: "获取连接 P95",
  previous_count: "前窗慢 SQL 数", count: "当前慢 SQL 数", max_ms: "最慢耗时",
  egress_mbps: "出口带宽", limit_mbps: "出口上限", loss_pct: "丢包率", rtt_ms: "往返时延"
};
const units = { ms: " ms", pct: "%", mbps: " Mbps", s: " 条/秒" };
const states = { watch: "仅观察", alert: "告警", recovered: "已恢复", incomplete: "数据不全", ok: "正常" };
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

const routeSelect = byID("trend-route");
const percentiles = ["p50", "p95", "p99"];
let trendWindows = [];
let minuteMode = false;

// Anchor the chart to the journal's last closed minute, including when
// replaying an old read-only file. Empty slots mark gaps, never observations.
function minuteWindows(records) {
  const minute = 60000;
  const slots = new Map();
  for (const point of Array.isArray(records) ? records : []) {
    const at = Date.parse(point?.end);
    if (!Number.isFinite(at) || at % minute !== 0 || !Array.isArray(point.routes)) continue;
    slots.set(at, point.routes.filter(row => typeof row?.route_label === "string" && row.route_label));
  }
  if (!slots.size) return [];
  const last = Math.max(...slots.keys());
  const start = Math.max(Math.min(...slots.keys()), last - 59 * minute);
  const windows = [];
  for (let at = start; at <= last; at += minute) {
    const end = new Date(at).toISOString().replace(".000Z", "Z");
    windows.push({end, at, span: minute, rows: slots.get(at) || []});
  }
  return windows;
}

function minutePoint(w, name) {
  const row = w.rows.find(r => r.route_label === name);
  const values = percentiles.map(key => row?.[key + "_ms"]);
  const valid = row?.state === "ready" && Number.isSafeInteger(row.matched) && row.matched > 0 &&
    values.every(v => Number.isSafeInteger(v) && v >= 0);
  const count = n => valid && Number.isSafeInteger(n) && n >= 0 && n <= row.matched ? n : null;
  let status = row ? label(streamStates, row.state) : "未记录";
  if (row?.state === "ready") status = valid ? "已采样" : "数据不全";
  if (row?.state === "idle") status = "本分钟未见目标请求";
  return {...w, status, values: valid ? values : null, requests: count(row?.matched),
    slow: count(row?.slow_requests), errors: count(row?.errors_5xx)};
}

function showTrend(data) {
  trendWindows = minuteWindows(data.cri_trend);
  minuteMode = trendWindows.length > 0;
  if (minuteMode) {
    const routes = new Set(trendWindows.flatMap(w => w.rows.map(r => r.route_label)));
    selectTrend(routes, true);
    return;
  }
  // The latest check can also be the newest transition. A repeated read of
  // the same export window replaces the older measurement for that window.
  const records = data.latest ? [data.latest, ...data.incidents] : data.incidents;
  const seen = new Set();
  const routes = new Set();
  let enabled = false;
  for (const record of records) {
    const api = record.samples?.find(s => s.source === "api");
    const rank = api?.route_ranking;
    if (!api && !record.missing?.includes("api")) continue;
    if (rank) enabled = true;
    const end = api?.end || record.at;
    const at = Date.parse(end);
    if (!Number.isFinite(at) || seen.has(at)) continue;
    seen.add(at);
    const rows = [...(rank?.rows || []), ...(rank?.unranked || [])];
    for (const row of rows) routes.add(row.template);
    trendWindows.push({end, at, span: at - Date.parse(api?.start), rows, minimum: rank?.min_requests});
  }
  trendWindows.sort((a, b) => a.at - b.at);
  selectTrend(routes, enabled);
}

function selectTrend(routes, enabled) {
  byID("trend").hidden = !enabled;
  byID("trend-title").textContent = minuteMode ? "CRI 接口趋势 · 最近 60 分钟" : "接口耗时趋势";
  byID("trend-note").textContent = minuteMode
    ? "按完整分钟统计 · 分钟结束时间（UTC）· 耗时（ms）· 滚动窗口的告警样本门槛不影响每分钟读数"
    : "状态变更与最近检查 · 窗末时间（UTC）· 耗时（ms）";
  byID("trend-low").hidden = minuteMode;
  byID("trend-toggle").textContent = minuteMode ? "查看每分钟数值" : "查看各窗数值";
  byID("trend-rows").className = minuteMode ? "minutes" : "";
  const selected = routeSelect.value;
  const names = [...routes].sort();
  if (names.length !== routeSelect.children.length || names.some((v, i) => routeSelect.children[i].value !== v)) {
    routeSelect.replaceChildren(...names.map(name => new Option(name, name)));
    if (routes.has(selected)) routeSelect.value = selected;
  }
  routeSelect.parentElement.hidden = !routes.size;
  byID("trend-empty").hidden = routes.size > 0;
  byID("trend-data").hidden = !routes.size;
  if (routes.size) drawTrend();
  else {
    byID("trend-rows").replaceChildren();
    byID("plot").replaceChildren();
  }
}

function drawTrend() {
  const points = trendWindows.map(w => {
    if (minuteMode) return minutePoint(w, routeSelect.value);
    const row = w.rows.find(r => r.template === routeSelect.value);
    const values = percentiles.map(key => row?.[key + "_ms"]);
    const valid = row?.requests > 0 && values.every(v => Number.isFinite(v) && v >= 0);
    return {...w, values: valid ? values : null, requests: row?.requests, low: valid && row.requests < w.minimum};
  });
  const headers = [minuteMode ? "分钟结束（UTC）" : "时间（UTC）", "请求数", "P50", "P95", "P99",
    ...(minuteMode ? ["慢请求数", "5xx 数", "采样状态"] : ["样本"])];
  byID("trend-head").replaceChildren(...headers.map(name => node("th", name)));
  const rows = points.map(p => {
    const tr = node("tr");
    const th = node("th");
    th.scope = "row";
    th.append(instant(p.end));
    if (!p.span) th.append("（检查时间）");
    tr.append(th, node("td", p.requests ?? "—"));
    for (const value of p.values || ["—", "—", "—"]) tr.append(node("td", value));
    if (minuteMode) tr.append(node("td", p.slow ?? "—"), node("td", p.errors ?? "—"));
    const status = minuteMode ? p.status : !p.values ? "缺失" : p.low ? "低样本" : "达门槛";
    tr.append(node("td", status, p.low || !p.values ? "incomplete" : ""));
    headers.forEach((name, i) => { tr.children[i].dataset.label = name; });
    return tr;
  });
  byID("trend-rows").replaceChildren(...rows.reverse());
  plotLatency(points);
}

function plotLatency(points) {
  const plot = byID("plot");
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  function mark(tag, attrs, cls) {
    const el = document.createElementNS(svg.namespaceURI, tag);
    for (const [key, value] of Object.entries(attrs)) el.setAttribute(key, value);
    el.setAttribute("class", cls);
    svg.append(el);
  }
  const first = points[0], last = points.at(-1);
  const max = Math.max(1, ...points.flatMap(p => p.values || []));
  const x = p => (first === last ? 50 : 2 + 96 * (p.at - first.at) / (last.at - first.at)) + "%";
  const y = v => 128 - 116 * v / max;
  for (const v of [max, 0]) mark("line", {x1: 0, x2: "100%", y1: y(v), y2: y(v)}, "grid");
  for (const [i, p] of points.entries()) {
    if (!p.values) {
      mark("line", {x1: x(p), x2: x(p), y1: 8, y2: 132}, "gap");
      continue;
    }
    const prev = points[i - 1];
    percentiles.forEach((key, j) => {
      const cy = y(p.values[j]);
      if (prev?.values && !p.low && !prev.low && prev.span === p.span && p.at - prev.at <= p.span) {
        mark("line", {x1: x(prev), y1: y(prev.values[j]), x2: x(p), y2: cy}, key);
      }
      mark("circle", {cx: x(p), cy, r: 5 - j}, key + (p.low ? " low" : ""));
    });
  }
  const scale = node("div", null, "scale");
  scale.append(node("span", max), node("span", 0));
  const range = node("div", null, "line");
  range.append(instant(first.end));
  if (first !== last) range.append(instant(last.end));
  plot.replaceChildren(scale, svg, range);
}

routeSelect.addEventListener("change", drawTrend);

const streamStates = {
  ready: "已追平", catching_up: "正在追平", partial: "等待末行写完",
  history_gap: "历史可能不完整", unavailable: "读取失败", empty: "窗口内未见匹配请求",
  stale: "缺少新的请求样本", idle: "最近完整分钟未见本接口请求"
};
const gapReasons = {
  truncated: "文件截断或内容变化", missing_archive: "找不到归档文件",
  archive_sequence: "归档编号不连续或顺序不明", archive_changed: "归档内容变化",
  partial_archive: "归档末行不完整"
};

function streamRate(n, matched) {
  const pct = n * 100 / matched;
  return pct > 0 && pct < 0.01 ? "<0.01%" : pct.toFixed(2) + "%";
}

function underMinimum(s) {
  return s?.state === "ready" && !s.history_gap && Number.isSafeInteger(s.min_requests) &&
    Number.isSafeInteger(s.matched) && s.matched > 0 && s.matched < s.min_requests;
}

function streamBlock(s, heading) {
  const panel = node("section", null, "stream");
  const title = node("div", null, "line");
  const count = n => Number.isSafeInteger(n) && n >= 0;
  const windowLabel = count(s.window_minutes) && s.window_minutes > 0 ? " · " + s.window_minutes + " 分钟窗口" : "";
  const gap = s.history_gap || s.state === "history_gap";
  const complete = s.state === "ready" && !gap;
  const status = gap ? streamStates.history_gap : label(streamStates, s.state);
  title.append(node(heading, "CRI 增量监控" + windowLabel), node("span", status, "state " + (complete ? "ok" : "incomplete")));
  panel.append(title);
  if (gap) {
    const reason = Object.hasOwn(gapReasons, s.gap_reason) ? gapReasons[s.gap_reason] : "原因未知";
    panel.append(node("p", "历史缺口风险 · " + reason + "。请核对归档与业务序号。", "missing"));
  }

  if (underMinimum(s)) {
    panel.append(node("p", "滚动窗口样本不足（" + s.matched + "/" + s.min_requests +
      " 次）。暂不依据 P95 告警或判定恢复，仍检查 5xx 等信号。", "missing"));
  }

  // Missing or stale observations must never become zero latency or a zero error rate.
  const valid = count(s.matched) && s.matched > 0 && ["ready", "history_gap"].includes(s.state);
  const values = node("dl");
  function metric(name, value, ratio) {
    const pair = node("div");
    const dd = node("dd", value);
    if (ratio) dd.append(node("small", ratio));
    pair.append(node("dt", name), dd);
    values.append(pair);
  }
  function share(name, n) {
    if (!valid || !count(n) || n > s.matched) return metric(name, "—");
    metric(name, n, streamRate(n, s.matched));
  }
  metric("匹配请求", valid ? s.matched : "—");
  metric("P95", valid && count(s.p95_ms) ? s.p95_ms + " ms" : "—");
  if (count(s.threshold_ms) && s.threshold_ms > 0) {
    share("耗时 ≥ " + s.threshold_ms + " ms", s.slow_requests);
  }
  share("HTTP 5xx", s.errors_5xx);
  const meta = node("div", null, "meta");
  // A persistent gap can mask an unreadable file. Zero then means unknown.
  const progress = n => s.state !== "unavailable" && count(n) && (!gap || valid || n > 0) ? n : "—";
  meta.append(node("span", "当前文件积压 " + progress(s.backlog_bytes) + " B"),
    node("span", "待处理文件 " + progress(s.pending_files)));
  if (["ready", "idle", "empty", "stale"].includes(s.state) && count(s.other_requests)) {
    meta.append(node("span", "最近完整分钟内同文件其他请求 " + s.other_requests + " 条"));
  }
  if (!gap && ["empty", "stale"].includes(s.state)) {
    meta.append(node("span", "仅凭当前样本无法判断日志是否中断。", "incomplete"));
  }
  if (valid && !complete) meta.append(node("span", "仅统计已读取的请求", "incomplete"));
  panel.append(values, meta);
  if (s.triage) {
    const notes = node("dl", null, "triage");
    for (const [key, name] of [["known", "已知"], ["unknown", "待确认"], ["next_check", "下一项只读核查"]]) {
      const text = s.triage[key];
      if (typeof text !== "string" || !text.trim()) continue;
      const row = node("div");
      row.append(node("dt", name), node("dd", text));
      notes.append(row);
    }
    if (notes.children.length) panel.append(notes);
  }
  return panel;
}

function routesOf(record) {
  return Array.isArray(record?.cri_routes) ? record.cri_routes.filter(r => r && typeof r === "object") : [];
}

function routeName(route) {
  return typeof route.route_label === "string" && route.route_label.trim() ? route.route_label : "未命名接口";
}

// Prefer the child that changed. A service can stay in alert while a
// different endpoint fails or recovers.
function focusRoute(routes, term = "", status = "") {
  const filtered = routes.filter(r => !status || r.status === status);
  const named = filtered.filter(r => routeName(r).toLowerCase().includes(term));
  if (named.length) routes = named;
  else if (filtered.length) routes = filtered;
  return routes.find(r => r.changed && r.status === "alert") || routes.find(r => r.changed) ||
    routes.find(r => r.status === "alert") || routes.find(r => r.status === "incomplete") || routes[0];
}

function routeHint(routes, term, status) {
  const focus = focusRoute(routes, term, status);
  const others = routes.filter(r => r !== focus && r.changed).length;
  return routeName(focus) + " · " + label(states, focus.status) + (others ? " · 另有 " + others + " 个接口变化" : "");
}

function tailHint(record) {
  if (record.cri_tail_event === "partial") return "共享日志末行连续两轮未写完";
  if (record.cri_tail_event === "complete") return "共享日志末行已补齐";
  return "";
}

function routePanels(record, routes, heading, previous) {
  const group = node("div", null, "cri-routes");
  const tail = tailHint(record);
  if (tail) {
    const partial = record.cri_tail_event === "partial";
    group.append(node("p", tail + (partial ? "。各接口暂缺完整证据。" : "。请分别查看各接口的状态。"),
      partial ? "missing" : "muted"));
  }
  const focus = previous ? focusRoute(routes) : focusRoute(routes, query.value?.trim().toLowerCase(), statusFilter.value);
  const compact = previous && globalThis.matchMedia?.("(max-width: 680px)").matches;
  const prior = new Map();
  // Refresh only the data. Preserve the operator's open and closed rows.
  for (const row of previous?.querySelectorAll(".cri-route") || []) prior.set(row.dataset.route, row.open);
  for (const route of routes) {
    const name = routeName(route);
    const row = node("details", null, "cri-route");
    row.dataset.route = name;
    row.open = prior.get(name) ?? (!compact && route === focus);
    const summary = node("summary");
    summary.append(node("strong", name), state(route.status));
    const s = route.stream;
    const hasSample = s?.state === "ready" && !s.history_gap && Number.isSafeInteger(s.matched) && s.matched > 0;
    const shared = s?.history_gap || s?.state === "history_gap";
    const notice = shared ? record.notify_status : route.notify_status;
    let metric = s ? label(streamStates, shared ? "history_gap" : s.state) : "缺少采样";
    if (hasSample && Number.isSafeInteger(s.p95_ms) && s.p95_ms >= 0) metric = s.matched + " 次 · P95 " + s.p95_ms + " ms";
    if (hasSample && Number.isSafeInteger(s.errors_5xx) && s.errors_5xx > 0 && s.errors_5xx <= s.matched) {
      metric += " · 5xx " + streamRate(s.errors_5xx, s.matched);
    }
    if (underMinimum(s)) metric += " · 滚动窗样本不足";
    summary.append(node("span", metric, underMinimum(s) ? "incomplete" : "muted"),
      node("span", (shared ? "共享通知 " : "通知 ") + label(notifyStates, notice), notice === "failed" ? "alert" : "muted"),
      node("span", "详情", "toggle"));
    if (Array.isArray(route.signals) && route.signals.length) {
      summary.append(node("span", route.signals.join("、"), "route-signals"));
    }
    row.append(summary);
    if (route.pending) row.append(node("p", "仍在冷却期，已暂缓处理。", "missing"));
    if (s) row.append(streamBlock(s, heading));
    else row.append(node("p", "没有可用的采样指标。", "muted"));
    if (route.ai) row.append(findingBlock("AI 排查顺序", [route.ai]));
    group.append(row);
  }
  return group;
}

const discoveryStates = {
  ready: "已采样", empty: "窗口内未见请求", partial: "数据不完整", catching_up: "正在追平",
  history_gap: "历史可能不完整", unavailable: "数据不可用", capacity: "已达容量上限"
};
const discoveryStatuses = {
  alert: "告警", watch: "仅观察", ok: "正常", learning: "学习中", low_volume: "样本不足", unknown: "业务结果未知"
};
const confidenceLevels = {low: "低", medium: "中", high: "高"};
const baselineSources = {
  same_time: "过去 7 天同时段", recent: "前 7 个固定窗口", learning: "基线学习中", frozen: "触发告警时的基线"
};
const discoveryReasons = {
  relative_p95: "P95 较基线升高", absolute_p95: "P95 达到绝对阈值", http_5xx: "HTTP 5xx 占比超标",
  extreme_latency: "单次请求极慢", slow_fraction: "慢请求占比超标", business_failure: "业务返回码异常"
};

function discoveredRoutes(d) {
  return d?.state === "ready" && Array.isArray(d.routes) ? d.routes.filter(r => typeof r?.id === "string" && r.id) : [];
}

function unresolvedIDs(d) {
  return Array.isArray(d?.unresolved) ? d.unresolved.filter(id => typeof id === "string" && id) : [];
}

function discoveryName(r) {
  return [r.method, r.template || r.id].filter(Boolean).join(" ");
}

function discoveryMatch(r, term) {
  return discoveryName(r).toLowerCase().includes(term) || r.id.toLowerCase().includes(term);
}

function discoveryHint(d, term, status) {
  const rows = discoveredRoutes(d);
  const pending = unresolvedIDs(d);
  const match = term && rows.find(r => discoveryMatch(r, term) && (!status || r.status === status));
  if (match) return discoveryName(match) + " · " + label(discoveryStatuses, match.status);
  const id = term && pending.find(id => id.toLowerCase().includes(term));
  if (id) return id + " · 先前告警待确认";
  const alert = rows.find(r => r.status === "alert");
  if (alert) return discoveryName(alert) + " · 告警";
  if (pending.length) return pending.length + " 个接口的先前告警待确认";
  const focus = rows.find(r => r.status === "watch") || rows.find(r => r.status === "unknown");
  if (focus) return discoveryName(focus) + " · " + label(discoveryStatuses, focus.status);
  return "接口发现 · " + label(discoveryStates, d.state);
}

function validCount(n) {
  return Number.isSafeInteger(n) && n >= 0;
}

function queryCost(stats) {
  const line = node("div", null, "meta");
  line.append(node("strong", "查询成本"));
  for (const [key, title, unit] of [
    ["queries", "查询", " 次"], ["cache_hits", "缓存命中", " 次"], ["rows", "行数", ""],
    ["bytes", "数据量", " B"], ["elapsed_ms", "耗时", " ms"], ["failed_queries", "失败", " 次"]
  ]) {
    const n = stats[key];
    const failed = key === "failed_queries" && validCount(n) && n > 0;
    line.append(node("span", title + " " + (validCount(n) ? n + unit : "—"), failed ? "incomplete" : ""));
  }
  return line;
}

function hasBusinessCodes(r) {
  return r.policy?.business_enabled ?? (r.business_known != null);
}

const reviewNames = {
  latency: "请求耗时", http: "HTTP 错误", business: "业务失败", application: "应用错误",
  mysql: "MySQL", redis: "Redis", rabbitmq: "RabbitMQ"
};

function reviewName(key) {
  return Object.hasOwn(reviewNames, key) ? reviewNames[key] : "未知方向";
}

function sampleSummary(sample, link) {
  const business = {success: "成功", failure: "失败"};
  const parts = [validCount(sample?.duration_ms) ? sample.duration_ms + " ms" : "耗时未知",
    validCount(sample?.status) && sample.status >= 100 && sample.status <= 599 ? "HTTP " + sample.status : "状态未知",
    "业务" + (Object.hasOwn(business, sample?.business) ? business[sample.business] : "未知")];
  if (!link) return parts.join(" · ");
  if (link.state !== "matched") return parts.join(" · ") + " · 事件未可靠关联";
  if (validCount(link.errors)) parts.push("关联错误 " + link.errors + " 次");
  const deps = link.dependencies;
  for (const kind of ["mysql", "redis", "rabbitmq"]) {
    const item = deps?.by_kind?.[kind];
    if (!item || item.state === "missing") continue;
    const times = [];
    if (validCount(item.max_ms)) times.push("最长调用 " + item.max_ms + " ms");
    if (validCount(item.max_wait_ms)) times.push("最长等待 " + item.max_wait_ms + " ms");
    if (Array.isArray(deps.disagreement) && deps.disagreement.includes(kind)) times.push("与窗口信号不一致");
    if (times.length) parts.push(reviewName(kind) + " " + times.join("，"));
  }
  return parts.join(" · ");
}

function casebookPanel(a, status) {
  const section = node("section", null, "casebook");
  section.append(node("strong", "历史参考 · 仅供核查"));
  function note(text) {
    section.append(node("small", text, "muted"));
    return section;
  }
  if (status === "disabled") return note("本次未启用案例库。");
  if (status === "omitted") return note("报告空间不足，历史参考已省略。");
  const recall = a.case_recall;
  if (recall?.status === "insufficient") return note("当前证据不足，未检索案例。");
  if (recall?.status === "no_match") return note("没有符合当前范围和信号的历史案例。");
  // Older reports can have a route-level result without a report-level flag.
  if (recall?.status !== "matched" || !Array.isArray(recall.references)) {
    return note("此报告未记录案例检索结果。");
  }
  const refs = recall.references.slice(0, 3).filter(ref =>
    typeof ref?.id === "string" && /^KB-[0-9]{4,10}$/.test(ref.id) &&
    Number.isSafeInteger(ref.revision) && ref.revision > 0 && ref.revision <= 999999 &&
    Array.isArray(ref.matched_signals) && ref.matched_signals.length > 0 &&
    ref.matched_signals.length <= Object.keys(reviewNames).length &&
    ref.matched_signals.every(key => typeof key === "string" && Object.hasOwn(reviewNames, key)) &&
    typeof ref.next_check === "string" && ref.next_check.trim());
  if (!refs.length) return note("历史引用不完整，无法展示。");
  note("命中信号相似，仍需用当前请求验证，不能据此确认根因。");
  for (const ref of refs) {
    const item = node("div", null, "casebook-item");
    const cited = ref.cited === true && ref.matched_signals.includes(a.review?.primary);
    item.append(node("strong", ref.id + " · 修订 " + ref.revision + (cited ? " · AI 已引用" : "")),
      node("span", "命中信号 · " + ref.matched_signals.map(reviewName).join("、")),
      node("span", "只读核查 · " + ref.next_check));
    section.append(item);
  }
  return section;
}

function diagnosisPanel(r, expanded, casebookStatus) {
  const a = r.rca;
  const samples = Array.isArray(a.samples) ? a.samples.slice(0, 3) : [];
  const panel = node("details", null, "route-diagnosis");
  panel.dataset.route = r.id;
  panel.open = expanded;
  const summary = node("summary", "排查证据 · " + samples.length + " 条样本");
  summary.append(node("span", "根因待确认", "incomplete"));
  panel.append(summary);
  function line(name, value, tone) {
    if (typeof value !== "string" || !value.trim()) return;
    const row = node("div", null, "diagnosis-line");
    row.append(node("strong", name, tone), node("span", value));
    panel.append(row);
  }
  const o = r.overlap;
  if (o && [o.threshold_ms, o.slow, o.slow_failed, o.slow_unknown, r.requests].every(validCount) &&
      o.threshold_ms > 0 && o.slow <= r.requests && o.slow_failed + o.slow_unknown <= o.slow) {
    line("整窗交集", "≥ " + o.threshold_ms + " ms 的 " + o.slow + " 次请求中，业务失败 " +
      o.slow_failed + " 次，结果未知 " + o.slow_unknown + " 次。");
  }
  for (const f of Array.isArray(a.findings) ? a.findings : []) {
    const index = f?.sample_index;
    const ref = validCount(index) && index < samples.length ? " · 样本 " + (index + 1) : "";
    line("观察" + ref, f?.observation);
    line("只读核查", f?.next_check, "check-label");
  }
  if (samples.length) {
    panel.append(node("small", "样本仅作举例，比例按整个窗口统计。调用和等待可能重叠。", "muted"));
    samples.forEach((s, i) => line("样本 " + (i + 1), sampleSummary(s, a.application_events?.[i])));
  }
  for (const gap of Array.isArray(a.missing) ? a.missing : []) line("证据缺口", gap, "incomplete");
  const v = a.review;
  if (v?.primary) {
    line("AI 建议", "优先核实" + reviewName(v.primary) + (v.alternative ? "，备选为" + reviewName(v.alternative) : "") + "。");
    const refs = {p95_ms: "当前 P95", errors_5xx: "HTTP 5xx 数", business_failures: "业务失败数",
      samples_with_errors: "关联错误样本数", mysql_slow_samples: "MySQL 慢样本数",
      redis_slow_samples: "Redis 慢样本数", rabbitmq_slow_samples: "RabbitMQ 慢样本数"};
    if (Object.hasOwn(refs, v.evidence)) line("引用证据", refs[v.evidence]);
    if (v.counter) line("相反信号", "样本与窗口信号有差异，请分别核实。", "incomplete");
    line("下一步", v.next_check, "check-label");
    const status = v.assessment?.status;
    const verdict = {aligned: "与本地优先级一致", disagrees: "与本地优先级不一致，请复核交集", inconclusive: "证据不足，无法比较优先级"};
    if (Object.hasOwn(verdict, status)) line("规则对照", verdict[status] + "。此对照不能确认根因。", status === "disagrees" ? "incomplete" : "");
  }
  panel.append(casebookPanel(a, casebookStatus));
  return panel;
}

function discoveryEvidence(r, columns, expanded, casebookStatus) {
  const policy = r.policy;
  const sampled = validCount(r.requests) && r.requests > 0;
  // Slow requests use total traffic. Business failures use only known return codes.
  function fraction(n, total) {
    if (!sampled || !validCount(total) || total === 0 || total > r.requests || !validCount(n) || n > total) return null;
    return n + "/" + total + "（" + streamRate(n, total) + "）";
  }
  const evidence = node("div", null, "route-evidence");
  evidence.append(node("span", "最慢 " + (sampled && validCount(r.max_ms) ? r.max_ms + " ms" : "—")),
    node("span", "慢请求 " + (fraction(r.slow_requests, r.requests) ?? "—")));
  if (hasBusinessCodes(r)) {
    const known = sampled && validCount(r.business_known) && r.business_known <= r.requests;
    const unknown = known ? r.requests - r.business_known : null;
    const failures = fraction(r.business_failures, r.business_known);
    const http200 = failures && validCount(r.business_failed_200) && r.business_failed_200 <= r.business_failures;
    evidence.append(node("span", "业务失败 " + (failures ?? "—") +
      (http200 ? " · 其中 HTTP 200 有 " + r.business_failed_200 + " 次" : "")));
    if (unknown) {
      evidence.append(node("span", "返回码未知 " + unknown + " 次", "incomplete"));
      if (failures) evidence.append(node("span", "告警按全部请求计算 " + fraction(r.business_failures, r.requests)));
    }
  } else if (policy?.business_enabled === false) {
    evidence.append(node("span", "业务码检查未启用", "muted"));
  }
  const row = node("tr", null, "discovery-evidence");
  const cell = node("td");
  row.setAttribute("aria-label", discoveryName(r) + " 的采样证据与阈值");
  cell.colSpan = columns;
  cell.append(evidence);
  if (policy) {
    const limits = [];
    function threshold(name, value, unit) {
      const valid = unit === "%" ? Number.isFinite(value) && value <= 100 : validCount(value);
      if (valid && value > 0) limits.push(name + " ≥ " + value + unit);
    }
    threshold("请求数", policy.min_requests, " 次");
    threshold("P95", policy.api_p95_ms, " ms");
    threshold("慢请求", policy.slow_ms, " ms");
    threshold("慢请求占比", policy.slow_percent, "%");
    threshold("极慢请求", policy.extreme_ms, " ms");
    if (policy.business_enabled) threshold("业务失败率", policy.business_percent, "%");
    if (limits.length) cell.append(node("small", (policy.custom ? "自定义阈值" : "默认阈值") + " · " + limits.join(" · ")));
  }
  if (r.rca) cell.append(diagnosisPanel(r, expanded, casebookStatus));
  row.append(cell);
  return row;
}

function discoveryRow(r, headers) {
  const row = node("tr");
  const name = node("th", discoveryName(r));
  name.scope = "row";
  if (r.template) name.append(node("small", r.id));
  row.append(name);
  function cell(value) {
    const td = node("td", value);
    td.dataset.label = headers[row.children.length];
    row.append(td);
    return td;
  }
  const sampled = validCount(r.requests) && r.requests > 0;
  const measured = sampled && validCount(r.p95_ms);
  const known = ["same_time", "recent", "frozen"].includes(r.baseline_source) && validCount(r.baseline_ms);
  cell(sampled ? r.requests : "—");
  const errors = sampled && validCount(r.errors_5xx) && r.errors_5xx <= r.requests;
  const http = cell(errors ? r.errors_5xx : "—");
  if (errors) http.append(node("small", streamRate(r.errors_5xx, r.requests)));
  cell(measured ? r.p95_ms + " ms" : "—");
  const base = cell(known ? r.baseline_ms + " ms" : "—");
  const windows = validCount(r.baseline_windows) && r.baseline_windows > 0 ? " · " + r.baseline_windows + " 窗" : "";
  base.append(node("small", label(baselineSources, r.baseline_source) + windows));
  // Use the reported multiplier for display only. Alert decisions use unrounded values.
  const ratio = measured && known && r.baseline_ms > 0 && Number.isFinite(r.ratio) && r.ratio >= 0;
  cell(ratio ? (r.ratio === 0 && r.p95_ms > 0 ? "<0.01" : r.ratio.toFixed(2)) + "×" : "—");
  const status = cell();
  const tone = ["alert", "ok"].includes(r.status) ? r.status : "incomplete";
  status.append(node("span", label(discoveryStatuses, r.status), "state " + tone));
  if (Array.isArray(r.reasons) && r.reasons.length) {
    status.append(node("small", r.reasons.map(reason => label(discoveryReasons, reason)).join("、")));
  }
  if (Object.hasOwn(confidenceLevels, r.confidence)) {
    status.append(node("small", "样本置信度 " + confidenceLevels[r.confidence]));
  }
  return row;
}

function discoveryBlock(d, heading, aiStatus, expanded = new Set()) {
  const panel = node("section", null, "discovery");
  const title = node("div", null, "line");
  title.append(node(heading, "接口发现 · " + label(sources, d.source)),
    node("span", label(discoveryStates, d.state), d.state === "ready" ? "muted" : "incomplete"));
  const meta = node("div", null, "meta");
  if (d.start && d.end) meta.append(node("time", timestamp(d.start) + " 至 " + timestamp(d.end) + " UTC"));
  if (Number.isSafeInteger(d.min_requests) && d.min_requests > 0) {
    const thresholdLabel = d.watch_count == null ? "告警门槛" : "默认样本门槛";
    meta.append(node("span", thresholdLabel + " ≥ " + d.min_requests + " 次请求"));
  }
  const rows = discoveredRoutes(d);
  if (d.state === "ready" && Number.isSafeInteger(d.route_count) && d.route_count >= rows.length) {
    meta.append(node("span", "共 " + d.route_count + " 个接口"));
    if (d.route_count > rows.length) meta.append(node("span", "仅展示 " + rows.length + " 个接口，告警优先", "incomplete"));
  }
  if (d.state === "ready" && validCount(d.alert_count)) {
    meta.append(node("strong", "本窗告警 " + d.alert_count + " 个", d.alert_count > 0 ? "alert" : ""));
  }
  if (d.state === "ready" && validCount(d.watch_count)) {
    meta.append(node("strong", "仅观察 " + d.watch_count + " 个", d.watch_count ? "incomplete" : ""));
  }
  panel.append(title, meta);
  if (validCount(d.rca_omitted) && d.rca_omitted > 0) {
    panel.append(node("p", d.rca_omitted + " 个告警或观察接口缺少诊断样本，仍保留窗口统计。", "incomplete"));
  }
  if (aiStatus === "fallback") panel.append(node("p", "AI 复核未通过或不可用，保留本地规则和告警。", "incomplete"));
  if (d.query_stats) panel.append(queryCost(d.query_stats));
  const pending = unresolvedIDs(d);
  if (pending.length) {
    const ids = pending.slice(0, 3).join("、") + (pending.length > 3 ? " 等" : "");
    panel.append(node("p", pending.length + " 个接口的先前告警尚未解除，仍需足够证据确认恢复。涉及 " + ids, "missing"));
  }
  if (!rows.length) return panel;
  const enhanced = r => r.rca || r.policy || r.confidence || r.max_ms != null || r.slow_requests != null || r.business_known != null;
  if (rows.some(enhanced)) {
    let note = "样本置信度按请求数分级（低 < 5，中 5–19，高 ≥ 20），不代表故障概率。仅观察不会触发新告警。— 表示数据不足。";
    if (rows.some(hasBusinessCodes)) note += "业务失败按已知返回码展示，告警比例按全部请求计算。HTTP 200 也可能业务失败。";
    panel.append(node("p", note, "meta"));
  }
  function priority(r) {
    if (r.status === "alert") return 0;
    if (pending.includes(r.id)) return 1;
    return r.status === "watch" ? 2 : 3;
  }
  rows.sort((a, b) => priority(a) - priority(b));
  const table = node("table");
  table.setAttribute("aria-label", "接口发现与 P95 基线对比");
  const headers = ["接口", "请求数", "HTTP 5xx", "当前 P95", "基线 P95", "倍数", "状态与原因"];
  const head = node("thead");
  const tr = node("tr");
  for (const header of headers) {
    const th = node("th", header);
    th.scope = "col";
    tr.append(th);
  }
  head.append(tr);
  const body = node("tbody");
  for (const r of rows) {
    body.append(discoveryRow(r, headers));
    if (enhanced(r)) body.append(discoveryEvidence(r, headers.length, expanded.has(r.id), d.casebook_status));
  }
  table.append(head, body);
  const list = node("div", null, "discovery-list");
  list.tabIndex = 0;
  list.setAttribute("role", "region");
  list.setAttribute("aria-label", "接口列表，告警优先");
  list.append(table);
  panel.append(list);
  return panel;
}

// Each event already contains the process totals at that instant.
const aiReasons = {
  evidence: "本地证据不足", invalid: "复核校验未通过", auth: "认证失败", balance: "账户余额不足",
  rate_limit: "请求受限", not_found: "接口或模型不存在", bad_request: "请求参数有误",
  unavailable: "模型服务不可用", timeout: "请求超时", cancelled: "请求已取消",
  duplicate: "重复请求", budget: "请求预算不足"
};
const aiValidations = {
  config: "本地配置无效", request: "请求构造失败", response_size: "响应过长",
  envelope: "响应结构无效", tool_call: "回答包含工具调用", output_limit: "输出 Token 超限",
  truncated: "回答被截断", answer_size: "回答正文过长", empty: "回答为空",
  json: "JSON 格式错误", fields: "回答字段或类型无效", primary: "首选方向无效",
  alternative: "备选方向无效", evidence: "证据引用无效", counter: "反证引用无效", history: "历史引用无效"
};
const repairResults = {
  recovered: "第二次回答通过校验，仍不能确认根因。", failed: "纠正请求失败。",
  budget: "预算不足，未发送纠正请求。", cancelled: "已取消，未发送纠正请求。",
  duplicate: "请求重复，未发送纠正请求。", invalid: "请求无效，未发送纠正请求。"
};

function showReview(container, record) {
  const repair = record.ai_repair;
  if (!record.ai_status && !record.ai_reason && !record.ai_validation && !repair) return;
  const explain = (map, code) => typeof code === "string" && Object.hasOwn(map, code) ? map[code] : "未知";
  const panel = node("section", null, "ai-review");
  const result = node("div", null, "line");
  result.append(node("strong", "AI 复核 · " + explain(aiStates, record.ai_status)));
  if (record.ai_reason) result.append(node("span", explain(aiReasons, record.ai_reason)));
  panel.append(result);
  // Without a second attempt the final validation still refers to the first answer.
  const sameRejection = record.ai_validation === repair?.first_validation && repair?.status !== "failed";
  if (record.ai_validation && !sameRejection) {
    panel.append(node("p", "最终校验　" + explain(aiValidations, record.ai_validation)));
  }
  if (repair) {
    if (repair.first_validation) panel.append(node("p", "首次校验　" + explain(aiValidations, repair.first_validation)));
    panel.append(node("p", "自动纠正　" + explain(repairResults, repair.status)));
  }
  container.append(panel);
}

function showBudget(container, record, title) {
  const budget = record.ai_budget;
  if (!budget || record.ai_status === "disabled" || !validCount(budget.limit) || !budget.limit) return;
  const panel = node("section", null, "ai-budget");
  const count = n => validCount(n) ? n + " 次" : "—";
  const requests = node("div", null, "line");
  const exhausted = budget.remaining === 0;
  requests.append(node("strong", exhausted ? "已用尽 · 剩余 0 次" : "剩余 " + count(budget.remaining),
    exhausted ? "incomplete" : ""), node("span", "已尝试 " + count(budget.attempts)),
    node("span", "上限 " + count(budget.limit)));
  if (validCount(budget.in_flight) && budget.in_flight > 0) {
    requests.append(node("span", "进行中 " + count(budget.in_flight)));
  }
  panel.append(node("h3", title), requests);
  const values = node("dl");
  for (const [label, value] of [
    ["已知累计 Token", budget.total_tokens], ["已知输入 Token", budget.prompt_tokens],
    ["已知输出 Token", budget.completion_tokens], ["用量未知的请求", budget.unknown_requests]
  ]) {
    const pair = node("div");
    pair.append(node("dt", label), node("dd", validCount(value) ? value : "—"));
    values.append(pair);
  }
  panel.append(values);
  if (validCount(budget.unknown_requests) && budget.unknown_requests > 0) {
    panel.append(node("p", "部分请求用量未知，实际 Token 总量可能更高。", "incomplete"));
  }
  panel.append(node("p", "监控进程重启后，请求预算和累计用量会重置。", "muted"));
  container.append(panel);
}

function showLatest(latest) {
  const bar = byID("latest");
  const summary = bar.querySelector("summary");
  const evidence = byID("evidence");
  const stream = byID("stream");
  const expanded = new Set([...stream.querySelectorAll(".route-diagnosis")].filter(el => el.open).map(el => el.dataset.route));
  const offset = stream.querySelector(".discovery-list")?.scrollTop;
  const routes = routesOf(latest);
  if (routes.length) {
    const active = document.activeElement?.closest("#stream .cri-route")?.dataset.route;
    const group = routePanels(latest, routes, "h2", stream);
    stream.replaceChildren(group);
    if (active) {
      const selected = [...group.children].find(row => row.dataset.route === active);
      selected?.querySelector("summary").focus({preventScroll: true});
    }
  } else if (latest?.stream) stream.replaceChildren(streamBlock(latest.stream, "h2"));
  else stream.replaceChildren();
  if (latest?.discovery) {
    stream.append(discoveryBlock(latest.discovery, "h2", latest.ai_status, expanded));
    if (offset) {
      const list = stream.querySelector(".discovery-list");
      if (list) list.scrollTop = offset;
    }
  }
  bar.hidden = !latest;
  summary.replaceChildren();
  evidence.replaceChildren();
  if (!latest) return;
  summary.append(node("strong", "最近检查"), state(latest.status), node("span", latest.service),
    instant(latest.at), node("span", "本轮采样", "toggle"));
  showSignals(evidence, latest);
  const hasSignals = evidence.children.length > 0;
  showReview(evidence, latest);
  showBudget(evidence, latest, "当前进程的 AI 请求预算");
  if (routes.length) {
    for (const route of routes) {
      evidence.append(node("strong", routeName(route)), sampleBlock(route.samples || []));
    }
  } else if (!latest.discovery || latest.samples?.length) evidence.append(sampleBlock(latest.samples || []));
  else if (!hasSignals) evidence.append(node("p", "本轮接口采样见下方的接口发现。", "muted"));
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

function routeRanking(ranking) {
  const panel = node("div", null, "routes");
  panel.append(node("h4", "慢接口排行"), node("p",
    "当前窗 · 至少 " + ranking.min_requests + " 次请求 · 按 P95 降序取前 " + ranking.limit + " 条 · 毫秒", "muted"));
  if (!ranking.rows.length) {
    panel.append(node("p", "当前窗口没有达到最小请求数的配置路由。", "route-empty"));
    return panel;
  }
  const table = node("table");
  table.setAttribute("aria-label", "慢接口排行（毫秒）");
  const headers = ["路由模板", "请求数", "P50", "P95", "P99"];
  const head = table.createTHead().insertRow();
  for (const label of headers) {
    const th = node("th", label);
    th.scope = "col";
    head.append(th);
  }
  const body = table.createTBody();
  for (const route of ranking.rows) {
    const row = body.insertRow();
    const name = node("th", route.template);
    name.scope = "row";
    row.append(name);
    [route.requests, route.p50_ms, route.p95_ms, route.p99_ms].forEach((value, index) => {
      const cell = row.insertCell();
      cell.dataset.label = headers[index + 1];
      cell.textContent = value;
    });
  }
  panel.append(table);
  return panel;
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
    const name = sample.source === "cri" ? "CRI 容器请求" : label(sources, sample.source);
    heading.append(node("h4", name), node("time", start + " 至 " + end + " UTC"));
    row.append(heading);
    const {failure, decidable} = sample.metrics || {};
    if ((sample.source === "cri" || sample.source === "outcomes") &&
        validCount(failure) && validCount(decidable) && failure <= decidable) {
      const rate = decidable ? (100 * failure / decidable).toFixed(2) + "%" : "不可计算";
      const summary = node("div", null, "meta");
      summary.append(node("strong", "业务失败率 " + rate),
        node("span", "失败 " + failure + " 次，成功与失败共 " + decidable + " 次"));
      row.append(summary);
    }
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
    if (sample.route_ranking) row.append(routeRanking(sample.route_ranking));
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
    node("span", (tailHint(record) ? "本轮通知汇总　" : "通知　") + label(notifyStates, record.notify_status),
      record.notify_status === "failed" ? "alert" : "")
  );
  detail.append(title, meta, summary);
  if (record.pending) detail.append(node("p", "事件发生时仍在冷却期，已暂缓处理。", "missing"));
  showSignals(detail, record);
  showReview(detail, record);
  showBudget(detail, record, "事件发生时的 AI 请求预算");
  const routes = routesOf(record);
  if (routes.length) detail.append(routePanels(record, routes, "h3"));
  else if (record.stream) detail.append(streamBlock(record.stream, "h3"));
  if (record.discovery) detail.append(discoveryBlock(record.discovery, "h3", record.ai_status));
  if (record.ai) {
    const ranking = node("section", null, "ranking");
    ranking.append(node("h3", "AI 排查顺序"), node("p", "优先核实　" + record.ai.hypothesis));
    if (record.ai.verify && !record.findings?.some(f => f.verify === record.ai.verify)) {
      ranking.append(node("p", "验证建议　" + record.ai.verify));
    }
    if (record.alternative) ranking.append(node("p", "备选方向　" + record.alternative.hypothesis));
    detail.append(ranking);
  }
  if (validCount(record.usage?.total_tokens)) {
    detail.append(node("p", "本轮最后一次模型请求用量　" + record.usage.total_tokens + " Token", "meta"));
  }
  const legacy = !routes.length && !record.discovery;
  if (legacy || record.findings?.length) detail.append(findingBlock("规则分析", record.findings || []));
  if (legacy || record.samples?.length) detail.append(sampleBlock(record.samples || []));
  const back = node("button", "返回事件列表");
  back.addEventListener("click", () => events.querySelector('[aria-current="true"]').focus());
  detail.append(back);
}

function matchesEvent(row, term, status) {
  const general = [row.service, row.id].some(text => text.toLowerCase().includes(term));
  if (general && (!status || row.status === status)) return true;
  if (discoveredRoutes(row.discovery).some(r => (!status || r.status === status ||
      (status === "recovered" && row.status === status)) && (general || discoveryMatch(r, term)))) return true;
  if ((!status || row.status === status) && unresolvedIDs(row.discovery).some(id => id.toLowerCase().includes(term))) return true;
  return routesOf(row).some(route => (!status || route.status === status) &&
    (general || routeName(route).toLowerCase().includes(term)));
}

function render() {
  const term = query.value.trim().toLowerCase();
  const rows = historyRows.filter(row =>
    (!source.value || row.sources?.includes(source.value)) &&
    matchesEvent(row, term, statusFilter.value)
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
    const routes = routesOf(row);
    const tail = tailHint(row);
    if (tail) button.append(node("span", tail, "hint"));
    if (row.discovery) button.append(node("span", discoveryHint(row.discovery, term, statusFilter.value), "hint"));
    // A shared event can coincide with a real route change. Keep both visible.
    const candidates = tail ? routes.filter(r => r.changed) : routes;
    if (candidates.length) {
      button.append(node("span", routeHint(candidates, term, statusFilter.value), "hint"));
    } else if (!tail) {
      const hint = row.signals?.[0] || (row.missing?.length && "缺少 " + sourceNames(row.missing));
      if (hint) button.append(node("span", hint, "hint"));
    }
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
    showTrend(data);
    if (background && data.incidents[0]?.id === historyRows[0]?.id) {
      showLatest(data.latest);
      updated.textContent = "刷新于 " + new Date().toISOString().slice(11, 19) + " UTC";
      return;
    }
    if (selectedID === historyRows[0]?.id) selectedID = undefined;
    historyRows = data.incidents;
    const searchHint = historyRows.some(row => row.discovery) ? "搜索服务、接口或 ID" :
      historyRows.some(row => routesOf(row).length) ? "搜索服务、接口别名或事件 ID" : "搜索服务或事件 ID";
    query.placeholder = searchHint;
    query.setAttribute("aria-label", searchHint);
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
  if (!document.hidden && !events.contains(document.activeElement) && !document.activeElement?.closest("#detail .cri-route, .discovery-list") &&
      (minuteMode || !document.activeElement?.closest("#trend"))) load(true);
}, 5000);
load();
