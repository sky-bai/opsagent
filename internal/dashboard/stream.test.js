// Run with node --test internal/dashboard/stream.test.js. No server or network required.
const assert = require("node:assert/strict");
const {readFileSync} = require("node:fs");
const {test} = require("node:test");
const vm = require("node:vm");

// Exercise the actual dashboard rendering functions with a text-only DOM.
class Element {
  constructor(tag) { this.tagName = tag; }
  children = [];
  get childElementCount() { return this.children.filter(child => child instanceof Element).length; }
  dataset = {};
  setAttribute(name, value) { this[name] = value; }
  append(...items) { this.children.push(...items); }
  replaceChildren(...items) { this.children = items; }
  set textContent(value) { this.replaceChildren(String(value)); }
  get textContent() { return this.children.map(x => x.textContent ?? x).join(" "); }
  addEventListener() {}
  querySelector() { return new Element(); }
  querySelectorAll(selector) {
    return this.children.flatMap(child => [
      ...(child.className === selector.slice(1) ? [child] : []),
      ...(child.querySelectorAll?.(selector) || [])
    ]);
  }
}
const elements = new Map();
function getElementById(id) {
  if (!elements.has(id)) elements.set(id, new Element());
  return elements.get(id);
}
const dashboard = vm.createContext({
  document: {getElementById, querySelector: getElementById, createElement: tag => new Element(tag), createElementNS: (_, tag) => new Element(tag)},
  Option: class { constructor(text, value) { this.text = text; this.value = value; } },
  AbortController, setInterval() {}, setTimeout() {}, clearTimeout() {}, fetch: () => new Promise(() => {})
});
vm.runInContext(readFileSync(__dirname + "/dashboard.js", "utf8"), dashboard);

const stream = {
  state: "ready", window_minutes: 5, matched: 20, p95_ms: 160,
  slow_requests: 1, threshold_ms: 2100, errors_5xx: 0, backlog_bytes: 0, pending_files: 0
};

test("latest and detail show rates over matched requests, then clear on old data", () => {
  dashboard.showLatest({stream});
  dashboard.showDetail({stream});
  for (const id of ["stream", "detail"]) {
    const text = getElementById(id).textContent;
    assert.match(text, /5 分钟窗口.*匹配请求 20 P95 160 ms/);
    assert.match(text, /耗时 ≥ 2100 ms 1 5.00% HTTP 5xx 0 0.00%/);
  }
  dashboard.showLatest(undefined);
  dashboard.showDetail({});
  assert.equal(getElementById("stream").textContent, "");
  assert.doesNotMatch(getElementById("detail").textContent, /增量监控/);
});

test("missing data cannot appear healthy or imply zero error rates", () => {
  for (const state of ["empty", "partial", "unavailable", "catching_up", "stale"]) {
    dashboard.showLatest({stream: {...stream, state, matched: 0, p95_ms: 0, backlog_bytes: 320}});
    const text = getElementById("stream").textContent;
    assert.doesNotMatch(text, /已追平|%|NaN/);
    assert.match(text, /P95 —/);
    assert.match(text, state === "unavailable" ? /积压 — B/ : /积压 320 B/);
  }
});

test("a gap stays visible after catch-up, even if current samples are valid", () => {
  dashboard.showLatest({stream: {...stream, state: "history_gap", history_gap: true, gap_reason: "truncated"}});
  const text = getElementById("stream").textContent;
  assert.match(text, /历史可能不完整.*文件截断.*仅统计已读取的请求/);
  assert.doesNotMatch(text, /已追平/);
});

test("a missing count, a tiny positive rate and an unrecognized gap stay distinct", () => {
  dashboard.showLatest({stream: {...stream, matched: 600000, errors_5xx: 1,
    slow_requests: null, history_gap: true, gap_reason: "<img src=x>"}});
  const text = getElementById("stream").textContent;
  assert.match(text, /原因未知.*耗时 ≥ 2100 ms — HTTP 5xx 1 <0.01%/);
  assert.doesNotMatch(text, /<img/);
});

test("other requests imply activity in the file, never a verdict about this endpoint", () => {
  const idle = {...stream, state: "idle", other_requests: 17};
  dashboard.showLatest({stream: idle});
  dashboard.showDetail({stream: idle});
  for (const id of ["stream", "detail"]) {
    const text = getElementById(id).textContent;
    assert.match(text, /最近完整分钟未见本接口请求.*P95 —.*同文件其他请求 17 条/);
    assert.doesNotMatch(text, /%|已追平|正常|故障|中断/);
  }
  for (const state of ["stale", "empty"]) {
    dashboard.showLatest({stream: {...stream, state, other_requests: 0}});
    assert.match(getElementById("stream").textContent, /其他请求 0 条.*无法判断日志是否中断/);
  }
});

test("latest and history render read-only triage as text, including long unbroken values", () => {
  const known = "<img src=x onerror=alert(1)>" + "a".repeat(2048);
  const triage = {known, unknown: "数据库耗时待查", next_check: "核对连接等待时间"};
  dashboard.showLatest({stream: {...stream, triage}});
  dashboard.showDetail({stream: {...stream, triage}});
  for (const id of ["stream", "detail"]) {
    const text = getElementById(id).textContent;
    assert.ok(text.includes("已知 " + known + " 待确认 数据库耗时待查 下一项只读核查 核对连接等待时间"));
  }
});

