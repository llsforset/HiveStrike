/* HiveStrike 管理页面。无构建步骤、无依赖：页面由引擎自己提供，所有
   脚本和样式都来自引擎所在的源。
   安全：来自题目、模型或别的 agent 的文字一律用 textContent 放进页面，
   从不作为标记写入；JSON 里的 "<" 已被引擎转义。 */
(function () {
  "use strict";

  // ------------------------------------------------------------ 小工具
  const $ = (sel) => document.querySelector(sel);
  // 第四个参数是副文字：标题后面淡色的那半句，或空框里的第二行。样式早就为它
  // 留了位置（.card-title .muted、h2.section .muted、.empty b），这里把它放进去。
  const el = (tag, cls, text, sub) => {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    const empty = cls && /(^|\s)empty(\s|$)/.test(cls);
    if (text != null) e.textContent = empty ? "" : text;
    if (empty && text != null) e.appendChild(document.createElement("b")).textContent = text;
    if (sub != null) e.appendChild(el("span", empty ? null : "muted", sub));
    return e;
  };
  const svgEl = (tag, attrs) => {
    const e = document.createElementNS("http://www.w3.org/2000/svg", tag);
    for (const k in attrs) e.setAttribute(k, attrs[k]);
    return e;
  };
  const num = (n) => (n == null ? "—" : Number(n).toLocaleString("en-US"));
  const compact = (n) => {
    n = Number(n);
    if (!isFinite(n)) return "—";
    if (Math.abs(n) >= 1e6) return (n / 1e6).toFixed(n >= 1e7 ? 0 : 1) + "M";
    if (Math.abs(n) >= 1e4) return (n / 1e3).toFixed(0) + "K";
    return num(n);
  };
  const clock = (unix) => {
    if (!unix) return "";
    const d = new Date(unix * 1000);
    return String(d.getHours()).padStart(2, "0") + ":" + String(d.getMinutes()).padStart(2, "0") + ":" + String(d.getSeconds()).padStart(2, "0");
  };
  const howLong = (sec) => {
    sec = Math.max(0, Math.round(sec || 0));
    if (sec < 60) return sec + " 秒";
    if (sec < 3600) return Math.floor(sec / 60) + " 分 " + (sec % 60) + " 秒";
    return Math.floor(sec / 3600) + " 小时 " + Math.floor((sec % 3600) / 60) + " 分";
  };
  // 一段文字压成一行，去掉引擎给模型输出包的信封。
  const flat = (text, max) => {
    const bare = String(text == null ? "" : text)
      .replace(/<\/?untrusted_output[^>]*>/g, " ")
      .replace(/\[exit_code: ?-?\d+\]/g, " ");
    const s = bare.replace(/<[^>]*>/g, " ").replace(/\s+/g, " ").trim();
    return s.length > max ? s.slice(0, max - 1) + "…" : s;
  };
  // 一条命令的原文：引擎把它包在 JSON 里（{"command": …}），那层包装不是模型写的。
  const command = (args) => {
    try { const a = JSON.parse(args); return typeof a.command === "string" ? a.command : args; } catch (e) { return args; }
  };

  // ------------------------------------------------------------ 中文名
  const ROLE = { scout: "侦察蜂", blitz: "突击蜂", exploit: "利用蜂", neuro_sym: "神经符号蜂", psych_redteam: "心理红队蜂", pivot: "跳板蜂" };
  const TIER = { fast: "快速档", code: "代码档", reason: "推理档" };
  const STATUS = { pending: "未开始", scouting: "侦察中", blitz: "突击中", swarm: "蜂群中", parked: "已挂起", solved: "已解出" };
  const DIFF = { unknown: "未定级", easy: "简单", medium: "中等", hard: "困难" };
  const TRACK = { unknown: "未分类", web: "Web", source_audit: "源码审计", binary_pwn: "二进制", social_sim: "社会工程", ai_agent: "AI 智能体", intranet: "内网", full_chain: "全链路" };
  const FACT_KIND = { service: "服务", endpoint: "端点", cred: "凭据", vuln: "漏洞", loot: "战利品", origin: "起点", note: "备注", config: "配置", verification: "核实" };
  const SIG_KIND = { attack_surface: "攻击面", vuln_lead: "漏洞线索", credential: "凭据", shell_session: "会话", internal_net: "内网", binary_sample: "二进制样本", source_repo: "源码仓库", ai_agent_target: "AI 目标", bounty: "悬赏", human_hint: "人工提示" };
  const NODE = { target: "目标", bee: "工蜂", fact: "事实", signal: "线索", dead: "死路", flag: "Flag", chat: "讨论" };
  const EDGE = { launched: "打这道题时第一个出发", wrote: "写下", observer: "Observer 以它的名义记下", evidence: "它的工具调用产出了这条记录的证据", read: "出发时读到了", claimed: "认领", captured: "拿到 Flag", based_on: "基于", replies: "回答" };
  const MSG_KIND = { finding: "发现", help: "求助", reply: "回复", plan: "分工", note: "运营者", system: "系统" };
  const OUTCOME = { completed: "正常结束", concluded: "得出结论", cancelled: "被打断", failed: "出错", panic: "崩溃", timeout: "超时", forbidden: "用了被禁的手法，被引擎终止" };
  const HELP = { open: "待回应", answered: "已回应", closed: "已收下" };
  // 观察器对一只蜂做了什么：放着不管、纠偏、替它向讨论室求助、停下它。
  const LOOK = { ok: "放着不管", steer: "纠偏", ask: "替它向讨论室求助", kill: "停下这只蜂" };

  // ------------------------------------------------------------ 状态
  const state = {
    view: "overview",          // 当前页面
    challenge: null,           // 题目详情页里的题
    room: "global",           // 讨论室页里的房间
    tab: "graph",             // 题目详情的标签页
    overview: null,
    range: null,             // 靶场的读数；没有靶场的引擎是一条空读数
    challenges: [],
    detail: null,
    graph: null,
    rooms: [],
    logs: [],
    help: [],
    busy: false,
  };

  // ------------------------------------------------------------ 口令框
  // 引擎为页面设了口令时，每一次请求都带上它；口令只在 gate.js 的内存里。
  const gate = window.makeGate({ $ });

  // 使用者交出口令：页面记住它，收起口令框，重新取数。口令不对的话，
  // 下一次轮询会再得到 401，口令框带着错误提示回来。
  function unlock() {
    const input = $("#gate-password");
    const value = input ? input.value : "";
    if (!value) return;
    gate.take(value);
    gate.hide();
    schedule();
  }

  // ------------------------------------------------------------ 取数
  async function getJSON(path) {
    const res = await fetch(path, { cache: "no-store", credentials: "same-origin", headers: gate.headers() });
    if (!res.ok) {
      const err = new Error(gate.asks(res.status) ? "引擎要这一页的口令" : "引擎回答 " + res.status);
      err.status = res.status;
      throw err;
    }
    return res.json();
  }
  async function postJSON(path, body) {
    const res = await fetch(path, {
      method: "POST", cache: "no-store", credentials: "same-origin",
      // 请求头合并：控制请求要说明自己是 JSON，口令头也在。
      headers: Object.assign({ "Content-Type": "application/json" }, gate.headers()),
      body: JSON.stringify(body || {}),
    });
    let data = null;
    try { data = await res.json(); } catch (e) { /* 没有内容 */ }
    if (!res.ok) {
      const err = new Error((data && data.reason) || "引擎回答 " + res.status);
      err.status = res.status;
      throw err;
    }
    return data;
  }

  // ------------------------------------------------------------ 轮询
  // 各页面只取自己要的数据；切页时上一轮未完成的请求作废。
  let pollTimer = null;
  let pollSeq = 0;
  function stopPolling() {
    if (pollTimer) clearTimeout(pollTimer);
    pollTimer = null;
    pollSeq++;
  }
  // pollOnce 取一轮数据。它回答 false 时页面在等口令：这一轮没有取到
  // 数据，调用它的不要排下一轮，等使用者交出口令。
  async function pollOnce(seq) {
    try {
      const v = state.view;
      if (v === "overview") {
        state.overview = await getJSON("/api/overview");
        state.challenges = await getJSON("/api/challenges");
        state.range = await getJSON("/api/range");
      } else if (v === "challenges") {
        state.challenges = await getJSON("/api/challenges");
        state.overview = await getJSON("/api/overview");
        state.range = await getJSON("/api/range");
      } else if (v === "graph") {
        state.graph = await getJSON("/api/graph");
        state.challenges = await getJSON("/api/challenges");
      } else if (v === "rooms") {
        state.rooms = await getJSON("/api/rooms");
        state.roomData = await getJSON("/api/rooms/" + encodeURIComponent(state.room));
        state.help = await getJSON("/api/help");
      } else if (v === "logs") {
        state.logs = await getJSON("/api/logs");
      } else if (v === "settings") {
        state.overview = await getJSON("/api/overview");
        state.range = await getJSON("/api/range");
      } else if (v === "challenge" && state.challenge) {
        state.detail = await getJSON("/api/challenges/" + encodeURIComponent(state.challenge));
        state.overview = await getJSON("/api/overview");
        state.range = await getJSON("/api/range");
      }
      if (seq !== pollSeq) return;
      waitingForPassword = false;
      setOnline(true);
    } catch (e) {
      if (seq !== pollSeq) return;
      // 引擎在要口令：再问多少次也是 401，所以不再重试，等使用者输入。
      if (gate.asks(e && e.status)) {
        // 口令在手的 401 是它被拒了；没有口令的 401 是第一次问。
        gate.show(gate.held());
        waitingForPassword = true;
        setOnline(false);
        return false;
      }
      setOnline(false, e);
    }
    return true;
  }
  // 总览每轮都要的题目列表与求助数，给侧栏的角标用。
  async function pollBadges(seq) {
    try {
      const o = await getJSON("/api/overview");
      if (seq !== pollSeq) return;
      paintBadges(o);
    } catch (e) { /* 页面自己会说 */ }
  }
  function schedule() {
    stopPolling();
    const seq = pollSeq;
    const tick = async () => {
      const online = await pollOnce(seq);
      if (!online) return;
      if (state.view !== "overview") await pollBadges(seq);
      if (seq !== pollSeq) return;
      paint();
      pollTimer = setTimeout(tick, state.view === "logs" ? 1500 : 2500);
    };
    tick();
  }

  // waitingForPassword is on while the page shows the box that asks for the
  // password: the engine is not out of reach, and nothing is being retried.
  let waitingForPassword = false;
  function setOnline(ok, err) {
    const note = $("#poll-note");
    const dot = $("#engine-dot");
    const engine = $("#engine-chip");
    if (ok) {
      note.textContent = "已连接 " + clock(Date.now() / 1000) + " 更新";
      note.classList.remove("bad");
      dot.classList.remove("warn");
    } else {
      note.textContent = waitingForPassword ? "等待输入口令" : "连不上引擎（" + (err && err.message ? err.message : "未知原因") + "），重试中…";
      note.classList.add("bad");
      dot.classList.add("warn");
      engine.classList.remove("live");
      $("#engine-word").textContent = "引擎连不上";
    }
  }

  // ------------------------------------------------------------ 侧栏与顶栏
  const VIEWS = {
    overview: { title: "总览", crumb: "总览" },
    challenges: { title: "题目", crumb: "题目" },
    graph: { title: "线索图", crumb: "线索图" },
    rooms: { title: "讨论室", crumb: "讨论室" },
    logs: { title: "日志", crumb: "日志" },
    settings: { title: "运行设置", crumb: "运行设置" },
    challenge: { title: "题目", crumb: "题目" },
  };

  function paintBadges(o) {
    const set = (id, text, show) => {
      const b = $(id);
      if (!b) return;
      b.textContent = text || "";
      b.hidden = !show;
    };
    const unsolved = o.challenges - o.challenges_solved;
    set("#nav-unsolved", String(unsolved), unsolved > 0);
    set("#nav-help", String(o.help_open), o.help_open > 0);
  }

  function paintChrome(o) {
    const dot = $("#engine-dot");
    const engine = $("#engine-chip");
    const word = $("#engine-word");
    if (!o) return;
    if (o.queen === "paused") {
      dot.className = "engine-dot idle";
      engine.classList.remove("live");
      word.textContent = "蜂后已暂停";
    } else if (o.bees_active > 0) {
      dot.className = "engine-dot ok";
      engine.classList.add("live");
      word.textContent = "蜂群工作中 · " + o.bees_active + " 只在飞";
    } else {
      dot.className = "engine-dot";
      engine.classList.remove("live");
      word.textContent = "蜂群待命";
    }
    const pause = $("#pause-btn");
    if (o.can_control === false) { pause.hidden = true; return; }
    pause.hidden = false;
    pause.textContent = o.queen === "paused" ? "恢复蜂后" : "暂停蜂后";
  }

  // ------------------------------------------------------------ 路由
  function parseHash() {
    const h = location.hash.replace(/^#/, "");
    const [path, arg] = h.split("/");
    switch (path) {
      case "challenges": return { view: "challenges" };
      case "challenge": return { view: "challenge", challenge: arg ? decodeURIComponent(arg) : null };
      case "graph": return { view: "graph" };
      case "rooms": return { view: "rooms", room: arg || "global" };
      case "logs": return { view: "logs" };
      case "settings": return { view: "settings" };
      default: return { view: "overview" };
    }
  }
  function go(hash) { location.hash = hash; }
  function navigate() {
    const target = parseHash();
    const changed = target.view !== state.view || target.challenge !== state.challenge || target.room !== state.room;
    if (!changed) return;
    state.view = target.view;
    if (target.challenge !== undefined) state.challenge = target.challenge;
    if (target.room !== undefined) state.room = target.room;
    state.detail = null;
    state.tab = "graph";
    paintNav();
    for (const section of document.querySelectorAll(".view")) section.hidden = section.id !== "view-" + (state.view === "challenge" ? "challenges" : state.view);
    $("#crumb").textContent = (VIEWS[state.view] || {}).crumb || "";
    schedule();
  }
  function paintNav() {
    const active = state.view;
    for (const a of document.querySelectorAll(".nav-item")) {
      a.classList.toggle("active", a.dataset.view === active);
    }
  }

  // ------------------------------------------------------------ 绘制
  function paint() {
    const v = state.view;
    if (v === "overview") paintOverview($("#view-overview"));
    else if (v === "challenges") paintChallenges($("#view-challenges"));
    else if (v === "challenge") paintChallenge($("#view-challenges"));
    else if (v === "graph") paintGraphPage($("#view-graph"));
    else if (v === "rooms") paintRooms($("#view-rooms"));
    else if (v === "logs") paintLogs($("#view-logs"));
    else if (v === "settings") paintSettings($("#view-settings"));
    if (state.overview) { paintChrome(state.overview); paintBadges(state.overview); }
  }

  // ------------------------------------------------------------ 接上各页面
  // 各页面的绘制函数；下面三个脚本文件里定义，在这里接上。
  let paintOverview, paintChallenges, paintChallenge, paintGraphPage, paintRooms, paintLogs, paintSettings;
  // 页面的绘制分在三个文件里：pages.js（总览、题目、日志、设置）、
  // graph.js（线索图）、detail.js（题目详情、讨论室）。每个文件自带
  // 语法检查，这里只把它们接起来。
  const shared = { state, $, el, svgEl, num, compact, clock, howLong, flat, command, getJSON, postJSON, go, schedule, paint,
    ROLE, TIER, STATUS, DIFF, TRACK, FACT_KIND, SIG_KIND, NODE, EDGE, MSG_KIND, OUTCOME, HELP, LOOK };
  const rangePage = window.makeRangePage(shared);
  const base = window.makeBasePages(Object.assign({}, shared, { rangePage }));
  const graphPage = window.makeGraphPage(shared);
  const detail = window.makeDetailPages(Object.assign({}, shared, { graphPage }));
  paintOverview = base.overview;
  paintChallenges = base.challenges;
  paintChallenge = detail.challenge;
  paintGraphPage = graphPage.page;
  paintRooms = detail.rooms;
  paintLogs = base.logs;
  paintSettings = base.settings;

  // ------------------------------------------------------------ 顶栏的操作
  $("#pause-btn").addEventListener("click", async () => {
    const btn = $("#pause-btn");
    btn.disabled = true;
    try {
      const held = state.overview && state.overview.queen === "paused";
      await postJSON(held ? "/api/control/release" : "/api/control/hold", {});
      await pollOnce(pollSeq);
      paint();
    } catch (e) {
      if (gate.asks(e && e.status)) {
        // 页面手里的口令引擎不再认了：问过口令再由使用者重按。
        gate.show(true);
        waitingForPassword = true;
        setOnline(false);
        return;
      }
      setOnline(false, e);
      toast(e.message, true);
    } finally {
      btn.disabled = false;
    }
  });
  // 一句结果的话，说了就走。
  let toastTimer = null;
  function toast(text, bad) {
    const t = $("#toast");
    t.replaceChildren(el("span", null, text));
    t.classList.toggle("bad", !!bad);
    t.hidden = false;
    if (toastTimer) clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { t.hidden = true; }, bad ? 6000 : 3200);
  }

  // ------------------------------------------------------------ 主题与侧栏
  // 主题可以跟随系统（auto）或手动选（light / dark）；选择存在本地。
  const darkQuery = window.matchMedia("(prefers-color-scheme: dark)");
  function savedTheme() {
    try { return localStorage.getItem("hive-theme") || "auto"; } catch (e) { return "auto"; }
  }
  function applyTheme() {
    const saved = savedTheme();
    const theme = saved === "light" || saved === "dark" ? saved : (darkQuery.matches ? "dark" : "light");
    document.documentElement.dataset.theme = theme;
    document.documentElement.dataset.hiveTheme = saved;
    $("#theme-word").textContent = theme === "dark" ? "浅色" : "深色";
  }
  window.applyTheme = applyTheme;
  darkQuery.addEventListener("change", () => { if (savedTheme() === "auto") { applyTheme(); paint(); } });
  $("#theme-btn").addEventListener("click", () => {
    const dark = document.documentElement.dataset.theme === "dark";
    try { localStorage.setItem("hive-theme", dark ? "light" : "dark"); } catch (e) { /* 不许存：只对这次有效 */ }
    applyTheme();
    paint();
  });

  function initLayout() {
    let collapsed = false;
    try { collapsed = localStorage.getItem("hive-collapsed") === "1"; } catch (e) { /* 同上 */ }
    const shell = document.querySelector(".shell");
    // 窄屏（900px 及以下）侧栏不占位置，按钮把它展开成一层浮在内容上；宽屏按钮是收起/展开。
    const narrow = () => window.matchMedia("(max-width: 900px)").matches;
    const setCollapsed = (on) => {
      shell.classList.toggle("collapsed", on);
      try { localStorage.setItem("hive-collapsed", on ? "1" : "0"); } catch (e) { /* 同上 */ }
    };
    const setExpanded = (on) => shell.classList.toggle("expanded", on);
    setCollapsed(collapsed);
    if (narrow()) setExpanded(false);
    $("#menu-btn").addEventListener("click", () => {
      if (narrow()) setExpanded(!shell.classList.contains("expanded"));
      else setCollapsed(!shell.classList.contains("collapsed"));
    });
    // 浮层展开时，页面盖着一层遮罩（.shell.expanded::after）。点遮罩只收起浮层：
    // 遮罩自己接住这一下，下面的按钮不会被它带到。
    document.addEventListener("click", (ev) => {
      if (!shell.classList.contains("expanded")) return;
      if (ev.target === shell) setExpanded(false);
    }, true);
    // 选了一页就收起浮层。
    for (const item of document.querySelectorAll(".nav-item")) item.addEventListener("click", () => setExpanded(false));
    // 窗口变宽或变窄跨过 900px 时，另一种状态不留下：宽屏不保留浮层，窄屏不保留收起。
    window.matchMedia("(max-width: 900px)").addEventListener("change", (ev) => {
      if (!ev.matches) setExpanded(false);
    });
  }

  window.addEventListener("hashchange", navigate);
  // 口令框的提交。表单的 target 不写在标记里，由这里接上。
  $("#gate-form").addEventListener("submit", (event) => {
    event.preventDefault();
    unlock();
  });
  applyTheme();
  initLayout();
  navigate();
})();
