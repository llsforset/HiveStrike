/* 总览、题目列表、实时日志、运行设置四个基础页面。 */
window.makeBasePages = function (k) {
  "use strict";
  const { state, el, svgEl, num, compact, howLong, putJSON, schedule, toast, STATUS, DIFF, TRACK, rangePage } = k;

  function flagCount(c) {
    if (!c.flags) return "";
    return c.flags_taken + " / " + c.flags + " 面";
  }
  const TARGET_WORD = { waiting: "目标排队中", pending: "目标启动中", stop_pending: "目标关闭中" };

  function chip(text, cls) { return el("span", "chip" + (cls ? " " + cls : ""), text); }
  function statusChip(status) {
    const c = chip(STATUS[status] || status);
    const icon = { solved: "check", parked: "pause", pending: "circle" }[status] || "play";
    const svg = svgEl("svg", { viewBox: "0 0 20 20", "aria-hidden": "true" });
    const p = svgEl("path", { d: { check: "M4 10.5 8 14.5 16 5.5", pause: "M7 5v10M13 5v10", circle: "M10 5.5a4.5 4.5 0 1 0 0 9a4.5 4.5 0 1 0 0-9z", play: "M7.5 5.5 14.5 10 7.5 14.5z" }[icon] });
    if (icon === "play") p.style.fill = "currentColor";
    svg.appendChild(p);
    c.prepend(svg);
    c.classList.add(status === "solved" ? "solved" : status === "parked" || status === "pending" ? "idle" : "going");
    return c;
  }
  function tile(label, value, sub, mark, valCls) {
    const box = el("div", "card tile");
    box.appendChild(el("div", "tile-label", label));
    box.appendChild(el("div", "tile-value" + (valCls ? " " + valCls : ""), value));
    if (sub) box.appendChild(el("div", "tile-sub", sub));
    if (mark) {
      const m = svgEl("svg", { class: "tile-mark", viewBox: "0 0 32 32", "aria-hidden": "true" });
      m.appendChild(svgEl("path", { d: "M16 2.5 25.5 22l-9.5-4.6L6.5 22 16 2.5z" }));
      box.appendChild(m);
    }
    return box;
  }
  function pageHead(title, sub) {
    const head = el("div", "page-head");
    const words = el("div");
    words.appendChild(el("h1", null, title));
    if (sub) words.appendChild(el("p", "muted", sub));
    head.appendChild(words);
    return head;
  }
  function emptyCard(title, sub) {
    const box = el("div", "empty");
    box.appendChild(el("b", null, title));
    box.appendChild(el("span", null, sub || ""));
    return box;
  }
  function card(title, sub) {
    const c = el("div", "card");
    if (title) {
      const t = el("div", "card-title");
      const left = el("span", "card-title-left");
      left.appendChild(el("span", null, title));
      if (sub) left.appendChild(el("span", "muted", sub));
      t.appendChild(left);
      c.appendChild(t);
    }
    return c;
  }
  function meter(done, total) {
    const m = el("div", "meter");
    const fill = el("i", done >= total && total > 0 ? "done" : "");
    fill.style.width = (total > 0 ? Math.round(done / total * 100) : 0) + "%";
    m.appendChild(fill);
    return m;
  }
  function uptime(o) {
    const started = o.started_at || o.started || 0;
    const now = o.now || Math.floor(Date.now() / 1000);
    return started > 0 ? howLong(now - started) : "0 秒";
  }

  // ------------------------------------------------------------ 总览
  function overview(root) {
    if (!root) return;
    const o = state.overview;
    root.replaceChildren();
    if (!o) { root.appendChild(emptyCard("正在连接 BLACKLANCE", "等待引擎返回首份态势快照。")); return; }
    const against = rangePage.name() || o.mode;
    const head = pageHead("作战总览", against ? "对阵：" + against + " · 已运行 " + uptime(o) : "");
    const headRight = el("div", "btn-row");
    if (o.help_open > 0) headRight.appendChild(el("span", "chip stuck", "有 " + o.help_open + " 条求助待回应"));
    const telLink = el("a", "btn btn-small", "遥测与历史 →");
    telLink.href = "#telemetry";
    headRight.appendChild(telLink);
    head.appendChild(headRight);
    root.appendChild(head);

    const kpis = el("div", "grid kpis");
    const hero = el("div", "card tile hero");
    hero.appendChild(el("div", "tile-label", "已解出"));
    hero.appendChild(el("div", "hero-value", (o.challenges_solved || 0) + " / " + (o.challenges || 0)));
    hero.appendChild(meter(o.challenges_solved || 0, o.challenges || 0));
    hero.appendChild(el("div", "tile-sub", Math.max(0, (o.challenges || 0) - (o.challenges_solved || 0)) + " 道待攻克"));
    kpis.appendChild(hero);
    kpis.appendChild(tile("在线干员", String(o.operators_active || 0), "已结束 " + (o.operators_done || 0) + " 名", true, (o.operators_active || 0) > 0 ? "accent" : ""));
    const bt = o.tokens_by_tier || {};
    kpis.appendChild(tile("已用 token", compact(o.tokens), "推理档 " + compact(bt.reason || 0) + " · 代码档 " + compact(bt.code || 0)));
    kpis.appendChild(tile("指挥官", o.commander === "paused" ? "已暂停" : "在调度", o.commander === "paused" ? "不再派遣，在线干员跑完为止" : "按动态池与阶段策略调度", false, o.commander === "paused" ? "" : "good"));
    root.appendChild(kpis);

    if (state.range && (state.range.lifecycle || state.range.goals)) root.appendChild(rangePage.rangeCard(o, state.range));

    const two = el("div", "grid two");
    const byStatus = card("题目状态", "共 " + (o.challenges || 0) + " 道");
    const order = ["solved", "squad", "blitz", "scouting", "parked", "pending"];
    const bars = el("div", "bars card-pad");
    const bs = o.by_status || {};
    const most = Math.max(1, ...order.map((s) => bs[s] || 0));
    let anyStatus = false;
    for (const s of order) {
      const n = bs[s] || 0;
      if (!n) continue;
      anyStatus = true;
      const row = el("div", "bar-row");
      row.appendChild(el("span", "name", STATUS[s] || s));
      const track = el("div", "bar-track");
      const fill = el("i", s === "solved" ? "solved" : s === "parked" ? "warn" : "");
      fill.style.width = Math.round(n / most * 100) + "%";
      track.appendChild(fill);
      row.appendChild(track);
      row.appendChild(el("span", "num", String(n)));
      bars.appendChild(row);
    }
    if (!anyStatus) bars.appendChild(el("span", "muted", "暂无题目"));
    byStatus.appendChild(bars);
    two.appendChild(byStatus);

    const byTrack = card("各赛道", "已解出 / 题数");
    const list = el("div", "bars card-pad");
    const trMap = o.by_track || {};
    let anyTrack = false;
    for (const track of Object.keys(TRACK)) {
      const total = trMap[track] || 0;
      if (!total) continue;
      anyTrack = true;
      const solved = (state.challenges || []).filter((c) => c.track === track && c.solved).length;
      const row = el("div", "bar-row");
      row.appendChild(el("span", "name", TRACK[track]));
      const trackBar = el("div", "bar-track");
      if (solved > 0) {
        const done = el("i", "solved");
        done.style.width = Math.round(solved / total * 100) + "%";
        trackBar.appendChild(done);
      }
      if (total - solved > 0) {
        const rest = el("i", "");
        rest.style.width = Math.round((total - solved) / total * 100) + "%";
        trackBar.appendChild(rest);
      }
      row.appendChild(trackBar);
      row.appendChild(el("span", "num", solved + " / " + total));
      list.appendChild(row);
    }
    if (!anyTrack) list.appendChild(el("span", "muted", "暂无赛道数据"));
    byTrack.appendChild(list);
    two.appendChild(byTrack);
    root.appendChild(two);

    const two2 = el("div", "grid two");
    const chals = card("重点题目", "未解出优先 · 最多 10 道");
    if (!(state.challenges || []).length) {
      chals.appendChild(el("p", "muted pad", "黑板上没有题目。"));
    } else {
      const chalList = el("div", "list");
      const sorted = state.challenges.slice().sort((x, y) => (Number(!!x.solved) - Number(!!y.solved)) || (Number(y.status === "squad") - Number(x.status === "squad")) || (y.active_sec || 0) - (x.active_sec || 0));
      for (const c of sorted.slice(0, 10)) {
        const a = el("a", "mini-row");
        a.href = "#challenge/" + encodeURIComponent(c.id);
        const words = el("div", "mini-words");
        words.appendChild(el("div", "title", c.title || c.id));
        const activeOps = Number(c.operators_active || 0);
        const totalOps = activeOps + Number(c.operators_done || 0);
        const opSub = totalOps > 0 ? (" · 在岗 " + activeOps + " / 累计 " + totalOps + " 名") : "";
        words.appendChild(el("div", "sub", c.id + " · " + (TRACK[c.track] || c.track) + " · " + (DIFF[c.difficulty] || c.difficulty) + " · " + (c.points || 0) + " 分" + (flagCount(c) ? " · " + flagCount(c) : "") + opSub));
        a.appendChild(words);
        const chips = el("span", "row-chips");
        if (activeOps > 0) chips.appendChild(el("span", "chip going", "工作中 " + activeOps + " 名"));
        chips.appendChild(statusChip(c.status));
        a.appendChild(chips);
        const queued = TARGET_WORD[c.range_state] && c.status !== "solved";
        a.appendChild(el("span", "mini-time", queued ? TARGET_WORD[c.range_state] : c.solved ? "已解出" : c.active_sec ? howLong(c.active_sec) : "未开始"));
        chalList.appendChild(a);
      }
      chals.appendChild(chalList);
    }
    two2.appendChild(chals);

    const rooms = card("讨论室", "每题一室 · 含 HQ 广播");
    const names = Object.keys(o.rooms || {}).sort((a, b) => (a === "global" ? -1 : 0) - (b === "global" ? 1 : 0) || a.localeCompare(b));
    if (!names.length) {
      rooms.appendChild(el("p", "muted pad", "还没有干员发过言。"));
    } else {
      const roomList = el("div", "list");
      for (const name of names.slice(0, 12)) {
        const a = el("a", "mini-row two");
        a.href = "#rooms/" + encodeURIComponent(name);
        const words = el("div", "mini-words");
        const title = (state.challenges || []).find((c) => c.id === name);
        words.appendChild(el("div", "title", name === "global" ? "HQ 广播 · 全场讨论" : (title ? title.title : name)));
        words.appendChild(el("div", "sub", name === "global" ? "跨题通告与已解摘要" : name));
        a.appendChild(words);
        a.appendChild(el("span", "mini-time", o.rooms[name] + " 条"));
        roomList.appendChild(a);
      }
      rooms.appendChild(roomList);
    }
    two2.appendChild(rooms);
    root.appendChild(two2);
  }

  // ------------------------------------------------------------ 题目列表（挂载一次，轮询不破坏输入）
  const chalQuery = { text: "", status: "", track: "" };
  let chalMount = null;
  function challenges(root) {
    if (!root) return;
    const reuse = chalMount && chalMount.root === root && root.children && root.children.length > 0 && root.children[0] === chalMount.head;
    if (!reuse) {
      root.replaceChildren();
      const head = pageHead("题目", "点一道进入详情，查看攻击图谱、讨论室和每名干员。");
      const bar = el("div", "filter-row");
      const input = el("input");
      input.type = "search";
      input.placeholder = "按标题、编号或入口筛选…";
      input.value = chalQuery.text;
      const select = el("select");
      for (const s of ["", "pending", "scouting", "blitz", "squad", "parked", "solved"]) {
        const opt = el("option", null, s ? STATUS[s] : "全部状态");
        opt.value = s;
        select.appendChild(opt);
      }
      select.value = chalQuery.status;
      const trSel = el("select");
      trSel.appendChild(el("option", null, "全部赛道"));
      trSel.children[0].value = "";
      for (const tk of Object.keys(TRACK)) {
        const opt = el("option", null, TRACK[tk]);
        opt.value = tk;
        trSel.appendChild(opt);
      }
      trSel.value = chalQuery.track;
      const countSpan = el("span", "muted");
      const list = el("div", "card list");
      input.addEventListener("input", () => { chalQuery.text = input.value; drawChallengeList(); });
      select.addEventListener("change", () => { chalQuery.status = select.value; drawChallengeList(); });
      trSel.addEventListener("change", () => { chalQuery.track = trSel.value; drawChallengeList(); });
      bar.append(input, select, trSel, countSpan);
      root.append(head, bar, list);
      chalMount = { root, head, list, countSpan };
    }
    drawChallengeList();
  }
  function drawChallengeList() {
    if (!chalMount) return;
    const { list, countSpan } = chalMount;
    list.replaceChildren();
    const needle = chalQuery.text.trim().toLowerCase();
    const rows = (state.challenges || []).filter((c) =>
      (!chalQuery.status || c.status === chalQuery.status) &&
      (!chalQuery.track || c.track === chalQuery.track) &&
      (!needle || (c.title || "").toLowerCase().includes(needle) || c.id.toLowerCase().includes(needle) || (c.endpoints || []).some((e) => e.toLowerCase().includes(needle))));
    countSpan.textContent = "显示 " + rows.length + " / " + (state.challenges || []).length + " 道";
    if (!rows.length) { list.appendChild(emptyCard("没有符合条件的题目", "调整筛选条件或等待靶场同步。")); return; }
    for (const c of rows) {
      const a = el("a", "chal-row");
      a.href = "#challenge/" + encodeURIComponent(c.id);
      const words = el("div");
      words.appendChild(el("div", "title", c.title || c.id));
      const entry = (c.endpoints || [])[0];
      words.appendChild(el("div", "sub", c.id + " · " + (TRACK[c.track] || c.track) + " · " + (DIFF[c.difficulty] || c.difficulty) + (entry ? " · " + entry : "")));
      const activeOps = Number(c.operators_active || 0);
      const totalOps = activeOps + Number(c.operators_done || 0);
      if (flagCount(c) || totalOps > 0 || (TARGET_WORD[c.range_state] && c.status !== "solved")) {
        const marks = el("div", "row-marks");
        if (activeOps > 0) marks.appendChild(el("span", "chip going", "工作中 " + activeOps + " 名"));
        if (totalOps > 0) marks.appendChild(el("span", "chip", activeOps > 0 ? ("累计 " + totalOps + " 名") : ("在岗 0 · 累计 " + totalOps + " 名")));
        if (flagCount(c)) marks.appendChild(el("span", "chip chip-ink", flagCount(c)));
        if (TARGET_WORD[c.range_state] && c.status !== "solved") marks.appendChild(el("span", "chip warn", TARGET_WORD[c.range_state]));
        words.appendChild(marks);
      }
      a.appendChild(words);
      a.appendChild(statusChip(c.status));
      a.appendChild(el("div", "tokens", c.solved ? "已解出" : c.active_sec ? "已投入 " + howLong(c.active_sec) : "未开始"));
      a.appendChild(el("div", "tokens", (c.points || 0) + " 分"));
      list.appendChild(a);
    }
  }

  // ------------------------------------------------------------ 日志（保持真实滚动条底部粘性）
  const FLAG_LINE = /^\[flag\]|accepted chal=/;
  const WARN_LINE = /panic|guard\] refused|error|failed|could not|WARNING/i;
  let logMount = null;
  function logs(root) {
    if (!root) return;
    const lines = state.logs || [];
    const reuse = logMount && logMount.root === root && root.children && root.children.length > 0 && root.children[0] === logMount.head;
    if (!reuse) {
      root.replaceChildren();
      const head = pageHead("实时日志", "最近 " + lines.length + " 行");
      const sub = head.children[0] && head.children[0].children[1];
      const wrap = el("div", "log-box");
      wrap.setAttribute("role", "log");
      wrap.setAttribute("aria-live", "polite");
      wrap.setAttribute("aria-label", "引擎日志");
      const follow = el("button", "btn btn-small", "回到最新 ↓");
      follow.type = "button";
      follow.addEventListener("click", () => { wrap.scrollTop = wrap.scrollHeight; });
      head.appendChild(follow);
      root.append(head, wrap);
      logMount = { root, head, sub, wrap };
    }
    const { wrap, sub } = logMount;
    const sh = Number(wrap.scrollHeight || 0);
    const st = Number(wrap.scrollTop || 0);
    const ch = Number(wrap.clientHeight || 0);
    const atBottom = sh === 0 || (sh - st - ch < 48);
    const snapshot = JSON.stringify(lines);
    if (logMount.snapshot === snapshot) return;
    logMount.snapshot = snapshot;
    if (sub) sub.textContent = "最近 " + lines.length + " 行 · 滚动至底部后自动跟随";
    wrap.replaceChildren();
    for (const line of lines) {
      const row = el("div", "log-line" + (FLAG_LINE.test(line.text) ? " flag" : WARN_LINE.test(line.text) ? " warn" : ""));
      row.appendChild(el("span", "t", line.at || ""));
      row.appendChild(el("span", "text", line.text || ""));
      wrap.appendChild(row);
    }
    if (!lines.length) wrap.appendChild(el("div", "log-line muted", "还没有日志。"));
    if (typeof wrap.scrollHeight === "number") wrap.scrollTop = atBottom ? wrap.scrollHeight : st;
  }

  // ------------------------------------------------------------ 运行设置
  let settingsTab = "appearance";
  const pendingFields = new Map();
  function settings(root) {
    if (!root) return;
    if (typeof document !== "undefined" && document.activeElement && typeof root.contains === "function" && root.contains(document.activeElement)) {
      const tag = document.activeElement.tagName;
      if (tag === "INPUT" || tag === "SELECT" || tag === "TEXTAREA") return;
    }
    root.replaceChildren();
    const o = state.overview;
    const tabs = el("div", "tabs");
    root.appendChild(tabs);
    const sections = [];
    const section = (key, label, node) => {
      const tab = el("button", "tab", label);
      tab.type = "button";
      sections.push({ key, node, tab });
      tabs.appendChild(tab);
      tab.addEventListener("click", () => select(key));
      root.appendChild(node);
    };
    function select(key) {
      settingsTab = key;
      for (const entry of sections) {
        const on = entry.key === key;
        entry.tab.setAttribute("aria-pressed", String(on));
        entry.tab.classList.toggle("active", on);
        entry.node.hidden = !on;
      }
    }
    const pageCard = card("");
    pageCard.classList.add("settings-card");
    const themeRow = el("div", "setting-row theme-options");
    const words = el("div");
    words.appendChild(el("div", "name", "选择外观"));
    words.appendChild(el("div", "why", "外观偏好仅保存在当前浏览器。"));
    themeRow.appendChild(words);
    const group = el("div", "theme-list");
    for (const [name, theme] of [["浅色", "light"], ["深色", "dark"], ["跟随系统", "auto"]]) {
      const active = (document.documentElement.dataset.lanceTheme || "light") === theme;
      const btn = el("button", "theme-choice");
      btn.setAttribute("aria-pressed", String(active));
      btn.append(el("span", "theme-example theme-" + theme), el("span", null, name));
      btn.type = "button";
      btn.addEventListener("click", () => {
        try { localStorage.setItem("lance-theme", theme); } catch (e) { /* 忽略 */ }
        if (window.applyTheme) window.applyTheme();
        settings(root);
      });
      group.appendChild(btn);
    }
    themeRow.appendChild(group);
    pageCard.appendChild(themeRow);
    section("appearance", "外观", pageCard);

    // -------------------------------------------------------- 场景包与并发策略
    const missionsData = state.missions;
    if (missionsData && Array.isArray(missionsData.packs) && missionsData.packs.length) {
      const mCard = card("场景包与并发策略", missionsData.can_edit ? "按场景热生效 · 持久化到 SQLite" : "只读视图");
      mCard.classList.add("settings-card");
      const mBody = el("div", "card-pad");
      const capHint = el("div", "muted",
        "每个场景包拥有独立的默认并发口径与写入保护策略，保存后下一轮派发立即生效。" +
        (missionsData.global_operator_cap > 0 ? (" 全局干员上限：" + missionsData.global_operator_cap + "，同时任务上限：" + (missionsData.max_concurrent_tasks || "—") + "。") : ""));
      capHint.style.marginBottom = "12px";
      mBody.appendChild(capHint);

      const grid = el("div", "mission-grid");
      for (const p of missionsData.packs) {
        const eff = p.effective_concurrency || p.default_concurrency || {};
        const def = p.default_concurrency || {};
        const item = el("div", "mission-card");
        const mHead = el("div", "mission-card-head");
        const left = el("div", "btn-row");
        left.append(
          el("b", null, p.name || p.kind),
          el("span", "chip violet", p.kind),
          el("span", "chip", "策略: " + (p.policy_name || "default"))
        );
        if (p.active_operators > 0) left.appendChild(el("span", "chip going", "在途 " + p.active_operators));
        mHead.appendChild(left);
        item.appendChild(mHead);
        if (p.summary) item.appendChild(el("div", "muted mission-summary", p.summary));

        const form = el("div", "mission-form");
        const mkNum = (lbl, val, minV, maxV) => {
          const wrap = el("label", "field");
          wrap.appendChild(el("span", null, lbl));
          const inp = el("input");
          inp.type = "number";
          inp.min = String(minV);
          inp.max = String(maxV);
          inp.value = String(val == null ? minV : val);
          inp.disabled = !missionsData.can_edit;
          wrap.appendChild(inp);
          form.appendChild(wrap);
          return inp;
        };
        const mkSel = (lbl, val, opts) => {
          const wrap = el("label", "field");
          wrap.appendChild(el("span", null, lbl));
          const sel = el("select");
          for (const [v, text] of opts) {
            const opt = el("option", null, text);
            opt.value = v;
            sel.appendChild(opt);
          }
          sel.value = val || opts[0][0];
          sel.disabled = !missionsData.can_edit;
          wrap.appendChild(sel);
          form.appendChild(wrap);
          return sel;
        };

        const inMaxOps = mkNum("单任务 Agent 上限", eff.max_operators_per_task || 1, 1, 15);
        const inWriters = mkNum("单任务主写者上限", eff.max_writers_per_task || 1, 1, 15);
        const inTasks = mkNum("同场景并行任务数", eff.max_concurrent_tasks || 1, 1, 16);
        const inDur = mkNum("最长时长（分钟）", eff.max_task_duration_min || 240, 10, 1440);
        const selWrite = mkSel("写入保护模式", eff.write_policy || "single_writer_copy_on_write", [
          ["single_writer_copy_on_write", "1主写+只读副本 (CoW)"],
          ["parallel_orthogonal", "多路正交并行"],
        ]);
        const selSlice = mkSel("时间片模式", eff.slice_mode || "escalating_rounds", [
          ["escalating_rounds", "4轮阶梯调度 (15/30/60/20m)"],
          ["long_session", "长会话不断线"],
        ]);
        selWrite.addEventListener("change", () => {
          if (selWrite.value === "single_writer_copy_on_write") inWriters.value = "1";
        });
        // Retain only locally edited fields across polls. Unchanged fields stay live.
        const inputs = [inMaxOps, inWriters, inTasks, inDur, selWrite, selSlice];
        const changes = pendingFields.get(p.kind) || new Map();
        inputs.forEach((input, index) => {
          if (missionsData.can_edit && changes.has(index)) input.value = changes.get(index);
          const retain = () => {
            changes.set(index, input.value);
            if (input === selWrite) changes.set(1, inWriters.value);
            pendingFields.set(p.kind, changes);
          };
          input.addEventListener("change", retain);
          input.addEventListener("input", retain);
        });
        item.appendChild(form);

        if (missionsData.can_edit && putJSON) {
          const actRow = el("div", "btn-row");
          actRow.style.marginTop = "10px";
          actRow.style.justifyContent = "flex-end";
          const resetBtn = el("button", "btn btn-small btn-ghost", "恢复默认");
          resetBtn.type = "button";
          resetBtn.addEventListener("click", async () => {
            try {
              await putJSON("/api/missions/" + encodeURIComponent(p.kind) + "/concurrency", def);
              pendingFields.delete(p.kind);
              if (toast) toast("已恢复「" + (p.name || p.kind) + "」默认并发策略");
              if (schedule) schedule();
            } catch (e) {
              if (toast) toast("恢复失败：" + (e.message || e), true);
            }
          });
          const saveBtn = el("button", "btn btn-small btn-solid", "保存生效");
          saveBtn.type = "button";
          saveBtn.addEventListener("click", async () => {
            const payload = {
              max_operators_per_task: Number(inMaxOps.value) || 1,
              max_writers_per_task: Number(inWriters.value) || 1,
              max_concurrent_tasks: Number(inTasks.value) || 1,
              global_operator_cap: eff.global_operator_cap || 0,
              write_policy: selWrite.value,
              slice_mode: selSlice.value,
              max_task_duration_min: Number(inDur.value) || 240,
            };
            try {
              await putJSON("/api/missions/" + encodeURIComponent(p.kind) + "/concurrency", payload);
              pendingFields.delete(p.kind);
              if (toast) toast("已更新「" + (p.name || p.kind) + "」并发策略，下一轮派发立即生效");
              if (schedule) schedule();
            } catch (e) {
              if (toast) toast("保存失败：" + (e.message || e), true);
            }
          });
          actRow.append(resetBtn, saveBtn);
          item.appendChild(actRow);
        }
        grid.appendChild(item);
      }
      mBody.appendChild(grid);
      mCard.appendChild(mBody);
      section("missions", "场景配置", mCard);
    }

    const readCard = card("引擎读数", "实时同步");
    readCard.classList.add("settings-card");
    const dl = el("dl", "kv card-pad");
    const row = (name, value) => { dl.appendChild(el("dt", null, name)); dl.appendChild(el("dd", null, value)); };
    row("运行模式", o ? (o.mode || "—") : "—");
    row("调度状态", o ? (o.commander === "paused" ? "已暂停" : "运行中") : "—");
    row("已运行", o ? uptime(o) : "—");
    row("任务", o ? (o.challenges_solved || 0) + " / " + (o.challenges || 0) + " 已完成" : "—");
    row("Agent", o ? (o.operators_active || 0) + " 名在线，已结束 " + (o.operators_done || 0) + " 名" : "—");
    const bt = (o && o.tokens_by_tier) || {};
    row("Token", o ? num(o.tokens) + "（推理档 " + num(bt.reason || 0) + " · 代码档 " + num(bt.code || 0) + " · 快速档 " + num(bt.fast || 0) + "）" : "—");
    row("控制权限", o && o.can_control ? "可操作：暂停、发提示、回复、白名单、模型热更新" : "只读模式");
    row("在线翻译", o && o.can_translate ? "已启用（讨论室可切换中文译文，结果缓存在 SQLite）" : "未启用（零额外 token 消耗；启动时加 -ui-translate 或配置 BLACKLANCE_TRANSLATE_* 开启）");
    const switches = o && o.switches ? Object.keys(o.switches) : [];
    if (switches.length) {
      switches.sort();
      const on = switches.filter((x) => o.switches[x]);
      const off = switches.filter((x) => !o.switches[x]);
      row("开关", (on.length ? "开：" + on.join("、") : "没有开着的") + (off.length ? "；关：" + off.join("、") : ""));
    }
    rangePage.intoSettings(dl, row);
    readCard.appendChild(dl);
    section("engine", "引擎状态", readCard);
    select(sections.some((item) => item.key === settingsTab) ? settingsTab : "appearance");
  }

  return { overview, challenges, logs, settings };
};