test("partial triage skips invalid fields and legacy records clear previous notes", () => {
  dashboard.showLatest({stream: {...stream, triage: {known: " ", unknown: [], next_check: "核对归档"}}});
  const latest = getElementById("stream");
  assert.match(latest.textContent, /下一项只读核查 核对归档/);
  assert.doesNotMatch(latest.textContent, /已知|待确认/);
  dashboard.showLatest({stream});
  assert.doesNotMatch(latest.textContent, /只读核查|其他请求|undefined|NaN/);
});

const multi = {
  service: "orders-api", id: "event-1", status: "alert",
  cri_routes: [
    {route_label: "lookup", status: "incomplete", stream: {...stream, state: "idle", other_requests: 7}},
    {route_label: "checkout", status: "alert", changed: true, signals: ["接口偏慢"], notify_status: "failed",
      stream: {...stream, triage: {next_check: "核对交易耗时"}}}
  ]
};

test("scoped route states, metrics, notices and triage in latest and history", () => {
  dashboard.showLatest(multi);
  dashboard.showDetail(multi);
  for (const id of ["stream", "detail"]) {
    const rows = getElementById(id).querySelectorAll(".cri-route");
    assert.equal(rows.length, 2);
    const [idle, slow] = rows;
    assert.match(idle.textContent, /lookup 数据不全.*其他请求 7 条/);
    assert.doesNotMatch(idle.textContent, /160 ms|接口偏慢|核对交易耗时|%/);
    assert.match(slow.textContent, /checkout 告警 20 次 · P95 160 ms 通知 发送失败.*接口偏慢.*核对交易耗时/);
    assert.equal(idle.open, false);
    assert.equal(slow.open, true);
  }
});

test("preserve open aliases on a refresh and remove route rows on legacy input", () => {
  dashboard.showLatest(multi);
  const container = getElementById("stream");
  const rows = container.querySelectorAll(".cri-route");
  rows[0].open = true;
  rows[1].open = false;
  dashboard.showLatest({...multi, cri_routes: multi.cri_routes.slice().reverse()});
  const [slow, idle] = container.querySelectorAll(".cri-route");
  assert.equal(idle.open, true);
  assert.equal(slow.open, false);
  dashboard.showLatest({stream});
  assert.equal(container.querySelectorAll(".cri-route").length, 0);
  assert.doesNotMatch(container.textContent, /checkout|lookup/);
});

test("budget snapshots remain cumulative across refreshes and separate from request usage", () => {
  const ai_budget = {limit: 3, attempts: 1, remaining: 2, prompt_tokens: 90,
    completion_tokens: 30, total_tokens: 120, unknown_requests: 0};
  const event = {ai_status: "selected", ai_budget, ai: {hypothesis: "检查连接池"}, usage: {total_tokens: 120}};
  const skipped = {ai_status: "skipped", ai_budget: {...ai_budget}, discovery};
  dashboard.showLatest(event);
  dashboard.showLatest(skipped);
  dashboard.showDetail(event);
  const latest = getElementById("evidence");
  const detail = getElementById("detail");
  for (const surface of [latest, detail]) {
    assert.equal(surface.querySelectorAll(".ai-budget").length, 1);
    assert.match(surface.textContent, /剩余 2 次.*已尝试 1 次.*上限 3 次/);
    assert.match(surface.textContent, /已知累计 Token 120.*输入 Token 90.*输出 Token 30.*用量未知的请求 0/);
    assert.match(surface.textContent, /进程重启.*重置/);
    assert.doesNotMatch(surface.textContent, /240|可能更高/);
  }
  assert.match(latest.textContent, /当前进程的 AI 请求预算/);
  assert.match(latest.textContent, /本轮接口采样见下方的接口发现/);
  assert.match(detail.textContent, /事件发生时的 AI 请求预算.*最后一次模型请求用量.*120 Token/);
  dashboard.showLatest({ai_status: "budget", ai_budget: {...ai_budget, attempts: 3, remaining: 0, unknown_requests: 2}});
  assert.match(latest.textContent, /已用尽.*剩余 0 次.*用量未知的请求 2.*实际 Token 总量可能更高/);
  assert.match(detail.textContent, /剩余 2 次/);
});

test("absent and disabled budgets clear old counters without hiding reported usage", () => {
  const snapshot = {id: "fallback", ai_status: "fallback", ai_budget: {limit: 2, remaining: 1}, usage: {total_tokens: 35}};
  for (const event of [{id: "legacy", usage: snapshot.usage}, {id: "off", ai_status: "disabled", ai_budget: snapshot.ai_budget}]) {
    dashboard.showLatest(snapshot);
    dashboard.showDetail(snapshot);
    assert.match(getElementById("detail").textContent, /已知累计 Token —/);
    dashboard.showLatest(event);
    dashboard.showDetail(event);
    for (const id of ["evidence", "detail"]) {
      assert.doesNotMatch(getElementById(id).textContent, /AI 请求预算|已知累计|剩余|NaN|undefined/);
    }
    assert.equal(getElementById("detail").textContent.includes("35 Token"), !!event.usage);
  }
});

test("history hints prioritize the route that changed, search and status match one route", () => {
  const routes = [{...multi.cri_routes[1], changed: false}, {route_label: "pay", status: "recovered", changed: true}];
  assert.equal(dashboard.routeHint(routes), "pay · 已恢复");
  assert.match(dashboard.routeHint(routes, "check", "alert"), /^checkout · 告警/);
  getElementById("query").value = "LOOKUP";
  dashboard.showDetail(multi);
  assert.equal(getElementById("detail").querySelectorAll(".cri-route")[0].open, true);
  getElementById("query").value = "";
  assert.equal(dashboard.matchesEvent(multi, "lookup", "alert"), false);
  assert.equal(dashboard.matchesEvent(multi, "lookup", "incomplete"), true);
  assert.equal(dashboard.matchesEvent(multi, "orders-api", "incomplete"), true);
  assert.equal(dashboard.matchesEvent(multi, "check", "alert"), true);
});

