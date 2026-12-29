/* 遥测与历史运行页面（每题 + 每 Flag 双粒度监控 + 历史运行对比 + 白名单控制）。 */
window.makeTelemetryPage = function (k) {
  "use strict";
  const { state, el, svgEl, num, compact, money, clock, dateTime, howLong,
    postJSON, openRunRooms, openRunTelemetry, schedule, toast,
    STATUS, TRACK, DIFF, TIER, ROLE, OUTCOME } = k;

  const RUN_STATUS = {
    running: { text: "实时运行中", cls: "going" },
    completed: { text: "已完成", cls: "solved" },
    interrupted: { text: "中断", cls: "warn" },
    capped: { text: "触达上限", cls: "stuck" },
    archived: { text: "只读归档", cls: "idle" },
  };
  const FLAG_STATUS = {
    valid: { text: "有效", cls: "solved" },
    duplicate: { text: "重复", cls: "warn" },
    rejected: { text: "拒绝", cls: "stuck" },
    pending: { text: "待确认", cls: "idle" },
  };

  const expanded = new Set(); // 展开的 challenge_id
  let sortCol = "tokens_total";
  let sortAsc = false;
  let filterText = "";
  let filterStatus = "";
  let allowDraft = null;
  let lastAllowKey = "";

  function tile(label, value, sub, cls) {
    const box = el("div", "card tile");
    box.appendChild(el("div", "tile-label", label));
    box.appendChild(el("div", "tile-value" + (cls ? " " + cls : ""), value));
    if (sub) box.appendChild(el("div", "tile-sub", sub));
    return box;
  }
  function card(title, sub) {
    const c = el("div", "card");
    const t = el("div", "card-title");
    const left = el("span", "card-title-left");
    left.appendChild(el("span", null, title));
    if (sub) left.appendChild(el("span", "muted", sub));
    t.appendChild(left);
    c.appendChild(t);
    return c;
  }
  function parseSummary(raw) {
    try { return JSON.parse(raw || "{}"); } catch (e) { return {}; }
  }

  function renderTimeline(points) {
    const box = card("累计趋势", "橙线为累计 Token，绿线为累计有效 Flag");
    const wrap = el("div", "chart-wrap");
    if (!points || !points.length) {
      wrap.appendChild(el("p", "muted", "暂无时间线数据。"));
      box.appendChild(wrap);
      return box;
    }
    const W = 900, H = 220, PL = 56, PR = 44, PT = 18, PB = 28;
    const iw = W - PL - PR, ih = H - PT - PB;
    const minT = points[0].at, maxT = Math.max(minT + 1, points[points.length - 1].at);
    const maxTok = Math.max(1, ...points.map((p) => p.tokens_total || 0));
    const maxFlag = Math.max(1, ...points.map((p) => p.valid_flags || 0));
    const sx = (t) => PL + ((t - minT) / (maxT - minT)) * iw;
    const syTok = (v) => PT + ih - (v / maxTok) * ih;
    const syFlag = (v) => PT + ih - (v / maxFlag) * ih;

    const svg = svgEl("svg", { class: "chart-svg", viewBox: "0 0 " + W + " " + H, role: "img", "aria-label": "累计 Token 与 Flag 趋势" });
    for (let i = 0; i <= 4; i++) {
      const y = PT + (ih * i) / 4;
      svg.appendChild(svgEl("line", { x1: PL, y1: y, x2: W - PR, y2: y, class: i === 4 ? "chart-axis" : "chart-grid" }));
      const lt = svgEl("text", { x: PL - 6, y: y + 3.5, class: "chart-label", "text-anchor": "end" });
      lt.textContent = compact(maxTok * (1 - i / 4));
      svg.appendChild(lt);
      const lf = svgEl("text", { x: W - PR + 6, y: y + 3.5, class: "chart-label", "text-anchor": "start" });
      lf.textContent = String(Math.round(maxFlag * (1 - i / 4)));
      svg.appendChild(lf);
    }

    const tokPts = points.map((p) => sx(p.at).toFixed(1) + "," + syTok(p.tokens_total || 0).toFixed(1));
    if (tokPts.length >= 2) {
      const areaD = "M " + sx(minT).toFixed(1) + "," + (PT + ih) + " L " + tokPts.join(" L ") + " L " + sx(points[points.length - 1].at).toFixed(1) + "," + (PT + ih) + " Z";
      svg.appendChild(svgEl("path", { d: areaD, class: "chart-tok-area" }));
      svg.appendChild(svgEl("path", { d: "M " + tokPts.join(" L "), class: "chart-tok-line" }));
    }

    const flagPts = [];
    for (let i = 0; i < points.length; i++) {
      const p = points[i];
      const x = sx(p.at).toFixed(1);
      const y = syFlag(p.valid_flags || 0).toFixed(1);
      if (i > 0) {
        const prevY = syFlag(points[i - 1].valid_flags || 0).toFixed(1);
        flagPts.push(x + "," + prevY);
      }
      flagPts.push(x + "," + y);
    }
    if (flagPts.length >= 2) {
      svg.appendChild(svgEl("path", { d: "M " + flagPts.join(" L "), class: "chart-flag-line" }));
    }
    for (const p of points) {
      if (!p.challenge_id) continue;
      const dot = svgEl("circle", { cx: sx(p.at), cy: syFlag(p.valid_flags || 0), r: 3.4, class: "chart-flag-dot" });
      const title = svgEl("title");
      title.textContent = clock(p.at) + " · " + p.challenge_id + " · Flag #" + p.valid_flags + " · 累计 " + compact(p.tokens_total) + " tok";
      dot.appendChild(title);
      svg.appendChild(dot);
    }

    const startLbl = svgEl("text", { x: PL, y: H - 8, class: "chart-label" });
    startLbl.textContent = clock(minT);
    const endLbl = svgEl("text", { x: W - PR, y: H - 8, class: "chart-label", "text-anchor": "end" });
    endLbl.textContent = clock(points[points.length - 1].at);
    svg.append(startLbl, endLbl);
    wrap.appendChild(svg);
    box.appendChild(wrap);
    return box;
  }

  function renderBarsCard(title, mapObj, fmtVal, labelMap, colorCls, limit) {
    const c = card(title);
    const body = el("div", "bars card-pad");
    const entries = Object.entries(mapObj || {}).filter(([, v]) => v > 0).sort((a, b) => b[1] - a[1]);
    if (!entries.length) {
      body.appendChild(el("span", "muted", "暂无数据"));
      c.appendChild(body);
      return c;
    }
    const maxV = Math.max(1, entries[0][1]);
    for (const [key, val] of entries.slice(0, limit || 10)) {
      const row = el("div", "bar-row");
      const name = el("span", "name", (labelMap && labelMap[key]) || key);
      name.title = key;
      const track = el("div", "bar-track");
      const fill = el("i", colorCls || "");
      fill.style.width = Math.max(2, Math.round((val / maxV) * 100)) + "%";
      track.appendChild(fill);
      row.append(name, track, el("span", "num", fmtVal ? fmtVal(val) : num(val)));
      body.appendChild(row);
    }
    c.appendChild(body);
    return c;
  }

  function renderFlagsSubTable(ch) {
    const tr = el("tr", "sub-row");
    const td = el("td");
    td.colSpan = 12;
    const flags = ch.flags || [];
    if (!flags.length) {
      td.appendChild(el("span", "muted", "该题尚无 Flag 提交记录。 facts=" + (ch.facts_count || 0) + " · signals=" + (ch.signals_count || 0) + " · dead_ends=" + (ch.dead_ends_count || 0) + " · 平均回合 " + Number(ch.avg_operator_turns || 0).toFixed(1) + " · 守卫拦截 cmd=" + (ch.guard_cmd_refused || 0) + "/scope=" + (ch.guard_scope_denied || 0)));
      tr.appendChild(td);
      return tr;
    }
    const meta = el("div", "btn-row");
    meta.style.marginBottom = "8px";
    meta.append(
      el("span", "chip", "事实 " + (ch.facts_count || 0)),
      el("span", "chip", "线索 " + (ch.signals_count || 0)),
      el("span", "chip", "死路 " + (ch.dead_ends_count || 0)),
      el("span", "chip", "平均回合 " + Number(ch.avg_operator_turns || 0).toFixed(1)),
      el("span", "chip", "Overwatch 纠偏 " + (ch.overwatch_steers || 0) + " / 终止 " + (ch.overwatch_kills || 0)),
      el("span", "chip", "围栏 cmd " + (ch.guard_cmd_refused || 0) + " / scope " + (ch.guard_scope_denied || 0)),
      el("span", "chip", "峰值 Prompt " + compact(ch.max_prompt_tokens || 0))
    );
    td.appendChild(meta);

    const tbl = el("table", "sub-table");
    const thead = el("thead");
    const htr = el("tr");
    for (const [label, isNum] of [
      ["Flag 标识", false], ["状态", false], ["捕获时间", false], ["累计耗时", true], ["增量耗时", true],
      ["增量 Token", true], ["增量费用", true], ["LLM/工具增量", true], ["新增兵种", true], ["捕获者", false], ["备注", false],
    ]) {
      const th = el("th", isNum ? "num" : "", label);
      htr.appendChild(th);
    }
    thead.appendChild(htr);
    tbl.appendChild(thead);

    const tbody = el("tbody");
    for (const f of flags) {
      const r = el("tr");
      r.appendChild(el("td", "mono", f.flag_mask || (f.flag_index ? "#" + f.flag_index : "—")));
      const st = FLAG_STATUS[f.status] || { text: f.status, cls: "idle" };
      const stTd = el("td");
      stTd.appendChild(el("span", "chip " + st.cls, st.text));
      r.appendChild(stTd);
      r.appendChild(el("td", "mono", f.captured_at ? dateTime(f.captured_at) : "—"));
      r.appendChild(el("td", "num", f.status === "valid" ? howLong(f.elapsed_sec) : "—"));
      r.appendChild(el("td", "num", f.status === "valid" ? "+" + howLong(f.delta_sec) : "—"));
      r.appendChild(el("td", "num", f.status === "valid" ? compact(f.tokens_delta) : "—"));
      r.appendChild(el("td", "num", f.status === "valid" ? money(f.cost_usd_delta) : "—"));
      r.appendChild(el("td", "num", f.status === "valid" ? (f.llm_calls_delta || 0) + " / " + (f.tool_calls_delta || 0) : "—"));
      r.appendChild(el("td", "num", f.status === "valid" ? String(f.operators_delta || 0) : "—"));
      const who = f.captured_by_operator ? (f.captured_by_role ? (ROLE[f.captured_by_role] || f.captured_by_role) + " · " : "") + f.captured_by_operator : "—";
      r.appendChild(el("td", "mono", who));
      r.appendChild(el("td", "muted", f.last_response || ""));
      tbody.appendChild(r);
    }
    tbl.appendChild(tbody);
    td.appendChild(tbl);
    tr.appendChild(td);
    return tr;
  }

  function renderChallengeTable(rep, redraw) {
    const c = card("每题与每 Flag 增量明细", "点击任意行展开 per-flag 耗时/Token/调用增量");
    const tools = el("div", "filter-row card-pad");
    tools.style.marginBottom = "0";
    tools.style.borderBottom = "1px solid var(--line)";
    const inp = el("input");
    inp.type = "search";
    inp.placeholder = "筛选题目 ID 或标题…";
    inp.value = filterText;
    inp.addEventListener("input", () => { filterText = inp.value; redrawBody(); });
    const sel = el("select");
    for (const s of ["", "solved", "squad", "blitz", "scouting", "parked", "pending"]) {
      const opt = el("option", null, s ? STATUS[s] : "全部状态");
      opt.value = s;
      sel.appendChild(opt);
    }
    sel.value = filterStatus;
    sel.addEventListener("change", () => { filterStatus = sel.value; redrawBody(); });
    tools.append(inp, sel);
    c.appendChild(tools);

    const wrap = el("div", "table-scroll");
    const tbl = el("table", "data");
    const thead = el("thead");
    const htr = el("tr");
    const cols = [
      ["challenge_id", "题目", false],
      ["status", "状态", false],
      ["active_sec", "活跃 / 墙钟耗时", true],
      ["flags_valid", "Flags", true],
      ["tokens_total", "Token", true],
      ["cost_usd", "费用", true],
      ["llm_calls", "LLM / 工具", true],
      ["operators_total", "兵种 (在途)", true],
      ["container_starts", "启/重/挂", true],
      ["chat_messages", "讨论 / 回复", true],
      ["time_to_first_flag_sec", "首旗耗时", true],
      ["tokens_per_flag", "Token/旗", true],
    ];
    for (const [key, label, isNum] of cols) {
      const arrow = sortCol === key ? (sortAsc ? " ▲" : " ▼") : "";
      const th = el("th", "sort" + (isNum ? " num" : ""), label + arrow);
      th.addEventListener("click", () => {
        if (sortCol === key) sortAsc = !sortAsc;
        else { sortCol = key; sortAsc = key === "challenge_id" || key === "status"; }
        redraw();
      });
      htr.appendChild(th);
    }
    thead.appendChild(htr);
    tbl.appendChild(thead);
    const tbody = el("tbody");
    tbl.appendChild(tbody);
    wrap.appendChild(tbl);
    c.appendChild(wrap);

    const valOf = (ch, key) => {
      const v = ch[key];
      if (v == null) return sortAsc ? 1e18 : -1;
      if (typeof v === "string") return v.toLowerCase();
      return Number(v);
    };
    function redrawBody() {
      tbody.replaceChildren();
      const needle = filterText.trim().toLowerCase();
      const list = (rep.challenges || []).filter((ch) =>
        (!filterStatus || ch.status === filterStatus) &&
        (!needle || ch.challenge_id.toLowerCase().includes(needle) || (ch.title || "").toLowerCase().includes(needle)));
      list.sort((a, b) => {
        const va = valOf(a, sortCol), vb = valOf(b, sortCol);
        const cmp = va < vb ? -1 : va > vb ? 1 : 0;
        return sortAsc ? cmp : -cmp;
      });
      if (!list.length) {
        const tr = el("tr");
        const td = el("td", "muted", "没有符合条件的题目。");
        td.colSpan = 12;
        tr.appendChild(td);
        tbody.appendChild(tr);
        return;
      }
      for (const ch of list) {
        const isOpen = expanded.has(ch.challenge_id);
        const tr = el("tr", "row-link");
        const tdName = el("td");
        tdName.appendChild(el("span", "expand-caret" + (isOpen ? " open" : ""), "▶"));
        tdName.appendChild(el("span", "mono", ch.challenge_id + " "));
        tdName.appendChild(el("span", "muted", ch.title && ch.title !== ch.challenge_id ? ch.title : ""));
        tr.appendChild(tdName);
        const tdSt = el("td");
        tdSt.appendChild(el("span", "chip " + (ch.status === "solved" ? "solved" : ch.status === "parked" || ch.status === "pending" ? "idle" : "going"), STATUS[ch.status] || ch.status));
        tr.appendChild(tdSt);
        tr.appendChild(el("td", "num", howLong(ch.active_sec) + " / " + howLong(ch.wall_elapsed_sec)));
        const flagStr = (ch.flags_valid || 0) + (ch.flags_duplicate ? " (重" + ch.flags_duplicate + ")" : "") + (ch.flags_rejected ? " (拒" + ch.flags_rejected + ")" : "");
        tr.appendChild(el("td", "num", flagStr));
        tr.appendChild(el("td", "num", compact(ch.tokens_total)));
        tr.appendChild(el("td", "num", money(ch.cost_usd)));
        tr.appendChild(el("td", "num", (ch.llm_calls || 0) + " / " + (ch.tool_calls || 0)));
        tr.appendChild(el("td", "num", (ch.operators_total || 0) + (ch.operators_active ? " (" + ch.operators_active + ")" : "")));
        tr.appendChild(el("td", "num", (ch.container_starts || 0) + "/" + (ch.reset_count || 0) + "/" + (ch.park_count || 0)));
        tr.appendChild(el("td", "num", (ch.chat_messages || 0) + " / " + (ch.peer_replies || 0)));
        tr.appendChild(el("td", "num", ch.time_to_first_flag_sec != null ? howLong(ch.time_to_first_flag_sec) : "—"));
        tr.appendChild(el("td", "num", ch.tokens_per_flag != null ? compact(ch.tokens_per_flag) : "—"));
        tr.addEventListener("click", () => {
          if (expanded.has(ch.challenge_id)) expanded.delete(ch.challenge_id);
          else expanded.add(ch.challenge_id);
          redrawBody();
        });
        tbody.appendChild(tr);
        if (isOpen) tbody.appendChild(renderFlagsSubTable(ch));
      }
    }
    redrawBody();
    return c;
  }

  function renderRunsTable(workbench = false) {
    const c = card("历史运行记录", "支持当前库历次运行与 DataDir/history/*.db 只读归档");
    const runs = state.runs || [];
    if (!runs.length) {
      c.appendChild(el("p", "muted card-pad", "暂无历史运行记录。"));
      return c;
    }
    const wrap = el("div", "table-wrap");
    const tbl = el("table", "data");
    const thead = el("thead");
    const htr = el("tr");
    for (const [label, isNum] of [["运行", false], ["模式", false], ["状态", false], ["开始时间", false], ["时长", true], [workbench ? "已完成" : "解出", true], ["Tokens", true], ["操作", false]]) {
      htr.appendChild(el("th", isNum ? "num" : "", label));
    }
    thead.appendChild(htr);
    tbl.appendChild(thead);
    const tbody = el("tbody");
    for (const r of runs) {
      const tr = el("tr");
      const sum = parseSummary(r.summary_json);
      const tdLbl = el("td");
      tdLbl.appendChild(el("span", null, r.label || r.id));
      if (r.id === (state.runID || "all")) tdLbl.appendChild(el("span", "chip going", " 当前查看"));
      tr.appendChild(tdLbl);
      tr.appendChild(el("td", "muted", r.mode || "—"));
      const st = RUN_STATUS[r.status] || { text: r.status || "—", cls: "idle" };
      const tdSt = el("td");
      tdSt.appendChild(el("span", "chip " + st.cls, st.text));
      tr.appendChild(tdSt);
      tr.appendChild(el("td", "mono", dateTime(r.started_at)));
      const dur = sum.duration_sec != null ? sum.duration_sec : (r.started_at && r.ended_at ? r.ended_at - r.started_at : null);
      tr.appendChild(el("td", "num", dur != null ? howLong(dur) : "—"));
      tr.appendChild(el("td", "num", sum.solved != null ? sum.solved + (sum.total ? " / " + sum.total : "") : "—"));
      tr.appendChild(el("td", "num", sum.tokens != null ? compact(sum.tokens) : "—"));
      const tdAct = el("td");
      const acts = el("div", "btn-row");
      const bTel = el("button", "btn btn-xs", "遥测");
      bTel.type = "button";
      bTel.addEventListener("click", () => { if (openRunTelemetry) openRunTelemetry(r.id); });
      const bRoom = el("button", "btn btn-xs", "讨论");
      bRoom.type = "button";
      bRoom.addEventListener("click", () => { if (openRunRooms) openRunRooms(r.id, "global"); });
      acts.appendChild(bTel);
      if (!workbench) acts.appendChild(bRoom);
      tdAct.appendChild(acts);
      tr.appendChild(tdAct);
      tbody.appendChild(tr);
    }
    tbl.appendChild(tbody);
    wrap.appendChild(tbl);
    c.appendChild(wrap);
    return c;
  }

  function renderAllowlistCard() {
    if (!state.allowlistCanControl) return null;
    const c = card("题目白名单控制", "留空表示运行全部题目；保存后下一拍立即生效");
    const body = el("div", "card-pad");
    const curKey = (state.allowlist || []).join(",");
    if (allowDraft === null || lastAllowKey !== curKey) {
      allowDraft = (state.allowlist || []).join(", ");
      lastAllowKey = curKey;
    }
    const row = el("div", "filter-row");
    row.style.marginBottom = "0";
    const inp = el("input");
    inp.type = "text";
    inp.style.flex = "1 1 320px";
    inp.placeholder = "例如：c-03, b-02, a-03, f2-05（逗号或空格分隔）";
    inp.value = allowDraft;
    inp.addEventListener("input", () => { allowDraft = inp.value; });
    const save = el("button", "btn btn-solid btn-small", "保存白名单");
    save.type = "button";
    const clear = el("button", "btn btn-small", "清空（全部运行）");
    clear.type = "button";
    const apply = async (ids) => {
      save.disabled = true; clear.disabled = true;
      try {
        await postJSON("/api/control/allowlist", { challenges: ids });
        if (toast) toast(ids.length ? "白名单已更新：" + ids.join(", ") : "已清空白名单，恢复全部题目");
        allowDraft = null;
        schedule();
      } catch (e) {
        if (toast) toast(e.message, true);
      } finally {
        save.disabled = false; clear.disabled = false;
      }
    };
    save.addEventListener("click", () => {
      const ids = inp.value.split(/[\s,，]+/).map((s) => s.trim()).filter(Boolean);
      apply(ids);
    });
    clear.addEventListener("click", () => apply([]));
    row.append(inp, save, clear);
    body.appendChild(row);
    c.appendChild(body);
    return c;
  }

  // The manual workbench has usage and delivery records, independent of competition scoring.
  function usage(root, rep) {
    const totals = el("div", "grid usage-grid");
    totals.append(
      tile("Token 总量", compact(rep.tokens_total), num(rep.tokens_total) + " tokens", "accent"),
      tile("运行时长", howLong(rep.duration_sec), "开始于 " + dateTime(rep.started_at)),
      tile("模型调用", num(rep.llm_calls), "共 " + num(rep.operators_total) + " 个 Agent"),
      tile("估算费用", money(rep.cost_usd), "按已配置的模型单价计算")
    );
    root.appendChild(totals);
    const metrics = el("div", "grid usage-charts");
    const io = card("输入与输出");
    const box = el("div", "card-pad");
    const prompt = Number(rep.tokens_prompt || 0), completion = Number(rep.tokens_completion || 0);
    const sum = prompt + completion;
    if (sum) {
      const meter = el("div", "io-meter");
      const fill = el("i");
      fill.style.width = (100 * prompt / sum) + "%";
      meter.appendChild(fill);
      box.appendChild(meter);
      for (const [label, value] of [["输入", prompt], ["输出", completion]]) {
        const line = el("div", "io-row");
        line.append(el("span", null, label), el("b", null, num(value)), el("span", "muted", (100 * value / sum).toFixed(1) + "%"));
        box.appendChild(line);
      }
    } else box.appendChild(el("span", "muted", "暂无用量数据"));
    io.appendChild(box);
    metrics.append(io, renderBarsCard("各模型 Token 用量", rep.tokens_by_model, compact, null, "violet", 8));
    root.appendChild(metrics);

    const detail = card("任务用量");
    const rows = rep.challenges || [];
    if (rows.length) {
      const wrap = el("div", "table-wrap");
      const table = el("table", "data");
      const header = el("tr");
      for (const key of ["任务", "活跃时长", "输入 Token", "输出 Token", "模型调用", "预估费用"]) {
        header.appendChild(el("th", key === "任务" ? "" : "num", key));
      }
      const thead = el("thead"), tbody = el("tbody");
      thead.appendChild(header);
      for (const row of rows) {
        const tr = el("tr");
        tr.appendChild(el("td", "usage-name", row.title || row.challenge_id));
        for (const value of [howLong(row.active_sec), num(row.tokens_prompt), num(row.tokens_completion), num(row.llm_calls), money(row.cost_usd)]) {
          tr.appendChild(el("td", "num", value));
        }
        tbody.appendChild(tr);
      }
      table.append(thead, tbody);
      wrap.appendChild(table);
      detail.appendChild(wrap);
    } else detail.appendChild(el("p", "muted card-pad", "所选运行中还没有任务记录。"));
    const group = el("div", "grid");
    group.append(detail, renderRunsTable(true));
    root.appendChild(group);
  }


  function page(root) {
    if (!root) return;
    // 如果焦点在筛选框或白名单输入框内，不打断用户输入
    if (document.activeElement && root.contains && root.contains(document.activeElement) && document.activeElement.tagName === "INPUT") {
      return;
    }
    root.replaceChildren();
    const head = el("div", "page-head");
    const words = el("div");
    const manual = (state.telemetry?.mode || state.overview?.mode) === "manual";
    words.appendChild(el("h1", null, manual ? "用量与历史" : "遥测与历史运行"));
    words.appendChild(el("p", "muted", manual ? "按运行记录查看任务时长、模型调用和费用。" : "查看当前运行或只读归档中的耗时、Token 和费用。"));
    head.appendChild(words);
    root.appendChild(head);

    const bar = el("div", "run-bar");
    const sel = el("select");
    sel.setAttribute("aria-label", "选择运行记录");
    const runs = state.runs || [];
    for (const r of runs) {
      const tag = r.current ? " [实时]" : r.source === "archive" ? " [归档]" : "";
      const opt = el("option", null, (r.label || r.id) + tag);
      opt.value = r.id;
      sel.appendChild(opt);
    }
    const curRunID = state.runID || (runs[0] ? runs[0].id : "all");
    if (!runs.length) {
      const all = el("option", null, "全部记录");
      all.value = curRunID;
      sel.appendChild(all);
      sel.disabled = true;
    }
    sel.value = curRunID;
    sel.addEventListener("change", () => {
      if (openRunTelemetry) openRunTelemetry(sel.value);
    });
    const curRun = runs.find((r) => r.id === curRunID);
    bar.append(el("span", "muted", "当前查看："), sel);
    if (curRun) {
      const st = RUN_STATUS[curRun.status] || { text: curRun.status, cls: "idle" };
      bar.appendChild(el("span", "chip " + st.cls, st.text));
    }
    const toRooms = el("button", "btn btn-small", "查看本次讨论 →");
    toRooms.type = "button";
    toRooms.addEventListener("click", () => { if (openRunRooms) openRunRooms(curRunID === "all" ? "" : curRunID, "global"); });
    if (!manual) bar.appendChild(toRooms);
    root.appendChild(bar);

    const rep = state.telemetry;
    if (!rep) {
      root.appendChild(el("div", "empty", "正在加载遥测数据…"));
      return;
    }

    if (manual) {
      usage(root, rep);
      return;
    }

    const kpis = el("div", "grid kpis-6");
    kpis.appendChild(tile("总 Token", compact(rep.tokens_total), "输入 " + compact(rep.tokens_prompt) + " · 输出 " + compact(rep.tokens_completion) + " · 比值 " + Number(rep.prompt_completion_ratio || 0).toFixed(1) + ":1", "accent"));
    kpis.appendChild(tile("总耗时", howLong(rep.duration_sec), "燃耗 " + compact(rep.tokens_per_min) + " tok/min · 峰值 " + compact(rep.max_prompt_tokens)));
    kpis.appendChild(tile("有效 Flag", String(rep.flags_valid || 0), "解出 " + (rep.solved_challenges || 0) + "/" + (rep.total_challenges || 0) + " · 重 " + (rep.flags_duplicate || 0) + " · 拒 " + (rep.flags_rejected || 0), "good"));
    kpis.appendChild(tile("调用次数", num(rep.llm_calls), "工具调用 " + num(rep.tool_calls) + " · 兵种 " + (rep.operators_total || 0) + " (在途 " + (rep.operators_active || 0) + ")"));
    kpis.appendChild(tile("估算费用", money(rep.cost_usd), (rep.points_per_1m_tokens ? Number(rep.points_per_1m_tokens).toFixed(1) + " 分/1M tok" : "按模型单价计") + (rep.avg_time_to_flag_sec != null ? " · 均首旗 " + howLong(rep.avg_time_to_flag_sec) : "")));
    kpis.appendChild(tile("协作与去重", (Number(rep.peer_reply_rate || 0) * 100).toFixed(1) + "%", "同行回复 " + (rep.peer_replies || 0) + "/" + (rep.chat_total || 0) + " · HQ " + (rep.global_messages || 0) + " · 去重命中 " + (rep.dedup_hits || 0)));
    root.appendChild(kpis);

    const tlWrap = el("div", "grid");
    tlWrap.appendChild(renderTimeline(rep.timeline));
    root.appendChild(tlWrap);

    const breaks = el("div", "grid three");
    breaks.appendChild(renderBarsCard("按模型档位 (Token)", rep.tokens_by_tier, compact, TIER, "", 6));
    breaks.appendChild(renderBarsCard("按模型 ID (Token)", rep.tokens_by_model, compact, null, "violet", 8));
    breaks.appendChild(renderBarsCard("按工具分布 (次数)", rep.tools_by_name, num, null, "fact", 10));
    breaks.appendChild(renderBarsCard("兵种结局分布", rep.operators_by_outcome, num, OUTCOME, "signal", 8));
    root.appendChild(breaks);

    const tblWrap = el("div", "grid");
    tblWrap.appendChild(renderChallengeTable(rep, () => page(root)));
    root.appendChild(tblWrap);

    const runsWrap = el("div", "grid");
    runsWrap.appendChild(renderRunsTable());
    root.appendChild(runsWrap);

    const alCard = renderAllowlistCard();
    if (alCard) {
      const alWrap = el("div", "grid");
      alWrap.appendChild(alCard);
      root.appendChild(alWrap);
    }
  }

  return { page };
};
