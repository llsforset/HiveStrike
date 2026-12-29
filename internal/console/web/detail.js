/* 题目详情与讨论室。
   - 讨论室统一使用 roomThread() 渲染嵌套回复（兼容详情页与独立 #rooms 页）
   - 独立 #rooms 页支持历史运行切换（含 read-only 归档 DB 回放）
   - 支持 EN | 中文 实时翻译切换（调用 /api/rooms/translate 并缓存）
   - 挂载复用：2.5s 轮询绝不清空正在输入的文本框或回复目标 */
window.makeDetailPages = function (k) {
  "use strict";
  const { state, el, svgEl, num, compact, clock, howLong, flat, command, roleFromOperator,
    getJSON, postJSON, loadGraphFor, translateMessages, resetTranslateQueue, setChatLang, isReadOnlyRun, openRunTelemetry, go, schedule, paint, toast,
    ROLE, TIER, STATUS, DIFF, TRACK, FACT_KIND, SIG_KIND, NODE, EDGE, MSG_KIND, OUTCOME, LOOK, graphPage } = k;

  const TABS = [["graph", "线索图"], ["operators", "干员"], ["records", "记录"], ["room", "讨论室"], ["plan", "计划"]];
  let showLifecycle = false;
  const showOrig = new Set(); // 已点击「查看原文」的消息 ID
  const draftMap = new Map(); // channel -> 正在输入的草稿
  let replyTarget = null;     // { channel, id, ref, author, preview }

  function resolveRole(id) {
    if (typeof roleFromOperator === "function") {
      const r = roleFromOperator(id);
      if (typeof r === "string") return r;
    }
    const s = String(id || "");
    for (const r of ["neuro_sym", "psych_redteam", "striker", "verifier", "exploit", "pivot", "scout", "blitz"]) {
      if (s.includes("_" + r + "_") || s === r) return r;
    }
    return s.split("_")[1] || "";
  }
  function head(title, sub) {
    const box = el("div", "page-head");
    const words = el("div");
    words.appendChild(el("h1", null, title));
    if (sub) words.appendChild(el("p", "muted", sub));
    box.appendChild(words);
    return box;
  }
  function statusChip(status) {
    const c = el("span", "chip" + (status === "solved" ? " solved" : status === "parked" || status === "pending" ? " idle" : " going"), STATUS[status] || status);
    const p = svgEl("path", { d: { solved: "M4 10.5 8 14.5 16 5.5", parked: "M7 5v10M13 5v10", pending: "M10 5.5a4.5 4.5 0 1 0 0 9a4.5 4.5 0 1 0 0-9z" }[status] || "M7.5 5.5 14.5 10 7.5 14.5z" });
    if (status !== "solved" && status !== "parked" && status !== "pending") p.style.fill = "currentColor";
    const svg = svgEl("svg", { viewBox: "0 0 20 20", "aria-hidden": "true" });
    svg.appendChild(p);
    c.prepend(svg);
    return c;
  }
  function langToggle() {
    const cur = state.chatLang === "zh" ? "zh" : "en";
    const wrap = el("div", "seg-toggle");
    wrap.setAttribute("role", "group");
    wrap.setAttribute("aria-label", "讨论语言切换");
    const bEn = el("button", cur === "en" ? "on" : "", "EN 原文");
    bEn.type = "button";
    const bZh = el("button", cur === "zh" ? "on" : "", "中文译文");
    bZh.type = "button";
    bEn.addEventListener("click", () => { if (typeof setChatLang === "function") setChatLang("en"); });
    bZh.addEventListener("click", () => { if (typeof setChatLang === "function") setChatLang("zh"); });
    wrap.append(bEn, bZh);
    return wrap;
  }
  function canTranslate() {
    return !!(state.overview && state.overview.can_translate);
  }
  function xlateKey(m, runPrefix) {
    return (runPrefix ? runPrefix + ":" : "") + (m.id || m.ref || "");
  }
  function maybeTranslate(msgs, runPrefix) {
    if (!canTranslate() || state.chatLang !== "zh" || typeof translateMessages !== "function" || !msgs || !msgs.length) return;
    const items = [];
    for (const m of msgs.slice(-80)) {
      if (!m || !m.body) continue;
      items.push({ key: xlateKey(m, runPrefix), text: m.body });
    }
    if (items.length) translateMessages(items);
  }

  // ------------------------------------------------------------ 题目详情
  let lastChallenge = null;
  let openOperator = null;
  let detailGraphHost = null;
  function challenge(root) {
    if (!root) return;
    const id = state.challenge;
    const d = state.detail && state.detail.challenge && state.detail.challenge.id === id ? state.detail : null;
    if (id !== lastChallenge) { openOperator = null; lastChallenge = id; detailGraphHost = null; }
    if (!id) { root.replaceChildren(head("题目", "点总览或题目列表里的一道题。")); return; }
    if ((!state.graph || state.graphChallenge !== id) && typeof loadGraphFor === "function") {
      const p = loadGraphFor(id, state.graphReads, false);
      if (p && typeof p.then === "function") {
        p.then(() => { if (state.challenge === id && state.tab === "graph" && detailGraphHost && graphPage.renderInto) graphPage.renderInto(detailGraphHost, id); }).catch(() => {});
      }
    }
    if (!d) { root.replaceChildren(el("div", "empty", "正在读取题目详情…")); return; }

    // 如果当前在 graph 标签且详情主框已存在，仅更新图谱避免打断缩放/拖拽
    if (state.tab === "graph" && detailGraphHost && root.children && root.children.length > 0 && root._chalID === id && root._tab === "graph" && graphPage.renderInto) {
      graphPage.renderInto(detailGraphHost, id);
      return;
    }
    // 如果当前在 room 标签且焦点在 textarea 中，跳过整页重建保护草稿
    if (state.tab === "room" && root._chalID === id && root._tab === "room" && root._roomMount) {
      updateRoomMount(root._roomMount, d.room || [], d, id, "", !(state.overview && state.overview.can_control));
      return;
    }

    const c = d.challenge;
    const scroll = root.parentElement ? Number(root.parentElement.scrollTop || 0) : 0;
    root.replaceChildren();
    root._chalID = id;
    root._tab = state.tab;
    root._roomMount = null;
    detailGraphHost = null;

    const back = el("a", "back", "← 返回题目列表");
    back.href = "#challenges";
    root.appendChild(back);

    const pageHeadBox = el("div", "detail-head");
    const words = el("div");
    words.appendChild(el("h1", null, c.title || c.id));
    const meta = el("div", "meta");
    meta.appendChild(statusChip(c.status));
    meta.appendChild(el("span", "chip", TRACK[c.track] || c.track || "未分类"));
    meta.appendChild(el("span", "chip", "难度 " + (DIFF[c.difficulty] || c.difficulty || "未定级")));
    meta.appendChild(el("span", "chip", (c.points || 0) + " 分"));
    if (c.flags) meta.appendChild(el("span", "chip chip-ink", c.flags_taken + " / " + c.flags + " 面 Flag"));
    const activeOps = Number(c.operators_active || 0);
    const totalOps = activeOps + Number(c.operators_done || 0);
    if (activeOps > 0) meta.appendChild(el("span", "chip going", "工作中 " + activeOps + " 名"));
    if (totalOps > 0) meta.appendChild(el("span", "chip", activeOps > 0 ? ("累计 " + totalOps + " 名") : ("在岗 0 · 累计 " + totalOps + " 名")));
    if (c.range_state === "waiting" && c.status !== "solved") meta.appendChild(el("span", "chip warn", "目标排队中：靶场槽位满了，一有空槽就开"));
    if (c.range_state === "pending") meta.appendChild(el("span", "chip going", "目标启动中"));
    if (c.active_sec) meta.appendChild(el("span", "chip chip-ink", "已投入 " + howLong(c.active_sec)));
    words.appendChild(meta);
    if (c.description) words.appendChild(el("p", "desc", c.description));
    if (c.endpoints && c.endpoints.length) {
      const eps = el("div", "endpoints");
      for (const e of c.endpoints) eps.appendChild(el("span", "chip mono", e));
      words.appendChild(eps);
    }
    pageHeadBox.appendChild(words);
    if (state.overview && state.overview.can_control && c.status !== "solved") {
      const acts = el("div", "btn-row");
      const hintBtn = el("button", "btn btn-amber", "发提示");
      hintBtn.type = "button";
      hintBtn.addEventListener("click", () => openHint(pageHeadBox, c));
      acts.appendChild(hintBtn);
      const againBtn = el("button", "btn", "重新派遣");
      againBtn.type = "button";
      againBtn.disabled = c.status === "pending";
      againBtn.addEventListener("click", () => act(() => postJSON("/api/control/redispatch", { challenge: c.id }), "已让指挥官重新派遣"));
      acts.appendChild(againBtn);
      pageHeadBox.appendChild(acts);
    }
    root.appendChild(pageHeadBox);

    const tabs = el("div", "tabs");
    for (const [key, name] of TABS) {
      const t = el("button", "tab" + (state.tab === key ? " active" : ""), name);
      t.type = "button";
      const size = (list) => (list || []).length;
      const n = key === "operators" ? size(d.operators) : key === "room" ? size(d.room) : key === "records" ? size(d.facts) + size(d.signals) + size(d.dead_ends) : 0;
      if (key === "operators" && activeOps > 0) t.appendChild(el("span", "count", activeOps + " 在岗 / " + n));
      else if (n) t.appendChild(el("span", "count", String(n)));
      t.addEventListener("click", () => {
        state.tab = key;
        if (typeof resetTranslateQueue === "function") resetTranslateQueue(key === "room" ? "chal:" + id + ":room" : "");
        root._tab = null;
        paint();
      });
      tabs.appendChild(t);
    }
    root.appendChild(tabs);
    if (state.tab === "graph") tabGraph(root, d);
    else if (state.tab === "operators") tabOperators(root, d, () => { root._tab = null; paint(); });
    else if (state.tab === "records") tabRecords(root, d);
    else if (state.tab === "room") tabRoom(root, d);
    else tabPlan(root, d);
    if (root.parentElement) root.parentElement.scrollTop = scroll;
  }

  function openHint(anchor, c) {
    const card = el("div", "card pad");
    card.style.marginBottom = "14px";
    const label = el("div", "field");
    label.appendChild(el("span", null, "给 " + (c.title || c.id) + " 的干员一句话（写入讨论室并作为人工提示线索落板）"));
    const box = el("textarea");
    box.maxLength = 2000;
    box.placeholder = "例：登录框的报错会回显，从这里入手。";
    label.appendChild(box);
    card.appendChild(label);
    const foot = el("div", "btn-row");
    foot.style.marginTop = "10px";
    const send = el("button", "btn btn-solid", "发送");
    send.type = "button";
    const cancel = el("button", "btn", "取消");
    cancel.type = "button";
    const note = el("span", "muted");
    foot.append(send, cancel, note);
    card.appendChild(foot);
    cancel.addEventListener("click", () => card.remove());
    const submit = async () => {
      const text = box.value.trim();
      if (!text) { note.textContent = "提示是空的"; return; }
      send.disabled = true;
      try {
        await postJSON("/api/control/hint", { challenge: c.id, text });
        box.value = "";
        card.remove();
        if (toast) toast("提示已发给干员");
        schedule();
      } catch (e) {
        note.textContent = e.message;
      } finally {
        send.disabled = false;
      }
    };
    send.addEventListener("click", submit);
    box.addEventListener("keydown", (ev) => { if (ev.key === "Enter" && (ev.metaKey || ev.ctrlKey)) { ev.preventDefault(); submit(); } });
    anchor.after(card);
    box.focus();
  }

  async function act(run, done) {
    try {
      await run();
      if (done && toast) toast(done);
      schedule();
    } catch (e) {
      if (toast) toast(e.message, true);
    }
  }

  function tabGraph(root, d) {
    const host = el("div");
    root.appendChild(host);
    detailGraphHost = host;
    if (graphPage && typeof graphPage.renderInto === "function") {
      graphPage.renderInto(host, d.challenge.id);
    }
  }

  // ------------------------------------------------------------ 标签：干员
  function tabOperators(root, d, redraw) {
    if (!(d.operators || []).length) { root.appendChild(el("div", "empty", "还没有干员前往这道题")); return; }
    const list = el("div", "card");
    const headRow = el("div", "op-head");
    for (const h of ["干员", "档位", "怎么结束的", "任务", "token"]) headRow.appendChild(el("span", null, h));
    list.appendChild(headRow);
    const sortedOps = (d.operators || []).slice().sort((a, b) => {
      const ar = (a.running || !a.ended_at) ? 1 : 0;
      const br = (b.running || !b.ended_at) ? 1 : 0;
      if (ar !== br) return br - ar;
      return (b.started_at || 0) - (a.started_at || 0);
    });
    for (const b of sortedOps) {
      const isActive = !!(b.running || !b.ended_at);
      const row = el("div", "op-row" + (isActive ? " active" : ""));
      row.tabIndex = 0;
      row.setAttribute("role", "button");
      row.appendChild(el("span", "role", ROLE[b.role] || b.role || "干员"));
      row.appendChild(el("span", "tier", TIER[b.tier] || b.tier));
      row.appendChild(el("span", "state" + (isActive ? " going" : ""), isActive ? "在工作" : (OUTCOME[b.outcome] || b.outcome || "结束")));
      const aim = el("span", "aim");
      aim.appendChild(el("span", "aim-text", b.mission || "—"));
      const seen = lastSeen(b);
      if (seen) aim.appendChild(el("span", "op-seen" + (seen.off ? " off" : ""), "观察器最后看到（" + seen.ran + "）：" + seen.working));
      row.appendChild(aim);
      row.appendChild(el("span", "tok", num(b.tokens)));
      row.addEventListener("click", () => { openOperator = openOperator === b.id ? null : b.id; redraw(); });
      row.addEventListener("keydown", (ev) => { if (ev.key === "Enter" || ev.key === " ") { ev.preventDefault(); openOperator = openOperator === b.id ? null : b.id; redraw(); } });
      if (openOperator === b.id) row.classList.add("on");
      list.appendChild(row);
      if (openOperator === b.id) operatorBox(row, b, d);
    }
    root.appendChild(list);
  }
  function lastSeen(b) {
    const looks = b.looks || [];
    let off = false;
    for (let i = looks.length - 1; i >= 0; i--) {
      const look = looks[i];
      if (look.action === "ok") off = false;
      if (look.action === "steer" || look.action === "kill" || look.action === "ask") off = true;
      if (look.working) return { ran: look.ran || "—", working: look.working, off };
    }
    return null;
  }
  function lookList(b) {
    const looks = b.looks || [];
    if (!looks.length) return el("div");
    const wrap = el("div", "looks");
    wrap.appendChild(el("h3", "section-title", "观察器的查看"));
    for (const look of looks.slice().reverse()) {
      const step = el("div", "step" + (look.action === "kill" ? " refused" : look.action === "steer" || look.action === "ask" ? " failed" : ""));
      step.appendChild(el("p", "step-note" + (look.action === "kill" ? " refused-note" : ""),
        clock(look.at) + " · 干员已跑 " + (look.ran || "—") + " · " + (look.by === "model" ? "模型" : "规则") + " · " + (LOOK[look.action] || look.action)));
      if (look.working) step.appendChild(el("div", "step-head", "干员当时在做：" + look.working));
      if (look.reason) step.appendChild(el("div", "step-result", "→ " + flat(look.reason, 600)));
      wrap.appendChild(step);
    }
    return wrap;
  }
  function operatorBox(row, b, d) {
    const box = el("div", "op-open card-pad");
    const dl = el("dl", "kv");
    const row2 = (name, value) => { dl.appendChild(el("dt", null, name)); dl.appendChild(el("dd", null, value == null || value === "" ? "—" : String(value))); };
    row2("编号", b.id);
    row2("认领的线索", b.claimed ? (d.signals.find((s) => s.id === b.claimed) || {}).title || b.claimed : "没有认领");
    row2("出发时读到", b.read && b.read.length ? b.read.map((r) => (NODE[r.kind] || r.kind) + " " + r.id).join("，") : "没有");
    row2("回合", String(b.turns || 0));
    if (b.started_at) row2("出发 / 结束", clock(b.started_at) + (b.ended_at ? " → " + clock(b.ended_at) + "（" + howLong(b.ended_at - b.started_at) + "）" : " → 还在工作"));
    box.appendChild(dl);
    box.appendChild(lookList(b));
    box.appendChild(el("h3", "section-title", "工具调用"));
    if (!b.calls || !b.calls.length) box.appendChild(el("p", "muted", "该干员没有留下工具调用。"));
    for (const call of b.calls || []) {
      const step = el("div", "step" + (call.refused ? " refused" : call.cancelled ? " cancelled" : call.failed ? " failed" : ""));
      if (call.refused) step.appendChild(el("p", "step-note refused-note", "✕ 被围栏拒收"));
      if (call.cancelled) step.appendChild(el("p", "step-note", "■ 没有跑完，被取消"));
      if (call.failed) step.appendChild(el("p", "step-note", "工具报错"));
      const cmd = command(call.arguments);
      const line = el("div", "step-head", "第 " + call.turn + " 回合 · " + (call.tool === "bash" ? "$ " : call.tool + " ") + cmd);
      step.appendChild(line);
      if (cmd.length > 160 || (call.result && call.result.length > 260)) {
        if (cmd.length > 160) line.classList.add("long");
        const more = el("button", "step-more", "展开全文");
        more.type = "button";
        more.addEventListener("click", () => {
          const open = step.classList.toggle("open");
          more.textContent = open ? "收起" : "展开全文";
        });
        step.appendChild(more);
      }
      if (call.result) step.appendChild(el("div", "step-result", "→ " + flat(call.result, 1200)));
      box.appendChild(step);
    }
    row.after(box);
  }

  // ------------------------------------------------------------ 标签：记录
  function tabRecords(root, d) {
    root.appendChild(el("h2", "section", "线索"));
    records(root, d, "signal", d.signals || [], "还没有线索");
    root.appendChild(el("h2", "section", "事实"));
    records(root, d, "fact", d.facts || [], "还没有事实");
    root.appendChild(el("h2", "section", "死路"));
    records(root, d, "dead", d.dead_ends || [], "还没有记下死路");
  }
  function records(root, d, kind, list, emptyText) {
    const card = el("div", "card records");
    if (!list.length) { card.appendChild(el("p", "muted card-pad", emptyText)); root.appendChild(card); return; }
    const box = el("div", "record-list");
    for (const r of list.slice().reverse()) {
      const row = el("div", "record " + kind);
      row.appendChild(el("i"));
      const words = el("div");
      words.appendChild(el("div", "r-title", r.title || r.fingerprint || r.id));
      words.appendChild(el("div", "r-sub", r.summary || r.reason || payloadLine(r.payload)));
      if (kind === "signal" && r.tries) words.appendChild(triesLine(r.tries));
      if (kind === "signal" && r.kind === "bounty") words.appendChild(bountyLine(r.takes));
      if (kind === "signal" && r.votes) words.appendChild(votesLine(r.votes));
      const said = saidUnder(d, kind, r.id);
      if (said) words.appendChild(said);
      row.appendChild(words);
      const side = el("div", "r-side");
      if (kind === "signal" && r.held_by) {
        const rr = resolveRole(r.held_by);
        side.appendChild(el("span", "holder", "由 " + (ROLE[rr] || rr) + " 持有"));
      } else if (kind === "signal" && r.kind === "bounty") side.appendChild(el("span", null, r.resolved ? "已了结" : "无人认领"));
      else if (kind === "signal") side.appendChild(el("span", null, r.resolved ? "已了结" : "空闲"));
      side.appendChild(el("span", null, clock(r.at)));
      row.appendChild(side);
      box.appendChild(row);
    }
    card.appendChild(box);
    root.appendChild(card);
  }
  function saidUnder(d, kind, id) {
    if (!d || !d.room) return null;
    const lines = d.room.filter((m) => (m.based_on || []).some((r) => r.kind === kind && r.id === id));
    if (!lines.length) return null;
    const box = el("div", "r-said");
    for (const m of lines.slice(-6)) {
      const line = el("div", "r-said-line");
      line.appendChild(el("span", "r-said-who", (m.author === "commander") ? "指挥官" : m.author === "operator" ? "运营者" : (ROLE[m.role] || m.author)));
      line.appendChild(el("span", "r-said-body", m.body));
      box.appendChild(line);
    }
    return box;
  }
  function bountyLine(takes) {
    const role = ROLE[takes];
    return el("div", "r-sub r-bounty", role ? "悬赏 · 需要" + role : "悬赏 · 没有写需要哪种干员");
  }
  function votesLine(v) {
    const parts = [];
    if (v.questions) parts.push(v.questions + " 名干员质疑");
    if (v.confirms) parts.push(v.confirms + " 名干员确认");
    return el("div", "r-sub r-votes", parts.join(" · "));
  }
  function triesLine(t) {
    const parts = [];
    let head = "试过 " + t.tries + " 次";
    if (t.open > 0) head += "，" + t.open + " 名在上面";
    parts.push(head + (t.worked ? "，有一条走通了" : ""));
    if (t.failed_ways && t.failed_ways.length) parts.push("失败过的做法：" + t.failed_ways.join("；"));
    if (t.last_said) parts.push("上一名干员说：" + t.last_said);
    const line = el("div", "r-sub r-tries", parts.join(" · "));
    line.title = parts.join(" · ");
    return line;
  }
  function payloadLine(payload) {
    if (!payload || typeof payload !== "object") return payload == null ? "" : String(payload);
    const parts = [];
    for (const key of Object.keys(payload).sort()) {
      const v = payload[key];
      let text = typeof v === "string" ? v : JSON.stringify(v);
      if (typeof v === "string" && /^(\/|[A-Za-z]:\\)/.test(v)) text = "文件 " + v.replace(/[\\/]/g, "/").split("/").pop().slice(-40);
      parts.push(key + "：" + (text.length > 120 ? text.slice(0, 119) + "…" : text));
    }
    return parts.join(" · ");
  }

  // ------------------------------------------------------------ 统一讨论室组件
  function message(m, d, allMsgs, opts) {
    const o = opts || {};
    const row = el("div", "msg");
    row.setAttribute("data-msg", m.id);
    const roleKey = m.role || resolveRole(m.author);
    let avCls = "msg-av";
    let avText = (m.author || "?").slice(0, 2).toUpperCase();
    if (m.author === "commander") { avCls += " commander-av"; avText = "指"; }
    else if (m.author === "operator") { avCls += " op-av"; avText = "OP"; }
    else if (m.kind === "system" || m.role === "system") { avCls += " sys-av"; avText = "SYS"; }
    else if (roleKey) avText = roleKey.slice(0, 2).toUpperCase();
    row.appendChild(el("div", avCls, avText));

    const col = el("div", "msg-col");
    const line = el("div", "msg-head");
    const whoText = (m.author === "commander") ? "指挥官" : m.author === "operator" ? "运营者" : m.author;
    line.appendChild(el("span", "who", whoText));
    if (m.role && m.author !== "commander" && m.author !== "operator") {
      line.appendChild(el("span", null, ROLE[m.role] || m.role));
    }
    const asked = m.kind === "help" && /^OPERATOR REQUEST \(([^)]*)\):/.exec(m.body || "");
    const kind = el("span", "msg-kind " + m.kind, asked ? "增援 · " + (ROLE[asked[1]] || asked[1] || "?") : (MSG_KIND[m.kind] || m.kind));
    line.appendChild(kind);
    if (m.ref) line.appendChild(el("span", "ref", m.ref));
    if (m.reply_to) line.appendChild(el("span", "msg-of", "回复：" + wordsOf(m.reply_to, allMsgs)));
    line.appendChild(el("span", null, clock(m.at)));
    col.appendChild(line);

    const xk = xlateKey(m, o.runPrefix || "");
    const translated = canTranslate() && state.chatLang === "zh" && state.translations && state.translations[xk];
    const hasDiff = translated && translated.trim() !== String(m.body || "").trim();
    const showingOrig = showOrig.has(xk);
    col.appendChild(el("div", "msg-body", hasDiff && !showingOrig ? translated : m.body));
    if (hasDiff && showingOrig) {
      col.appendChild(el("div", "msg-body-orig", "译文：" + translated));
    }

    if ((m.based_on && m.based_on.length) || m.artifact_id) {
      const refs = el("div", "msg-refs");
      if (m.artifact_id) refs.appendChild(el("span", "chip mono", m.artifact_id));
      for (const r of m.based_on || []) {
        const name = (d && ((d.facts || []).find((f) => f.id === r.id) || (d.signals || []).find((s) => s.id === r.id) || (d.dead_ends || []).find((x) => x.id === r.id) || {}).title) || null;
        refs.appendChild(el("span", "chip", (NODE[r.kind] || r.kind) + "：" + (name || r.id)));
      }
      col.appendChild(refs);
    }

    const actions = el("div", "msg-actions");
    if (hasDiff) {
      const toggle = el("button", "msg-act", showingOrig ? "切换回译文" : "译 · 查看原文");
      toggle.type = "button";
      toggle.addEventListener("click", () => {
        if (showOrig.has(xk)) showOrig.delete(xk);
        else showOrig.add(xk);
        if (o.onRedraw) o.onRedraw();
      });
      actions.appendChild(toggle);
    }
    if (o.canReply && !o.readOnly) {
      const rb = el("button", "msg-act", "回复");
      rb.type = "button";
      rb.addEventListener("click", () => {
        if (o.onReply) o.onReply(m);
      });
      actions.appendChild(rb);
    }
    if (actions.children.length) col.appendChild(actions);

    row.appendChild(col);
    return row;
  }

  function roomThread(d, msgsOverride, opts) {
    const list = msgsOverride || (d && d.room) || [];
    const msgs = el("div", "msgs");
    const byID = {};
    for (const m of list) byID[m.id] = m;
    const answered = {};
    for (const m of list) if (m.reply_to && m.reply_to !== m.id && byID[m.reply_to]) answered[m.id] = true;
    const pathOf = {};
    const alongOf = (m) => {
      if (pathOf[m.id]) return pathOf[m.id];
      const along = {};
      for (let at = m, n = 0; at && n <= list.length; at = (at.reply_to ? byID[at.reply_to] : null), n++) along[at.id] = true;
      pathOf[m.id] = along;
      return along;
    };
    const hang = (row, of) => {
      const along = alongOf(of);
      const children = el("div", "msg-children");
      for (const m of list) {
        if (m.reply_to === of.id && !along[m.id]) {
          const child = message(m, d, list, opts);
          hang(child, m);
          children.appendChild(child);
        }
      }
      if (children.children.length) row.appendChild(children);
    };
    for (const m of list) {
      if (answered[m.id]) continue;
      const row = message(m, d, list, opts);
      hang(row, m);
      msgs.appendChild(row);
    }
    return msgs;
  }

  function wordsOf(id, list) {
    const of = (list || []).find((m) => m.id === id);
    if (!of) return "一条早先的话";
    const words = String(of.body == null ? "" : of.body).replace(/\s+/g, " ").trim();
    return "「" + (words.length > 40 ? words.slice(0, 39) + "…" : words) + "」";
  }

  function mountRoomCard(channel, title, sub, readOnly, canControl) {
    const card = el("div", "card");
    const header = el("div", "card-title");
    const left = el("span", "card-title-left");
    const titleEl = el("span", null, title);
    const subEl = el("span", "muted", sub);
    left.append(titleEl, subEl);
    const right = el("div", "btn-row");
    header.append(left, right);
    card.appendChild(header);

    const notice = el("div", "pad");
    notice.hidden = true;
    card.appendChild(notice);

    const scroll = el("div", "msgs-scroll");
    card.appendChild(scroll);

    let composer = null, box = null, replyBar = null, send = null, footNote = null;
    if (canControl && !readOnly) {
      composer = el("div", "composer");
      replyBar = el("div", "reply-banner");
      replyBar.hidden = true;
      box = el("textarea");
      box.maxLength = 2000;
      box.placeholder = channel === "global" ? "向 HQ 广播发送一句话（所有在线干员可见）…" : "给这道题的干员一句话…";
      box.value = draftMap.get(channel) || "";
      box.addEventListener("input", () => draftMap.set(mount.channel, box.value));
      const foot = el("div", "foot");
      footNote = el("span", null, channel === "global" ? "写入 HQ 广播" : "写入讨论室并作为人工提示线索落板 · ⌘/Ctrl + 回车发送");
      send = el("button", "btn btn-solid btn-small", "发送");
      send.type = "button";
      foot.append(footNote, send);
      composer.append(replyBar, box, foot);
      card.appendChild(composer);
    }

    const mount = { card, titleEl, subEl, right, notice, scroll, composer, box, replyBar, send, footNote, channel, sig: "" };
    const syncReplyBar = () => {
      if (!replyBar) return;
      if (replyTarget && replyTarget.channel === mount.channel) {
        replyBar.replaceChildren(el("span", null, "回复 " + (replyTarget.ref || replyTarget.author) + "：" + flat(replyTarget.preview, 40)));
        const x = el("button", null, "×");
        x.type = "button";
        x.addEventListener("click", () => { replyTarget = null; syncReplyBar(); });
        replyBar.appendChild(x);
        replyBar.hidden = false;
        if (footNote) footNote.textContent = "将以回复形式发送至 " + (replyTarget.ref || replyTarget.id) + " · ⌘/Ctrl + 回车";
      } else {
        replyBar.hidden = true;
        if (footNote) footNote.textContent = mount.channel === "global" ? "写入 HQ 广播" : "写入讨论室并作为人工提示线索落板 · ⌘/Ctrl + 回车发送";
      }
    };
    mount.syncReplyBar = syncReplyBar;
    if (send && box) {
      const submit = async () => {
        const text = box.value.trim();
        if (!text) return;
        send.disabled = true;
        try {
          if (replyTarget && replyTarget.channel === mount.channel) {
            await postJSON("/api/control/say", { channel: mount.channel, text, reply_to: replyTarget.id });
            replyTarget = null;
          } else if (mount.channel === "global") {
            await postJSON("/api/control/say", { channel: "global", text });
          } else {
            await postJSON("/api/control/hint", { challenge: mount.channel, text });
          }
          box.value = "";
          draftMap.delete(mount.channel);
          syncReplyBar();
          schedule();
        } catch (e) {
          if (toast) toast(e.message, true);
        } finally {
          send.disabled = false;
        }
      };
      send.addEventListener("click", submit);
      box.addEventListener("keydown", (ev) => { if (ev.key === "Enter" && (ev.metaKey || ev.ctrlKey)) { ev.preventDefault(); submit(); } });
    }
    return mount;
  }

  function isLifecycleMsg(m) {
    const b = String((m && m.body) || "").trim();
    return b.indexOf("STARTING:") === 0 || b.indexOf("I am stopping here") === 0;
  }

  function updateRoomMount(mount, msgs, detail, channel, runPrefix, readOnly) {
    const rawList = msgs || [];
    const lifeCount = rawList.filter(isLifecycleMsg).length;
    const list = showLifecycle ? rawList : rawList.filter((m) => !isLifecycleMsg(m));
    const xlateOn = canTranslate();
    maybeTranslate(list, runPrefix);
    const controls = [];
    if (lifeCount > 0) {
      const lb = el("button", "btn btn-small" + (showLifecycle ? " on" : ""), (showLifecycle ? "隐藏" : "显示") + "起止事件 (" + lifeCount + ")");
      lb.type = "button";
      lb.addEventListener("click", () => { showLifecycle = !showLifecycle; mount.sig = ""; updateRoomMount(mount, rawList, detail, channel, runPrefix, readOnly); });
      controls.push(lb);
    }
    if (xlateOn) controls.push(langToggle());
    mount.right.replaceChildren(...controls);
    if (xlateOn && state.chatLang === "zh" && state.xlateUnavailable) {
      mount.notice.replaceChildren(el("div", "banner warn", state.xlateUnavailable));
      mount.notice.hidden = false;
    } else {
      mount.notice.hidden = true;
    }
    const last = list.length ? list[list.length - 1] : null;
    const xCount = Object.keys(state.translations || {}).length;
    const sig = [channel, runPrefix, rawList.length, list.length, showLifecycle ? 1 : 0, last ? last.id : "", state.chatLang, xCount, showOrig.size, readOnly ? 1 : 0, xlateOn ? 1 : 0].join("|");
    if (sig === mount.sig) return;
    const sh = Number(mount.scroll.scrollHeight || 0);
    const st = Number(mount.scroll.scrollTop || 0);
    const ch = Number(mount.scroll.clientHeight || 0);
    const atBottom = sh === 0 || (sh - st - ch < 60);
    mount.sig = sig;
    mount.scroll.replaceChildren();
    if (!list.length) {
      mount.scroll.appendChild(el("p", "muted pad", "这个房间里还没有消息。"));
    } else {
      const thread = roomThread(detail, list, {
        runPrefix,
        readOnly,
        canReply: !!(state.overview && state.overview.can_control && !readOnly),
        onRedraw: () => { mount.sig = ""; updateRoomMount(mount, rawList, detail, channel, runPrefix, readOnly); },
        onReply: (m) => {
          replyTarget = { channel, id: m.id, ref: m.ref, author: m.author, preview: m.body };
          mount.syncReplyBar();
          if (mount.box) mount.box.focus();
        },
      });
      mount.scroll.appendChild(thread);
    }
    mount.syncReplyBar();
    if (atBottom && typeof mount.scroll.scrollHeight === "number") mount.scroll.scrollTop = mount.scroll.scrollHeight;
  }

  function tabRoom(root, d) {
    const canControl = !!(state.overview && state.overview.can_control);
    const mount = mountRoomCard(d.challenge.id, "这道题的讨论室", "只有阶段性发现、求助与回复才发到这里", false, canControl);
    root.appendChild(mount.card);
    root._roomMount = mount;
    updateRoomMount(mount, d.room || [], d, d.challenge.id, "", !canControl);
  }

  // ------------------------------------------------------------ 标签：计划
  function tabPlan(root, d) {
    if (!d.plan) { root.appendChild(el("div", "empty", "指挥官还没有为这道题定过计划", "侦察和突击阶段只派一名干员，不定计划。")); return; }
    const p = d.plan;
    const card = el("div", "card");
    const MADE = { model: "模型制定", rule: "规则制定", council: "开会制定" };
    const title = el("div", "card-title");
    const left = el("span", "card-title-left");
    left.append(el("span", null, "指挥官的分工"), el("span", "muted", clock(p.at) + " · " + (MADE[p.source] || "规则制定")));
    title.appendChild(left);
    card.appendChild(title);
    const box = el("div", "plan");
    box.appendChild(el("div", "why", p.rationale || "—"));
    const rows = el("div", "plan-rows");
    for (const r of p.roles || []) {
      const line = el("div", "plan-line");
      line.appendChild(el("span", "who", (ROLE[r.role] || r.role) + " × " + r.count));
      const laneTag = r.lane ? "[" + r.lane + (r.scope_key ? "/" + r.scope_key : "") + "] " : "";
      line.appendChild(el("span", "goal", laneTag + (r.focus ? r.focus + "：" : "") + (r.goal || "")));
      const checking = !r.signal_id && (r.goal || "").indexOf("CHECK THE CONCLUSION ") === 0;
      const chooses = !r.signal_id && !checking && state.overview && state.overview.switches && state.overview.switches.autonomy;
      const where = el("span", "n" + (r.signal_id ? " at-sig" : ""), r.signal_id ? "线索 " + r.signal_id : checking ? "核实结论" : chooses ? "自己挑线索" : "读板子");
      line.appendChild(where);
      rows.appendChild(line);
    }
    box.appendChild(rows);
    card.appendChild(box);
    root.appendChild(card);
    if (d.links && d.links.length) {
      root.appendChild(el("h2", "section", "记录之间的关系", "由干员在报告里写明，引擎校验存在"));
      const table = el("table", "data fixed");
      const tr = el("tr");
      for (const [h, wide] of [["从", "45%"], ["关系", "15%"], ["到", "40%"]]) {
        const th = el("th", null, h); th.style.width = wide; tr.appendChild(th);
      }
      table.appendChild(tr);
      const words = (id) => {
        const hit = (d.facts || []).find((f) => f.id === id) || (d.signals || []).find((s) => s.id === id) || (d.dead_ends || []).find((x) => x.id === id);
        if (hit) return hit.title || hit.fingerprint;
        const said = (d.room || []).find((m) => m.id === id);
        return said ? flat(said.body, 120) : null;
      };
      const name = (kind, id) => (NODE[kind] || kind) + "：" + (words(id) || id);
      const cell = (text) => {
        const td = el("td", "clip");
        const line = el("div", "clip-text", text); line.title = text; td.appendChild(line);
        return td;
      };
      for (const l of d.links) {
        const row = el("tr");
        row.appendChild(cell(name(l.src_kind, l.src_id)));
        row.appendChild(el("td", null, EDGE[l.kind] || l.kind));
        row.appendChild(cell(name(l.dst_kind, l.dst_id)));
        table.appendChild(row);
      }
      const wrap = el("div", "card table-wrap");
      wrap.appendChild(table);
      root.appendChild(wrap);
    }
  }

  // ------------------------------------------------------------ 独立讨论室页（支持历史运行 + 中英切换 + 嵌套回复）
  let roomsMount = null;
  function rooms(root) {
    if (!root) return;
    const rid = state.roomRunID || "";
    const readOnly = typeof isReadOnlyRun === "function" ? isReadOnlyRun(rid) === true : false;
    const canControl = !!(state.overview && state.overview.can_control && !readOnly);
    const xlateOn = canTranslate();
    const channel = state.room || "global";
    const reuse = roomsMount && roomsMount.root === root && root.children && root.children.length > 0 && roomsMount.channel === channel && roomsMount.readOnly === readOnly && roomsMount.canControl === canControl && roomsMount.xlateOn === xlateOn;
    if (!reuse) {
      root.replaceChildren();
      const topBar = el("div", "room-toolbar");
      const runSel = el("select");
      runSel.setAttribute("aria-label", "选择历史运行");
      runSel.addEventListener("change", () => {
        state.roomRunID = runSel.value;
        state.roomData = null;
        if (typeof resetTranslateQueue === "function") resetTranslateQueue("rooms:" + state.roomRunID + ":" + (state.room || "global"));
        if (roomsMount) roomsMount.roomCard.sig = "";
        schedule();
      });
      const roBadge = el("span", "chip warn", "历史只读回放");
      roBadge.hidden = !readOnly;
      const toTel = el("a", "btn btn-small", "查看遥测 →");
      toTel.href = "#telemetry";
      toTel.addEventListener("click", (ev) => {
        if (typeof openRunTelemetry === "function") {
          ev.preventDefault();
          openRunTelemetry(state.roomRunID || "all");
        }
      });
      topBar.append(el("span", "muted", "运行记录："), runSel, roBadge, toTel);

      const layout = el("div", "room-layout");
      const side = el("div", "room-side");
      const listCard = el("div", "card");
      const lTitle = el("div", "card-title");
      lTitle.append(el("span", "card-title-left", "频道"), el("span", "muted", "每题一室 + HQ 广播"));
      listCard.appendChild(lTitle);
      const items = el("div", "list room-list-scroll");
      listCard.appendChild(items);
      side.appendChild(listCard);

      const helpCard = el("div", "card");
      const hTitle = el("div", "card-title");
      const hSub = el("span", "muted");
      const hLeft = el("span", "card-title-left");
      hLeft.append(el("span", null, "待处理求助"), hSub);
      hTitle.appendChild(hLeft);
      helpCard.appendChild(hTitle);
      const helpList = el("div");
      helpCard.appendChild(helpList);
      side.appendChild(helpCard);

      const name = channel === "global" ? "HQ 广播 · 全场讨论" : ((state.challenges || []).find((c) => c.id === channel) || {}).title || channel;
      const roomSub = channel === "global" ? (xlateOn ? "跨题通告与已解摘要（内部英文，可切换中文译文）" : "跨题通告与已解摘要") : channel;
      const roomCard = mountRoomCard(channel, name, roomSub, readOnly, canControl);
      layout.append(side, roomCard.card);
      root.append(topBar, layout);
      roomsMount = { root, runSel, roBadge, items, helpCard, helpList, hSub, roomCard, channel, readOnly, canControl, xlateOn };
    }

    // 更新运行下拉
    const { runSel, items, helpCard, helpList, hSub, roomCard } = roomsMount;
    const runs = state.runs || [];
    const curRunKey = runs.map((r) => r.id).join(",");
    if (runSel._key !== curRunKey) {
      runSel._key = curRunKey;
      runSel.replaceChildren();
      const liveOpt = el("option", null, "实时（当前运行 / 全部）");
      liveOpt.value = "";
      runSel.appendChild(liveOpt);
      for (const r of runs) {
        if (r.id === "all") continue;
        const tag = r.current ? " [当前]" : r.source === "archive" ? " [归档]" : " [历史]";
        const opt = el("option", null, (r.label || r.id) + tag);
        opt.value = r.id;
        runSel.appendChild(opt);
      }
    }
    runSel.value = rid;

    // 更新频道清单
    items.replaceChildren();
    const channels = (state.rooms || []).slice();
    if (!channels.find((r) => r.channel === "global")) channels.push({ channel: "global", messages: 0, help_open: 0 });
    channels.sort((x, y) => (x.channel === "global" ? -1 : 0) - (y.channel === "global" ? 1 : 0) || x.channel.localeCompare(y.channel));
    for (const r of channels) {
      const title = r.channel === "global" ? "HQ 广播 · 全场讨论" : ((state.challenges || []).find((c) => c.id === r.channel) || {}).title || r.channel;
      const item = el("button", "room-item" + (r.channel === channel ? " on" : ""));
      item.type = "button";
      item.appendChild(el("span", null, title));
      const sideText = el("span", "n", r.messages + " 条");
      if (r.help_open) sideText.appendChild(el("span", "help", " · " + r.help_open));
      item.appendChild(sideText);
      item.addEventListener("click", () => { state.room = r.channel; go("#rooms/" + encodeURIComponent(r.channel)); });
      items.appendChild(item);
    }

    // 待处理求助（仅实时模式展示）
    helpCard.hidden = readOnly;
    if (!readOnly) {
      const open = (state.help || []).filter((h) => h.status !== "closed");
      hSub.textContent = open.length ? open.length + " 条" : "无";
      helpList.replaceChildren();
      for (const h of open.slice(0, 12)) {
        const row = el("div", "help-item");
        const chName = h.channel === "global" ? "HQ 广播" : (((state.challenges || []).find((c) => c.id === h.channel) || {}).title || h.channel);
        row.appendChild(el("div", "q", chName + " · " + (h.status === "open" ? "待回应" : "已回应 " + h.replies)));
        row.appendChild(el("div", "sub", flat(h.body, 110)));
        row.addEventListener("click", () => { state.room = h.channel; go("#rooms/" + encodeURIComponent(h.channel)); });
        helpList.appendChild(row);
      }
      if (!open.length) helpList.appendChild(el("p", "muted card-pad", "暂无待处理求助。"));
    }

    const detail = !readOnly && state.detail && state.detail.challenge && state.detail.challenge.id === channel ? state.detail : null;
    const msgs = (state.roomData && state.roomData.messages) || [];
    updateRoomMount(roomCard, msgs, detail, channel, rid, readOnly);
  }

  return { challenge, rooms };
};