function historyHints(record, query = "") {
  getElementById("query").value = query;
  vm.runInContext("row => { historyRows = [row]; render(); }", dashboard)(record);
  getElementById("query").value = "";
  return getElementById("events").querySelectorAll(".hint").map(h => h.textContent);
}

test("shared partial history names the log, not the first route or its notification", () => {
  const record = {...multi, status: "incomplete", cri_tail_event: "partial", notify_status: "sent",
    cri_routes: multi.cri_routes.map(r => ({route_label: r.route_label, status: "incomplete",
      stream: {state: "partial"}, notify_status: "skipped"}))};
  assert.deepEqual(historyHints(record), ["共享日志末行连续两轮未写完"]);
  dashboard.showLatest(record);
  dashboard.showDetail(record);
  for (const id of ["stream", "detail"]) {
    const panel = getElementById(id);
    assert.match(panel.textContent, /共享日志末行连续两轮未写完/);
    for (const row of panel.querySelectorAll(".cri-route")) {
      assert.match(row.textContent, /等待末行写完 通知 已跳过/);
      assert.doesNotMatch(row.textContent, /已发送/);
    }
  }
  assert.match(getElementById("detail").textContent, /本轮通知汇总　已发送/);
  dashboard.showLatest({...record, cri_tail_event: undefined});
  assert.doesNotMatch(getElementById("stream").textContent, /连续两轮/);
});

test("completing a shared line keeps real route changes separate and clears on legacy data", () => {
  const record = {...multi, cri_tail_event: "complete", notify_status: "failed"};
  assert.deepEqual(historyHints(record, "lookup"), ["共享日志末行已补齐", "checkout · 告警"]);
  const steady = {...record, cri_routes: record.cri_routes.map(r => ({...r, changed: false}))};
  assert.deepEqual(historyHints(steady), ["共享日志末行已补齐"]);
  dashboard.showLatest(record);
  dashboard.showDetail(record);
  for (const id of ["stream", "detail"]) {
    const panel = getElementById(id);
    assert.match(panel.textContent, /共享日志末行已补齐.*checkout 告警.*通知 发送失败/);
    assert.doesNotMatch(panel.textContent, /已恢复/);
  }
  const legacy = {...steady, cri_tail_event: undefined};
  assert.deepEqual(historyHints(legacy), ["checkout · 告警"]);
  dashboard.showLatest(legacy);
  dashboard.showDetail(legacy);
  for (const id of ["stream", "detail"]) assert.doesNotMatch(getElementById(id).textContent, /共享日志/);
});

test("eight routes keep untrusted text literal, missing metrics absent and gap notices shared", () => {
  const label = "<img src=x onerror=alert(1)>";
  const routes = Array.from({length: 8}, (_, i) => ({route_label: "r" + i, stream}));
  routes[0] = {route_label: label, signals: [label]};
  routes[1].stream = {state: "history_gap", history_gap: true};
  dashboard.showLatest({cri_routes: routes, notify_status: "sent"});
  const rows = getElementById("stream").querySelectorAll(".cri-route");
  assert.equal(rows.length, 8);
  assert.ok(rows[0].textContent.includes(label));
  assert.match(rows[0].textContent, /缺少采样/);
  assert.doesNotMatch(rows[0].textContent, /%|0 ms|undefined|NaN/);
  assert.match(rows[1].textContent, /历史可能不完整 共享通知 已发送/);
});

test("narrow screens show all latest route summaries before opening a chart", () => {
  dashboard.showLatest({stream});
  dashboard.matchMedia = () => ({matches: true});
  try {
    dashboard.showLatest({cri_routes: [multi.cri_routes[0], {...multi.cri_routes[1],
      stream: {...stream, errors_5xx: 2}}]});
    const rows = getElementById("stream").querySelectorAll(".cri-route");
    assert.ok(rows.every(r => !r.open));
    assert.match(rows[1].children[0].textContent, /5xx 10.00%/);
  } finally {
    delete dashboard.matchMedia;
  }
});

const minute = {route_label: "default", state: "ready", matched: 2, p50_ms: 0, p95_ms: 5, p99_ms: 7,
  slow_requests: 1, errors_5xx: 0};
const point = (end, ...routes) => ({end: new Date(Date.UTC(2026, 0, 1, 0, end)).toISOString(), routes});
function trend(routes, selected = "default") {
  const select = getElementById("trend-route");
  select.parentElement = new Element();
  select.value = selected;
  dashboard.showTrend({incidents: [], cri_trend: routes});
}

test("UTC minute chart keeps measured zeroes and breaks lines at gaps without inventing observations", () => {
  trend([point(1, minute), point(2, minute), point(4, minute), point(5, {...minute, state: "partial"}), point(6, minute)]);
  const rows = getElementById("trend-rows").children;
  assert.equal(rows.length, 6);
  assert.match(rows[0].textContent, /2026-01-01 00:06:00 UTC 2 0 5 7 1 0 已采样/);
  assert.match(rows[1].textContent, /— — — — — — 等待末行写完/);
  assert.match(rows[3].textContent, /00:03:00 UTC — — — — — — 未记录/);
  const marks = getElementById("plot").children[1].children;
  assert.equal(marks.filter(m => m.class === "gap").length, 2);
  assert.equal(marks.filter(m => m.tagName === "line" && m.class === "p95").length, 1);
  assert.equal(marks.filter(m => m.tagName === "circle" && m.class === "p50" && m.cy === 128).length, 4);
});

