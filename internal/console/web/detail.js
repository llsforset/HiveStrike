/* 题目详情和讨论室。详情一次取整道题：事实、线索、死路、工蜂及其工具
   调用、最新计划、关系、房间；图取自 /api/graph。 */
window.makeDetailPages = function (k) {
  "use strict";
  const { state, $, el, svgEl, num, clock, howLong, flat, command, getJSON, postJSON, go, schedule, paint, toast,
    ROLE, TIER, STATUS, DIFF, TRACK, FACT_KIND, SIG_KIND, NODE, EDGE, MSG_KIND, OUTCOME, HELP, LOOK, graphPage } = k;

  const TABS = [["graph", "线索图"], ["bees", "工蜂"], ["records", "记录"], ["room", "讨论室"], ["plan", "计划"]];

  function head(title, sub) {
    const box = el("div", "page-head");
    const words = el("div");
    words.appendChild(el("h1", null, title));
    if (sub) words.appendChild(el("p", "muted", sub));
    box.appendChild(words);
    return box;
  }
  function statusChip(status) {
    const c = el("span", "chip" + (status === "solved" ? " solved" : status === "parked" ? " idle" : " going"), STATUS[status] || status);
    const p = svgEl("path", { d: { solved: "M4 10.5 8 14.5 16 5.5", parked: "M7 5v10M13 5v10", pending: "M10 5.5a4.5 4.5 0 1 0 0 9a4.5 4.5 0 1 0 0-9z" }[status] || "M7.5 5.5 14.5 10 7.5 14.5z" });
    if (status !== "solved" && status !== "parked" && status !== "pending") p.style.fill = "currentColor";
    c.prepend(svgEl("svg", { viewBox: "0 0 20 20", "aria-hidden": "true" }));
    c.firstChild.appendChild(p);
    return c;
  }

  // ------------------------------------------------------------ 题目详情
  let lastChallenge = null;  // 上次画过的题；换题时收起展开着的工蜂
  let openBee = null;        // 展开着的工蜂；页面重画时它保持展开
  function challenge(root) {
    const id = state.challenge;
    const d = state.detail && state.detail.challenge.id === id ? state.detail : null;
    if (id !== lastChallenge) { openBee = null; lastChallenge = id; }
    if (!id) { root.replaceChildren(); root.appendChild(head("题目", "点总览或题目列表里的一道题。")); return; }
    // 轮询时图随页面一起取；进入详情页时取一次。
    if (!state.graph) { getJSON("/api/graph").then((g) => { state.graph = g; paint(); }).catch(() => {}); }
    if (!d) { root.replaceChildren(); root.appendChild(el("div", "empty", "正在读这道题…")); return; }
    const c = d.challenge;
    // 记住滚动位置和输入框，重画时不跳。
    const scroll = root.parentElement.scrollTop;
    const root0 = root;
    root.replaceChildren();
    const back = el("a", "back", "← 题目列表");
    back.href = "#challenges";
    root.appendChild(back);

    const pageHeadBox = el("div", "detail-head");
    const words = el("div");
    words.appendChild(el("h1", null, c.title || c.id));
    const meta = el("div", "meta");
    meta.appendChild(statusChip(c.status));
    meta.appendChild(el("span", "chip", TRACK[c.track] || c.track || "未分类"));
    meta.appendChild(el("span", "chip", "难度 " + (DIFF[c.difficulty] || c.difficulty || "未定级")));
    meta.appendChild(el("span", "chip", c.points + " 分"));
    // 多面 Flag 的题：拿到了几面。目标在靶场上排队时说一声，免得像蜂后没派蜂。
    if (c.flags) meta.appendChild(el("span", "chip chip-ink", c.flags_taken + " / " + c.flags + " 面 Flag"));
    if (c.range_state === "waiting" && c.status !== "solved") meta.appendChild(el("span", "chip", "目标排队中：靶场的槽位满了，一有空槽就开"));
    if (c.range_state === "pending") meta.appendChild(el("span", "chip", "目标启动中"));
    if (c.active_sec) meta.appendChild(el("span", "chip chip-ink", "已投入 " + howLong(c.active_sec)));
    words.appendChild(meta);
    if (c.description) words.appendChild(el("p", "desc", c.description));
    if (c.endpoints && c.endpoints.length) {
      const eps = el("div", "endpoints");
      for (const e of c.endpoints) eps.appendChild(el("span", "chip mono", e));
      words.appendChild(eps);
    }
    pageHeadBox.appendChild(words);
    // 操作：发提示、重新派蜂、暂停蜂后。
    if (state.overview && state.overview.can_control && c.status !== "solved") {
      const acts = el("div", "btn-row");
      const hintBtn = el("button", "btn btn-amber", "发提示");
      hintBtn.type = "button";
      hintBtn.addEventListener("click", () => openHint(pageHeadBox, c));
      acts.appendChild(hintBtn);
      const againBtn = el("button", "btn", "重新派蜂");
      againBtn.type = "button";
      againBtn.disabled = c.status === "pending";
      againBtn.title = c.status === "pending" ? "这道题还没开始，蜂后下一拍就会派蜂" : "停掉这道题的蜂，让蜂后下一拍重新决定";
      againBtn.addEventListener("click", () => act(() => postJSON("/api/control/redispatch", { challenge: c.id }), "已让蜂后重新派蜂"));
      acts.appendChild(againBtn);
      pageHeadBox.appendChild(acts);
    }
    root.appendChild(pageHeadBox);

    // 标签页
    const tabs = el("div", "tabs");
    for (const [key, name] of TABS) {
      const t = el("button", "tab" + (state.tab === key ? " active" : ""), name);
      t.type = "button";
      const size = (list) => (list || []).length;
      const n = key === "bees" ? size(d.bees) : key === "room" ? size(d.room) : key === "records" ? size(d.facts) + size(d.signals) + size(d.dead_ends) : 0;
      if (n) t.appendChild(el("span", "count", String(n)));
      t.addEventListener("click", () => { state.tab = key; paint(); });
      tabs.appendChild(t);
    }
    root.appendChild(tabs);
    if (state.tab === "graph") tabGraph(root, d);
    else if (state.tab === "bees") tabBees(root, d, () => paint());
    else if (state.tab === "records") tabRecords(root, d);
    else if (state.tab === "room") tabRoom(root, d);
    else tabPlan(root, d);
    root0.parentElement.scrollTop = scroll;
  }

  // 发提示：一句话，写进这道题的讨论室，并作为一条人工提示线索落板。
  function openHint(anchor, c) {
    const card = el("div", "card pad");
    card.style.marginBottom = "14px";
    const label = el("div", "field");
    label.appendChild(el("span", null, "给 " + (c.title || c.id) + " 的工蜂一句话（写到讨论室，并作为一条人工提示线索落板）"));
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
    foot.appendChild(send);
    foot.appendChild(cancel);
    foot.appendChild(note);
    card.appendChild(foot);
    cancel.addEventListener("click", () => card.remove());
    const submit = async () => {
      const text = box.value.trim();
      if (!text) { note.textContent = "提示是空的"; return; }
      send.disabled = true;
      try {
        await postJSON("/api/control/hint", { challenge: c.id, text: text });
        box.value = "";
        card.remove();
        toast("提示已发给工蜂");
        schedule();
      } catch (e) {
        note.textContent = e.message;
      } finally {
        send.disabled = false;
      }
    };
    send.addEventListener("click", submit);
    box.addEventListener("keydown", (ev) => {
      if (ev.key === "Enter" && (ev.metaKey || ev.ctrlKey)) { ev.preventDefault(); submit(); }
    });
    anchor.after(card);
    box.focus();
  }

  async function act(run, done) {
    try {
      await run();
      if (done) toast(done);
      schedule();
    } catch (e) {
      toast(e.message, true);
    }
  }

  // ------------------------------------------------------------ 标签：线索图
  function tabGraph(root, d) {
    const split = el("div", "split");
    const wrap = el("div", "graph-wrap graph-scroll");
    const svg = svgEl("svg", { id: "graph", role: "img", "aria-label": "线索图：" + (d.challenge.title || d.challenge.id) });
    wrap.appendChild(svg);
    split.appendChild(wrap);
    const panel = el("aside", "card side-panel");
    panel.id = "graph-panel";
    panel.appendChild(el("p", "muted", "点一张卡片：看它的证据原件、写下它的工蜂，以及它出发时读到了什么。"));
    split.appendChild(panel);
    root.appendChild(split);
    if (!state.graph) { svg.replaceChildren(); return; }
    graphPage.render(svg, d.challenge.id);
    graphPage.reopen(d.challenge.id);
  }

  // ------------------------------------------------------------ 标签：工蜂
  function tabBees(root, d, redraw) {
    if (!(d.bees || []).length) { root.appendChild(el("div", "empty", "还没有工蜂去过这道题")); return; }
    const list = el("div", "card");
    const headRow = el("div", "bee-head");
    for (const h of ["工蜂", "档位", "怎么结束的", "任务", "token"]) headRow.appendChild(el("span", null, h));
    list.appendChild(headRow);
    for (const b of d.bees) {
      const row = el("div", "bee-row");
      row.tabIndex = 0;
      row.setAttribute("role", "button");
      row.appendChild(el("span", "role", ROLE[b.role] || b.role || "工蜂"));
      row.appendChild(el("span", "tier", TIER[b.tier] || b.tier));
      row.appendChild(el("span", "state", b.ended_at ? (OUTCOME[b.outcome] || b.outcome || "结束") : "在工作"));
      // 任务下面的一行小字：观察器最后一次看到这只蜂在做什么、那是它跑了多久的时候。
      // 不点开这只蜂也看得到谁在干活、谁跑偏了。没被看过的蜂没有这一行。
      const aim = el("span", "aim");
      aim.appendChild(el("span", "aim-text", b.mission || "—"));
      const seen = lastSeen(b);
      if (seen) aim.appendChild(el("span", "bee-seen" + (seen.off ? " off" : ""), "观察器最后看到（" + seen.ran + "）：" + seen.working));
      row.appendChild(aim);
      row.appendChild(el("span", "tok", num(b.tokens)));
      // 展开这一只：它读到了什么、认领了什么、每一次工具调用。
      row.addEventListener("click", () => toggleBee(row, b, d, redraw));
      row.addEventListener("keydown", (ev) => { if (ev.key === "Enter" || ev.key === " ") { ev.preventDefault(); toggleBee(row, b, d, redraw); } });
      if (openBee === b.id) row.classList.add("on");
      list.appendChild(row);
      if (openBee === b.id) beeBox(row, b, d);
    }
    root.appendChild(list);
  }
  function toggleBee(row, b, d, redraw) {
    openBee = openBee === b.id ? null : b.id;
    redraw();
  }
  // 观察器最后一次看到这只蜂在做什么：取最近一次说出了它在做什么的查看。
  // 观察器在那之后（或同时）纠偏或停下了它，而此后没有再放着不管，这一行就是提醒色。
  function lastSeen(b) {
    const looks = b.looks || [];
    let off = false;
    for (let i = looks.length - 1; i >= 0; i--) {
      const look = looks[i];
      if (look.action === "ok") off = false;
      if (look.action === "steer" || look.action === "kill" || look.action === "ask") off = true;
      if (look.working) return { ran: look.ran || "—", working: look.working, off: off };
    }
    return null;
  }
  // 观察器对一只蜂的查看：什么时候看的、看了它当时在做什么、观察器做了什么。
  // 蜂当时在做什么是模型写的字，只经 textContent 放进来。一只蜂没被看过时，这一节不画。
  function lookList(b) {
    const looks = b.looks || [];
    if (!looks.length) return el("div");
    const wrap = el("div", "looks");
    wrap.appendChild(el("h3", "section-title", "观察器的查看"));
    // 最近的一次在最上面：先看到观察器最后见它在做什么。
    for (const look of looks.slice().reverse()) {
      const step = el("div", "step" + (look.action === "kill" ? " refused" : look.action === "steer" || look.action === "ask" ? " failed" : ""));
      step.appendChild(el("p", "step-note" + (look.action === "kill" ? " refused-note" : look.action === "steer" || look.action === "ask" ? "" : ""),
        clock(look.at) + " · 蜂跑了 " + (look.ran || "—") + " · " + (look.by === "model" ? "模型" : "规则") + " · " + (LOOK[look.action] || look.action)));
      if (look.working) step.appendChild(el("div", "step-head", "蜂当时在做：" + look.working));
      if (look.reason) step.appendChild(el("div", "step-result", "→ " + flat(look.reason, 600)));
      wrap.appendChild(step);
    }
    return wrap;
  }
  function beeBox(row, b, d) {
    const box = el("div", "bee-open card-pad");
    const facts = el("div", "kv-wrap");
    const dl = el("dl", "kv");
    const row2 = (name, value) => { dl.appendChild(el("dt", null, name)); dl.appendChild(el("dd", null, value == null || value === "" ? "—" : String(value))); };
    row2("编号", b.id);
    row2("认领的线索", b.claimed ? (d.signals.find((s) => s.id === b.claimed) || {}).title || b.claimed : "没有认领");
    row2("出发时读到", b.read && b.read.length ? b.read.map((r) => NODE[r.kind] + " " + r.id).join("，") : "没有");
    row2("回合", String(b.turns || 0));
    if (b.started_at) row2("出发 / 结束", clock(b.started_at) + (b.ended_at ? " → " + clock(b.ended_at) + "（" + howLong(b.ended_at - b.started_at) + "）" : " → 还在工作"));
    facts.appendChild(dl);
    box.appendChild(facts);
    box.appendChild(lookList(b));
    box.appendChild(el("h3", "section-title", "工具调用"));
    if (!b.calls || !b.calls.length) box.appendChild(el("p", "muted", "这只蜂没有留下工具调用。"));
    for (const call of b.calls || []) {
      const step = el("div", "step" + (call.refused ? " refused" : call.cancelled ? " cancelled" : call.failed ? " failed" : ""));
      if (call.refused) step.appendChild(el("p", "step-note refused-note", "✕ 被围栏拒收"));
      if (call.cancelled) step.appendChild(el("p", "step-note", "■ 没有跑完，被取消"));
      if (call.failed) step.appendChild(el("p", "step-note", "工具报错"));
      const cmd = command(call.arguments);
      const line = el("div", "step-head", "第 " + call.turn + " 回合 · " + (call.tool === "bash" ? "$ " : call.tool + " ") + cmd);
      step.appendChild(line);
      if (call.result) {
        const res = el("div", "step-result", "→ " + flat(call.result, 600));
        step.appendChild(res);
      }
      box.appendChild(step);
    }
    row.after(box);
  }

  // ------------------------------------------------------------ 标签：记录
  function tabRecords(root, d) {
    root.appendChild(el("h2", "section", "线索"));
    records(root, d, "signal", d.signals, "还没有线索");
    root.appendChild(el("h2", "section", "事实"));
    records(root, d, "fact", d.facts, "还没有事实");
    root.appendChild(el("h2", "section", "死路"));
    records(root, d, "dead", d.dead_ends, "还没有记下死路");
  }
  function records(root, d, kind, list, emptyText) {
    const card = el("div", "card records");
    if (!list.length) { card.appendChild(el("p", "muted card-pad", emptyText)); root.appendChild(card); return; }
    const box = el("div", "record-list");
    for (const r of list.slice().reverse()) {
      const row = el("div", "record " + kind);
      const mark = el("i");
      row.appendChild(mark);
      const words = el("div");
      words.appendChild(el("div", "r-title", r.title || r.fingerprint || r.id));
      words.appendChild(el("div", "r-sub", r.summary || r.reason || payloadLine(r.payload)));
      // 这条线索被试过的情况：几次、几只在上面、哪些做法失败过、上一只蜂说了什么。
      // 都是蜂写下的字，只经 textContent 放进来。
      if (kind === "signal" && r.tries) words.appendChild(triesLine(r.tries));
      // 悬赏：一只蜂怀疑、自己证明不了的线索，写明它要哪种蜂来证明。角色名是引擎核对过的，
      // 这里再查一次页面自己的词表；查不到的只说是悬赏。
      if (kind === "signal" && r.kind === "bounty") words.appendChild(bountyLine(r.takes));
      if (kind === "signal" && r.votes) words.appendChild(votesLine(r.votes));
      // 讨论室里靠在这条记录上的话：谁说的、说了什么。蜂写的字只经 textContent 放进来。
      const said = saidUnder(d, kind, r.id);
      if (said) words.appendChild(said);
      row.appendChild(words);
      const side = el("div", "r-side");
      if (kind === "signal" && r.held_by) side.appendChild(el("span", "holder", "由 " + ROLE[r.held_by.split("_")[1]] + " 持有"));
      else if (kind === "signal" && r.kind === "bounty") side.appendChild(el("span", null, r.resolved ? "已了结" : "无人认领"));
      else if (kind === "signal") side.appendChild(el("span", null, r.resolved ? "已了结" : "空闲"));
      side.appendChild(el("span", null, clock(r.at)));
      row.appendChild(side);
      box.appendChild(row);
    }
    card.appendChild(box);
    root.appendChild(card);
  }

  // 讨论室里靠在某条记录（事实、线索、死路）上的话，一条一行：谁说的、说了什么。
  // 没有时不画这一块。最多列出几条，免得一条被议论得多的记录占满整页。
  const MOST_SAID = 6;
  function saidUnder(d, kind, id) {
    if (!d || !d.room) return null;
    const lines = d.room.filter((m) => (m.based_on || []).some((r) => r.kind === kind && r.id === id));
    if (!lines.length) return null;
    const box = el("div", "r-said");
    for (const m of lines.slice(-MOST_SAID)) {
      const line = el("div", "r-said-line");
      line.appendChild(el("span", "r-said-who", m.author === "queen" ? "蜂后" : m.author === "operator" ? "运营者" : (ROLE[m.role] || m.author)));
      line.appendChild(el("span", "r-said-body", m.body));
      box.appendChild(line);
    }
    return box;
  }

  // 一条悬赏写明它要的角色。引擎只送来蜂群里有的角色名；没有的话只说是悬赏。
  function bountyLine(takes) {
    const role = ROLE[takes];
    return el("div", "r-sub r-bounty", role ? "悬赏 · 需要" + role : "悬赏 · 没有写需要哪种蜂");
  }

  // 一条线索上蜂的投票，排成一行：质疑的在前，确认的在后。
  function votesLine(v) {
    const parts = [];
    if (v.questions) parts.push(v.questions + " 只蜂质疑");
    if (v.confirms) parts.push(v.confirms + " 只蜂确认");
    return el("div", "r-sub r-votes", parts.join(" · "));
  }

  // 一条线索被试过的情况，排成一行。没说过的部分不占位置。
  function triesLine(t) {
    const parts = [];
    let head = "试过 " + t.tries + " 次";
    if (t.open > 0) head += "，" + t.open + " 只在上面";
    parts.push(head + (t.worked ? "，有一条走通了" : ""));
    if (t.failed_ways && t.failed_ways.length) parts.push("失败过的做法：" + t.failed_ways.join("；"));
    if (t.last_said) parts.push("上一只蜂说：" + t.last_said);
    // 一行放不下时行尾省略，全文放在悬停提示里，同样是文字。
    const line = el("div", "r-sub r-tries", parts.join(" · "));
    line.title = parts.join(" · ");
    return line;
  }

  // 一条线索的 payload 是给工蜂读的数据，页面上只排成一行：字段和值。值是一个
  // 主机上的路径时只说「文件」，因为路径对看页面的人没有用处。
  function payloadLine(payload) {
    if (!payload || typeof payload !== "object") return payload == null ? "" : String(payload);
    const parts = [];
    for (const k of Object.keys(payload).sort()) {
      const v = payload[k];
      let text = typeof v === "string" ? v : JSON.stringify(v);
      // 主机上的绝对路径（/a/b/c、C:\a\b）：靶标上的路径不是这样开头的，照原样显示。
      if (typeof v === "string" && /^(\/|[A-Za-z]:\\)/.test(v)) text = "文件 " + v.replace(/[\\/]/g, "/").split("/").pop().slice(-40);
      parts.push(k + "：" + (text.length > 120 ? text.slice(0, 119) + "…" : text));
    }
    return parts.join(" · ");
  }

  // ------------------------------------------------------------ 标签：讨论室
  function tabRoom(root, d) {
    const card = el("div", "card");
    card.appendChild(el("div", "card-title", "这道题的讨论室", "只有阶段性发现和求助才发到这里"));
    if (!d.room.length) card.appendChild(el("p", "muted card-pad", "还没有工蜂在这里说过话。"));
    card.appendChild(roomThread(d));
    // 操作者可以在这里说话。
    const comp = el("div", "composer");
    const box = el("textarea");
    box.maxLength = 2000;
    box.placeholder = "给这道题的工蜂一句话…";
    comp.appendChild(box);
    const foot = el("div", "foot");
    foot.appendChild(el("span", null, "写入讨论室，并作为一条人工提示线索落板。⌘/Ctrl + 回车发送"));
    const send = el("button", "btn btn-solid btn-small", "发送");
    send.type = "button";
    foot.appendChild(send);
    comp.appendChild(foot);
    const submit = async () => {
      const text = box.value.trim();
      if (!text) return;
      send.disabled = true;
      try {
        await postJSON("/api/control/hint", { challenge: d.challenge.id, text });
        box.value = "";
        schedule();
      } catch (e) {
        toast(e.message, true);
      } finally {
        send.disabled = false;
      }
    };
    send.addEventListener("click", submit);
    box.addEventListener("keydown", (ev) => { if (ev.key === "Enter" && (ev.metaKey || ev.ctrlKey)) { ev.preventDefault(); submit(); } });
    card.appendChild(comp);
    root.appendChild(card);
  }

  // 一条消息。data-msg 是它在引擎里的编号：只用来把一条回复放到它回答的消息下面，
  // 不显示在页面上。
  function message(m, d) {
    const row = el("div", "msg");
    row.setAttribute("data-msg", m.id);
    const av = el("div", "msg-av" + (m.author === "queen" ? " queen-av" : ""), m.author === "queen" ? "" : (ROLE[m.author.split("_")[1]] ? m.author.split("_")[1].slice(0, 2) : (m.author || "?").slice(0, 2)));
    if (m.author === "queen") av.textContent = "后";
    row.appendChild(av);
    const body = el("div");
    const line = el("div", "msg-head");
    line.appendChild(el("span", "who", m.author === "queen" ? "蜂后" : m.author === "operator" ? "运营者" : m.author));
    if (m.role && m.author !== "queen" && m.author !== "operator") line.appendChild(el("span", null, (ROLE[m.role] || m.role)));
    // 工蜂请蜂后再派一只蜂（request_bee）时，正文是「BEE REQUEST (角色): 理由」：标成「求蜂」并写明角色，和卡住时的求助分开。
    const asked = m.kind === "help" && /^BEE REQUEST \(([^)]*)\):/.exec(m.body || "");
    const kind = el("span", "msg-kind " + m.kind, asked ? "求蜂 · " + (ROLE[asked[1]] || asked[1] || "?") : (MSG_KIND[m.kind] || m.kind));
    line.appendChild(kind);
    // 一条回复写明它回答的是哪一句：被回复消息的开头几个字，而不是引擎里的编号。
    if (m.reply_to) line.appendChild(el("span", "msg-of", "回复：" + wordsOf(m.reply_to, d)));
    line.appendChild(el("span", null, clock(m.at)));
    body.appendChild(line);
    body.appendChild(el("div", "msg-body", m.body));
    if (m.based_on && m.based_on.length) {
      const refs = el("div", "msg-refs");
      for (const r of m.based_on) {
        const name = (d && (d.facts.find((f) => f.id === r.id) || d.signals.find((s) => s.id === r.id) || d.dead_ends.find((x) => x.id === r.id) || {}).title) || null;
        refs.appendChild(el("span", "chip", (NODE[r.kind] || r.kind) + "：" + (name || r.id)));
      }
      body.appendChild(refs);
    }
    row.appendChild(body);
    return row;
  }

  // 讨论室按对话来排：一条回复放在它回答的那条消息下面，回复的回复再放在下面，
  // 不论几层。回答了别人的消息不留在顶层；它回答的消息不在这个房间里时（不在这一页
  // 送来的消息里），它留在顶层，一条话也不丢。
  function roomThread(d) {
    const msgs = el("div", "msgs");
    const byID = {};
    for (const m of d.room) byID[m.id] = m;
    // answered 是回答了房间里某条消息的消息；它们不站在顶层。
    const answered = {};
    for (const m of d.room) if (m.reply_to && m.reply_to !== m.id && byID[m.reply_to]) answered[m.id] = true;
    // 顶层消息的下面挂上回答它的消息；along 记下走过的消息，数据有环时也不会绕个没完。
    const hang = (row, of) => {
      const along = alongOf(of);
      const children = el("div", "msg-children");
      for (const m of d.room) {
        if (m.reply_to === of.id && !along[m.id]) {
          const child = message(m, d);
          hang(child, m);
          children.appendChild(child);
        }
      }
      if (children.children.length) row.appendChild(children);
    };
    // 每条消息往上到顶的路径，用来不走回头路。
    const pathOf = {};
    const alongOf = (m) => {
      if (pathOf[m.id]) return pathOf[m.id];
      const along = {};
      for (let at = m, n = 0; at && n <= d.room.length; at = (at.reply_to ? byID[at.reply_to] : null), n++) along[at.id] = true;
      pathOf[m.id] = along;
      return along;
    };
    for (const m of d.room) {
      if (answered[m.id]) continue;
      const row = message(m, d);
      hang(row, m);
      msgs.appendChild(row);
    }
    return msgs;
  }

  // 一条回复回答的那句话的开头几个字。被回复的消息不在这一页里时，只说它回答了一条
  // 早先的话；引擎里的编号不显示。
  function wordsOf(id, d) {
    const of = (d && d.room) ? d.room.find((m) => m.id === id) : null;
    if (!of) return "一条早先的话";
    const words = String(of.body == null ? "" : of.body).replace(/\s+/g, " ").trim();
    return "「" + (words.length > 40 ? words.slice(0, 39) + "…" : words) + "」";
  }

  // ------------------------------------------------------------ 标签：计划
  function tabPlan(root, d) {
    if (!d.plan) { root.appendChild(el("div", "empty", "蜂后还没有为这道题定过计划", "侦察和突击阶段只派一只蜂，不定计划。")); return; }
    const p = d.plan;
    const card = el("div", "card");
    // 一份计划有三种来源：模型定的、模型没应答时按规则定的、开过会再定的。
    const MADE = { model: "模型制定", rule: "规则制定", council: "开会制定" };
    card.appendChild(el("div", "card-title", "蜂后的分工", clock(p.at) + " · " + (MADE[p.source] || "规则制定")));
    const box = el("div", "plan");
    box.appendChild(el("div", "why", p.rationale || "—"));
    const rows = el("div", "plan-rows");
    for (const r of p.roles || []) {
      const line = el("div", "plan-line");
      line.appendChild(el("span", "who", (ROLE[r.role] || r.role) + " × " + r.count));
      line.appendChild(el("span", "goal", (r.focus ? r.focus + "：" : "") + (r.goal || "")));
      // 最后一格说这只蜂去哪：一条线索的编号，或者由它自己挑。蜂后给出方向、不点线索时，工蜂自己选一条线索（claim_lead），没有合适的就自己开一条。
      // 核实另一只蜂结论的那条线（目标以 CHECK THE CONCLUSION 开头）：工蜂去核实，不在线索上工作。
      const checking = !r.signal_id && (r.goal || "").indexOf("CHECK THE CONCLUSION ") === 0;
      const chooses = !r.signal_id && !checking && state.overview && state.overview.switches && state.overview.switches.autonomy;
      const where = el("span", "n" + (r.signal_id ? " at-sig" : ""), r.signal_id ? "线索 " + r.signal_id : checking ? "核实结论" : chooses ? "自己挑线索" : "读板子");
      if (r.signal_id) where.title = "派往线索 " + r.signal_id;
      else if (checking) where.title = "蜂后派这只蜂去核实另一只蜂的结论，它不在线索上工作";
      else if (chooses) where.title = "蜂后给了方向，工蜂自己选一条线索，或者自己开一条";
      line.appendChild(where);
      rows.appendChild(line);
    }
    box.appendChild(rows);
    card.appendChild(box);
    root.appendChild(card);
    // 这道题上的关系：哪条记录基于哪条。
    if (d.links && d.links.length) {
      root.appendChild(el("h2", "section", "记录之间的关系", "由工蜂在报告里自己写明，引擎只校验记录存在"));
      // 列宽由表头说定：格子里的字再长，也不把后两栏顶出屏幕，长的那一格打着省略号，
      // 全文在鼠标悬停时读。
      const table = el("table", "data fixed");
      const tr = el("tr");
      for (const [h, wide] of [["从", "45%"], ["关系", "15%"], ["到", "40%"]]) {
        const th = el("th", null, h);
        th.style.width = wide;
        tr.appendChild(th);
      }
      table.appendChild(tr);
      // A record is named by what it says. A message of the room by the
      // first words of its body, as the graph names it; one whose words the
      // page does not have is named by its id: there is nothing else to call it.
      const words = (id) => {
        const hit = d.facts.find((f) => f.id === id) || d.signals.find((s) => s.id === id) || d.dead_ends.find((x) => x.id === id);
        if (hit) return hit.title || hit.fingerprint;
        const said = (d.room || []).find((m) => m.id === id);
        return said ? flat(said.body, 120) : null;
      };
      const name = (kind, id) => (NODE[kind] || kind) + "：" + (words(id) || id);
      // 一格的长文字：块级的一行，超出的部分打省略号，全文在悬停时读。
      const cell = (text) => {
        const td = el("td", "clip");
        const line = el("div", "clip-text", text);
        line.title = text;
        td.appendChild(line);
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

  // ------------------------------------------------------------ 讨论室页
  // 左边是房间清单和求助，右边是选中的房间。
  function rooms(root) {
    const data = state.roomData;
    const help = state.help || [];
    root.replaceChildren();
    const layout = el("div", "room-layout");

    const side = el("div", "room-side");
    const list = el("div", "card");
    list.appendChild(el("div", "card-title", "房间", "每条题一个，加一个全场"));
    const items = el("div", "list");
    const channels = state.rooms.slice();
    if (!channels.find((r) => r.channel === "global")) channels.push({ channel: "global", messages: 0, help_open: 0 });
    // 全场在前，其余按编号。
    channels.sort((x, y) => (x.channel === "global" ? -1 : 0) - (y.channel === "global" ? 1 : 0) || x.channel.localeCompare(y.channel));
    for (const r of channels) {
      const title = r.channel === "global" ? "全场讨论" : (state.challenges.find((c) => c.id === r.channel) || {}).title || r.channel;
      const item = el("button", "room-item" + (r.channel === state.room ? " on" : ""));
      item.type = "button";
      item.appendChild(el("span", null, title));
      const sideText = el("span", "n", r.messages + " 条");
      if (r.help_open) {
        const h = el("span", "help", " · " + r.help_open + " 待回应");
        sideText.appendChild(h);
      }
      item.appendChild(sideText);
      item.addEventListener("click", () => { state.room = r.channel; go("#rooms/" + encodeURIComponent(r.channel)); });
      items.appendChild(item);
    }
    list.appendChild(items);
    side.appendChild(list);

    // 求助清单：所有房间里还没收下的。
    const open = help.filter((h) => h.status !== "closed");
    const helps = el("div", "card");
    helps.appendChild(el("div", "card-title", "求助", open.length ? open.length + " 条还没收下" : "没有待处理的"));
    for (const h of open.slice(0, 12)) {
      const row = el("div", "help-item");
      row.tabIndex = 0;
      const words = el("div");
      words.appendChild(el("div", "q", (h.channel === "global" ? "全场" : ((state.challenges.find((c) => c.id === h.channel) || {}).title || h.channel)) + " · " + (h.status === "open" ? "待回应" : "已回应 " + h.replies + " 条")));
      words.appendChild(el("div", "sub", flat(h.body, 120)));
      row.appendChild(words);
      row.addEventListener("click", () => { state.room = h.channel; go("#rooms/" + encodeURIComponent(h.channel)); });
      helps.appendChild(row);
    }
    if (!open.length) helps.appendChild(el("p", "muted card-pad", "工蜂卡住时会在房间里求助；这里会出现它的问题。"));
    side.appendChild(helps);
    layout.appendChild(side);

    const card = el("div", "card");
    const name = state.room === "global" ? "全场讨论" : (state.challenges.find((c) => c.id === state.room) || {}).title || state.room;
    card.appendChild(el("div", "card-title", name, state.room === "global" ? "只记录最关键或最通用的提示" : "只有阶段性发现和求助才发到这里"));
    const msgs = el("div", "msgs");
    if (!data || !data.messages || !data.messages.length) msgs.appendChild(el("p", "muted pad", "这个房间里还没有消息。"));
    const detail = state.detail && state.detail.challenge.id === state.room ? state.detail : null;
    for (const m of (data && data.messages) || []) msgs.appendChild(message(m, detail));
    card.appendChild(msgs);
    // 全场房间是给所有工蜂读的：运营者的一句话写进去时不落线索，因为线索要落在某道题上。
    if (state.overview && state.overview.can_control) {
      const comp = el("div", "composer");
      const box = el("textarea");
      box.maxLength = 2000;
      box.placeholder = state.room === "global" ? "给所有工蜂的一句话…" : "给这道题的工蜂一句话…";
      comp.appendChild(box);
      const foot = el("div", "foot");
      foot.appendChild(el("span", null, state.room === "global" ? "写入全场讨论室" : "写入讨论室，并作为一条人工提示线索落板 · ⌘/Ctrl + 回车发送"));
      const send = el("button", "btn btn-solid btn-small", "发送");
      send.type = "button";
      foot.appendChild(send);
      comp.appendChild(foot);
      const submit = async () => {
        const text = box.value.trim();
        if (!text) return;
        send.disabled = true;
        try {
          if (state.room === "global") await postJSON("/api/control/say", { channel: "global", text: text });
          else await postJSON("/api/control/hint", { challenge: state.room, text: text });
          box.value = "";
          schedule();
        } catch (e) {
          toast(e.message, true);
        } finally {
          send.disabled = false;
        }
      };
      send.addEventListener("click", submit);
      box.addEventListener("keydown", (ev) => { if (ev.key === "Enter" && (ev.metaKey || ev.ctrlKey)) { ev.preventDefault(); submit(); } });
      card.appendChild(comp);
    }
    layout.appendChild(card);
    root.appendChild(layout);
  }
  function chip0(text) { return el("span", "chip", text); }

  return { challenge, rooms };
};
