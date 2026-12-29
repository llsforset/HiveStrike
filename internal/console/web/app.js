/* BLACKLANCE · BlackLance 战术控制台。
   无构建步骤、零外部依赖、严格同源 CSP：所有来自题目、模型或 agent 的文字
   一律经 textContent 写入，绝不使用 innerHTML。 */
(function () {
  "use strict";

  // ------------------------------------------------------------ 小工具
  const $ = (sel) => document.querySelector(sel);
  const el = (tag, cls, text, sub) => {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    const empty = cls && /(^|\s)empty(\s|$)/.test(cls);
    if (text != null) e.textContent = empty ? "" : String(text);
    if (empty && text != null) e.appendChild(document.createElement("b")).textContent = String(text);
    if (sub != null) e.appendChild(el("span", empty ? null : "muted", String(sub)));
    return e;
  };
  const svgEl = (tag, attrs) => {
    const e = document.createElementNS("http://www.w3.org/2000/svg", tag);
    for (const k in attrs) e.setAttribute(k, String(attrs[k]));
    return e;
  };
  const num = (n) => (n == null || !isFinite(Number(n)) ? "—" : Number(n).toLocaleString("en-US"));
  const compact = (n) => {
    n = Number(n);
    if (!isFinite(n)) return "—";
    if (Math.abs(n) >= 1e9) return (n / 1e9).toFixed(2) + "B";
    if (Math.abs(n) >= 1e6) return (n / 1e6).toFixed(Math.abs(n) >= 1e7 ? 1 : 2) + "M";
    if (Math.abs(n) >= 1e4) return (n / 1e3).toFixed(0) + "K";
    if (Math.abs(n) >= 1e3) return (n / 1e3).toFixed(1) + "K";
    return num(Math.round(n));
  };
  const money = (n) => {
    n = Number(n);
    if (!isFinite(n) || n === 0) return "$0.00";
    if (n < 0.01) return "$" + n.toFixed(4);
    return "$" + n.toFixed(2);
  };
  const clock = (unix) => {
    if (!unix) return "";
    const d = new Date(unix * 1000);
    return String(d.getHours()).padStart(2, "0") + ":" + String(d.getMinutes()).padStart(2, "0") + ":" + String(d.getSeconds()).padStart(2, "0");
  };
  const dateTime = (unix) => {
    if (!unix) return "—";
    const d = new Date(unix * 1000);
    return d.getFullYear() + "-" + String(d.getMonth() + 1).padStart(2, "0") + "-" + String(d.getDate()).padStart(2, "0") + " " + clock(unix);
  };
  const howLong = (sec) => {
    if (sec == null || !isFinite(Number(sec))) return "—";
    sec = Math.max(0, Math.round(Number(sec)));
    if (sec < 60) return sec + " 秒";
    if (sec < 3600) return Math.floor(sec / 60) + " 分 " + (sec % 60) + " 秒";
    return Math.floor(sec / 3600) + " 小时 " + Math.floor((sec % 3600) / 60) + " 分";
  };
  const flat = (text, max) => {
    const bare = String(text == null ? "" : text)
      .replace(/<\/?untrusted_output[^>]*>/g, " ")
      .replace(/\[exit_code: ?-?\d+\]/g, " ");
    const s = bare.replace(/<[^>]*>/g, " ").replace(/\s+/g, " ").trim();
    return s.length > max ? s.slice(0, max - 1) + "…" : s;
  };
  const command = (args) => {
    try { const a = JSON.parse(args); return typeof a.command === "string" ? a.command : args; } catch (e) { return args; }
  };
  const roleFromOperator = (id) => {
    const s = String(id || "");
    for (const r of ["neuro_sym", "psych_redteam", "striker", "verifier", "exploit", "pivot", "scout", "blitz"]) {
      if (s.includes("_" + r + "_") || s === r) return r;
    }
    return s.split("_")[1] || "";
  };

  // ------------------------------------------------------------ 中文名（保持单行与 2 空格缩进以兼容测试解析）
  const ROLE = { scout: "侦察手", blitz: "突击手", striker: "主攻手", exploit: "尖兵", neuro_sym: "解析手", psych_redteam: "影袭手", pivot: "渗透手", verifier: "复核手" };
  const ROLE_TAG = { scout: "RECON", blitz: "BLITZ", striker: "STRIKER", exploit: "VANGUARD", neuro_sym: "CIPHER", psych_redteam: "SPECTER", pivot: "GHOST", verifier: "VERIFY" };
  const TIER = { fast: "快速档", code: "代码档", reason: "推理档" };
  const STATUS = { pending: "未开始", scouting: "侦察中", blitz: "突击中", squad: "协同攻坚中", parked: "已挂起", solved: "已解出" };
  const DIFF = { unknown: "未定级", easy: "简单", medium: "中等", hard: "困难" };
  const TRACK = { unknown: "未分类", web: "Web", source_audit: "源码审计", binary_pwn: "二进制", social_sim: "社会工程", ai_agent: "AI 智能体", intranet: "内网", full_chain: "全链路" };
  const FACT_KIND = { service: "服务", endpoint: "端点", cred: "凭据", vuln: "漏洞", loot: "战利品", origin: "起点", note: "备注", config: "配置", verification: "核实" };
  const SIG_KIND = { attack_surface: "攻击面", vuln_lead: "漏洞线索", credential: "凭据", shell_session: "会话", internal_net: "内网", binary_sample: "二进制样本", source_repo: "源码仓库", ai_agent_target: "AI 目标", bounty: "悬赏", human_hint: "人工提示" };
  const NODE = { target: "目标", operator: "干员", fact: "事实", signal: "线索", dead: "死路", flag: "Flag", chat: "讨论" };
  const EDGE = { launched: "打这道题时第一个出发", wrote: "写下", observer: "Observer 以它的名义记下", evidence: "它的工具调用产出了这条记录的证据", read: "出发时读到了", claimed: "认领", captured: "拿到 Flag", based_on: "基于", replies: "回答" };
  const MSG_KIND = { finding: "发现", help: "求助", reply: "回复", plan: "分工", note: "运营者", system: "系统" };
  const OUTCOME = { completed: "正常结束", concluded: "得出结论", cancelled: "被打断", aborted: "异常中断", error: "出错", failed: "出错", panic: "崩溃", timeout: "超时", forbidden: "用了被禁的手法，被引擎终止" };
  const HELP = { open: "待回应", commander_noted: "指挥已记", answered: "已回应", closed: "已收下" };
  const LOOK = { ok: "放着不管", steer: "纠偏", ask: "替它向讨论室求助", kill: "终止该干员" };

  // ------------------------------------------------------------ 状态
  let savedLang = "en";
  try { savedLang = localStorage.getItem("lance-chat-lang") === "zh" ? "zh" : "en"; } catch (e) { /* 忽略 */ }

  const state = {
    view: "overview",
    challenge: null,
    room: "global",
    tab: "graph",
    overview: null,
    range: null,
    challenges: [],
    detail: null,
    graph: null,
    graphChallenge: null,
    graphReads: false,
    graphCalls: false,
    operatorCallsCache: {},
    rooms: [],
    roomData: null,
    logs: [],
    help: [],
    runs: [],
    currentRunID: "",
    runID: "",          // 遥测页选中的运行 ID（"" 表示自动选中当前/all）
    roomRunID: "",      // 讨论室选中的运行 ID（"" 表示实时）
    telemetry: null,
    allowlist: [],
    allowlistCanControl: false,
    models: [],
    modelsCanControl: false,
    chatAvailable: true,
    chatCanLaunch: true,
    chatReason: "",
    chatSessions: [],
    chatSessionID: "",
    chatDetail: null,
    missions: null,
    taskDeliverables: null,
    taskChecklist: null,
    maskConfig: null,
    maskCatalog: null,
    maskHits: [],
    egressAvailable: true,
    egressActive: null,
    egressServers: [],
    egressProfiles: [],
    egressCommandLists: [],
    translations: {},   // key -> zh string
    chatLang: savedLang,
    xlateUnavailable: "",
    busy: false,
  };

  // ------------------------------------------------------------ 口令框
  const gate = window.makeGate({ $ });
  function unlock() {
    const input = $("#gate-password");
    const value = input ? input.value : "";
    if (!value) return;
    gate.take(value);
    gate.hide();
    schedule();
  }

  // ------------------------------------------------------------ HTTP 请求
  async function getJSON(path) {
    const res = await fetch(path, { cache: "no-store", credentials: "same-origin", headers: gate.headers() });
    if (!res.ok) {
      const err = new Error(gate.asks(res.status) ? "引擎要这一页的口令" : "引擎回答 " + res.status);
      err.status = res.status;
      throw err;
    }
    return res.json();
  }
  async function getText(path) {
    const res = await fetch(path, { cache: "no-store", credentials: "same-origin", headers: gate.headers() });
    if (!res.ok) {
      const err = new Error(gate.asks(res.status) ? "引擎要这一页的口令" : "引擎回答 " + res.status);
      err.status = res.status;
      throw err;
    }
    return res.text();
  }
  async function sendJSON(method, path, body, extraOpts) {
    const opts = {
      method, cache: "no-store", credentials: "same-origin",
      headers: Object.assign({ "Content-Type": "application/json" }, gate.headers()),
    };
    if (body !== undefined) opts.body = JSON.stringify(body);
    if (extraOpts && extraOpts.signal) opts.signal = extraOpts.signal;
    const res = await fetch(path, opts);
    let data = null;
    try { data = await res.json(); } catch (e) { /* 空响应 */ }
    if (!res.ok) {
      const err = new Error((data && (data.reason || data.error)) || "引擎回答 " + res.status);
      err.status = res.status;
      throw err;
    }
    return data;
  }
  const postJSON = (path, body, opts) => sendJSON("POST", path, body || {}, opts);
  const putJSON = (path, body) => sendJSON("PUT", path, body || {});
  const deleteJSON = (path) => sendJSON("DELETE", path);

  // ------------------------------------------------------------ 按需加载 & 翻译
  async function loadGraphFor(chalID, reads, calls) {
    if (!chalID) return null;
    state.graphChallenge = chalID;
    state.graphReads = !!reads;
    state.graphCalls = !!calls;
    const url = "/api/challenges/" + encodeURIComponent(chalID) + "/graph?reads=" + (reads ? "1" : "0") + "&calls=" + (calls ? "1" : "0");
    const g = await getJSON(url);
    if (state.graphChallenge === chalID) {
      state.graph = g;
      // 合并已缓存的干员工具调用
      for (const b of (g.operators || [])) {
        if ((!b.calls || !b.calls.length) && state.operatorCallsCache[b.id]) b.calls = state.operatorCallsCache[b.id];
      }
    }
    return g;
  }
  async function loadOperatorCalls(operatorID) {
    if (!operatorID) return [];
    if (state.operatorCallsCache[operatorID]) return state.operatorCallsCache[operatorID];
    const data = await getJSON("/api/operators/" + encodeURIComponent(operatorID) + "/calls");
    const calls = (data && data.calls) || [];
    state.operatorCallsCache[operatorID] = calls;
    if (state.graph && state.graph.operators) {
      const hit = state.graph.operators.find((b) => b.id === operatorID);
      if (hit) hit.calls = calls;
    }
    return calls;
  }

  const XLATE_MAX_ITEMS = 8;
  const XLATE_MAX_CHARS = 4000;
  const XLATE_FAIL_COOLDOWN_MS = 60000;
  let xlateBusy = false;
  let xlateAbort = null;
  let xlateScope = "";
  const xlateQueued = new Map();
  const xlateInflight = new Set();
  const xlateFailed = new Map(); // key -> retryAfter epoch ms

  function canTranslate() {
    return !!(state.overview && state.overview.can_translate);
  }
  function currentTranslateScope() {
    if (state.view === "rooms") return "rooms:" + (state.roomRunID || "") + ":" + (state.room || "global");
    if (state.view === "challenge" && state.challenge && state.tab === "room") return "chal:" + state.challenge + ":room";
    return "";
  }
  function resetTranslateQueue(nextScope) {
    const scope = nextScope == null ? currentTranslateScope() : String(nextScope);
    if (scope === xlateScope) return;
    xlateScope = scope;
    xlateQueued.clear();
    if (xlateAbort) {
      try { xlateAbort.abort(); } catch (e) { /* 忽略 */ }
      xlateAbort = null;
    }
    state.xlateUnavailable = "";
  }
  async function translateMessages(items) {
    if (!canTranslate() || state.chatLang !== "zh" || !items || !items.length) return;
    if (state.xlateUnavailable) return;
    const now = Date.now();
    let added = 0;
    for (const it of items) {
      if (!it || !it.key || typeof it.text !== "string") continue;
      if (!it.text.trim()) {
        if (state.translations[it.key] === undefined) state.translations[it.key] = it.text;
        continue;
      }
      if (state.translations[it.key] !== undefined || xlateQueued.has(it.key) || xlateInflight.has(it.key)) continue;
      if ((xlateFailed.get(it.key) || 0) > now) continue;
      xlateQueued.set(it.key, it.text);
      added++;
    }
    if (!added || xlateBusy) return;
    xlateBusy = true;
    try {
      while (xlateQueued.size > 0 && canTranslate() && state.chatLang === "zh" && !state.xlateUnavailable) {
        const batch = [];
        let batchChars = 0;
        const pickNow = Date.now();
        for (const [k, text] of xlateQueued.entries()) {
          if (state.translations[k] !== undefined || xlateInflight.has(k) || (xlateFailed.get(k) || 0) > pickNow) {
            xlateQueued.delete(k);
            continue;
          }
          if (batch.length >= XLATE_MAX_ITEMS || (batch.length > 0 && batchChars + text.length > XLATE_MAX_CHARS)) {
            break;
          }
          batch.push({ key: k, text });
          batchChars += text.length;
          xlateQueued.delete(k);
          xlateInflight.add(k);
        }
        if (!batch.length) continue;

        const reqScope = xlateScope;
        const ac = typeof AbortController === "function" ? new AbortController() : null;
        xlateAbort = ac;
        let res = null;
        let reqErr = null;
        let aborted = false;
        try {
          res = await postJSON("/api/rooms/translate", { lang: "zh", items: batch }, ac ? { signal: ac.signal } : undefined);
        } catch (e) {
          aborted = (e && e.name === "AbortError") || !!(ac && ac.signal && ac.signal.aborted);
          if (!aborted) reqErr = e;
        } finally {
          if (xlateAbort === ac) xlateAbort = null;
          for (const it of batch) xlateInflight.delete(it.key);
        }
        if (aborted) continue;

        const got = (res && res.translations && typeof res.translations === "object") ? res.translations : {};
        for (const k in got) {
          state.translations[k] = got[k];
          xlateFailed.delete(k);
        }
        if (reqScope !== xlateScope) continue;

        if (reqErr) {
          state.xlateUnavailable = "翻译请求失败：" + (reqErr && reqErr.message ? reqErr.message : "网络错误");
          xlateQueued.clear();
          paint();
          break;
        }
        if (res && res.unavailable) {
          state.xlateUnavailable = res.reason || "翻译服务暂不可用";
          xlateQueued.clear();
          paint();
          break;
        }
        const retryAt = Date.now() + XLATE_FAIL_COOLDOWN_MS;
        for (const it of batch) {
          if (state.translations[it.key] === undefined) {
            xlateFailed.set(it.key, retryAt);
          }
        }
        paint();
      }
    } finally {
      xlateBusy = false;
    }
  }
  function setChatLang(lang) {
    state.chatLang = lang === "zh" ? "zh" : "en";
    state.xlateUnavailable = "";
    xlateFailed.clear();
    if (state.chatLang !== "zh") {
      xlateQueued.clear();
      if (xlateAbort) {
        try { xlateAbort.abort(); } catch (e) { /* 忽略 */ }
        xlateAbort = null;
      }
    }
    try { localStorage.setItem("lance-chat-lang", state.chatLang); } catch (e) { /* 忽略 */ }
    paint();
  }
  function isReadOnlyRun(runID) {
    if (!runID || runID === "current") return false;
    if (runID.indexOf("archive:") === 0) return true;
    const hit = state.runs.find((r) => r.id === runID);
    return !!(hit && hit.read_only && hit.id !== "all");
  }
  function openRunTelemetry(runID) {
    state.runID = runID || "all";
    state.telemetry = null;
    go("#telemetry");
    schedule();
  }
  function openRunRooms(runID, channel) {
    state.roomRunID = runID || "";
    state.room = channel || "global";
    state.roomData = null;
    resetTranslateQueue("rooms:" + state.roomRunID + ":" + state.room);
    go("#rooms/" + encodeURIComponent(state.room));
    schedule();
  }

  // ------------------------------------------------------------ 轮询
  let pollTimer = null;
  let pollSeq = 0;
  function stopPolling() {
    if (pollTimer) clearTimeout(pollTimer);
    pollTimer = null;
    pollSeq++;
  }
  async function refreshRuns() {
    const data = await getJSON("/api/runs");
    state.runs = (data && data.runs) || [];
    state.currentRunID = (data && data.current_run_id) || "";
    if (!state.runID && state.runs.length) {
      const live = state.runs.find((r) => r.current);
      state.runID = live ? live.id : state.runs[0].id;
    }
  }
  async function pollOnce(seq) {
    try {
      const v = state.view;
      // 始终先请求 /api/overview（若触发 401 口令校验，确保只发 1 次请求即停止）
      state.overview = await getJSON("/api/overview");
      if (seq !== pollSeq) return false;
      if (v === "overview" || v === "challenges") {
        const [chals, rng] = await Promise.all([getJSON("/api/challenges"), getJSON("/api/range")]);
        state.challenges = chals;
        state.range = rng;
      } else if (v === "graph") {
        state.challenges = await getJSON("/api/challenges");
        if (!state.graphChallenge && state.challenges.length) {
          const active = state.challenges.find((c) => !c.solved && c.status !== "pending") || state.challenges[0];
          state.graphChallenge = active.id;
        }
        if (state.graphChallenge) {
          await loadGraphFor(state.graphChallenge, state.graphReads, state.graphCalls);
        }
      } else if (v === "rooms") {
        if (!state.runs.length || !isReadOnlyRun(state.roomRunID)) {
          try { await refreshRuns(); } catch (e) { /* 忽略 */ }
        }
        const rid = state.roomRunID;
        const roomsURL = rid ? "/api/runs/" + encodeURIComponent(rid) + "/rooms" : "/api/rooms";
        const roomURL = rid ? "/api/runs/" + encodeURIComponent(rid) + "/rooms/" + encodeURIComponent(state.room) : "/api/rooms/" + encodeURIComponent(state.room);
        const [rooms, roomData, help, chals] = await Promise.all([
          getJSON(roomsURL),
          getJSON(roomURL).catch(() => ({ channel: state.room, messages: [] })),
          getJSON("/api/help"),
          state.challenges.length ? Promise.resolve(state.challenges) : getJSON("/api/challenges"),
        ]);
        state.rooms = rooms || [];
        state.roomData = roomData;
        state.help = help || [];
        state.challenges = chals || [];
      } else if (v === "telemetry") {
        await refreshRuns();
        const rid = state.runID || "all";
        const [tel, al] = await Promise.all([
          getJSON("/api/runs/" + encodeURIComponent(rid) + "/telemetry"),
          getJSON("/api/allowlist").catch(() => ({ challenges: [], can_control: false })),
        ]);
        state.telemetry = tel;
        state.allowlist = (al && al.challenges) || [];
        state.allowlistCanControl = !!(al && al.can_control);
      } else if (v === "models") {
        const data = await getJSON("/api/models");
        state.models = (data && data.models) || [];
        state.modelsCanControl = !!(data && data.can_control);
      } else if (v === "chat") {
        const [res, mRes] = await Promise.all([
          getJSON("/api/chat/sessions"),
          getJSON("/api/missions").catch(() => null),
        ]);
        if (mRes) state.missions = mRes;
        state.chatAvailable = !!(res && res.available);
        state.chatCanLaunch = !!(res && res.can_launch);
        state.chatReason = (res && res.reason) || "";
        state.chatSessions = (res && res.sessions) || [];
        if (!state.chatSessionID && state.chatSessions.length) {
          state.chatSessionID = state.chatSessions[0].id;
        }
        if (state.chatSessionID) {
          try {
            state.chatDetail = await getJSON("/api/chat/sessions/" + encodeURIComponent(state.chatSessionID));
          } catch (e) {
            state.chatDetail = null;
          }
          const tid = state.chatDetail && state.chatDetail.session && state.chatDetail.session.task_id;
          if (tid) {
            const [dRes, cRes] = await Promise.all([
              getJSON("/api/tasks/" + encodeURIComponent(tid) + "/deliverables").catch(() => null),
              getJSON("/api/tasks/" + encodeURIComponent(tid) + "/checklist").catch(() => null),
            ]);
            state.taskDeliverables = dRes;
            state.taskChecklist = cRes;
          } else {
            state.taskDeliverables = null;
            state.taskChecklist = null;
          }
        } else {
          state.taskDeliverables = null;
          state.taskChecklist = null;
        }
      } else if (v === "mask") {
        const [cfgRes, hitsRes] = await Promise.all([
          getJSON("/api/data-mask"),
          getJSON("/api/data-mask/hits?limit=100").catch(() => ({ hits: [] })),
        ]);
        state.maskConfig = (cfgRes && cfgRes.config) || null;
        state.maskCatalog = (cfgRes && cfgRes.catalog) || null;
        state.maskHits = (hitsRes && hitsRes.hits) || [];
      } else if (v === "egress") {
        const [eg, srvs, profs, lists] = await Promise.all([
          getJSON("/api/egress"),
          getJSON("/api/servers").catch(() => ({ items: [] })),
          getJSON("/api/egress/profiles").catch(() => ({ items: [] })),
          getJSON("/api/egress/command-lists").catch(() => ({ items: [] })),
        ]);
        state.egressAvailable = !!(eg && eg.available);
        state.egressActive = (eg && eg.active) || null;
        state.egressServers = (srvs && srvs.items) || [];
        state.egressProfiles = (profs && profs.items) || [];
        state.egressCommandLists = (lists && lists.items) || [];
      } else if (v === "logs") {
        state.logs = await getJSON("/api/logs");
      } else if (v === "settings") {
        const [rng, mRes] = await Promise.all([
          getJSON("/api/range"),
          getJSON("/api/missions").catch(() => null),
        ]);
        state.range = rng;
        if (mRes) state.missions = mRes;
      } else if (v === "challenge" && state.challenge) {
        const reqs = [
          getJSON("/api/challenges/" + encodeURIComponent(state.challenge)),
          getJSON("/api/range"),
        ];
        if (state.tab === "graph" || state.graphChallenge !== state.challenge) {
          reqs.push(loadGraphFor(state.challenge, state.graphReads, state.graphCalls));
        }
        const [det, rng] = await Promise.all(reqs);
        state.detail = det;
        state.range = rng;
      }
      if (seq !== pollSeq) return false;
      waitingForPassword = false;
      setOnline(true);
    } catch (e) {
      if (seq !== pollSeq) return false;
      if (gate.asks(e && e.status)) {
        gate.show(gate.held());
        waitingForPassword = true;
        setOnline(false);
        return false;
      }
      setOnline(false, e);
    }
    return true;
  }
  function schedule() {
    stopPolling();
    const seq = pollSeq;
    const tick = async () => {
      const online = await pollOnce(seq);
      if (!online || seq !== pollSeq) return;
      paint();
      const delay = state.view === "logs" ? 1500 : (state.view === "telemetry" || state.view === "models" || state.view === "mask" || state.view === "egress") ? 5000 : 2500;
      pollTimer = setTimeout(tick, delay);
    };
    tick();
  }

  let waitingForPassword = false;
  function setOnline(ok, err) {
    const note = $("#poll-note");
    const dot = $("#engine-dot");
    const engine = $("#engine-chip");
    const word = $("#engine-word");
    if (ok) {
      if (note) { note.textContent = "已同步 " + clock(Date.now() / 1000); note.classList.remove("bad"); }
      if (dot) dot.classList.remove("warn");
    } else {
      if (note) {
        note.textContent = waitingForPassword ? "等待输入口令" : "连接中断（" + (err && err.message ? err.message : "未知原因") + "），重试中…";
        note.classList.add("bad");
      }
      if (dot) dot.classList.add("warn");
      if (engine) engine.classList.remove("live");
      if (word) word.textContent = waitingForPassword ? "等待口令" : "引擎离线";
    }
  }

  // ------------------------------------------------------------ 侧栏与顶栏
  const VIEWS = {
    chat: { crumb: "任务对话" },
    overview: { crumb: "总览" },
    challenges: { crumb: "题目 / 任务" },
    graph: { crumb: "攻击图谱" },
    rooms: { crumb: "讨论室" },
    telemetry: { crumb: "遥测与历史" },
    logs: { crumb: "实时日志" },
    models: { crumb: "模型配置" },
    egress: { crumb: "出口与转发" },
    mask: { crumb: "数据脱敏" },
    settings: { crumb: "运行设置" },
    challenge: { crumb: "任务详情" },
  };

  function paintBadges(o) {
    const set = (id, text, show) => {
      const b = $(id);
      if (!b) return;
      b.textContent = text || "";
      b.hidden = !show;
    };
    const unsolved = Math.max(0, (o.challenges || 0) - (o.challenges_solved || 0));
    set("#nav-active", String(o.operators_active || 0), (o.operators_active || 0) > 0);
    set("#nav-unsolved", String(unsolved), unsolved > 0);
    set("#nav-help", String(o.help_open || 0), (o.help_open || 0) > 0);
  }

  function paintChrome(o) {
    const dot = $("#engine-dot");
    const engine = $("#engine-chip");
    const word = $("#engine-word");
    const pause = $("#pause-btn");
    if (!o) return;
    if (o.commander === "paused") {
      if (dot) dot.className = "engine-dot idle";
      if (engine) engine.classList.remove("live");
      if (word) word.textContent = "指挥已暂停";
    } else if (o.operators_active > 0) {
      if (dot) dot.className = "engine-dot ok";
      if (engine) engine.classList.add("live");
      if (word) word.textContent = "作战中 · " + o.operators_active + " 在途";
    } else {
      if (dot) dot.className = "engine-dot";
      if (engine) engine.classList.remove("live");
      if (word) word.textContent = "待命";
    }
    if (!pause) return;
    if (o.can_control === false) { pause.hidden = true; return; }
    pause.hidden = false;
    pause.textContent = o.commander === "paused" ? "恢复指挥" : "暂停指挥";
  }

  // ------------------------------------------------------------ 路由
  function parseHash() {
    const h = String(location.hash || "").replace(/^#/, "");
    const parts = h.split("/");
    const path = parts[0];
    const arg = parts[1];
    switch (path) {
      case "chat": return { view: "chat" };
      case "challenges": return { view: "challenges" };
      case "challenge": return { view: "challenge", challenge: arg ? decodeURIComponent(arg) : null };
      case "graph": return { view: "graph", graphChallenge: arg ? decodeURIComponent(arg) : undefined };
      case "rooms": return { view: "rooms", room: arg ? decodeURIComponent(arg) : "global" };
      case "telemetry": return { view: "telemetry" };
      case "logs": return { view: "logs" };
      case "models": return { view: "models" };
      case "egress": return { view: "egress" };
      case "mask": return { view: "mask" };
      case "settings": return { view: "settings" };
      default: return { view: "overview" };
    }
  }
  function go(hash) { location.hash = hash; }
  let initialized = false;
  function navigate() {
    const target = parseHash();
    const changed = !initialized || target.view !== state.view || target.challenge !== state.challenge || target.room !== state.room || (target.graphChallenge && target.graphChallenge !== state.graphChallenge);
    if (!changed) return;
    initialized = true;
    const prevView = state.view;
    state.view = target.view;
    if (target.challenge !== undefined) {
      if (target.challenge !== state.challenge) {
        state.detail = null;
        state.tab = "graph";
      }
      state.challenge = target.challenge;
    } else if (target.view !== "challenge") {
      state.challenge = null;
    }
    if (target.room !== undefined) state.room = target.room;
    if (target.graphChallenge) state.graphChallenge = target.graphChallenge;
    if (prevView !== state.view && state.view === "challenge") state.tab = "graph";
    resetTranslateQueue(currentTranslateScope());
    paintNav();
    const activeSection = "view-" + (state.view === "challenge" ? "challenges" : state.view);
    for (const section of document.querySelectorAll(".view")) section.hidden = section.id !== activeSection;
    const crumb = $("#crumb");
    if (crumb) {
      crumb.textContent = state.view === "challenge" && state.challenge ? "题目 / " + state.challenge : ((VIEWS[state.view] || {}).crumb || "");
    }
    schedule();
  }
  function paintNav() {
    const active = state.view === "challenge" ? "challenges" : state.view;
    for (const a of document.querySelectorAll(".nav-item")) {
      a.classList.toggle("active", a.dataset.view === active);
    }
  }

  // ------------------------------------------------------------ Toast
  let toastTimer = null;
  function toast(text, bad) {
    const t = $("#toast");
    if (!t) return;
    t.replaceChildren(el("span", null, text));
    t.classList.toggle("bad", !!bad);
    t.hidden = false;
    if (toastTimer) clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { t.hidden = true; }, bad ? 6000 : 3200);
  }

  // ------------------------------------------------------------ 绘制
  let paintChat, paintOverview, paintChallenges, paintChallenge, paintGraphPage, paintRooms, paintTelemetry, paintLogs, paintModels, paintEgress, paintMask, paintSettings;
  function paint() {
    const v = state.view;
    if (v === "chat" && paintChat) paintChat($("#view-chat"));
    else if (v === "overview" && paintOverview) paintOverview($("#view-overview"));
    else if (v === "challenges" && paintChallenges) paintChallenges($("#view-challenges"));
    else if (v === "challenge" && paintChallenge) paintChallenge($("#view-challenges"));
    else if (v === "graph" && paintGraphPage) paintGraphPage($("#view-graph"));
    else if (v === "rooms" && paintRooms) paintRooms($("#view-rooms"));
    else if (v === "telemetry" && paintTelemetry) paintTelemetry($("#view-telemetry"));
    else if (v === "logs" && paintLogs) paintLogs($("#view-logs"));
    else if (v === "models" && paintModels) paintModels($("#view-models"));
    else if (v === "egress" && paintEgress) paintEgress($("#view-egress"));
    else if (v === "mask" && paintMask) paintMask($("#view-mask"));
    else if (v === "settings" && paintSettings) paintSettings($("#view-settings"));
    if (state.overview) { paintChrome(state.overview); paintBadges(state.overview); }
  }

  const shared = {
    state, $, el, svgEl, num, compact, money, clock, dateTime, howLong, flat, command, roleFromOperator,
    getJSON, getText, postJSON, putJSON, deleteJSON, loadGraphFor, loadOperatorCalls, translateMessages, resetTranslateQueue, setChatLang,
    isReadOnlyRun, openRunRooms, openRunTelemetry, go, schedule, paint, toast,
    ROLE, ROLE_TAG, TIER, STATUS, DIFF, TRACK, FACT_KIND, SIG_KIND, NODE, EDGE, MSG_KIND, OUTCOME, HELP, LOOK,
  };
  const rangePage = window.makeRangePage(shared);
  const base = window.makeBasePages(Object.assign({}, shared, { rangePage }));
  const graphPage = window.makeGraphPage(shared);
  const detail = window.makeDetailPages(Object.assign({}, shared, { graphPage }));
  const telemetryPage = window.makeTelemetryPage(shared);
  const modelsPage = window.makeModelsPage(shared);
  const chatPage = window.makeChatPage(shared);
  const maskPage = window.makeMaskPage(shared);
  const egressPage = window.makeEgressPage(shared);
  paintChat = chatPage.page;
  paintOverview = base.overview;
  paintChallenges = base.challenges;
  paintChallenge = detail.challenge;
  paintGraphPage = graphPage.page;
  paintRooms = detail.rooms;
  paintTelemetry = telemetryPage.page;
  paintLogs = base.logs;
  paintModels = modelsPage.page;
  paintEgress = egressPage.page;
  paintMask = maskPage.page;
  paintSettings = base.settings;

  // ------------------------------------------------------------ 顶栏操作
  const pauseBtn = $("#pause-btn");
  if (pauseBtn) {
    pauseBtn.addEventListener("click", async () => {
      pauseBtn.disabled = true;
      try {
        const held = state.overview && state.overview.commander === "paused";
        await postJSON(held ? "/api/control/release" : "/api/control/hold", {});
        await pollOnce(pollSeq);
        paint();
      } catch (e) {
        if (gate.asks(e && e.status)) {
          gate.show(true);
          waitingForPassword = true;
          setOnline(false);
          return;
        }
        setOnline(false, e);
        toast(e.message, true);
      } finally {
        pauseBtn.disabled = false;
      }
    });
  }

  // ------------------------------------------------------------ 主题与侧栏（默认深色）
  const darkQuery = window.matchMedia("(prefers-color-scheme: dark)");
  function savedTheme() {
    try { return localStorage.getItem("lance-theme") || "dark"; } catch (e) { return "dark"; }
  }
  function applyTheme() {
    const saved = savedTheme();
    const theme = saved === "light" || saved === "dark" ? saved : (darkQuery.matches ? "dark" : "light");
    document.documentElement.dataset.theme = theme;
    document.documentElement.dataset.lanceTheme = saved;
    const tw = $("#theme-word");
    if (tw) tw.textContent = theme === "dark" ? "浅色" : "深色";
  }
  window.applyTheme = applyTheme;
  darkQuery.addEventListener("change", () => { if (savedTheme() === "auto") { applyTheme(); paint(); } });
  const themeBtn = $("#theme-btn");
  if (themeBtn) {
    themeBtn.addEventListener("click", () => {
      const dark = document.documentElement.dataset.theme === "dark";
      try { localStorage.setItem("lance-theme", dark ? "light" : "dark"); } catch (e) { /* 忽略 */ }
      applyTheme();
      paint();
    });
  }

  function initLayout() {
    let collapsed = false;
    try { collapsed = localStorage.getItem("lance-collapsed") === "1"; } catch (e) { /* 忽略 */ }
    const shell = document.querySelector(".shell");
    if (!shell) return;
    const narrow = () => window.matchMedia("(max-width: 900px)").matches;
    const setCollapsed = (on) => {
      shell.classList.toggle("collapsed", on);
      try { localStorage.setItem("lance-collapsed", on ? "1" : "0"); } catch (e) { /* 忽略 */ }
    };
    const setExpanded = (on) => shell.classList.toggle("expanded", on);
    setCollapsed(collapsed);
    if (narrow()) setExpanded(false);
    const menuBtn = $("#menu-btn");
    if (menuBtn) {
      menuBtn.addEventListener("click", () => {
        if (narrow()) setExpanded(!(shell.classList.contains && shell.classList.contains("expanded")));
        else setCollapsed(!(shell.classList.contains && shell.classList.contains("collapsed")));
      });
    }
    document.addEventListener("click", (ev) => {
      if (!(shell.classList.contains && shell.classList.contains("expanded"))) return;
      if (ev.target === shell) setExpanded(false);
    }, true);
    for (const item of document.querySelectorAll(".nav-item")) item.addEventListener("click", () => setExpanded(false));
    window.matchMedia("(max-width: 900px)").addEventListener("change", (ev) => {
      if (!ev.matches) setExpanded(false);
    });
  }

  window.addEventListener("hashchange", navigate);
  const gateForm = $("#gate-form");
  if (gateForm) {
    gateForm.addEventListener("submit", (event) => {
      event.preventDefault();
      unlock();
    });
  }
  applyTheme();
  initLayout();
  navigate();
})();