test("CRI and outcome samples label raw fields and divide failures by decidable requests", () => {
  const metrics = {matched: 10, success: 3, failure: 1, cancelled: 2, unknown: 4,
    decidable: 4, http_200_failures: 1, errors_5xx: 0, future_metric: 17};
  const samples = [
    {source: "cri", metrics: {...metrics, stdout: 8, stderr: 2, p50_ms: 13, p95_ms: 42, p99_ms: 91}},
    {source: "outcomes", metrics}
  ];
  dashboard.showLatest({samples});
  dashboard.showDetail({samples});
  for (const id of ["evidence", "detail"]) {
    const [cri, outcomes] = getElementById(id).querySelectorAll(".sample");
    assert.match(cri.textContent, /CRI 容器请求.*标准输出行数 stdout 8.*标准错误行数 stderr 2/);
    assert.match(cri.textContent, /p50_ms 13 ms.*p95_ms 42 ms.*p99_ms 91 ms/);
    assert.match(outcomes.textContent, /业务结果/);
    for (const row of [cri, outcomes]) {
      assert.match(row.textContent, /业务失败率 25\.00%.*失败 1 次，成功与失败共 4 次/);
      assert.match(row.textContent, /匹配请求数 matched 10.*HTTP 200 业务失败数 http_200_failures 1/);
      assert.match(row.textContent, /future_metric 17/);
    }
  }
});

test("sample rates distinguish zero, no decidable requests and legacy data", () => {
  const render = (metrics, source = "outcomes") => dashboard.sampleBlock([{source, metrics}]).textContent;
  assert.match(render({failure: 0, decidable: 3, errors_5xx: 2}), /业务失败率 0\.00%/);
  assert.match(render({failure: 0, decidable: 0}), /业务失败率 不可计算/);
  for (const metrics of [{failure: 1}, {decidable: 4}, {failure: null, decidable: 2}, {failure: 3, decidable: 2}]) {
    assert.doesNotMatch(render(metrics), /业务失败率|NaN|Infinity/);
  }
  assert.doesNotMatch(render({failure: 1, decidable: 2}, "api"), /业务失败率/);
});

test("rolling sample protection does not suppress minute values or HTTP errors", () => {
  const low = {...stream, min_requests: 21, errors_5xx: 1};
  dashboard.showLatest({stream: low});
  dashboard.showDetail({cri_routes: [{route_label: "cart", stream: low, status: "alert"}, multi.cri_routes[0]]});
  for (const id of ["stream", "detail"]) {
    assert.match(getElementById(id).textContent, /滚动窗口样本不足（20\/21 次）.*仍检查 5xx.*HTTP 5xx 1 5.00%/);
  }
  dashboard.showLatest({stream: {...low, min_requests: 20}});
  assert.doesNotMatch(getElementById("stream").textContent, /样本不足/);
  trend([point(1, {...minute, matched: 1})]);
  assert.match(getElementById("trend-rows").textContent, /1 0 5 7 1 0 已采样/);
});

test("read-only history, late corrections and route selection use the last sixty clock minutes", () => {
  const second = {...minute, route_label: "pay", p95_ms: 6};
  trend([point(1, minute), point(61, minute, second)], "pay");
  assert.equal(getElementById("trend-rows").children.length, 60);
  assert.match(getElementById("trend-rows").children[0].textContent, /01:01:00 UTC 2 0 6 7/);
  dashboard.showTrend({incidents: [], cri_trend: [point(61, minute, second), point(61, minute, {...second, state: "idle"})]});
  assert.equal(getElementById("trend-route").value, "pay");
  assert.match(getElementById("trend-rows").textContent, /本分钟未见目标请求/);
  getElementById("trend-route").value = "default";
  dashboard.drawTrend();
  assert.match(getElementById("trend-rows").textContent, /2 0 5 7 1 0 已采样/);
  for (const state of ["partial", "idle", "empty", "history_gap", "stale", "unavailable", "catching_up"]) {
    const p = dashboard.minutePoint({rows: [{...minute, state}]}, "default");
    assert.equal(p.values, null);
    assert.equal(p.requests, null);
  }
});

test("switching to legacy journals removes CRI-only columns and keeps Nginx sample rules", () => {
  trend([point(1, minute)]);
  getElementById("trend-route").value = "/health";
  dashboard.showTrend({incidents: [{samples: [{source: "api", start: point(0).end, end: point(1).end,
    route_ranking: {min_requests: 3, rows: [{template: "/health", requests: 2, p50_ms: 0, p95_ms: 7, p99_ms: 9}]}}]}]});
  assert.equal(getElementById("trend-head").children.length, 6);
  assert.match(getElementById("trend-rows").textContent, /2 0 7 9 低样本/);
  dashboard.showTrend({incidents: []});
  assert.equal(getElementById("trend").hidden, true);
  assert.equal(getElementById("plot").children.length, 0);
});

