"use strict";
(() => {
  const $ = (id) => document.getElementById(id);
  const reports = window.OPS_REPORTS;
  const cases = [
    ["slow", "订单接口变慢", "Order API latency", "api"],
    ["errors", "结算接口报错", "Checkout errors", "alert"],
    ["mysql-pool", "连接池耗尽", "Pool saturation", "db"],
    ["mysql-lock", "MySQL 锁等待", "MySQL lock waits", "lock"],
    ["redis", "Redis 缓存异常", "Redis pressure", "redis"],
    ["mq", "消息队列积压", "Queue backlog", "mq"],
    ["network", "带宽压力", "Bandwidth pressure", "network"],
    ["linux-disk", "磁盘 I/O 延迟", "Disk I/O latency", "disk"],
    ["linux-net", "主机出口丢包", "Egress loss", "host"],
    ["missing", "证据缺失", "Missing evidence", "gap"],
    ["quiet", "入口平稳", "Quiet entry", "check"],
  ];
  const paths = {
    api: "M2 12h5l3-8 4 16 3-8h5",
    host: "M3 3h18v7H3zM3 14h18v7H3zM6 6.5h2M6 17.5h2",
    db: "M4 6c0-5 16-5 16 0s-16 5-16 0v12c0 5 16 5 16 0V6M4 12c0 5 16 5 16 0",
    sql: "M3 3h17v9M3 3v16h7M3 8h17M9 8v11M19 18a4 4 0 1 0-1 1l4 3",
    logs: "M5 3h14v18H5zM9 8h6M9 12h6M9 16h3",
    mysql: "M4 6c0-5 16-5 16 0s-16 5-16 0v12c0 5 16 5 16 0V6M4 12c0 5 16 5 16 0",
    lock: "M5 10h14v11H5zM8 10V7a4 4 0 0 1 8 0v3m-4 4v3",
    redis: "m2 7 10-5 10 5-10 5zM2 12l10 5 10-5M2 17l10 5 10-5",
    mq: "M3 4h18v4H3zm0 8h14v4H3zm0 8h9",
    linux: "M3 4h18v13H3zM8 21h8m-4-4v4M7 9l2 2-2 2m5 0h4",
    network: "M9 3h6v5H9zM3 16h6v5H3zm12 0h6v5h-6zM12 8v4m-6 4v-4h12v4",
    disk: "M3 13l3-9h12l3 9v7H3zM3 13h18m-5 3.5h2",
    alert: "M12 3 2 20h20L12 3Zm0 6v4m0 3v.5",
    gap: "M3 7V3h4m10 0h4v4m0 10v4h-4M7 21H3v-4m4-5h10",
    check: "M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0M8 12l3 3 5-6",
    chevron: "m9 6 6 6-6 6",
    link: "M10 14a5 5 0 0 0 7 0l3-3a5 5 0 0 0-7-7l-2 2M14 10a5 5 0 0 0-7 0l-3 3a5 5 0 0 0 7 7l2-2",
    play: "M6 3v18l14-9Z",
    stop: "M6 5v14M18 5v14",
    globe: "M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0M3 12h18M12 3q-8 9 0 18 8-9 0-18",
    copy: "M9 9h12v12H9zM5 15H3V3h12v2",
    json: "M9 3c-6 0 0 9-6 9 6 0 0 9 6 9m6-18c6 0 0 9 6 9-6 0 0 9-6 9",
    close: "M5 5l14 14M19 5 5 19",
    save: "M12 3v12m-5-5 5 5 5-5M3 16v5h18v-5",
    next: "M3 12h17m-6-6 6 6-6 6",
    target: "M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0M12 8a4 4 0 1 1 0 8 4 4 0 1 1 0-8",
  };
  function icon(name) {
    const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    for (const [key, v] of Object.entries({
      viewBox: "0 0 24 24",
      fill: "none",
      stroke: "currentColor",
      "stroke-width": 1.75,
      "stroke-linejoin": "round",
      "stroke-linecap": "round",
      "aria-hidden": true,
    }))
      svg.setAttribute(key, v);
    const p = document.createElementNS(svg.namespaceURI, "path");
    p.setAttribute("d", paths[name]);
    svg.append(p);
    return svg;
  }
  function el(tag, cls = "", text = "") {
    const node = document.createElement(tag);
    node.className = cls;
    node.textContent = text;
    return node;
  }
  const labels = {
    api: ["接口", "API"],
    host: ["主机", "Host"],
    logs: ["日志", "Logs"],
    db: ["连接池", "Pool"],
    sql: ["慢查询", "SQL"],
    mysql: ["MySQL", "MySQL"],
    redis: ["Redis", "Redis"],
    linux: ["系统", "Linux"],
    mq: ["队列", "Queue"],
    network: ["网络", "Network"],
  };
  const fields = {
    previous_p95_ms: ["前窗 P95", "Previous P95", "ms"],
    p95_ms: ["当前 P95", "Current P95", "ms"],
    requests: ["请求量", "Requests"],
    errors_5xx: ["5xx 错误", "5xx errors"],
    cpu_pct: ["CPU 使用率", "CPU usage", "%"],
    memory_pct: ["内存使用率", "Memory usage", "%"],
    pool_timeouts: ["等待连接超时", "Pool timeouts"],
    upstream_errors: ["上游错误", "Upstream errors"],
    consumer_errors: ["消费错误", "Consumer errors"],
    in_use: ["已用连接", "In use"],
    capacity: ["连接上限", "Pool capacity"],
    wait_ms: ["获取连接 P95", "Pool wait P95", "ms"],
    previous_count: ["前窗慢查询", "Previous slow queries"],
    count: ["当前慢查询", "Current slow queries"],
    max_ms: ["最长耗时", "Longest query", "ms"],
    lock_waiters: ["等锁事务", "Lock waiters"],
    max_lock_wait_ms: ["最长锁等待", "Max lock wait", "ms"],
    oldest_trx_ms: ["最久事务", "Oldest transaction", "ms"],
    previous_lag: ["期初积压", "Opening backlog"],
    lag: ["期末积压", "Closing backlog"],
    in_per_s: ["生产速率", "Incoming", "/s"],
    out_per_s: ["消费速率", "Outgoing", "/s"],
    egress_mbps: ["出口带宽", "Egress", "Mbps"],
    limit_mbps: ["带宽上限", "Limit", "Mbps"],
    loss_pct: ["丢包率", "Packet loss", "%"],
    rtt_ms: ["往返耗时", "Round trip", "ms"],
    hit_rate_pct: ["缓存命中率", "Hit rate", "%"],
    connected_clients: ["已连接客户端", "Connected clients"],
    cpu_cores: ["逻辑 CPU 数", "CPU cores"],
    load1_x100: ["1 分钟负载", "1 min load"],
    disk_await_ms: ["平均 I/O 耗时", "Mean disk I/O", "ms"],
    cpu_some_pct: ["CPU 压力", "CPU pressure", "%"],
    io_some_pct: ["I/O 压力", "I/O pressure", "%"],
    memory_some_pct: ["内存压力", "Memory pressure", "%"],
  };
  const signalText = {
    延迟升高: "Latency increased",
    "5xx 比例偏高": "High 5xx rate",
    上游请求报错: "Upstream errors",
    等待连接超时: "Pool timeouts",
    连接池等待: "Connection wait",
    "慢 SQL 增多": "More slow queries",
    发现长事务: "Long transactions",
    锁等待时间较长: "Long lock waits",
    采样时连接池已满: "Pool at capacity",
    "Redis 内存使用率高": "High Redis memory usage",
    "Redis 缓存命中率低": "Low hit rate",
    积压增长: "Backlog growing",
    生产快于消费: "Arrivals exceed completions",
    消费者报错: "Consumer errors",
    出口接近上限: "Egress near capacity",
    观测到丢包: "Packet loss",
    "1 分钟负载达到或超过逻辑 CPU 数": "Load at or above core count",
    "I/O 压力升高": "Elevated I/O pressure",
    "设备平均 I/O 耗时偏高": "High disk latency",
  };
  const netFinding = [
    [
      "Network pressure detected",
      "Compare bandwidth, packet loss and retransmissions at both ends to distinguish link issues from an egress limit.",
    ],
  ];
  const findingsEN = {
    slow: [
      [
        "Investigate connection waits and slow queries together",
        "Compare pool wait and SQL execution times on the same slow requests. Check lock waits and transaction durations.",
      ],
    ],
    errors: [
      [
        "An upstream dependency may be failing",
        "Match trace IDs to upstream response codes and latency for the same requests.",
      ],
    ],
    "mysql-pool": [
      [
        "Pool full at sampling time, with connection waits",
        "Check per-request acquisition and hold times, transaction boundaries, connection release and concurrency peaks.",
      ],
    ],
    "mysql-lock": [
      [
        "Slow queries increased",
        "Match request traces to SQL fingerprints. Compare call counts and duration per call.",
      ],
      [
        "Long transactions and lock waits",
        "Check transaction boundaries and external calls. Match waiting and blocking transaction IDs to the slow request.",
      ],
    ],
    redis: [
      [
        "High Redis memory use and a low cache hit rate",
        "Check evictions against the memory budget. Compare cache misses and database traffic, then trace fallback time.",
      ],
    ],
    mq: [
      [
        "Arrivals outpace completions",
        "Compare backlog and processing time by partition. Check active consumers and retries.",
      ],
      ["Consumer failures may slow processing", "Check error types, retries and downstream latency."],
    ],
    network: netFinding,
    "linux-net": netFinding,
    "linux-disk": [
      [
        "High load, I/O pressure and slow device operations",
        "Match the request window to disk queues and latency. Identify the process issuing the I/O.",
      ],
    ],
  };
  const query = new URLSearchParams(location.search);
  let en = query.get("lang") === "en";
  let key = cases.some((c) => c[0] === query.get("case")) ? query.get("case") : "slow";
  let index = 0,
    visible = reports[key].evidence.length,
    timer,
    toastTimer;
  const tr = (cn, eng) => (en ? eng : cn);
  function action(id, glyph, label) {
    $(id).replaceChildren(icon(glyph), label);
  }
  function syncURL() {
    const url = new URL(
      location.protocol === "file:" ? "https://sky-bai.github.io/opsagent/" : location.href,
    );
    url.search = "";
    if (en) url.searchParams.set("lang", "en");
    if (key !== "slow") url.searchParams.set("case", key);
    if (location.protocol !== "file:") history.replaceState(null, "", url);
    return url.href;
  }
  function renderNav() {
    const opts = $("picker"),
      nav = $("cases");
    opts.replaceChildren();
    nav.replaceChildren();
    let group;
    cases.forEach(([id, zh, eng, shape], n) => {
      if ([0, 2, 6, 9].includes(n)) {
        group = el("div", n ? "group" : "");
        nav.append(group);
      }
      const text = tr(zh, eng);
      opts.add(new Option(text, id, false, id === key));
      const b = el("button", "case");
      b.append(icon(shape), text);
      b.dataset.case = id;
      b.onclick = () => choose(id);
      b.setAttribute("aria-current", id === key);
      if (id === key) {
        const chevron = icon("chevron");
        chevron.classList.add("chevron");
        b.append(chevron);
      }
      group.append(b);
    });
  }
  function choose(id) {
    stop();
    key = id;
    index = 0;
    visible = reports[key].evidence.length;
    const focus = $("cases").contains(document.activeElement);
    render();
    if (focus) $("cases").querySelector("[aria-current=true]").focus({ preventScroll: true });
  }
  function stop() {
    clearInterval(timer);
    timer = null;
  }
  function inspect(n, focus) {
    if (n < 0 || n >= visible) return;
    if (timer) stop();
    index = n;
    renderEvidence();
    if (focus) $("track").children[n].focus({ preventScroll: true });
  }
  function metric(k, value) {
    const [zh, eng, unit] = fields[k] || [k, k];
    const line = el("div"),
      v = el("dd", "", (k === "load1_x100" ? value / 100 : value).toLocaleString("en-US"));
    if (unit) v.append(el("span", "unit", unit));
    line.append(el("dt", "", tr(zh, eng)), v);
    return line;
  }
  function renderDetail(ob) {
    const box = $("detail"),
      head = el("div", "toolHeader");
    const signals = (ob.signals || []).map((s) => (en ? signalText[s] || s : s));
    box.className = signals.length ? "alert" : "";
    const sig = el("span", "signals" + (ob.missing ? " missing" : signals.length ? "" : " ok"));
    sig.append(
      icon(ob.missing ? "gap" : signals.length ? "alert" : "check"),
      ob.missing
        ? tr("证据缺失", "Missing data")
        : signals.join(" · ") || tr("未触发异常信号", "No flag raised"),
    );
    head.append(el("strong", "", tr(...labels[ob.tool])), sig);
    box.replaceChildren(head);
    if (ob.missing) {
      box.append(
        el(
          "p",
          "",
          tr(
            "已尝试读取，但当前快照缺少这组指标。不能按零处理。",
            "This check was attempted. Missing values are unknown, not zero.",
          ),
        ),
      );
      return;
    }
    const values = ob.values;
    const pair = [
      ["previous_p95_ms", "p95_ms"],
      ["previous_count", "count"],
      ["previous_lag", "lag"],
      ["in_use", "capacity"],
      ["egress_mbps", "limit_mbps"],
    ].find((p) => p.every((k) => Object.hasOwn(values, k)));
    const list = el("dl", "metricList");
    const keys = Object.keys(fields).filter((k) => Object.hasOwn(values, k));
    for (const k of keys) {
      const line = metric(k, values[k]);
      if (pair?.includes(k)) {
        const rail = el("div", "rail"),
          bar = el("span");
        bar.style.width = (100 * values[k]) / Math.max(1, ...pair.map((x) => values[x])) + "%";
        rail.append(bar);
        line.append(rail);
      }
      list.append(line);
    }
    if (pair) list.classList.add("compare");
    box.append(list);
  }
  function renderFindings(r) {
    const panel = $("findings"),
      title = el("h2");
    panel.replaceChildren(title);
    if (visible < r.evidence.length) {
      title.append(
        icon("play"),
        timer
          ? tr("正在回放已记录的检查", "Replaying recorded checks")
          : tr("回放已暂停", "Replay paused"),
      );
      const finish = el("button", "source", tr("跳至完整报告", "Skip to full report"));
      finish.onclick = () => {
        stop();
        visible = r.evidence.length;
        inspect(visible - 1, true);
      };
      panel.append(finish);
      return;
    }
    title.append(
      icon(r.missing ? "gap" : r.findings ? "target" : "check"),
      r.missing
        ? tr("先补齐证据", "Collect missing evidence")
        : r.findings
          ? tr("排查方向 · 根因待确认", "Leads to verify")
          : tr("入口未触发后续检查", "Stopped at the entry check"),
    );
    if (!r.findings) {
      panel.append(
        el(
          "p",
          "",
          r.missing
            ? tr(
                "请补齐同一服务、同一时间窗的指标。",
                "Collect these metrics for the same service and time window.",
              )
            : tr(r.status, "Entry thresholds were not met. Other components were not checked."),
        ),
      );
      for (const s of r.missing || []) panel.append(source(s, r));
    }
    (r.findings || []).forEach((f, i) => {
      const row = el("div", "finding"),
        [lead, verify] = en ? findingsEN[key][i] : [f.hypothesis, f.verify];
      row.append(el("h3", "", lead));
      for (const s of f.sources) row.append(source(s, r));
      row.append(el("p", "", verify));
      panel.append(row);
    });
  }
  function source(tool, r) {
    const b = el("button", "source", tool);
    b.setAttribute("aria-label", tr("查看证据 ", "Inspect ") + tool);
    b.onclick = () => {
      inspect(
        r.evidence.findIndex((o) => o.tool === tool),
        true,
      );
      $("detail").scrollIntoView({ block: "nearest" });
    };
    return b;
  }
  function renderEvidence() {
    const r = reports[key],
      n = r.evidence.length;
    action(
      "play",
      timer ? "stop" : "play",
      timer ? tr("暂停", "Pause") : visible < n ? tr("继续回放", "Resume") : tr("逐步回放", "Replay"),
    );
    $("play").disabled = n === 1;
    if (n === 1) action("play", "check", tr("仅检查入口", "One check"));
    $("progress").textContent = tr("虚构样例 · 已读 ", "Sample · Read ") + visible + " / " + n;
    const track = $("track");
    track.className = n > 5 ? "long" : "";
    track.replaceChildren();
    r.evidence.forEach((o, i) => {
      const lit = i < visible,
        state = lit ? (o.missing ? " missing" : o.signals?.length ? " alert" : "") : "";
      const b = el("button", "step" + (lit ? " lit" : "") + state + (index === i ? " current" : ""));
      b.disabled = !lit;
      b.setAttribute("aria-pressed", index === i);
      const node = el("span", "node");
      node.append(icon(o.tool), el("i", "", String(i + 1)));
      b.append(node, tr(...labels[o.tool]));
      b.onclick = () => inspect(i, true);
      track.append(b);
    });
    renderDetail(r.evidence[index]);
    renderFindings(r);
  }
  function render() {
    document.documentElement.lang = en ? "en" : "zh-CN";
    const r = reports[key],
      c = cases.find((c) => c[0] === key);
    const title = tr(c[1], c[2]);
    document.title = title + " · OpsAgent";
    $("name").textContent = title;
    $("subtitle").textContent = tr("故障回放", "Incident replay");
    $("choose").textContent = tr("选择场景", "Scenarios");
    $("total").textContent = cases.length;
    action("lang", "globe", tr("English", "中文"));
    action("share", "link", tr("复制链接", "Share"));
    action("json", "json", tr("原始 JSON", "Raw JSON"));
    action("copy", "copy", tr("复制", "Copy"));
    action("close", "close", tr("关闭", "Close"));
    action("save", "save", tr("下载 JSON", "Download JSON"));
    $("rawTitle").textContent = key + " · " + tr("完整原始报告", "Full CLI report");
    $("pathTitle").textContent = tr("取证路径", "Evidence trail");
    $("local").textContent = tr("在终端复现", "Run locally");
    $("cmd").textContent =
      "go run github.com/sky-bai/opsagent/cmd/opsagent@v0.2.0 -case " + key + " -json";
    $("note").textContent = tr(
      "回放来自 Go 离线规则，不调用模型。终端复现需要 Go 1.22+ 和模块源访问权限。",
      "Recorded Go rule output. No model calls. The command needs Go 1.22+ and module access.",
    );
    const [start, end] = r.window.split(" ～ ");
    $("meta").replaceChildren(
      el("span", "", r.service),
      el(
        "span",
        "",
        start.slice(0, 10) +
          "  " +
          start.slice(11, 16) +
          " – " +
          end.slice(11, 16) +
          "  UTC" +
          start.slice(-6),
      ),
    );
    renderNav();
    renderEvidence();
    syncURL();
  }
  async function copy(text) {
    try {
      await navigator.clipboard.writeText(text);
      $("toast").textContent = tr("已复制", "Copied");
      clearTimeout(toastTimer);
      toastTimer = setTimeout(() => {
        $("toast").textContent = "";
      }, 1700);
    } catch {
      window.prompt(tr("请手动复制", "Copy manually"), text);
    }
  }
  $("picker").onchange = (e) => choose(e.target.value);
  $("play").onclick = () => {
    if (timer) {
      stop();
      renderEvidence();
      return;
    }
    const n = reports[key].evidence.length;
    if (visible === n) {
      index = 0;
      visible = 1;
    }
    timer = setInterval(() => {
      if (visible < n) index = visible++;
      if (visible === n) stop();
      renderEvidence();
    }, 1650);
    renderEvidence();
  };
  $("share").onclick = () => copy(syncURL());
  $("copy").onclick = () => copy($("cmd").textContent);
  $("lang").onclick = () => {
    en = !en;
    render();
  };
  $("json").onclick = () => {
    stop();
    renderEvidence();
    $("raw").textContent = JSON.stringify(reports[key], null, 2);
    $("dialog").showModal();
  };
  $("close").onclick = () => $("dialog").close();
  $("save").onclick = () => {
    const url = URL.createObjectURL(
      new Blob([$("raw").textContent + "\n"], { type: "application/json" }),
    );
    const link = el("a");
    link.download = "opsagent-" + key + ".json";
    link.href = url;
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 1500);
  };
  render();
})();
