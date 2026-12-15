/* 总览、题目列表、日志、运行设置四个页面。app.js 提供小工具和状态。 */
window.makeBasePages = function (k) {
  "use strict";
  const { state, $, el, svgEl, num, compact, clock, howLong, ROLE, STATUS, DIFF, TRACK, TIER, rangePage } = k;

  // 靶场上的一道题：几面 Flag 拿了几面，目标开着没有。靶场不数 Flag 的题不显示计数。
  function flagCount(c) {
    if (!c.flags) return "";
    return c.flags_taken + " / " + c.flags + " 面";
  }
  // 题目的目标在靶场上的状态；只有还在排队的题值得单独说一声。
  const TARGET_WORD = { waiting: "目标排队中", pending: "目标启动中", stop_pending: "目标关闭中" };

  // ------------------------------------------------------------ 构件
  function chip(text, cls) { return el("span", "chip" + (cls ? " " + cls : ""), text); }
  // 状态不单靠颜色：每个状态有自己的符号和文字。
  function statusChip(status) {
    const c = chip(STATUS[status] || status);
    const icon = { solved: "check", parked: "pause", pending: "circle" }[status] || "play";
    const svg = svgEl("svg", { viewBox: "0 0 20 20", "aria-hidden": "true" });
    const p = svgEl("path", { d: { check: "M4 10.5 8 14.5 16 5.5", pause: "M7 5v10M13 5v10", circle: "M10 5.5a4.5 4.5 0 1 0 0 9a4.5 4.5 0 1 0 0-9z", play: "M7.5 5.5 14.5 10 7.5 14.5z" }[icon] });
    if (icon === "play") p.style.fill = "currentColor";
    svg.appendChild(p);
    c.prepend(svg);
    c.classList.add(status === "solved" ? "solved" : status === "parked" ? "idle" : "going");
    return c;
  }
  function tile(label, value, sub, mark) {
    const box = el("div", "card tile");
    box.appendChild(el("div", "tile-label", label));
    box.appendChild(el("div", "tile-value", value));
    if (sub) box.appendChild(el("div", "tile-sub", sub));
    if (mark) {
      const m = svgEl("svg", { class: "tile-mark", viewBox: "0 0 32 32", "aria-hidden": "true" });
      m.appendChild(svgEl("path", { d: "M16 2 28.1 9v14L16 30 3.9 23V9z" }));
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
      const t = el("div", "card-title", title);
      if (sub) t.appendChild(el("span", "muted", sub));
      c.appendChild(t);
    }
    return c;
  }
  // 一条量条：一道题或一批题的进度，不靠颜色单独表达。
  function meter(done, total) {
    const m = el("div", "meter");
    const fill = el("i", done >= total && total > 0 ? "done" : "");
    fill.style.width = (total > 0 ? Math.round(done / total * 100) : 0) + "%";
    m.appendChild(fill);
    return m;
  }

  // ------------------------------------------------------------ 总览
  function overview(root) {
    const o = state.overview;
    root.replaceChildren();
    if (!o) { root.appendChild(emptyCard("还没有数据", "等引擎回答一次。")); return; }
    // 标题下的一句说出在对阵什么。靶场有自己的名字时用它：引擎把不是内置靶场的靶场
    // 一律叫做 arena，这一句要对使用者说出是哪一个。内置靶场没有靶场读数，用引擎的话。
    const against = rangePage.name() || o.mode;
    const head = pageHead("蜂群总览", against ? "对阵：" + against + " · 已运行 " + howLong(o.now - o.started) : "");
    if (o.help_open > 0) head.appendChild(el("span", "chip stuck", "有 " + o.help_open + " 条求助待回应"));
    root.appendChild(head);

    // 主数字是已解出的题；其余是并排的读数。
    const kpis = el("div", "grid kpis");
    const hero = el("div", "card tile hero");
    hero.appendChild(el("div", "tile-label", "已解出"));
    hero.appendChild(el("div", "hero-value", o.challenges_solved + " / " + o.challenges));
    hero.appendChild(meter(o.challenges_solved, o.challenges));
    hero.appendChild(el("div", "tile-sub", o.challenges - o.challenges_solved + " 道还没解出"));
    kpis.appendChild(hero);
    kpis.appendChild(tile("在飞的工蜂", String(o.bees_active), "已结束 " + o.bees_done + " 只", true));
    kpis.appendChild(tile("已用 token", compact(o.tokens), "推理档 " + compact(o.tokens_by_tier.reason) + " · 代码档 " + compact(o.tokens_by_tier.code)));
    kpis.appendChild(tile("蜂后", o.queen === "paused" ? "已暂停" : "在调度", o.queen === "paused" ? "不再派蜂，在飞的蜂跑完为止" : "每一步都有阶段判断"));
    root.appendChild(kpis);

    // 靶场：靶场自己开关目标时，或者按目标计数时（渗透测试），才有这一张卡。
    // 内置靶场没有可读的进度，所以没有这张卡。
    if (state.range && (state.range.lifecycle || state.range.goals)) root.appendChild(rangePage.rangeCard(o, state.range));

    const two = el("div", "grid two");
    // 按状态的题目数：排行横条，一种颜色。
    const byStatus = card("题目状态", "共 " + o.challenges + " 道");
    const order = ["solved", "swarm", "blitz", "scouting", "parked", "pending"];
    const bars = el("div", "bars card-pad");
    const most = Math.max(1, ...order.map((s) => o.by_status[s] || 0));
    for (const s of order) {
      const n = o.by_status[s] || 0;
      if (!n) continue;
      const row = el("div", "bar-row");
      row.appendChild(el("span", "name", STATUS[s] || s));
      const track = el("div", "bar-track");
      const fill = el("i", s === "solved" ? "solved" : "");
      fill.style.width = Math.round(n / most * 100) + "%";
      track.appendChild(fill);
      row.appendChild(track);
      row.appendChild(el("span", "num", String(n)));
      bars.appendChild(row);
    }
    byStatus.appendChild(bars);
    two.appendChild(byStatus);

    // 按赛道的进度：已解出 / 总数。
    // 各赛道：一条赛道一道题时，条就是一条量条（已解出的部分实心）；
    // 题多的赛道，条更长，所以读的是「这条赛道解出了多少」而不是赛道之间比长短。
    const byTrack = card("各赛道", "已解出 / 题数");
    const list = el("div", "bars card-pad");
    for (const track of Object.keys(TRACK)) {
      const total = o.by_track[track] || 0;
      if (!total) continue;
      const solved = state.challenges.filter((c) => c.track === track && c.solved).length;
      const row = el("div", "bar-row");
      row.appendChild(el("span", "name", TRACK[track]));
      // 一条里两种状态：解出的（绿）和没解出的（琥珀），中间留 2px 的缝。
      const trackBar = el("div", "bar-track");
      const done = el("i", "solved");
      done.style.width = "calc(" + Math.round(solved / total * 100) + "% - " + (solved && solved < total ? 1 : 0) + "px)";
      const rest = el("i", "");
      rest.style.width = Math.round((total - solved) / total * 100) + "%";
      trackBar.appendChild(done);
      trackBar.appendChild(rest);
      row.appendChild(trackBar);
      row.appendChild(el("span", "num", solved + " / " + total));
      list.appendChild(row);
    }
    byTrack.appendChild(list);
    two.appendChild(byTrack);
    root.appendChild(two);

    // 讨论室与最近的题目。
    const two2 = el("div", "grid two");
    const rooms = card("讨论室", "每条题一个，加一个全场");
    const names = Object.keys(o.rooms || {}).sort((a, b) => (a === "global" ? -1 : 0) - (b === "global" ? 1 : 0));
    if (!names.length) {
      rooms.appendChild(el("p", "muted pad", "还没有工蜂说过话。"));
    } else {
      const roomList = el("div", "list");
      for (const name of names) {
        const a = el("a", "mini-row two");
        a.href = "#rooms/" + encodeURIComponent(name);
        const words = el("div", "mini-words");
        const title = state.challenges.find((c) => c.id === name);
        words.appendChild(el("div", "title", name === "global" ? "全场讨论" : (title ? title.title : name)));
        words.appendChild(el("div", "sub", name === "global" ? "通用提示，所有工蜂都读" : name));
        a.appendChild(words);
        a.appendChild(el("span", "mini-time", o.rooms[name] + " 条"));
        roomList.appendChild(a);
      }
      rooms.appendChild(roomList);
    }
    two2.appendChild(rooms);

    const chals = card("题目", "未解出的在前");
    if (!state.challenges.length) {
      chals.appendChild(el("p", "muted pad", "黑板上没有题目。"));
    } else {
      const chalList = el("div", "list");
      const sorted = state.challenges.slice().sort((x, y) => (x.solved - y.solved) || (y.status === "swarm") - (x.status === "swarm") || (y.active_sec || 0) - (x.active_sec || 0));
      for (const c of sorted.slice(0, 8)) {
        const a = el("a", "mini-row");
        a.href = "#challenge/" + encodeURIComponent(c.id);
        const words = el("div", "mini-words");
        words.appendChild(el("div", "title", c.title || c.id));
        words.appendChild(el("div", "sub", (TRACK[c.track] || c.track) + " · " + (DIFF[c.difficulty] || c.difficulty) + " · " + c.points + " 分" + (flagCount(c) ? " · " + flagCount(c) : "")));
        a.appendChild(words);
        a.appendChild(statusChip(c.status));
        // 已解出的题不再计时，读数留给还在进行的题；在排队的题说它在排队。
        const queued = TARGET_WORD[c.range_state] && c.status !== "solved";
        a.appendChild(el("span", "mini-time", queued ? TARGET_WORD[c.range_state] : c.solved ? "" : c.active_sec ? howLong(c.active_sec) : "未开始"));
        chalList.appendChild(a);
      }
      chals.appendChild(chalList);
    }
    two2.appendChild(chals);
    root.appendChild(two2);
  }

  // ------------------------------------------------------------ 题目列表
  function challenges(root) {
    root.replaceChildren();
    const head = pageHead("题目", "点一道看它的线索图、讨论室和每一只工蜂。");
    root.appendChild(head);
    const bar = el("div", "filter-row");
    const input = el("input");
    input.type = "text";
    input.placeholder = "按标题、编号或入口筛选";
    const select = el("select");
    for (const s of ["", "pending", "scouting", "blitz", "swarm", "parked", "solved"]) {
      const opt = el("option", null, s ? STATUS[s] : "全部状态");
      opt.value = s;
      select.appendChild(opt);
    }
    const query = { text: "", status: "" };
    const list = el("div", "card list");
    const draw = () => {
      list.replaceChildren();
      const needle = query.text.trim().toLowerCase();
      const rows = state.challenges.filter((c) =>
        (!query.status || c.status === query.status) &&
        (!needle || (c.title || "").toLowerCase().includes(needle) || c.id.toLowerCase().includes(needle) || (c.endpoints || []).some((e) => e.toLowerCase().includes(needle))));
      if (!rows.length) list.appendChild(emptyCard("没有符合条件的题目", ""));
      for (const c of rows) {
        const a = el("a", "chal-row");
        a.href = "#challenge/" + encodeURIComponent(c.id);
        const words = el("div");
        words.appendChild(el("div", "title", c.title || c.id));
        const entry = (c.endpoints || [])[0];
        words.appendChild(el("div", "sub", c.id + " · " + (TRACK[c.track] || c.track) + " · " + (DIFF[c.difficulty] || c.difficulty) + (entry ? " · " + entry : "")));
        a.appendChild(words);
        a.appendChild(statusChip(c.status));
        // 多面 Flag 的题：状态只说拿到过一面，这里说拿到了几面。目标在排队的题也标出来。
        if (flagCount(c) || (TARGET_WORD[c.range_state] && c.status !== "solved")) {
          // 标记放在题目那一格里、副标题的下面，行还是四列。
          const marks = el("div", "row-marks");
          if (flagCount(c)) marks.appendChild(el("span", "chip chip-ink", flagCount(c)));
          if (TARGET_WORD[c.range_state] && c.status !== "solved") marks.appendChild(el("span", "chip", TARGET_WORD[c.range_state]));
          words.appendChild(marks);
        }
        a.appendChild(el("div", "tokens", c.solved ? "已解出" : c.active_sec ? "已投入 " + howLong(c.active_sec) : "未开始"));
        a.appendChild(el("div", "tokens", c.points + " 分"));
        list.appendChild(a);
      }
    };
    input.addEventListener("input", () => { query.text = input.value; draw(); });
    select.addEventListener("change", () => { query.status = select.value; draw(); });
    bar.appendChild(input);
    bar.appendChild(select);
    root.appendChild(bar);
    root.appendChild(list);
    draw();
  }

  // ------------------------------------------------------------ 日志
  const FLAG_LINE = /^\[flag\]|accepted chal=/;
  const WARN_LINE = /panic|guard\] refused|error|failed|could not|WARNING/i;
  function logs(root) {
    root.replaceChildren();
    const lines = state.logs || [];
    const head = pageHead("日志", "引擎最近的 " + lines.length + " 行，最新的在最下面。");
    const wrap = el("div", "log-box");
    wrap.setAttribute("role", "log");
    wrap.setAttribute("aria-live", "polite");
    wrap.setAttribute("aria-label", "引擎日志");
    const atBottom = wrap.scrollHeight - wrap.scrollTop - wrap.clientHeight < 40;
    for (const line of lines) {
      const row = el("div", "log-line" + (FLAG_LINE.test(line.text) ? " flag" : WARN_LINE.test(line.text) ? " warn" : ""));
      row.appendChild(el("span", "t", line.at));
      row.appendChild(el("span", "text", line.text));
      wrap.appendChild(row);
    }
    if (!lines.length) wrap.appendChild(el("div", "log-line muted", "还没有日志。"));
    root.appendChild(head);
    root.appendChild(wrap);
    wrap.scrollTop = atBottom ? wrap.scrollHeight : wrap.scrollTop;
  }

  // ------------------------------------------------------------ 运行设置
  // 这一页只放页面的设置和引擎此刻的读数。引擎自己的配置在它的 YAML
  // 里，不在页面上改：改了也要重启才作数，而且文件里可能有令牌。
  function settings(root) {
    root.replaceChildren();
    const o = state.overview;
    root.appendChild(pageHead("运行设置", "这里只放页面自己的设置和引擎此刻的读数。引擎的配置在它的 YAML 里，不在页面上改。"));
    const pageCard = card("页面");
    pageCard.classList.add("settings-card");
    // 主题：跟随系统，或者手动选。
    const themeRow = el("div", "setting-row");
    const words = el("div");
    words.appendChild(el("div", "name", "深浅色"));
    words.appendChild(el("div", "why", "跟随系统，或者手动选一个。"));
    themeRow.appendChild(words);
    const group = el("div", "btn-row");
    const current = document.documentElement.dataset.theme;
    for (const [name, theme] of [["跟随系统", "auto"], ["浅色", "light"], ["深色", "dark"]]) {
      const btn = el("button", "btn btn-small" + ((document.documentElement.dataset.hiveTheme || "auto") === theme ? " btn-solid" : ""), name);
      btn.type = "button";
      btn.addEventListener("click", () => {
        try { localStorage.setItem("hive-theme", theme); } catch (e) { /* 不许存就只在这次有效 */ }
        window.applyTheme();
        settings(root);
      });
      group.appendChild(btn);
    }
    themeRow.appendChild(group);
    pageCard.appendChild(themeRow);
    root.appendChild(pageCard);

    // 引擎此刻的读数：每项名字和值，值都是文字。
    const readCard = card("引擎", "每几秒读一次");
    readCard.classList.add("settings-card");
    const dl = el("dl", "kv card-pad");
    const row = (name, value) => { dl.appendChild(el("dt", null, name)); dl.appendChild(el("dd", null, value)); };
    row("对阵", o ? (o.mode || "—") : "—");
    row("蜂后", o ? (o.queen === "paused" ? "已暂停，不派蜂" : "在调度") : "—");
    row("已运行", o ? howLong(o.now - o.started) : "—");
    row("题目", o ? o.challenges + " 道，已解出 " + o.challenges_solved + " 道" : "—");
    row("工蜂", o ? o.bees_active + " 只在飞，已结束 " + o.bees_done + " 只" : "—");
    row("token", o ? num(o.tokens) + "（推理档 " + num(o.tokens_by_tier.reason) + " · 代码档 " + num(o.tokens_by_tier.code) + " · 快速档 " + num(o.tokens_by_tier.fast) + "）" : "—");
    row("这一页", o && o.can_control ? "可以操作引擎：暂停蜂后、发提示、重新派蜂" : "只能查看");
    // 蜂群带着哪些开关在跑。名字和 HIVESTRIKE_DISABLE 里的一样，关着的写明。
    const switches = o && o.switches ? Object.keys(o.switches) : [];
    if (switches.length) {
      switches.sort();
      const on = switches.filter((k) => o.switches[k]);
      const off = switches.filter((k) => !o.switches[k]);
      row("开关", (on.length ? "开：" + on.join("、") : "没有开着的") + (off.length ? "；关：" + off.join("、") : ""));
    }
    rangePage.intoSettings(dl, row);
    readCard.appendChild(dl);
    root.appendChild(readCard);
  }

  return { overview, challenges, logs, settings };
};