const discovered = {
  id: "route-1", method: "GET", template: "/orders/:id", requests: 50, p95_ms: 160, errors_5xx: 0,
  baseline_source: "recent", baseline_ms: 100, baseline_windows: 4, ratio: 1.6, status: "ok", reasons: []
};
const anomaly = {
  ...discovered, id: "route-2", method: "POST", template: "/pay", requests: 100, errors_5xx: 3, p95_ms: 250,
  baseline_source: "same_time", baseline_windows: 6, ratio: 2.5, status: "alert",
  reasons: ["relative_p95", "absolute_p95", "http_5xx"]
};
const discovery = {
  state: "ready", source: "cri", min_requests: 20, start: point(0).end, end: point(5).end,
  routes: [discovered, anomaly], route_count: 9, alert_count: 1
};

test("discovery prioritizes anomalies and reports truncation, both baselines and reasons", () => {
  dashboard.showLatest({discovery, stream});
  dashboard.showDetail({discovery});
  for (const id of ["stream", "detail"]) {
    const panel = getElementById(id).querySelectorAll(".discovery")[0];
    const text = panel.textContent;
    assert.match(text, /接口发现 · CRI 已采样.*00:00:00.*00:05:00.*门槛 ≥ 20 次请求.*共 9 个接口.*仅展示 2 个接口.*告警 1 个/);
    assert.match(text, /POST \/pay route-2 100 3 3.00% 250 ms 100 ms 过去 7 天同时段 · 6 窗 2.50× 告警/);
    assert.match(text, /P95 较基线升高、P95 达到绝对阈值、HTTP 5xx 占比超标.*GET \/orders\/:id route-1 50 0 0.00% 160 ms 100 ms 前 7 个固定窗口 · 4 窗 1.60× 正常/);
    const table = panel.querySelectorAll(".discovery-list")[0].children[0];
    const [head, body] = table.children;
    assert.deepEqual(body.children[0].children.slice(1).map(c => c.dataset.label),
      head.children[0].children.slice(1).map(c => c.textContent));
  }
  assert.equal(discovery.routes[0], discovered);
  assert.match(getElementById("stream").textContent, /CRI 增量监控/);
  assert.doesNotMatch(getElementById("detail").textContent, /没有可用的采样/);
  dashboard.showLatest({stream});
  dashboard.showDetail({});
  for (const id of ["stream", "detail"]) assert.doesNotMatch(getElementById(id).textContent, /接口发现|route-2/);
});

test("discovery preserves observed zeroes and never divides by zero or invents missing values", () => {
  const raw = "<img src=x onerror=alert(1)>";
  const routes = [
    {...discovered, template: raw, p95_ms: 0, baseline_ms: 0, ratio: undefined},
    {...discovered, template: undefined, requests: 0, p95_ms: 0, errors_5xx: 0,
      status: "low_volume", baseline_source: "learning", baseline_ms: null, baseline_windows: 0},
    {...discovered, id: "route-3", template: undefined, requests: 20, p95_ms: null, errors_5xx: 21,
      status: "learning", baseline_source: "learning", baseline_ms: undefined, baseline_windows: 0}
  ];
  dashboard.showLatest({discovery: {...discovery, source: "victorialogs", routes, route_count: 3, alert_count: 0}});
  const text = getElementById("stream").textContent;
  assert.ok(text.includes("GET " + raw));
  assert.match(text, /VictoriaLogs.*共 3 个接口.*告警 0 个.*50 0 0.00% 0 ms 0 ms 前 7 个固定窗口 · 4 窗 — 正常/);
  assert.match(text, /GET route-1 — — — — 基线学习中 — 样本不足.*GET route-3 20 — — — 基线学习中 — 学习中/);
  assert.doesNotMatch(text, /仅展示|×|NaN|undefined|Infinity/);
});

test("an open relative alert shows the original baseline without a fictitious window count", () => {
  const frozen = {...anomaly, baseline_source: "frozen", baseline_windows: 0, reasons: ["relative_p95"]};
  dashboard.showLatest({discovery: {...discovery, route_count: 1, routes: [frozen]}});
  const text = getElementById("stream").textContent;
  assert.match(text, /250 ms 100 ms 触发告警时的基线 2.50× 告警 P95 较基线升高/);
  assert.doesNotMatch(text, /0 窗/);
});

test("discovery distinguishes every incomplete state and bounds prior alert IDs even without new samples", () => {
  const unresolved = Array.from({length: 512}, (_, i) => "prior-" + i);
  for (const [state, message] of Object.entries({
    empty: "窗口内未见请求", partial: "数据不完整", catching_up: "正在追平",
    history_gap: "历史可能不完整", unavailable: "数据不可用", capacity: "已达容量上限"
  })) {
    const record = {service: "api", id: "event-2", status: "incomplete",
      discovery: {source: "cri", state, routes: state === "partial" ? [discovered] : null,
        route_count: 0, alert_count: 0, unresolved}};
    dashboard.showLatest(record);
    const text = getElementById("stream").textContent;
    assert.ok(text.includes(message));
    assert.match(text, /512 个接口的先前告警尚未解除.*prior-0、prior-1、prior-2 等/);
    assert.doesNotMatch(text, /prior-3|告警 0 个|正常|已恢复|0 ms|0%/);
    assert.deepEqual(historyHints(record), ["512 个接口的先前告警待确认"]);
    assert.deepEqual(historyHints(record, "PRIOR-511"), ["prior-511 · 先前告警待确认"]);
  }
});

