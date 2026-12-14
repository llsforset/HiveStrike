/* 线索图。每张卡片是黑板上的一行或一次工蜂运行，每条线是一条写下来的
   关系。引擎已经把图算好（卡片、线、每只蜂的工具调用）；这里只负责摆
   放和画出来。
   放法：一张卡片的「栏」是通向它的最长接力链的长度——目标、第一只出发
   的蜂、它写下的记录、读到记录才出发的蜂、后来的记录、Flag。线一律从
   左到右，所以图读起来就是事情发生的顺序。 */
window.makeGraphPage = function (k) {
  "use strict";
  const { state, $, el, svgEl, num, clock, howLong, flat, command, go, paint, ROLE, TIER, STATUS, DIFF, TRACK, FACT_KIND, SIG_KIND, NODE, EDGE, MSG_KIND, OUTCOME } = k;

  const CARD_W = 272, CARD_H = 76, GAP_X = 74, GAP_Y = 14, PAD = 16, TOP = 46;
  const EDGE_STYLE = { launched: "launch", wrote: "write", observer: "observer", evidence: "evidence", read: "read", claimed: "claim", captured: "capture", based_on: "based", replies: "based" };

  const nodeById = (id) => state.graph.nodes.find((n) => n.id === id);
  const beeById = (id) => state.graph.bees.find((b) => b.id === id);
  // 工蜂的编号是 <题目>_<角色>_<角度>_<数字>；角色已经写在上一行。
  const shortBee = (id) => String(id).replace(/_(scout|blitz|exploit|neuro_sym|psych_redteam|pivot)?_(plan\d+|primary|angle_a|angle_b)_\d{6}$/, "");

  function accent(n) {
    return n.kind === "fact" ? "var(--fact)" : n.kind === "signal" ? "var(--signal)"
         : n.kind === "dead" ? "var(--critical)" : n.kind === "flag" ? "var(--good)" : "var(--axis)";
  }

  // 卡片上说的话：种类一行、副文一行，以及悬停时的全文。
  function describe(n) {
    const d = n.detail || {};
    const when = n.t == null ? "" : "第 " + n.t + " 秒";
    switch (n.kind) {
      case "target":
        return { kind: "目标 · " + (TRACK[d.track] || d.track || "未分类"),
                 sub: "难度 " + (DIFF[d.difficulty] || d.difficulty || "未定级") + " · " + (STATUS[d.status] || d.status) + " · " + (d.points || 0) + " 分",
                 tip: (d.endpoints || []).join("\n") };
      case "bee": {
        let sub = (d.calls || 0) + " 次工具调用 · " + num(d.tokens) + " token";
        if (d.refused) sub += " · " + d.refused + " 次被围栏拒收";
        if (d.stopped) sub += " · 中途被打断";
        const reads = state.graph.edges.filter((e) => e.to === n.id && e.kind === "read").length;
        return { kind: ROLE[d.role] || d.role || "工蜂", sub,
                 tip: sub + "\n出发时读到 " + reads + " 条记录" + (d.claimed ? "\n认领了线索 " + d.claimed : "") };
      }
      case "fact":
        return { kind: "事实 · " + (FACT_KIND[d.kind] || d.kind || "其他"),
                 sub: flat(d.summary, 200) + (when ? "  ·  " + when : ""), tip: (d.summary || "") + "\n证据原件 " + (d.artifact || "无") };
      case "signal": {
        const tried = d.tried ? "  ·  " + triedText(d.tried) : "";
        // 悬赏：副标题写明它要的角色。角色名是引擎核对过的，页面再查一次自己的词表。
        const takes = d.kind === "bounty" && ROLE[d.takes] ? "需要" + ROLE[d.takes] + "  ·  " : "";
        // 蜂的投票：几只质疑这条线索，写在副标题里。没人投票的不写。
        const doubted = d.voted && d.voted.questions ? d.voted.questions + " 只蜂质疑  ·  " : "";
        return { kind: "线索 · " + (SIG_KIND[d.kind] || d.kind || "其他"),
                 sub: takes + doubted + (d.creator ? "由 " + shortBee(d.creator) + " 写下" : "") + (when ? "  ·  " + when : "") + tried, tip: n.label + "\n证据原件 " + (d.artifact || "无") + (tried ? "\n" + triedText(d.tried) : "") };
      }
      case "dead":
        return { kind: "✕ 死路", sub: flat(d.summary, 200), tip: d.summary || "" };
      case "flag":
        return { kind: "✓ Flag", sub: "平台已接受" + (when ? "  ·  " + when : ""), tip: "这道题的 Flag 已被平台接受。\n证据原件 " + (d.artifact || "无") };
      case "chat":
        return { kind: "讨论 · " + (MSG_KIND[d.kind] || d.kind || ""), sub: flat(d.body, 200), tip: (d.author || "") + "：" + (d.body || "") };
    }
    return { kind: NODE[n.kind] || n.kind, sub: "", tip: "" };
  }

  // 一条线索被试过几次，说成一句。都是引擎自己的计数，没有蜂写下的字。
  // 一条线索上蜂的投票，排成一句：质疑的在前，确认的在后。
  function votesText(v) {
    const parts = [];
    if (v.questions) parts.push(v.questions + " 只蜂质疑");
    if (v.confirms) parts.push(v.confirms + " 只蜂确认");
    return parts.join(" · ");
  }

  function triedText(t) {
    const parts = ["试过 " + t.tries + " 次"];
    if (t.open) parts.push(t.open + " 只在上面");
    if (t.failed) parts.push(t.failed + " 次没成");
    if (t.worked) parts.push("有一条走通了");
    return parts.join("，");
  }

  // ------------------------------------------------------------ 布局
  function layout(chal) {
    const ns = state.graph.nodes.filter((n) => n.chal === chal);
    const ids = new Set(ns.map((n) => n.id));
    // 关系的方向决定栏的先后：读到记录的蜂站在记录的右边。
    const out = new Map(ns.map((n) => [n.id, []]));
    for (const e of state.graph.edges) if (ids.has(e.from) && ids.has(e.to)) out.get(e.from).push(e.to);
    const layer = new Map(ns.map((n) => [n.id, 0]));
    for (let pass = 0; pass < ns.length; pass++) {
      let moved = false;
      for (const a of ns) for (const b of out.get(a.id)) {
        if (layer.get(b) < layer.get(a.id) + 1) { layer.set(b, layer.get(a.id) + 1); moved = true; }
      }
      if (!moved) break;
    }
    const cols = [];
    for (const n of ns) {
      const col = layer.get(n.id);
      (cols[col] = cols[col] || []).push(n);
    }
    // 栏内按发生的先后；收尾的 Flag 排最后。
    for (const col of cols) col.sort((a, b) => ((a.kind === "flag") - (b.kind === "flag")) || ((a.t ?? 1e9) - (b.t ?? 1e9)) || a.row - b.row);
    const rows = Math.max(...cols.map((c) => c.length), 1);
    const columnH = rows * (CARD_H + GAP_Y) - GAP_Y;
    const pos = {};
    // 每一栏都站在图的中间，所以只有一张卡片的栏与邻栏的中间齐平，它们之间的线是直的。
    cols.forEach((col, i) => {
      const h = col.length * (CARD_H + GAP_Y) - GAP_Y;
      col.forEach((n, j) => { pos[n.id] = { x: PAD + i * (CARD_W + GAP_X), y: TOP + (columnH - h) / 2 + j * (CARD_H + GAP_Y) }; });
    });
    return { ns, cols, pos, out, width: PAD + cols.length * CARD_W + (cols.length - 1) * GAP_X + PAD, height: TOP + columnH + PAD };
  }

  let current = null;   // 线索图页选中的题目
  let selected = null;  // 侧栏此刻显示的卡片
  let picked = null;    // 读者点开的卡片，和它所在的题目

  // 图的大小：能放进容器就放进去，一打开看得见全貌；但卡片上的字不缩到
  // MIN_SCALE 以下，放不下的那部分靠容器横向滚动看。
  const MIN_SCALE = 0.62;
  function size(svg, width, height) {
    const room = svg.parentElement ? svg.parentElement.clientWidth - 18 : width;
    const scale = room > 0 ? Math.max(MIN_SCALE, Math.min(1, room / width)) : 1;
    svg.style.width = Math.round(width * scale) + "px";
    svg.style.height = Math.round(height * scale) + "px";
  }
  // 窗口变了，图按新的宽度重新放。
  let resizeTimer = null;
  window.addEventListener("resize", () => {
    clearTimeout(resizeTimer);
    resizeTimer = setTimeout(() => {
      const svg = $("#graph");
      if (svg && svg._layout) size(svg, svg._layout.width, svg._layout.height);
    }, 120);
  });

  // 图保持自己的大小：卡片是按可读的字号画的，图比容器宽时容器横向
  // 滚动，而不是把整张图缩小。
  function render(svg, chal) {
    const L = layout(chal);
    svg._chal = chal;
    svg.setAttribute("viewBox", "0 0 " + L.width + " " + L.height);
    size(svg, L.width, L.height);
    svg.replaceChildren();
    const defs = svgEl("defs");
    // 箭头两种颜色：普通的和点亮的。
    for (const id of ["arrow", "arrow-lit", "arrow-good", "arrow-fact", "arrow-crit"]) {
      const marker = svgEl("marker", { id: id, viewBox: "0 0 10 10", refX: 9, refY: 5, markerWidth: 7, markerHeight: 7, orient: "auto" });
      const tip = svgEl("path", { d: "M0 0 L10 5 L0 10 Z" });
      tip.style.fill = { "arrow": "var(--axis)", "arrow-lit": "var(--ink)", "arrow-good": "var(--good)", "arrow-fact": "var(--fact)", "arrow-crit": "var(--critical)" }[id];
      marker.appendChild(tip);
      defs.appendChild(marker);
    }
    const gText = svgEl("g"), gEdges = svgEl("g"), gHits = svgEl("g"), gNodes = svgEl("g");
    svg.append(defs, gEdges, gHits, gNodes, gText);

    const COL_TITLE = ["目标", "先出发的工蜂", "它们写下的记录", "读到记录才出发的工蜂", "后来的记录", "再后来的工蜂"];
    for (let i = 1; i < L.cols.length; i++) {
      const first = L.cols[i][0];
      const title = svgEl("text", { x: L.pos[first.id].x, y: 24, class: "col-title" });
      title.textContent = COL_TITLE[i] || "第 " + (i + 1) + " 栏";
      gText.appendChild(title);
    }

    const visible = [];
    for (const [a, outs] of L.out) for (const b of outs) visible.push({ a, b, kind: edgeKind(a, b) });
    // 一只蜂出发时读到的若干记录是「一束」线：悬停任何一条点亮整束。
    const bundle = new Map();
    for (const e of visible) if (e.kind === "read") bundle.set(e.b, (bundle.get(e.b) || []).concat(e.a));
    for (const e of visible) if (e.kind === "read") e.also = bundle.get(e.b);
    const outgoing = new Map(), incoming = new Map();
    for (const e of visible) {
      outgoing.set(e.a, (outgoing.get(e.a) || []).concat(e));
      incoming.set(e.b, (incoming.get(e.b) || []).concat(e));
    }
    const slot = (list, me) => (list.length > 1 ? (list.indexOf(me) - (list.length - 1) / 2) * 10 : 0);
    for (const e of visible) {
      const A = L.pos[e.a], B = L.pos[e.b];
      const from = outgoing.get(e.a), to = incoming.get(e.b);
      // 一束「读到」的线从各自的记录出发，落在蜂的同一个高度上。
      const reads = to.filter((x) => x.kind === "read" && x.b === e.b);
      const atTarget = reads.length > 1 && reads.includes(e) ? slot(to, reads[0]) : slot(to, e);
      const y1 = A.y + CARD_H / 2 + slot(from, e);
      const y2 = B.y + CARD_H / 2 + atTarget;
      const bend = (B.x - 5 - (A.x + CARD_W)) * 0.5;
      const x1 = A.x + CARD_W, x2 = B.x - 5;
      const d = "M " + x1 + " " + y1 + " C " + (x1 + bend) + " " + y1 + ", " + (x2 - bend) + " " + y2 + ", " + x2 + " " + y2;
      const cls = "edge " + (EDGE_STYLE[e.kind] || "write");
      for (const hit of [false, true]) {
        const p = svgEl("path", { d: d, class: cls + (hit ? " hit" : "") });
        p.dataset.from = e.a;
        p.dataset.to = e.b;
        p.dataset.kind = e.kind;
        if (e.also) p.dataset.also = e.also.join(" ");
        (hit ? gHits : gEdges).appendChild(p);
      }
    }

    // 卡片上的字按卡片的宽度量着截断，不是数着字符截。
    const measure = svgEl("text", { class: "card-text label", x: -9999, y: -9999 });
    gText.appendChild(measure);
    const fit = (text, cls, max) => {
      measure.setAttribute("class", "card-text " + cls);
      measure.textContent = text;
      if (measure.getComputedTextLength() <= max) return text;
      let s = text;
      while (s.length > 1 && (measure.textContent = s.slice(0, -1) + "…"), measure.getComputedTextLength() > max) s = s.slice(0, -1);
      return s.slice(0, -1) + "…";
    };
    for (const col of L.cols) {
      for (const n of col) {
        const box = L.pos[n.id], d = describe(n);
        const g = svgEl("g", { class: "card-g" + (selected === n.id ? " picked" : ""), "data-id": n.id, tabindex: "0", role: "button" });
        g.setAttribute("aria-label", d.kind + "：" + n.label + (d.sub ? "，" + d.sub : ""));
        g.appendChild(svgEl("rect", { class: "card-box", x: box.x, y: box.y, width: CARD_W, height: CARD_H, rx: 8 }));
        g.appendChild(svgEl("rect", { x: box.x, y: box.y, width: 4, height: CARD_H, rx: 2, fill: accent(n) }));
        const line = (text, dy, cls) => {
          const t = svgEl("text", { class: "card-text " + cls, x: box.x + 16, y: box.y + dy });
          t.textContent = fit(text, cls, CARD_W - 28);
          g.appendChild(t);
        };
        line(d.kind, 20, "kind");
        line(n.label, 41, "label");
        if (d.sub) line(d.sub, 61, "sub");
        gNodes.appendChild(g);
        listen(g, n.id, d.kind + "：" + n.label + (d.tip ? "\n" + d.tip : ""));
      }
    }
    for (const hit of gHits.children) {
      const ends = () => [hit.dataset.from].concat((hit.dataset.also || "").split(" ").filter(Boolean));
      const text = () => {
        const a = nodeById(hit.dataset.from), b = nodeById(hit.dataset.to);
        if (hit.dataset.kind === "read") {
          return "这只蜂出发时读到了 " + ends().length + " 条记录：\n" + ends().map((id) => "· " + (nodeById(id) || {}).label).join("\n");
        }
        return (NODE[a.kind] || a.kind) + " → " + (NODE[b.kind] || b.kind) + "：" + (EDGE[hit.dataset.kind] || hit.dataset.kind) + "\n" + a.label + "  →  " + b.label;
      };
      hit.addEventListener("pointerenter", (ev) => { setLit(ends(), true); showTip(ev.clientX, ev.clientY, text()); });
      hit.addEventListener("pointermove", (ev) => showTip(ev.clientX, ev.clientY, text()));
      hit.addEventListener("pointerleave", () => { setLit(ends(), false); hideTip(); });
    }
    svg._layout = L;
    // 图比容器宽时，一打开停在右端：故事收尾的地方，Flag 和拿到它的那只蜂。
    // 左边是它怎么来的，往左滚着看。
    const box = svg.parentElement;
    if (box && box.scrollWidth > box.clientWidth) box.scrollLeft = box.scrollWidth;
  }

  // 两张卡片之间有多条关系时取最强的那条。
  const EDGE_RANK = ["captured", "observer", "wrote", "based_on", "replies", "evidence", "claimed", "read", "launched"];
  const edgeKind = (a, b) => {
    let best = null;
    for (const e of state.graph.edges) {
      if (e.from === a && e.to === b && (!best || EDGE_RANK.indexOf(e.kind) < EDGE_RANK.indexOf(best))) best = e.kind;
    }
    return best;
  };

  function listen(g, id, text) {
    g.addEventListener("click", () => show(id, true));
    g.addEventListener("keydown", (ev) => {
      if (ev.key === "Enter" || ev.key === " ") { ev.preventDefault(); show(id, true); }
    });
    g.addEventListener("pointerenter", (ev) => { setLit([id], true); showTip(ev.clientX, ev.clientY, text); });
    g.addEventListener("pointermove", (ev) => showTip(ev.clientX, ev.clientY, text));
    g.addEventListener("pointerleave", () => { setLit([id], false); hideTip(); });
    g.addEventListener("focus", () => { setLit([id], true); const r = g.getBoundingClientRect(); showTip(r.right, r.top, text); });
    g.addEventListener("blur", () => { setLit([id], false); hideTip(); });
  }
  // 悬停和聚焦点亮一张卡片，以及碰到它的每一条线。
  function setLit(ids, on) {
    for (const p of document.querySelectorAll("#graph .edge")) {
      const stands = [p.dataset.from, p.dataset.to].concat((p.dataset.also || "").split(" ").filter(Boolean));
      p.classList.toggle("lit", on && stands.some((id) => ids.includes(id)));
    }
    for (const g of document.querySelectorAll("#graph .card-g")) {
      g.classList.toggle("lit", on && ids.includes(g.dataset.id));
    }
  }
  function showTip(x, y, text) {
    const tip = $("#tip");
    tip.textContent = text;
    tip.hidden = false;
    const w = tip.offsetWidth, h = tip.offsetHeight;
    tip.style.left = Math.min(x + 14, window.innerWidth - w - 8) + "px";
    tip.style.top = (y + 18 + h > window.innerHeight ? y - h - 10 : y + 18) + "px";
  }
  function hideTip() { $("#tip").hidden = true; }

  // ------------------------------------------------------------ 侧栏：一张卡片的内容
  // reopen is the card the side panel shows after the graph of a challenge
  // was drawn again.
  function reopen(chal) {
    // 读者在这道题上点开的卡片还在图上：还是它。页面每隔几秒重绘一次，
    // 不能把读者点开的卡片换成别的。
    if (picked && picked.chal === chal && nodeById(picked.id)) { show(picked.id, false); return; }
    // 刚打开时选中 Flag（如果有）：它收尾整个故事。
    const flag = state.graph.nodes.find((n) => n.chal === chal && n.kind === "flag");
    if (flag) { show(flag.id, false); return; }
    // 没有 Flag 的题目，从第一只工蜂看起。
    const first = state.graph.nodes.find((n) => n.chal === chal && n.kind === "bee");
    if (first) show(first.id, false);
  }
  // byReader says the card was opened by a click, not chosen by the page.
  function show(id, byReader) {
    selected = id;
    if (byReader) picked = { id: id, chal: (nodeById(id) || {}).chal };
    const n = nodeById(id);
    if (!n) return;
    const panel = $("#graph-panel");
    if (!panel) return;
    panel.replaceChildren();
    const d = n.detail || {};
    const row = (name, value) => {
      const r = el("div", "panel-row");
      r.appendChild(el("span", "k", name));
      r.appendChild(el("span", "v", value == null || value === "" ? "—" : String(value)));
      panel.appendChild(r);
    };
    panel.appendChild(el("p", "panel-kind", describe(n).kind));
    panel.appendChild(el("h2", null, n.label));
    if (n.kind === "target") {
      row("赛道", TRACK[d.track] || d.track);
      row("难度", DIFF[d.difficulty] || d.difficulty);
      row("状态", STATUS[d.status] || d.status);
      row("分值", d.points);
      for (const e of d.endpoints || []) row("入口", e);
    }
    if (n.kind === "bee") {
      const b = beeById(id.slice(4)) || { calls: [] };
      row("角色", ROLE[d.role] || d.role || "工蜂");
      row("模型档位", TIER[d.tier] || d.tier);
      row("token", num(d.tokens));
      if (d.outcome) row("怎么结束的", OUTCOME[d.outcome] || d.outcome);
      row("认领的线索", d.claimed ? (nodeById("signal:" + d.claimed) || {}).label || d.claimed : "没有认领");
      if (d.mission) row("任务（蜂后原话）", d.mission);
      // 它出发时读到的记录，就是图上指向它的「读到」线。
      const readCards = state.graph.edges.filter((e) => e.to === id && e.kind === "read").map((e) => nodeById(e.from)).filter(Boolean);
      if (readCards.length) {
        panel.appendChild(el("h3", null, "出发时读到的记录"));
        for (const r of readCards) panel.appendChild(linkLine(NODE[r.kind] || r.kind, r));
      }
      panel.appendChild(el("h3", null, "工具调用"));
      if (!b.calls || !b.calls.length) panel.appendChild(el("p", "panel-text", "这只蜂没有调用过工具。"));
      steps(panel, b.calls);
    }
      if (n.kind === "fact" || n.kind === "signal") {
      if (d.summary) panel.appendChild(el("p", "panel-text", d.summary));
      row("证据原件", d.artifact);
      row("写下的蜂", d.creator);
      if (n.kind === "signal") row("线索种类", SIG_KIND[d.kind] || d.kind);
      // 悬赏要的角色：引擎只送来蜂群里有的角色名。
      if (n.kind === "signal" && d.kind === "bounty") row("需要的蜂", ROLE[d.takes] || "没有写");
      // 蜂的投票：几只质疑、几只确认。引擎只送来数量。
      if (n.kind === "signal" && d.voted) row("蜂的投票", votesText(d.voted));
      // 蜂的投票：几只质疑、几只确认。引擎只送来数量。
      if (n.kind === "signal" && d.tried) row("被试过", triedText(d.tried));
    }
    if (n.kind === "dead") {
      panel.appendChild(el("p", "panel-text", d.summary || ""));
      row("写下的蜂", d.creator);
    }
    if (n.kind === "flag") {
      row("平台答复", "已接受");
      row("证据原件", d.artifact);
      const taker = (state.graph.edges.filter((e) => e.to === id && e.kind === "captured") || [])[0];
      panel.appendChild(el("h3", null, "拿到 Flag 的蜂的全部工具调用（按顺序）"));
      if (taker) steps(panel, (beeById(taker.from.slice(4)) || {}).calls || []);
      else panel.appendChild(el("p", "panel-text", "黑板上没有记下是哪只蜂。"));
    }
    if (n.kind === "chat") {
      panel.appendChild(el("p", "panel-text", d.body || ""));
      row("谁说的", d.author);
      row("哪一类", MSG_KIND[d.kind] || d.kind);
    }
    panel.scrollTop = 0;
    // 再画一遍，让选中的卡片带上记号。
    const svg = $("#graph");
    if (svg && svg._chal) render(svg, svg._chal);
  }

  // 一行可点的文字，点了跳到那张卡片。
  function linkLine(name, card) {
    const p = el("p", "panel-text link", "· " + name + "：" + card.label);
    p.addEventListener("click", () => show(card.id, true));
    return p;
  }

  // 一只蜂的工具调用，带围栏留下的标记。
  function steps(panel, list) {
    for (const s of list || []) {
      const box = el("div", "step" + (s.refused ? " refused" : s.cancelled ? " cancelled" : s.failed ? " failed" : ""));
      const cmd = command(s.arguments);
      if (s.refused) box.appendChild(el("p", "step-note refused-note", "✕ 被围栏拒收"));
      if (s.cancelled) box.appendChild(el("p", "step-note", "■ 没有跑完，被取消"));
      if (s.failed) box.appendChild(el("p", "step-note", "工具报错"));
      const head = el("div", "step-head");
      head.textContent = "$ " + cmd;
      box.appendChild(head);
      // 长命令折到两行；点一下看全文。
      if (cmd.length > 150) {
        head.classList.add("long");
        const more = el("button", "step-more", "展开全文");
        more.type = "button";
        more.addEventListener("click", () => {
          const open = head.classList.toggle("open");
          more.textContent = open ? "收起" : "展开全文";
        });
        box.appendChild(more);
      }
      if (s.result) box.appendChild(el("div", "step-result", "→ " + flat(s.result, 600)));
      panel.appendChild(box);
    }
  }

  // ------------------------------------------------------------ 整页
  function page(root) {
    root.replaceChildren();
    if (!state.graph) { root.appendChild(el("div", "empty", "还没有图")); return; }
    const chals = state.graph.challenges;
    if (!chals.length) { root.appendChild(el("div", "empty", "黑板上没有题目")); return; }
    if (!current || !chals.find((c) => c.id === current)) current = chals[0].id;
    const chal = chals.find((c) => c.id === current);
    const head = pageHeadLocal("线索图", "每张卡片是黑板上的一条记录或一只工蜂，每条线是一条写下来的关系。点一张卡片看它的来龙去脉。");
    const legend = el("div", "legend");
    const swatch = (color, name) => {
      const s = el("span", "swatch");
      const i = el("i"); i.style.background = color;
      s.appendChild(i); s.appendChild(el("span", null, name));
      legend.appendChild(s);
    };
    swatch("var(--fact)", "事实");
    swatch("var(--signal)", "线索");
    swatch("var(--critical)", "✕ 死路");
    swatch("var(--good)", "✓ Flag");
    const lineKey = (cls, name) => {
      const s = el("span", "swatch");
      const svg = svgEl("svg", { width: "34", height: "12", class: "swatch-line" });
      svg.appendChild(svgEl("path", { d: "M1 6 L27 6", class: "edge " + cls }));
      const tip = svgEl("path", { d: "M27 2 L33 6 L27 10 Z", class: "swatch-tip" });
      svg.appendChild(tip);
      s.appendChild(svg); s.appendChild(el("span", null, name));
      legend.appendChild(s);
    };
    lineKey("write", "工蜂写下");
    lineKey("read", "出发时读到");
    lineKey("claim", "认领");
    lineKey("capture", "拿到 Flag");
    head.appendChild(legend);
    root.appendChild(head);

    // 题目切换：一题一个标签。
    const tabs = el("div", "tabs");
    for (const c of chals) {
      const b = el("button", "tab" + (c.id === current ? " active" : ""), c.title || c.id);
      b.type = "button";
      b.appendChild(el("span", "count", "  " + (STATUS[c.status] || c.status)));
      tabs.appendChild(b);
      b.addEventListener("click", () => { current = c.id; selected = null; page(root); });
    }
    root.appendChild(tabs);

    const split = el("div", "split");
    const wrap = el("div", "graph-wrap graph-scroll");
    const svg = svgEl("svg", { id: "graph", role: "img", "aria-label": "线索图：" + (chal.title || chal.id) });
    wrap.appendChild(svg);
    split.appendChild(wrap);
    const panel = el("aside", "card side-panel");
    panel.id = "graph-panel";
    panel.appendChild(el("p", "muted", "点一张卡片：看它的证据原件、写下它的工蜂，以及它出发时读到了什么。"));
    split.appendChild(panel);
    root.appendChild(split);
    render(svg, current);
    reopen(current);
  }
  function pageHeadLocal(title, sub) {
    const head = el("div", "page-head");
    const words = el("div");
    words.appendChild(el("h1", null, title));
    if (sub) words.appendChild(el("p", "muted", sub));
    head.appendChild(words);
    return head;
  }

  return { page, render, describe, layout, show, reopen };
};
