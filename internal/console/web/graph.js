/* 攻击图谱：按单题懒加载的交互式分层 DAG 画布。
   特性：
   - 仅用因果边分层（默认屏蔽密集的 read/evidence 边）+ DFS 破环
   - Sugiyama 重心法减少交叉 + 大量叶子 fact/dead 自动折叠为可展开簇卡片
   - 差异化紧凑卡片 + 端口按邻居 Y 排序分散
   - 实例级作用域（无重复 DOM ID）、滚轮缩放/拖拽平移/适应画布/缩略小地图/搜索高亮
   - 签名跳过（轮询无变化不重绘）、仅切换 .picked 选中态、点击干员懒加载工具调用 */
window.makeGraphPage = function (k) {
  "use strict";
  const { state, $, el, svgEl, num, compact, flat, command, loadGraphFor, loadOperatorCalls, schedule, paint,
    ROLE, ROLE_TAG, TIER, STATUS, DIFF, TRACK, FACT_KIND, SIG_KIND, NODE, EDGE, MSG_KIND, OUTCOME } = k;

  const CAUSAL_EDGES = { launched: 1, wrote: 1, claimed: 1, based_on: 1, replies: 1, captured: 1, observer: 1 };
  const EDGE_STYLE = { launched: "launch", wrote: "write", observer: "observer", evidence: "evidence", read: "read", claimed: "claim", captured: "capture", based_on: "based", replies: "based" };
  const EDGE_RANK = ["captured", "observer", "wrote", "based_on", "replies", "evidence", "claimed", "read", "launched"];
  const CARD_SIZE = {
    target: { w: 252, h: 68 },
    operator: { w: 252, h: 68 },
    flag: { w: 232, h: 64 },
    signal: { w: 238, h: 62 },
    fact: { w: 224, h: 52 },
    dead: { w: 216, h: 48 },
    chat: { w: 216, h: 48 },
    cluster: { w: 220, h: 46 },
  };
  const GAP_X = 78;
  const GAP_Y = 12;
  const PAD = 32;
  const TOP = 54;
  const CLUSTER_THRESHOLD = 4;

  const graphData = () => state.graph || { nodes: [], edges: [], operators: [], challenges: [] };
  const nodeById = (id, g) => ((g || graphData()).nodes || []).find((n) => n.id === id);
  const operatorById = (id, g) => ((g || graphData()).operators || []).find((b) => b.id === id);
  const shortOperator = (id) => String(id || "").replace(/_(scout|blitz|striker|verifier|exploit|neuro_sym|psych_redteam|pivot)_(plan\d+|primary|angle_a|angle_b)_(\d+)$/, " #$3");

  function accent(n) {
    if (n.kind === "fact") return "var(--fact)";
    if (n.kind === "signal") return "var(--signal)";
    if (n.kind === "dead") return "var(--critical)";
    if (n.kind === "flag") return "var(--good)";
    if (n.kind === "target") return "var(--accent)";
    if (n.kind === "cluster") return n.detail && n.detail.itemKind === "dead" ? "var(--critical)" : "var(--fact)";
    if (n.kind === "operator") {
      const r = (n.detail || {}).role;
      if (r === "neuro_sym") return "var(--violet)";
      if (r === "pivot") return "var(--signal)";
      if (r === "verifier") return "var(--good)";
      if (r === "scout" || r === "blitz" || r === "striker") return "var(--accent)";
      return "var(--fact)";
    }
    return "var(--axis)";
  }

  function votesText(v) {
    const parts = [];
    if (v.questions) parts.push(v.questions + " 名干员质疑");
    if (v.confirms) parts.push(v.confirms + " 名干员确认");
    return parts.join(" · ");
  }
  function triedText(t) {
    const parts = ["试过 " + t.tries + " 次"];
    if (t.open) parts.push(t.open + " 名在上面");
    if (t.failed) parts.push(t.failed + " 次没成");
    if (t.worked) parts.push("有一条走通了");
    return parts.join("，");
  }

  function describe(n) {
    const d = (n && typeof n.detail === "object" && n.detail) ? n.detail : {};
    const when = n.t == null ? "" : "第 " + n.t + " 秒";
    switch (n.kind) {
      case "target":
        return {
          kind: "目标 · " + (TRACK[d.track] || d.track || "未分类"),
          sub: "难度 " + (DIFF[d.difficulty] || d.difficulty || "未定级") + " · " + (STATUS[d.status] || d.status) + " · " + (d.points || 0) + " 分",
          tip: (d.endpoints || []).join("\n"),
        };
      case "operator": {
        let sub = (d.calls || 0) + " 次调用 · " + compact(d.tokens) + " tok";
        if (d.refused) sub += " · " + d.refused + " 拒收";
        if (d.stopped) sub += " · 中断";
        const tag = ROLE_TAG && ROLE_TAG[d.role] ? " · " + ROLE_TAG[d.role] : "";
        return {
          kind: (ROLE[d.role] || d.role || "干员") + tag,
          sub,
          tip: n.label + "\n" + (d.calls || 0) + " 次工具调用 · " + num(d.tokens) + " token" + (d.claimed ? "\n认领线索 " + d.claimed : ""),
        };
      }
      case "fact":
        return {
          kind: "事实 · " + (FACT_KIND[d.kind] || d.kind || "其他"),
          sub: flat(d.summary, 140) + (when ? " · " + when : ""),
          tip: (d.summary || "") + "\n证据原件 " + (d.artifact || "无"),
        };
      case "signal": {
        const tried = d.tried ? "  ·  " + triedText(d.tried) : "";
        const takes = d.kind === "bounty" && ROLE[d.takes] ? "需要" + ROLE[d.takes] + "  ·  " : "";
        const doubted = d.voted && d.voted.questions ? d.voted.questions + " 名干员质疑  ·  " : "";
        return {
          kind: "线索 · " + (SIG_KIND[d.kind] || d.kind || "其他"),
          sub: takes + doubted + (d.creator ? "由 " + shortOperator(d.creator) + " 写下" : "") + (when ? "  ·  " + when : "") + tried,
          tip: n.label + "\n证据原件 " + (d.artifact || "无") + (tried ? "\n" + triedText(d.tried) : ""),
        };
      }
      case "dead":
        return { kind: "✕ 死路", sub: flat(d.summary, 120), tip: d.summary || "" };
      case "flag":
        return { kind: "✓ Flag", sub: "平台已接受" + (when ? " · " + when : ""), tip: "已接受的 Flag。\n证据原件 " + (d.artifact || "无") };
      case "chat":
        return { kind: "讨论 · " + (MSG_KIND[d.kind] || d.kind || ""), sub: flat(d.body, 120), tip: (d.author || "") + "：" + (d.body || "") };
      case "cluster":
        return { kind: d.itemKind === "dead" ? "死路簇" : "事实簇", sub: "点击展开 " + (d.items ? d.items.length : 0) + " 条", tip: "包含 " + (d.items ? d.items.length : 0) + " 条同源叶子记录" };
    }
    return { kind: NODE[n.kind] || n.kind || "", sub: "", tip: "" };
  }

  // ------------------------------------------------------------ DAG 分层 + 破环 + 折叠 + 交叉减少
  function layout(chalOrObj, opts) {
    const o = Object.assign({ showDead: true, showChat: false, showRead: false, showEvidence: false, onlyCritical: false, expandedClusters: new Set() }, opts || {});
    let g, chal;
    if (chalOrObj && typeof chalOrObj === "object") {
      g = chalOrObj;
      chal = chalOrObj.id || "";
    } else {
      g = graphData();
      chal = chalOrObj || "";
    }
    const rawNodes = (g.nodes || []).filter((n) => !chal || n.chal === chal);
    const rawEdges = g.edges || [];
    const rawSet = new Set(rawNodes.map((n) => n.id));

    // 去重并保留每对节点最强边
    const pairBest = new Map();
    for (const e of rawEdges) {
      if (!rawSet.has(e.from) || !rawSet.has(e.to) || e.from === e.to) continue;
      const pk = e.from + "\0" + e.to;
      const prev = pairBest.get(pk);
      if (!prev || (EDGE_RANK.indexOf(e.kind) >= 0 && (EDGE_RANK.indexOf(prev.kind) < 0 || EDGE_RANK.indexOf(e.kind) < EDGE_RANK.indexOf(prev.kind)))) {
        pairBest.set(pk, e);
      }
    }

    // 过滤节点类型
    let ns = rawNodes.filter((n) => {
      if (n.kind === "dead" && !o.showDead) return false;
      if (n.kind === "chat" && !o.showChat) return false;
      return true;
    });

    // 仅关键路径过滤：从所有 flag（无 flag 则从最高层 operator/signal）沿因果边回溯
    if (o.onlyCritical && ns.length) {
      const keepSet = new Set();
      const causalIn = new Map();
      for (const e of pairBest.values()) {
        if (!CAUSAL_EDGES[e.kind]) continue;
        if (!causalIn.has(e.to)) causalIn.set(e.to, []);
        causalIn.get(e.to).push(e.from);
      }
      const seeds = ns.filter((n) => n.kind === "flag");
      const queue = seeds.length ? seeds.map((n) => n.id) : ns.filter((n) => n.kind === "signal").slice(-3).map((n) => n.id);
      for (const id of queue) keepSet.add(id);
      while (queue.length) {
        const cur = queue.shift();
        for (const p of causalIn.get(cur) || []) {
          if (!keepSet.has(p)) { keepSet.add(p); queue.push(p); }
        }
      }
      if (keepSet.size) ns = ns.filter((n) => keepSet.has(n.id));
    }

    const idSet = new Set(ns.map((n) => n.id));
    const causalEdges = [];
    const causalOut = new Map(ns.map((n) => [n.id, []]));
    const causalIn = new Map(ns.map((n) => [n.id, []]));
    for (const e of pairBest.values()) {
      if (!idSet.has(e.from) || !idSet.has(e.to)) continue;
      if (!CAUSAL_EDGES[e.kind]) continue;
      causalEdges.push(e);
      causalOut.get(e.from).push(e.to);
      causalIn.get(e.to).push(e.from);
    }

    // 批量叶子簇折叠：同一父节点下 > CLUSTER_THRESHOLD 个无出边 fact/dead
    const byId = new Map(ns.map((n) => [n.id, n]));
    const collapseGroups = new Map();
    for (const n of ns) {
      if (n.kind !== "fact" && n.kind !== "dead") continue;
      if ((causalOut.get(n.id) || []).length > 0) continue;
      const ins = causalIn.get(n.id) || [];
      if (ins.length !== 1) continue;
      const gk = ins[0] + "|" + n.kind;
      if (!collapseGroups.has(gk)) collapseGroups.set(gk, { parent: ins[0], itemKind: n.kind, items: [] });
      collapseGroups.get(gk).items.push(n);
    }
    const hiddenByCluster = new Set();
    const clusterNodes = [];
    const clusterEdges = [];
    for (const [gk, grp] of collapseGroups.entries()) {
      if (grp.items.length <= CLUSTER_THRESHOLD) continue;
      const cid = "cluster:" + gk;
      if (o.expandedClusters && o.expandedClusters.has(cid)) continue;
      for (const it of grp.items) hiddenByCluster.add(it.id);
      const cn = {
        id: cid,
        kind: "cluster",
        chal,
        label: "+" + grp.items.length + " 条" + (grp.itemKind === "dead" ? "死路" : "事实") + " · 点击展开",
        t: grp.items[0].t,
        detail: { parent: grp.parent, itemKind: grp.itemKind, items: grp.items },
      };
      clusterNodes.push(cn);
      clusterEdges.push({ from: grp.parent, to: cid, kind: grp.itemKind === "dead" ? "observer" : "wrote" });
    }
    ns = ns.filter((n) => !hiddenByCluster.has(n.id)).concat(clusterNodes);
    const visSet = new Set(ns.map((n) => n.id));
    const visCausal = causalEdges.filter((e) => visSet.has(e.from) && visSet.has(e.to)).concat(clusterEdges);

    // DFS 破环：剔除回边
    const adj = new Map(ns.map((n) => [n.id, []]));
    for (const e of visCausal) adj.get(e.from).push(e.to);
    const color = new Map(); // 0/undef unvisited, 1 visiting, 2 done
    const backEdge = new Set();
    const dfs = (u) => {
      color.set(u, 1);
      for (const v of adj.get(u) || []) {
        const c = color.get(v) || 0;
        if (c === 1) backEdge.add(u + "\0" + v);
        else if (c === 0) dfs(v);
      }
      color.set(u, 2);
    };
    const roots = ns.slice().sort((a, b) => (Number(b.kind === "target") - Number(a.kind === "target")) || ((a.t ?? 1e9) - (b.t ?? 1e9)));
    for (const r of roots) if (!color.get(r.id)) dfs(r.id);

    const dagOut = new Map(ns.map((n) => [n.id, []]));
    const indeg = new Map(ns.map((n) => [n.id, 0]));
    for (const e of visCausal) {
      if (backEdge.has(e.from + "\0" + e.to)) continue;
      dagOut.get(e.from).push(e.to);
      indeg.set(e.to, (indeg.get(e.to) || 0) + 1);
    }

    // Kahn 拓扑 + 最长路径分层（严格 DAG）
    const layer = new Map(ns.map((n) => [n.id, 0]));
    const q = [];
    for (const n of ns) if ((indeg.get(n.id) || 0) === 0) q.push(n.id);
    while (q.length) {
      const u = q.shift();
      const lu = layer.get(u) || 0;
      for (const v of dagOut.get(u) || []) {
        if ((layer.get(v) || 0) < lu + 1) layer.set(v, lu + 1);
        const nd = (indeg.get(v) || 1) - 1;
        indeg.set(v, nd);
        if (nd === 0) q.push(v);
      }
    }
    // 孤立无 target 的 operator 放第 1 列，target 固定第 0 列，flag 置最后一列
    const hasTarget = ns.some((n) => n.kind === "target");
    let maxLayer = 0;
    for (const n of ns) {
      let l = layer.get(n.id) || 0;
      if (hasTarget && n.kind === "operator" && l === 0) l = 1;
      layer.set(n.id, l);
      if (n.kind !== "flag" && l > maxLayer) maxLayer = l;
    }
    for (const n of ns) {
      if (n.kind === "flag" && (layer.get(n.id) || 0) <= maxLayer) {
        layer.set(n.id, maxLayer + 1);
      }
    }

    const cols = [];
    for (const n of ns) {
      const c = layer.get(n.id) || 0;
      (cols[c] = cols[c] || []).push(n);
    }
    for (let i = 0; i < cols.length; i++) cols[i] = cols[i] || [];
    const kindOrder = { target: 0, operator: 1, signal: 2, fact: 3, cluster: 4, chat: 5, dead: 6, flag: 7 };
    for (const col of cols) {
      col.sort((a, b) => ((kindOrder[a.kind] ?? 9) - (kindOrder[b.kind] ?? 9)) || ((a.t ?? 1e9) - (b.t ?? 1e9)) || String(a.id).localeCompare(String(b.id)));
    }

    // Sugiyama 重心法 3 轮前后扫描减少边交叉
    const neighbors = new Map(ns.map((n) => [n.id, { prev: [], next: [] }]));
    for (const e of visCausal) {
      const la = layer.get(e.from) || 0, lb = layer.get(e.to) || 0;
      if (lb > la) {
        neighbors.get(e.from).next.push(e.to);
        neighbors.get(e.to).prev.push(e.from);
      }
    }
    const orderIdx = new Map();
    const refreshIdx = () => { cols.forEach((col) => col.forEach((n, idx) => orderIdx.set(n.id, idx))); };
    refreshIdx();
    for (let sweep = 0; sweep < 3; sweep++) {
      for (let c = 1; c < cols.length; c++) {
        const bary = new Map();
        cols[c].forEach((n, idx) => {
          const ps = neighbors.get(n.id).prev;
          bary.set(n.id, ps.length ? ps.reduce((s, p) => s + (orderIdx.get(p) || 0), 0) / ps.length : idx + 0.01);
        });
        cols[c].sort((a, b) => bary.get(a.id) - bary.get(b.id));
      }
      refreshIdx();
      for (let c = cols.length - 2; c >= 0; c--) {
        const bary = new Map();
        cols[c].forEach((n, idx) => {
          const nx = neighbors.get(n.id).next;
          bary.set(n.id, nx.length ? nx.reduce((s, p) => s + (orderIdx.get(p) || 0), 0) / nx.length : idx + 0.01);
        });
        cols[c].sort((a, b) => bary.get(a.id) - bary.get(b.id));
      }
      refreshIdx();
    }

    // 计算每列宽与高度，垂直居中对齐
    const colWidths = cols.map((col) => Math.max(216, ...col.map((n) => (CARD_SIZE[n.kind] || CARD_SIZE.fact).w)));
    const colHeights = cols.map((col) => col.reduce((s, n, i) => s + (CARD_SIZE[n.kind] || CARD_SIZE.fact).h + (i ? GAP_Y : 0), 0));
    const maxH = Math.max(260, ...colHeights);
    const pos = {};
    const colX = [];
    let cx = PAD;
    for (let c = 0; c < cols.length; c++) {
      colX.push(cx);
      let cy = TOP + Math.max(0, (maxH - colHeights[c]) / 2);
      for (const n of cols[c]) {
        const sz = CARD_SIZE[n.kind] || CARD_SIZE.fact;
        pos[n.id] = { x: cx, y: cy, w: sz.w, h: sz.h };
        cy += sz.h + GAP_Y;
      }
      cx += colWidths[c] + GAP_X;
    }

    // 汇总可见边（因果边 + 可选 read/evidence + 簇边）
    const edges = [];
    for (const e of pairBest.values()) {
      if (!visSet.has(e.from) || !visSet.has(e.to)) continue;
      if (e.kind === "read" && !o.showRead) continue;
      if (e.kind === "evidence" && !o.showEvidence) continue;
      edges.push(e);
    }
    for (const e of clusterEdges) edges.push(e);

    const out = new Map(ns.map((n) => [n.id, []]));
    for (const e of edges) out.get(e.from).push(e.to);

    return {
      ns, cols, colX, colWidths, pos, edges, out,
      width: Math.max(480, cx - GAP_X + PAD),
      height: TOP + maxH + PAD,
      totalNodes: rawNodes.length,
      visibleNodes: ns.length,
      totalEdges: pairBest.size,
      visibleEdges: edges.length,
      clusterCount: clusterNodes.length,
      nodeMap: new Map(ns.map((n) => [n.id, n])),
    };
  }

  // ------------------------------------------------------------ 全局选中与实例状态
  let selected = null;
  let picked = null;
  let activeInst = null;
  const instances = new WeakMap();

  function defaultOpts() {
    return {
      showDead: true,
      showChat: false,
      showRead: !!state.graphReads,
      showEvidence: false,
      onlyCritical: false,
      search: "",
      expandedClusters: new Set(),
    };
  }

  function graphSig(chal, opts) {
    const g = graphData();
    const ns = (g.nodes || []).filter((n) => !chal || n.chal === chal);
    const es = g.edges || [];
    const last = ns.length ? ns[ns.length - 1].id : "";
    const exp = opts.expandedClusters ? Array.from(opts.expandedClusters).sort().join(",") : "";
    return [chal, ns.length, es.length, last, opts.showDead ? 1 : 0, opts.showChat ? 1 : 0, opts.showRead ? 1 : 0, opts.showEvidence ? 1 : 0, opts.onlyCritical ? 1 : 0, exp].join("|");
  }

  function applyTransform(inst) {
    if (!inst || !inst.viewport) return;
    inst.viewport.setAttribute("transform", "translate(" + inst.tx.toFixed(1) + "," + inst.ty.toFixed(1) + ") scale(" + inst.scale.toFixed(3) + ")");
    if (inst.zoomLabel) inst.zoomLabel.textContent = Math.round(inst.scale * 100) + "%";
    updateMinimapRect(inst);
  }

  function fitView(inst, toRight) {
    if (!inst || !inst.layout || !inst.stage) return;
    const sw = inst.stage.clientWidth || 960;
    const sh = inst.stage.clientHeight || 560;
    const lw = inst.layout.width || 600;
    const lh = inst.layout.height || 400;
    const pad = 28;
    const fitScale = Math.min((sw - pad * 2) / lw, (sh - pad * 2) / lh, 1.0);
    inst.scale = Math.max(0.22, Math.min(1.15, toRight && fitScale < 0.55 ? 0.62 : fitScale));
    if (toRight && lw * inst.scale > sw) {
      inst.tx = sw - lw * inst.scale - pad;
    } else {
      inst.tx = Math.max(pad, (sw - lw * inst.scale) / 2);
    }
    inst.ty = Math.max(pad + 18, (sh - lh * inst.scale) / 2);
    applyTransform(inst);
  }

  function updateMinimapRect(inst) {
    if (!inst || !inst.mmRect || !inst.layout || !inst.stage) return;
    const sw = inst.stage.clientWidth || 960;
    const sh = inst.stage.clientHeight || 560;
    const vx = -inst.tx / inst.scale;
    const vy = -inst.ty / inst.scale;
    const vw = sw / inst.scale;
    const vh = sh / inst.scale;
    inst.mmRect.setAttribute("x", String(vx));
    inst.mmRect.setAttribute("y", String(vy));
    inst.mmRect.setAttribute("width", String(vw));
    inst.mmRect.setAttribute("height", String(vh));
  }

  function drawMinimap(inst) {
    if (!inst || !inst.minimap || !inst.layout) return;
    const L = inst.layout;
    inst.minimap.replaceChildren();
    const msvg = svgEl("svg", { viewBox: "0 0 " + L.width + " " + L.height, preserveAspectRatio: "xMidYMid meet" });
    for (const n of L.ns) {
      const p = L.pos[n.id];
      if (!p) continue;
      msvg.appendChild(svgEl("rect", { x: p.x, y: p.y, width: p.w, height: p.h, rx: 4, fill: accent(n), opacity: n.kind === "flag" ? 1 : 0.6 }));
    }
    const rect = svgEl("rect", { fill: "rgba(34,211,238,0.14)", stroke: "var(--accent)", "stroke-width": Math.max(4, L.width / 160) });
    msvg.appendChild(rect);
    inst.minimap.appendChild(msvg);
    inst.mmRect = rect;
    updateMinimapRect(inst);
  }

  function applySearch(inst) {
    if (!inst || !inst.gNodes) return;
    const needle = String(inst.opts.search || "").trim().toLowerCase();
    for (const g of inst.gNodes.children || []) {
      const hay = (g.dataset && g.dataset.search) || "";
      const hit = needle && hay.includes(needle);
      g.classList.toggle("match", !!hit);
      g.classList.toggle("dim", !!needle && !hit);
    }
    if (inst.gEdges) {
      for (const p of inst.gEdges.children || []) p.classList.toggle("dim", !!needle);
    }
  }

  function setLit(inst, ids, on) {
    if (!inst) return;
    const set = new Set(ids || []);
    if (inst.gEdges) {
      for (const p of inst.gEdges.children || []) {
        const hit = on && (set.has(p.dataset.from) || set.has(p.dataset.to));
        p.classList.toggle("lit", hit);
        p.classList.toggle("dim", on && !hit);
      }
    }
    if (inst.gNodes) {
      const adjNodes = new Set(set);
      if (on && inst.gEdges) {
        for (const p of inst.gEdges.children || []) {
          if (set.has(p.dataset.from)) adjNodes.add(p.dataset.to);
          if (set.has(p.dataset.to)) adjNodes.add(p.dataset.from);
        }
      }
      for (const g of inst.gNodes.children || []) {
        g.classList.toggle("lit", on && set.has(g.dataset.id));
        g.classList.toggle("dim", on && !adjNodes.has(g.dataset.id));
      }
    }
  }

  function showTip(x, y, text) {
    const tip = $("#tip");
    if (!tip) return;
    tip.textContent = text;
    tip.hidden = false;
    const w = tip.offsetWidth || 200, h = tip.offsetHeight || 60;
    const iw = window.innerWidth || 1280, ih = window.innerHeight || 800;
    tip.style.left = Math.min(x + 14, iw - w - 8) + "px";
    tip.style.top = (y + 18 + h > ih ? y - h - 10 : y + 18) + "px";
  }
  function hideTip() { const tip = $("#tip"); if (tip) tip.hidden = true; }

  // 独立 render(svg, chal, opts)：也兼容单测直接调用
  function render(svg, chal, opts, inst) {
    if (!svg) return;
    const L = layout(chal, opts);
    svg._chal = typeof chal === "string" ? chal : (chal && chal.id) || "";
    svg._layout = L;
    svg.replaceChildren();
    const defs = svgEl("defs");
    for (const [id, fill] of [["bl-arrow", "var(--axis)"], ["bl-arrow-lit", "var(--accent-ink)"], ["bl-arrow-good", "var(--good)"]]) {
      const marker = svgEl("marker", { id, viewBox: "0 0 10 10", refX: 9, refY: 5, markerWidth: 6.5, markerHeight: 6.5, orient: "auto" });
      marker.appendChild(svgEl("path", { d: "M0 0 L10 5 L0 10 Z", fill }));
      defs.appendChild(marker);
    }
    const vp = svgEl("g");
    const gGuides = svgEl("g"), gEdges = svgEl("g"), gHits = svgEl("g"), gNodes = svgEl("g"), gText = svgEl("g");
    vp.append(gGuides, gEdges, gHits, gNodes, gText);
    svg.append(defs, vp);

    if (!inst) {
      svg.setAttribute("viewBox", "0 0 " + L.width + " " + L.height);
    } else {
      if (typeof svg.removeAttribute === "function") svg.removeAttribute("viewBox");
      inst.layout = L;
      inst.viewport = vp;
      inst.gEdges = gEdges;
      inst.gNodes = gNodes;
    }

    const COL_TITLE = ["TARGET", "WAVE 1 · OPS", "FINDINGS", "WAVE 2 · OPS", "DERIVED", "WAVE 3 · OPS"];
    for (let i = 0; i < L.cols.length; i++) {
      if (!L.cols[i].length) continue;
      const x = L.colX[i];
      const title = svgEl("text", { x: x + 2, y: 28, class: "col-title" });
      const hasFlag = L.cols[i].every((n) => n.kind === "flag");
      title.textContent = hasFlag ? "FLAGS" : (COL_TITLE[i] || "STAGE " + (i + 1)) + " (" + L.cols[i].length + ")";
      gText.appendChild(title);
      if (i > 0) {
        gGuides.appendChild(svgEl("line", { x1: x - GAP_X / 2, y1: 18, x2: x - GAP_X / 2, y2: L.height - 16, class: "col-guide" }));
      }
    }

    // 端口按邻居中心 Y 排序分散
    const outgoing = new Map(), incoming = new Map();
    for (const e of L.edges) {
      if (!outgoing.has(e.from)) outgoing.set(e.from, []);
      if (!incoming.has(e.to)) incoming.set(e.to, []);
      outgoing.get(e.from).push(e);
      incoming.get(e.to).push(e);
    }
    const centerY = (id) => { const p = L.pos[id]; return p ? p.y + p.h / 2 : 0; };
    for (const list of outgoing.values()) list.sort((a, b) => centerY(a.to) - centerY(b.to));
    for (const list of incoming.values()) list.sort((a, b) => centerY(a.from) - centerY(b.from));
    const portY = (p, list, e) => {
      const n = list.length;
      if (n <= 1) return p.y + p.h / 2;
      const idx = list.indexOf(e);
      const pad = 10;
      const span = Math.max(8, p.h - pad * 2);
      return p.y + pad + (span * idx) / (n - 1);
    };

    for (const e of L.edges) {
      const A = L.pos[e.from], B = L.pos[e.to];
      if (!A || !B) continue;
      const y1 = portY(A, outgoing.get(e.from), e);
      const y2 = portY(B, incoming.get(e.to), e);
      let d;
      if (B.x >= A.x + A.w) {
        const x1 = A.x + A.w, x2 = B.x - 4;
        const bend = Math.max(24, (x2 - x1) * 0.48);
        d = "M " + x1 + " " + y1 + " C " + (x1 + bend) + " " + y1 + ", " + (x2 - bend) + " " + y2 + ", " + x2 + " " + y2;
      } else {
        // 同列或回边：走柔和外弧避免穿过卡片
        const x1 = A.x + A.w / 2, x2 = B.x + B.w / 2;
        const arc = Math.min(A.y, B.y) - 34;
        d = "M " + x1 + " " + A.y + " Q " + ((x1 + x2) / 2) + " " + arc + ", " + x2 + " " + B.y;
      }
      const cls = "edge " + (EDGE_STYLE[e.kind] || "write");
      const p = svgEl("path", { d, class: cls });
      p.dataset.from = e.from;
      p.dataset.to = e.to;
      p.dataset.kind = e.kind;
      gEdges.appendChild(p);
      const hit = svgEl("path", { d, class: "edge hit" });
      hit.dataset.from = e.from;
      hit.dataset.to = e.to;
      hit.dataset.kind = e.kind;
      hit.addEventListener("pointerenter", (ev) => {
        setLit(inst, [e.from, e.to], true);
        const na = L.nodeMap.get(e.from) || {};
        const nb = L.nodeMap.get(e.to) || {};
        showTip(ev.clientX, ev.clientY, (NODE[na.kind] || na.kind) + " → " + (NODE[nb.kind] || nb.kind) + "：" + (EDGE[e.kind] || e.kind) + "\n" + (na.label || e.from) + " → " + (nb.label || e.to));
      });
      hit.addEventListener("pointermove", (ev) => showTip(ev.clientX, ev.clientY, ($("#tip") || {}).textContent || ""));
      hit.addEventListener("pointerleave", () => { setLit(inst, [], false); hideTip(); });
      gHits.appendChild(hit);
    }

    const measure = svgEl("text", { class: "card-text label", x: -9999, y: -9999 });
    gText.appendChild(measure);
    const hasMeasure = typeof measure.getComputedTextLength === "function";
    const fit = (text, cls, max) => {
      const str = String(text == null ? "" : text);
      if (!hasMeasure) return str.length > 32 ? str.slice(0, 31) + "…" : str;
      measure.setAttribute("class", "card-text " + cls);
      measure.textContent = str;
      if (measure.getComputedTextLength() <= max) return str;
      let lo = 1, hi = str.length;
      while (lo < hi) {
        const mid = (lo + hi + 1) >> 1;
        measure.textContent = str.slice(0, mid) + "…";
        if (measure.getComputedTextLength() <= max) lo = mid;
        else hi = mid - 1;
      }
      return str.slice(0, lo) + "…";
    };

    for (const n of L.ns) {
      const box = L.pos[n.id];
      const d = describe(n);
      const cls = "card-g " + n.kind + (selected === n.id ? " picked" : "");
      const g = svgEl("g", { class: cls, "data-id": n.id, tabindex: "0", role: "button" });
      g.dataset.id = n.id;
      g.dataset.search = (n.label + " " + d.kind + " " + d.sub + " " + n.id).toLowerCase();
      g.setAttribute("aria-label", d.kind + "：" + n.label);
      g.appendChild(svgEl("rect", { class: "card-box", x: box.x, y: box.y, width: box.w, height: box.h, rx: 8 }));
      g.appendChild(svgEl("rect", { x: box.x + 0.5, y: box.y + 0.5, width: 3.5, height: box.h - 1, rx: 2, fill: accent(n) }));
      const line = (text, dy, tcls) => {
        const t = svgEl("text", { class: "card-text " + tcls, x: box.x + 13, y: box.y + dy });
        t.textContent = fit(text, tcls, box.w - 22);
        g.appendChild(t);
      };
      if (n.kind === "cluster") {
        line(d.kind, 18, "kind");
        line(n.label, 35, "label");
      } else if (box.h <= 52) {
        line(d.kind, 17, "kind");
        line(n.kind === "operator" ? shortOperator(n.label) : n.label, 36, "label");
      } else {
        line(d.kind, 18, "kind");
        line(n.kind === "operator" ? shortOperator(n.label) : n.label, 37, "label");
        if (d.sub) line(d.sub, 54, "sub");
      }
      gNodes.appendChild(g);
      g.addEventListener("click", (ev) => {
        if (ev && ev.stopPropagation) ev.stopPropagation();
        if (n.kind === "cluster" && inst) {
          inst.opts.expandedClusters.add(n.id);
          inst.sig = "";
          render(inst.svg, inst.chal, inst.opts, inst);
          drawMinimap(inst);
          return;
        }
        show(n.id, true, inst);
      });
      g.addEventListener("keydown", (ev) => {
        if (ev.key === "Enter" || ev.key === " ") { ev.preventDefault(); show(n.id, true, inst); }
      });
      const tipText = d.kind + "：" + n.label + (d.tip ? "\n" + d.tip : "");
      g.addEventListener("pointerenter", (ev) => { setLit(inst, [n.id], true); showTip(ev.clientX, ev.clientY, tipText); });
      g.addEventListener("pointermove", (ev) => showTip(ev.clientX, ev.clientY, tipText));
      g.addEventListener("pointerleave", () => { setLit(inst, [], false); hideTip(); });
    }
    if (inst) {
      applySearch(inst);
      if (inst.statEl) {
        inst.statEl.textContent = L.visibleNodes + " 节点 · " + L.visibleEdges + " 连线" + (L.clusterCount ? "（已折叠 " + L.clusterCount + " 簇）" : "");
      }
      if (!inst.fitted) {
        fitView(inst, true);
        inst.fitted = true;
      } else {
        applyTransform(inst);
      }
      drawMinimap(inst);
    }
  }

  // ------------------------------------------------------------ 侧栏详情
  function highlightPicked(inst) {
    if (!inst || !inst.gNodes) return;
    for (const g of inst.gNodes.children || []) {
      g.classList.toggle("picked", g.dataset && g.dataset.id === selected);
    }
  }

  function reopen(chal, inst) {
    const g = graphData();
    const ns = g.nodes || [];
    if (picked && picked.chal === chal && nodeById(picked.id, g)) { show(picked.id, false, inst); return; }
    const flag = ns.find((n) => n.chal === chal && n.kind === "flag");
    if (flag) { show(flag.id, false, inst); return; }
    const first = ns.find((n) => n.chal === chal && n.kind === "operator");
    if (first) { show(first.id, false, inst); return; }
    const tgt = ns.find((n) => n.chal === chal && n.kind === "target");
    if (tgt) show(tgt.id, false, inst);
  }

  function show(id, byReader, inst) {
    selected = id;
    const g = graphData();
    const n = nodeById(id, g);
    if (byReader && n) picked = { id, chal: n.chal };
    const targetInst = inst || activeInst;
    highlightPicked(targetInst);
    if (!n) return;
    const panel = (targetInst && targetInst.panel) || $("#graph-panel");
    if (!panel) return;
    panel.replaceChildren();
    const d = (typeof n.detail === "object" && n.detail) ? n.detail : {};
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
    if (n.kind === "operator") {
      const oid = id.replace(/^operator:/, "");
      const b = operatorById(oid, g) || { id: oid, calls: [] };
      row("编号", oid);
      row("角色", ROLE[d.role] || d.role || "干员");
      row("模型档位", TIER[d.tier] || d.tier);
      row("token", num(d.tokens));
      row("工具调用", String(d.calls || (b.calls || []).length));
      if (d.outcome) row("结局", OUTCOME[d.outcome] || d.outcome);
      row("认领的线索", d.claimed ? (nodeById("signal:" + d.claimed, g) || {}).label || d.claimed : "没有认领");
      if (d.mission) row("任务", d.mission);
      panel.appendChild(el("h3", null, "工具调用"));
      const callsWrap = el("div");
      panel.appendChild(callsWrap);
      if (b.calls && b.calls.length) {
        steps(callsWrap, b.calls);
      } else if ((d.calls || 0) > 0 && typeof loadOperatorCalls === "function") {
        callsWrap.appendChild(el("p", "panel-text muted", "正在按需加载 " + d.calls + " 条工具调用…"));
        const p = loadOperatorCalls(oid);
        if (p && typeof p.then === "function") {
          p.then((list) => {
            if (selected !== id) return;
            callsWrap.replaceChildren();
            if (!Array.isArray(list) || !list.length) callsWrap.appendChild(el("p", "panel-text", "该干员没有调用记录。"));
            else steps(callsWrap, list);
          }).catch(() => {
            if (selected === id) callsWrap.replaceChildren(el("p", "panel-text muted", "工具调用加载失败。"));
          });
        }
      } else {
        callsWrap.appendChild(el("p", "panel-text", "该干员没有调用过工具。"));
      }
    }
    if (n.kind === "fact" || n.kind === "signal") {
      if (d.summary) panel.appendChild(el("p", "panel-text", d.summary));
      row("证据原件", d.artifact);
      row("写下的干员", d.creator);
      if (n.kind === "signal") row("线索种类", SIG_KIND[d.kind] || d.kind);
      if (n.kind === "signal" && d.kind === "bounty") row("需要的干员", ROLE[d.takes] || "没有写");
      if (n.kind === "signal" && d.voted) row("干员投票", votesText(d.voted));
      if (n.kind === "signal" && d.tried) row("被试过", triedText(d.tried));
    }
    if (n.kind === "dead") {
      panel.appendChild(el("p", "panel-text", d.summary || ""));
      row("写下的干员", d.creator);
    }
    if (n.kind === "flag") {
      row("平台答复", "已接受");
      if (d.index) row("序号", "#" + d.index);
      row("证据原件", d.artifact);
      const taker = ((g.edges || []).filter((e) => e.to === id && e.kind === "captured"))[0];
      panel.appendChild(el("h3", null, "捕获者工具调用"));
      if (taker && taker.from.indexOf("operator:") === 0) {
        const oid = taker.from.replace(/^operator:/, "");
        const b = operatorById(oid, g) || { calls: [] };
        const callsWrap = el("div");
        panel.appendChild(callsWrap);
        if (b.calls && b.calls.length) steps(callsWrap, b.calls);
        else if (typeof loadOperatorCalls === "function") {
          callsWrap.appendChild(el("p", "panel-text muted", "正在加载捕获者调用记录…"));
          const p = loadOperatorCalls(oid);
          if (p && typeof p.then === "function") {
            p.then((list) => {
              if (selected !== id) return;
              callsWrap.replaceChildren();
              if (Array.isArray(list)) steps(callsWrap, list);
            }).catch(() => {});
          }
        }
      } else {
        panel.appendChild(el("p", "panel-text", "黑板上没有记下捕获干员。"));
      }
    }
    if (n.kind === "chat") {
      panel.appendChild(el("p", "panel-text", d.body || ""));
      row("谁说的", d.author);
      row("哪一类", MSG_KIND[d.kind] || d.kind);
    }
    if (typeof panel.scrollTop === "number") panel.scrollTop = 0;
  }

  function steps(panel, list) {
    for (const s of list || []) {
      const box = el("div", "step" + (s.refused ? " refused" : s.cancelled ? " cancelled" : s.failed ? " failed" : ""));
      const cmd = command(s.arguments);
      if (s.refused) box.appendChild(el("p", "step-note refused-note", "✕ 被围栏拒收"));
      if (s.cancelled) box.appendChild(el("p", "step-note", "■ 被取消"));
      if (s.failed) box.appendChild(el("p", "step-note", "工具报错"));
      const head = el("div", "step-head", (s.tool === "bash" ? "$ " : s.tool + " ") + cmd);
      box.appendChild(head);
      if (cmd.length > 140 || (s.result && s.result.length > 220)) {
        if (cmd.length > 140) head.classList.add("long");
        const more = el("button", "step-more", "展开全文");
        more.type = "button";
        more.addEventListener("click", () => {
          const open = box.classList.toggle("open");
          more.textContent = open ? "收起" : "展开全文";
        });
        box.appendChild(more);
      }
      if (s.result) box.appendChild(el("div", "step-result", "→ " + flat(s.result, 1200)));
      panel.appendChild(box);
    }
  }

  // ------------------------------------------------------------ 实例挂载（用于 #graph 页与题目详情 tabGraph）
  function renderInto(container, chal) {
    if (!container) return;
    let inst = instances.get(container);
    if (!inst || !container.children || !container.children.length) {
      container.replaceChildren();
      const split = el("div", "split");
      const left = el("div");
      const stage = el("div", "graph-stage");
      const hud = el("div", "graph-hud");
      const hudLeft = el("div", "graph-hud-group");
      const hudRight = el("div", "graph-hud-group");

      const opts = defaultOpts();
      const mkTog = (label, key, refetch) => {
        const btn = el("button", "graph-tog" + (opts[key] ? " on" : ""), label);
        btn.type = "button";
        btn.addEventListener("click", () => {
          opts[key] = !opts[key];
          btn.classList.toggle("on", opts[key]);
          if (refetch && typeof loadGraphFor === "function") {
            const p = loadGraphFor(inst.chal, opts.showRead, false);
            if (p && typeof p.then === "function") p.then(() => { inst.sig = ""; updateInst(inst, inst.chal); }).catch(() => {});
          } else {
            inst.sig = "";
            updateInst(inst, inst.chal);
          }
        });
        hudLeft.appendChild(btn);
        return btn;
      };
      mkTog("死路", "showDead");
      mkTog("讨论", "showChat");
      mkTog("读到连线", "showRead", true);
      mkTog("仅关键路径", "onlyCritical");
      const search = el("input");
      search.type = "search";
      search.placeholder = "搜索节点…";
      search.addEventListener("input", () => { opts.search = search.value; applySearch(inst); });
      hudLeft.appendChild(search);

      const zoomOut = el("button", "graph-tog", "−");
      zoomOut.type = "button";
      const zoomLabel = el("span", "graph-zoom-label", "100%");
      const zoomIn = el("button", "graph-tog", "+");
      zoomIn.type = "button";
      const fitBtn = el("button", "graph-tog", "适应");
      fitBtn.type = "button";
      const resetBtn = el("button", "graph-tog", "1:1");
      resetBtn.type = "button";
      hudRight.append(zoomOut, zoomLabel, zoomIn, fitBtn, resetBtn);
      hud.append(hudLeft, hudRight);

      const svg = svgEl("svg", { class: "graph-svg", role: "img", "aria-label": "攻击图谱" });
      const minimap = el("div", "graph-minimap");
      stage.append(hud, svg, minimap);
      left.appendChild(stage);

      const legend = el("div", "graph-legend-bar");
      for (const [color, name] of [["var(--accent)", "目标 / 侦察"], ["var(--fact)", "事实 / 利用"], ["var(--violet)", "逆向审计"], ["var(--signal)", "线索 / 横向"], ["var(--critical)", "死路"], ["var(--good)", "Flag"]]) {
        const sw = el("span", "swatch");
        const dot = el("i"); dot.style.background = color;
        sw.append(dot, el("span", null, name));
        legend.appendChild(sw);
      }
      const statEl = el("span", "muted");
      legend.appendChild(statEl);
      left.appendChild(legend);

      const panel = el("aside", "card side-panel");
      panel.appendChild(el("p", "muted", "点击画布中的任意节点，查看证据、上下文或按需加载干员的工具调用。"));
      split.append(left, panel);
      container.appendChild(split);

      inst = { stage, svg, panel, minimap, zoomLabel, statEl, opts, chal: null, sig: "", tx: 24, ty: 24, scale: 1, fitted: false };
      instances.set(container, inst);

      // 缩放与拖拽平移
      const zoomBy = (factor, cx, cy) => {
        const sw = stage.clientWidth || 960, sh = stage.clientHeight || 560;
        const px = cx != null ? cx : sw / 2;
        const py = cy != null ? cy : sh / 2;
        const next = Math.max(0.18, Math.min(2.2, inst.scale * factor));
        inst.tx = px - (px - inst.tx) * (next / inst.scale);
        inst.ty = py - (py - inst.ty) * (next / inst.scale);
        inst.scale = next;
        applyTransform(inst);
      };
      zoomIn.addEventListener("click", () => zoomBy(1.2));
      zoomOut.addEventListener("click", () => zoomBy(0.82));
      fitBtn.addEventListener("click", () => fitView(inst, false));
      resetBtn.addEventListener("click", () => { inst.scale = 1; applyTransform(inst); });
      stage.addEventListener("wheel", (ev) => {
        if (!ev || !ev.preventDefault) return;
        ev.preventDefault();
        const r = stage.getBoundingClientRect ? stage.getBoundingClientRect() : { left: 0, top: 0 };
        zoomBy(ev.deltaY < 0 ? 1.12 : 0.89, (ev.clientX || 0) - r.left, (ev.clientY || 0) - r.top);
      }, { passive: false });

      let dragging = false, sx = 0, sy = 0, stx = 0, sty = 0;
      stage.addEventListener("pointerdown", (ev) => {
        if (ev.button !== 0 && ev.button != null) return;
        if (ev.target && ev.target.closest && (ev.target.closest(".graph-hud") || ev.target.closest(".graph-minimap") || ev.target.closest(".card-g"))) return;
        dragging = true;
        sx = ev.clientX || 0; sy = ev.clientY || 0; stx = inst.tx; sty = inst.ty;
        stage.classList.add("dragging");
      });
      window.addEventListener("pointermove", (ev) => {
        if (!dragging) return;
        inst.tx = stx + ((ev.clientX || 0) - sx);
        inst.ty = sty + ((ev.clientY || 0) - sy);
        applyTransform(inst);
      });
      window.addEventListener("pointerup", () => {
        if (!dragging) return;
        dragging = false;
        stage.classList.remove("dragging");
      });
      minimap.addEventListener("click", (ev) => {
        if (!inst.layout) return;
        const r = minimap.getBoundingClientRect ? minimap.getBoundingClientRect() : null;
        if (!r || !r.width || !r.height) return;
        const gx = ((ev.clientX - r.left) / r.width) * inst.layout.width;
        const gy = ((ev.clientY - r.top) / r.height) * inst.layout.height;
        inst.tx = (stage.clientWidth || 960) / 2 - gx * inst.scale;
        inst.ty = (stage.clientHeight || 560) / 2 - gy * inst.scale;
        applyTransform(inst);
      });
    }
    activeInst = inst;
    updateInst(inst, chal);
  }

  function updateInst(inst, chal) {
    if (!inst) return;
    if (inst.chal !== chal) {
      inst.chal = chal;
      inst.sig = "";
      inst.fitted = false;
      inst.opts.expandedClusters.clear();
    }
    const sig = graphSig(chal, inst.opts);
    if (sig !== inst.sig) {
      inst.sig = sig;
      render(inst.svg, chal, inst.opts, inst);
      reopen(chal, inst);
    }
  }

  // ------------------------------------------------------------ 独立整页（可搜索题目下拉器）
  let pageMount = null;
  function page(root) {
    if (!root) return;
    const chals = state.challenges && state.challenges.length ? state.challenges : (graphData().challenges || []);
    if (!chals.length) {
      pageMount = null;
      root.replaceChildren(el("div", "empty", "黑板上还没有题目", "等待引擎同步靶场题目。"));
      return;
    }
    if (!state.graphChallenge || !chals.find((c) => c.id === state.graphChallenge)) {
      state.graphChallenge = chals[0].id;
    }
    const reuse = pageMount && pageMount.root === root && root.children && root.children.length > 0 && root.children[0] === pageMount.head;
    if (!reuse) {
      root.replaceChildren();
      const head = el("div", "page-head");
      const words = el("div");
      words.appendChild(el("h1", null, "攻击图谱"));
      words.appendChild(el("p", "muted", "按单题懒加载的因果 DAG。支持滚轮缩放、拖拽平移、节点搜索、关键路径过滤与干员调用按需加载。"));
      head.appendChild(words);

      const bar = el("div", "graph-bar");
      const picker = el("div", "graph-picker");
      const input = el("input");
      input.type = "search";
      input.placeholder = "搜索或切换题目…";
      const menu = el("div", "graph-picker-menu");
      menu.hidden = true;
      picker.append(input, menu);
      const countBadge = el("span", "chip");
      bar.append(picker, countBadge);

      const host = el("div");
      root.append(head, bar, host);
      pageMount = { root, head, picker, input, menu, countBadge, host };

      const drawMenu = () => {
        menu.replaceChildren();
        const needle = input.value.trim().toLowerCase();
        const list = (state.challenges && state.challenges.length ? state.challenges : (graphData().challenges || [])).filter((c) =>
          !needle || c.id.toLowerCase().includes(needle) || (c.title || "").toLowerCase().includes(needle));
        for (const c of list.slice(0, 60)) {
          const btn = el("button", "graph-picker-opt" + (c.id === state.graphChallenge ? " on" : ""));
          btn.type = "button";
          btn.appendChild(el("span", null, c.id + " · " + (c.title || c.id)));
          const sub = (STATUS[c.status] || c.status || "") + (c.flags ? " · " + (c.flags_taken || 0) + "/" + c.flags : "");
          btn.appendChild(el("span", "opt-sub", sub));
          btn.addEventListener("click", () => {
            menu.hidden = true;
            state.graphChallenge = c.id;
            input.value = c.id + " · " + (c.title || c.id);
            if (typeof loadGraphFor === "function") {
              const p = loadGraphFor(c.id, state.graphReads, false);
              if (p && typeof p.then === "function") p.then(() => renderInto(host, c.id)).catch(() => {});
              else renderInto(host, c.id);
            } else {
              renderInto(host, c.id);
            }
          });
          menu.appendChild(btn);
        }
        if (!list.length) menu.appendChild(el("div", "pad muted", "没有匹配的题目"));
      };
      input.addEventListener("focus", () => { input.select && input.select(); drawMenu(); menu.hidden = false; });
      input.addEventListener("input", () => { drawMenu(); menu.hidden = false; });
      document.addEventListener("click", (ev) => {
        if (menu.hidden) return;
        if (ev && ev.target && picker.contains && !picker.contains(ev.target)) menu.hidden = true;
      });
    }
    const cur = chals.find((c) => c.id === state.graphChallenge) || chals[0];
    if (document.activeElement !== pageMount.input) {
      pageMount.input.value = cur.id + " · " + (cur.title || cur.id);
    }
    pageMount.countBadge.textContent = (STATUS[cur.status] || cur.status || "") + (cur.points ? " · " + cur.points + " 分" : "");
    renderInto(pageMount.host, cur.id);
  }

  return { page, render, renderInto, describe, layout, show, reopen };
};