test("discovery history searches method, template and ID with route-scoped alert status", () => {
  const record = {service: "api", id: "event-3", status: "alert", discovery};
  assert.deepEqual(historyHints(record), ["POST /pay · 告警"]);
  assert.deepEqual(historyHints(record, "GET /ORDERS"), ["GET /orders/:id · 正常"]);
  assert.equal(dashboard.matchesEvent(record, "route-1", "alert"), false);
  assert.equal(dashboard.matchesEvent(record, "route-2", "alert"), true);
  assert.equal(dashboard.matchesEvent(record, "missing", ""), false);
});

const policy = {
  min_requests: 5, slow_ms: 500, slow_percent: 25, extreme_ms: 5000, api_p95_ms: 900,
  business_percent: 2.5, custom: true, business_enabled: true
};
const observation = {
  id: "route-3", method: "GET", template: "/preview", requests: 3, p95_ms: 6500, max_ms: 6500,
  slow_requests: 1, errors_5xx: 0, business_known: 2, business_failures: 1, business_failed_200: 1,
  baseline_source: "learning", status: "watch", confidence: "low", policy,
  reasons: ["extreme_latency", "slow_fraction", "business_failure"]
};

test("discovery separates watch from alert and shows sample tiers, active limits and denominators", () => {
  const routes = [
    {...discovered, confidence: "high", policy: {...policy, custom: false, business_enabled: false}},
    observation, {...anomaly, confidence: "medium", requests: 12, policy}
  ];
  const record = {service: "api", id: "event-4", status: "alert", discovery: {...discovery, routes, watch_count: 2}};
  dashboard.showLatest(record);
  dashboard.showDetail(record);
  for (const id of ["stream", "detail"]) {
    const panel = getElementById(id).querySelectorAll(".discovery")[0];
    const text = panel.textContent;
    assert.match(text, /默认样本门槛 ≥ 20 次请求.*本窗告警 1 个 仅观察 2 个/);
    assert.match(text, /低 < 5，中 5–19，高 ≥ 20.*不代表故障概率.*仅观察不会触发新告警/);
    assert.match(text, /POST \/pay.*样本置信度 中.*GET \/preview.*仅观察 单次请求极慢、慢请求占比超标、业务返回码异常 样本置信度 低.*GET \/orders.*样本置信度 高/);
    const [alert, watch, ok] = panel.querySelectorAll(".discovery-evidence");
    assert.equal(watch.children[0].colSpan, 7);
    assert.equal(watch["aria-label"], "GET /preview 的采样证据与阈值");
    assert.match(watch.textContent, /最慢 6500 ms 慢请求 1\/3（33.33%） 业务失败 1\/2（50.00%） · 其中 HTTP 200 有 1 次 返回码未知 1 次/);
    assert.match(watch.textContent, /自定义阈值 · 请求数 ≥ 5 次 · P95 ≥ 900 ms · 慢请求 ≥ 500 ms · 慢请求占比 ≥ 25% · 极慢请求 ≥ 5000 ms · 业务失败率 ≥ 2.5%/);
    assert.match(alert.textContent, /最慢 — 慢请求 — 业务失败 —/);
    assert.match(ok.textContent, /业务码检查未启用 默认阈值/);
    assert.doesNotMatch(ok.textContent, /业务失败/);
  }
  assert.deepEqual(historyHints(record), ["POST /pay · 告警"]);
  assert.deepEqual(historyHints(record, "route-3"), ["GET /preview · 仅观察"]);
  assert.equal(dashboard.matchesEvent(record, "route-3", "alert"), false);
  assert.deepEqual(historyHints({...record, status: "ok", discovery: {...record.discovery,
    routes: [discovered, observation], alert_count: 0, watch_count: 1}}), ["GET /preview · 仅观察"]);
});

test("discovery distinguishes unknown business outcomes, measured zero and impossible counts", () => {
  const base = {...observation, status: "unknown", reasons: [], max_ms: 0, p95_ms: 0,
    slow_requests: 0, business_known: 0, business_failures: 0, business_failed_200: 0};
  const routes = [base, {...base, id: "known", status: "low_volume", business_known: 3},
    {...base, id: "bad", max_ms: -1, slow_requests: 4, business_known: 4},
    {...base, id: "bad-failures", business_known: 1, business_failures: 2},
    {...base, id: "bad-200", business_known: 2, business_failures: 1, business_failed_200: 2}];
  dashboard.showLatest({discovery: {...discovery, routes, watch_count: 0, alert_count: 0}});
  const panel = getElementById("stream").querySelectorAll(".discovery")[0];
  assert.match(panel.textContent, /仅观察 0 个.*业务结果未知/);
  assert.equal(dashboard.discoveryHint({state: "ready", routes}), "GET /preview · 业务结果未知");
  const [unknown, zero, bad, failures, subset] = panel.querySelectorAll(".route-evidence");
  assert.match(unknown.textContent, /最慢 0 ms 慢请求 0\/3（0.00%） 业务失败 — 返回码未知 3 次/);
  assert.match(zero.textContent, /业务失败 0\/3（0.00%） · 其中 HTTP 200 有 0 次/);
  assert.equal(bad.textContent, "最慢 — 慢请求 — 业务失败 —");
  assert.match(failures.textContent, /业务失败 — 返回码未知 2 次/);
  assert.match(subset.textContent, /业务失败 1\/2（50.00%） 返回码未知 1 次/);
  assert.doesNotMatch(panel.textContent, /NaN|Infinity|undefined/);
});

test("discovery query costs remain visible on incomplete reads and clear for legacy records", () => {
  const stats = {queries: 4, cache_hits: 8, rows: 0, bytes: 1209, elapsed_ms: 12, failed_queries: 1};
  const partial = {...discovery, source: "victorialogs", query_stats: stats, state: "partial", watch_count: 0};
  dashboard.showLatest({discovery: partial});
  const panel = getElementById("stream");
  assert.match(panel.textContent, /查询成本 查询 4 次 缓存命中 8 次 行数 0 数据量 1209 B 耗时 12 ms 失败 1 次/);
  assert.doesNotMatch(panel.textContent, /仅观察|本窗告警|route-1/);
  dashboard.showDetail({discovery: {...partial, query_stats: {queries: 0, rows: -1}}});
  assert.match(getElementById("detail").textContent, /查询成本 查询 0 次 缓存命中 — 行数 — 数据量 — 耗时 — 失败 —/);
  dashboard.showLatest({discovery});
  assert.doesNotMatch(panel.textContent, /查询成本|样本置信度|业务失败|仅观察|阈值 · 请求数/);
});

test("diagnosis separates window, samples, missing evidence and review on both surfaces", () => {
  const rca = {
    samples: [{duration_ms: 2100, status: 200, business: "success"}],
    application_events: [{state: "matched", errors: 1, dependencies: {
      by_kind: {redis: {state: "elevated", max_wait_ms: 1234}}, disagreement: ["redis"]}}],
    findings: [{observation: "P95 达到阈值", sample_index: 0, next_check: "核对分段耗时"}],
    missing: ["缺少完整调用链"],
    review: {primary: "business", evidence: "business_failures", alternative: "latency", next_check: "核对业务码",
      assessment: {status: "disagrees"}}
  };
  const route = {id: "r-one", status: "alert", requests: 20, p95_ms: 2100, errors_5xx: 0, rca,
    overlap: {threshold_ms: 1500, slow: 8, slow_failed: 0, slow_unknown: 2}};
  const discovery = {source: "cri", state: "ready", routes: [route], rca_omitted: 2};
  dashboard.showLatest({discovery});
  dashboard.showDetail({discovery});
  for (const id of ["stream", "detail"]) {
    const panel = getElementById(id);
    assert.match(panel.textContent, /2 个告警或观察接口缺少诊断样本/);
    const details = panel.querySelectorAll(".route-diagnosis")[0];
    assert.equal(details.open, false);
    assert.match(details.textContent, /根因待确认.*1500 ms.*业务失败 0 次，结果未知 2 次.*观察 · 样本 1.*核对分段耗时/);
    assert.match(details.textContent, /2100 ms.*HTTP 200.*业务成功.*Redis 最长等待 1234 ms.*不一致.*缺少完整调用链/);
    assert.match(details.textContent, /优先核实业务失败.*备选为请求耗时.*引用证据.*业务失败数.*核对业务码.*与本地优先级不一致/);
    details.open = true;
  }
  delete rca.review;
  dashboard.showLatest({discovery, ai_status: "fallback"});
  const refreshed = getElementById("stream");
  assert.equal(refreshed.querySelectorAll(".route-diagnosis")[0].open, true);
  assert.match(refreshed.textContent, /保留本地规则.*核对分段耗时/);
  assert.doesNotMatch(refreshed.textContent, /AI 建议/);
  delete route.rca;
  dashboard.showLatest({discovery});
  assert.equal(refreshed.querySelectorAll(".route-diagnosis").length, 0);
});

test("unknown evidence stays unknown, markup is text, stale references are ignored", () => {
  const marker = "<img src=x onerror=alert(1)>";
  const panel = dashboard.diagnosisPanel({id: "r", requests: 3,
    overlap: {threshold_ms: 50, slow: 2, slow_failed: 2, slow_unknown: 1},
    rca: {samples: [{}], findings: [{sample_index: 3, observation: marker}],
      application_events: [{state: "duplicate_key", errors: 99}],
      review: {primary: "__proto__", alternative: marker}}}, false);
  assert.match(panel.textContent, /耗时未知.*状态未知.*业务未知.*未可靠关联.*未知方向/);
  assert.doesNotMatch(panel.textContent, /样本 4|整窗交集|99|NaN|undefined/);
  assert.equal(panel.textContent.split(marker).length, 2);
  assert.equal(panel.querySelectorAll(".diagnosis-line")[0].children[1].textContent, marker);
});

test("casebook details distinguish local history from evidence on both surfaces", () => {
  const marker = "<img src=x onerror=alert(1)>";
  const ref = {id: "KB-0001", revision: 2, matched_signals: ["http", "latency"], cited: true,
    next_check: marker, past_cause: "private narrative", incident_id: "ref_secret"};
  const rca = {review: {primary: "http", evidence: "errors_5xx"},
    case_recall: {status: "matched", references: [ref, {...ref, id: "KB-0002", cited: false}]}};
  const discovery = {state: "ready", source: "cri", casebook_status: "enabled",
    routes: [{id: "r-one", status: "alert", requests: 20, p95_ms: 2100, errors_5xx: 3, rca}]};
  dashboard.showLatest({discovery});
  dashboard.showDetail({discovery});
  for (const id of ["stream", "detail"]) {
    const panel = getElementById(id).querySelectorAll(".route-diagnosis")[0];
    assert.match(panel.textContent, /根因待确认.*引用证据.*HTTP 5xx 数.*历史参考 · 仅供核查.*不能据此确认根因/);
    const items = panel.querySelectorAll(".casebook-item");
    assert.equal(items.length, 2);
    assert.match(items[0].textContent, /KB-0001 · 修订 2 · AI 已引用.*命中信号 · HTTP 错误、请求耗时/);
    assert.equal(items[0].children[2].textContent, "只读核查 · " + marker);
    assert.doesNotMatch(items[1].textContent, /AI 已引用/);
    assert.doesNotMatch(panel.textContent, /private narrative|ref_secret|已确认根因/);
  }
  delete rca.review;
  delete discovery.casebook_status;
  dashboard.showLatest({discovery});
  assert.match(getElementById("stream").textContent, /KB-0001/);
  assert.doesNotMatch(getElementById("stream").textContent, /AI 已引用/);
});

test("disabled, omitted, old, malformed and abstaining casebook reports are distinct", () => {
  for (const [status, result, expected] of [
    ["disabled", "matched", /未启用案例库/], ["omitted", undefined, /空间不足/],
    [undefined, undefined, /未记录案例检索结果/], ["enabled", "no_match", /没有符合/],
    ["enabled", "insufficient", /当前证据不足/], ["enabled", "matched", /引用不完整/]
  ]) {
    const rca = result ? {case_recall: {status: result, references: [null,
      {id: "KB-0003", revision: 1, matched_signals: ["__proto__"], next_check: "ignored"}]}} : {};
    const panel = dashboard.diagnosisPanel({rca}, false, status);
    assert.match(panel.textContent, expected);
    assert.doesNotMatch(panel.textContent, /KB-0003|ignored|undefined|NaN/);
  }
});

function casebookHistory(rows, query = "") {
  getElementById("query").value = query;
  vm.runInContext("rows => { historyRows = rows; render(); }", dashboard)(rows);
  getElementById("query").value = "";
  return getElementById("casebook-summary");
}

test("casebook summary counts each route once per filtered incident and replaces stale totals", () => {
  const ref = {id: "KB-0001", revision: 1, matched_signals: ["http"], cited: true, next_check: "检查状态码"};
  const match = (id, references) => ({id, rca: {review: {primary: "http"}, case_recall: {status: "matched", references}}});
  const event = (id, routes) => ({id, service: "demo", discovery: {state: "ready", routes}});
  const first = event("first", [match("orders", [ref, {...ref, id: "KB-0002", cited: false}]),
    {id: "billing", rca: {case_recall: {status: "no_match"}}}]);
  const second = event("second", [match("orders", [{...ref, cited: false}]),
    {id: "lookup", rca: {case_recall: {status: "insufficient"}}}]);
  const rows = [first, second];
  dashboard.showLatest(first);
  const summary = casebookHistory(rows);
  assert.equal(summary.hidden, false);
  assert.match(summary.textContent, /案例命中.*2\/3.*AI 采用.*1\/2.*证据不足 1/);
  assert.doesNotMatch(summary.textContent, /召回率|准确率|KB-0001|检查状态码/);
  // A route search selects the entire incident, including its other routes.
  assert.match(casebookHistory(rows, "billing").textContent, /案例命中.*1\/2.*AI 采用.*1\/1/);
  assert.match(casebookHistory([second]).textContent, /案例命中.*1\/1.*AI 采用.*0\/1/);
  const refreshed = summary.textContent;
  assert.equal(casebookHistory([second]).textContent, refreshed);
  casebookHistory(rows, "absent");
  assert.equal(summary.hidden, true);
  assert.equal(summary.textContent, "");
});

test("casebook summary separates exclusions and undefined denominators", () => {
  const event = (id, status, rca) => ({id, service: "demo", discovery: {
    state: "ready", casebook_status: status, routes: [{id: "orders", rca}]}});
  const stale = {case_recall: {status: "matched"}};
  const summary = casebookHistory([event("a", "disabled", stale), event("b", "omitted", stale),
    event("c", "enabled", {case_recall: {status: "insufficient"}}), event("d"), event("e", "enabled", {})]);
  assert.match(summary.textContent, /案例命中.*不可计算.*AI 采用.*不可计算/);
  assert.match(summary.textContent, /证据不足 1.*未启用 1.*空间省略 1.*未记录 2/);
  casebookHistory([event("f", "enabled", {case_recall: {status: "no_match"}})]);
  assert.match(summary.textContent, /案例命中.*0\/1.*AI 采用.*不可计算/);
  assert.doesNotMatch(summary.textContent, /\/0|NaN|Infinity|未记录 2/);
  assert.equal(casebookHistory([{id: "g", service: "demo"}]).hidden, true);
});

test("casebook adoption requires a valid citation matching the review, even for legacy hits", () => {
  const ref = {id: "KB-0001", revision: 1, matched_signals: ["http"], cited: true, next_check: "核查"};
  const route = (id, references, primary = "http") => ({id, rca: {
    review: {primary}, case_recall: {status: "matched", references}}});
  const routes = [route("a", [ref, {...ref, id: "KB-0002"}]), route("a", [ref]),
    route("b", [ref], "latency"), route("c", [null, {...ref, id: "bad"}, {...ref, cited: "true"}, ref]),
    route("d", [{...ref, revision: 0}, {...ref, next_check: " "}, {...ref, matched_signals: ["http", "invalid"]}]),
    route("e", undefined)];
  const summary = casebookHistory([{id: "legacy", service: "demo", discovery: {state: "ready", routes}}]);
  assert.match(summary.textContent, /案例命中.*5\/5.*AI 采用.*1\/5/);
});
