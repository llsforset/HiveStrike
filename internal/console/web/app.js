/* BLACKLANCE · 智能体工作台。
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
    chatReady: false,
    chatAvailable: false,
    sessionError: "",
    section: "",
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
    const shell = $(".shell");
    if (shell) shell.inert = false;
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
  async function readFile(path) {
    const res = await fetch(path, { cache: "no-store", credentials: "same-origin", headers: gate.headers() });
    if (!res.ok) {
      const err = new Error(gate.asks(res.status) ? "引擎要这一页的口令" : "引擎回答 " + res.status);
      err.status = res.status;
      throw err;
    }
    return res;
  }
  async function getText(path) {
    return (await readFile(path)).text();
  }
  async function getBlob(path) {
    return (await readFile(path)).blob();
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
    if (state.view !== "telemetry") go("#telemetry");
    else schedule();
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
  const isWorkspace = (view) => view === "workspace";
  async function loadSessions(seq) {
    const res = await getJSON("/api/chat/sessions");
    if (seq !== pollSeq) return;
    state.chatAvailable = !!res.available;
    state.chatCanLaunch = !!res.can_launch;
    state.chatReason = res.reason || "";
    state.chatSessions = res.sessions || [];
    state.chatReady = true;
  }
  // Never attach a delayed response to another conversation.
  async function loadWorkspace(seq) {
    const id = state.chatSessionID;
    const optional = (err) => {
      if (gate.asks(err.status)) throw err;
      return null;
    };
    const [, missions] = await Promise.all([
      loadSessions(seq),
      getJSON("/api/missions").catch(optional),
    ]);
    if (seq !== pollSeq) return;
    if (missions) state.missions = missions;
    if (!id) return;
    let detail;
    try {
      detail = await getJSON("/api/chat/sessions/" + encodeURIComponent(id));
    } catch (err) {
      if (seq !== pollSeq) return;
      if (gate.asks(err.status)) throw err;
      state.sessionError = err.status === 404 ? "任务不存在或已删除" : "无法读取任务，正在重试";
      if (err.status === 404) state.chatDetail = null;
      return;
    }
    if (seq !== pollSeq) return;
    const tid = detail.session.task_id;
    const url = "/api/tasks/" + encodeURIComponent(tid);
    const [files, checks] = tid ? await Promise.all([
      getJSON(url + "/deliverables").catch(optional),
      getJSON(url + "/checklist").catch(optional),
    ]) : [null, null];
    if (seq !== pollSeq || state.chatSessionID !== id) return;
    state.sessionError = "";
    state.chatDetail = detail;
    state.taskDeliverables = files;
    state.taskChecklist = checks;
  }
  async function pollOnce(seq) {
    try {
      const v = state.view;
      // 始终先请求 /api/overview（若触发 401 口令校验，确保只发 1 次请求即停止）
      const overview = await getJSON("/api/overview");
      if (seq !== pollSeq) return false;
      state.overview = overview;
      if (indexes.includes(v)) {
        await loadSessions(seq);
      } else if (v === "operations" || v === "range") {
        const [r, history] = await Promise.all([
          v === "range" ? getJSON("/api/range") : null,
          getJSON("/api/runs").catch((err) => {
            if (gate.asks(err.status)) throw err;
            return null;
          }),
        ]);
        if (seq !== pollSeq) return false;
        state.historyUnavailable = !history;
        state.runs = history?.runs || [];
        if (r) state.range = r;
      } else if (v === "overview" || v === "challenges") {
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
      } else if (isWorkspace(v) || v === "delivery") {
        await loadWorkspace(seq);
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
      if (!state.chatReady && Object.hasOwn(titles, v) && !isWorkspace(v) && !indexes.includes(v)) {
        await loadSessions(seq).catch((e) => { if (gate.asks(e.status)) throw e; });
        if (seq !== pollSeq) return false;
      }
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
      const fastRefresh = isWorkspace(state.view) || indexes.includes(state.view) || state.view === "delivery";
      const delay = state.view === "logs" ? 1500 : fastRefresh ? 2500 : 5000;
      pollTimer = setTimeout(tick, delay);
    };
    tick();
  }

  let waitingForPassword = false;
  function setOnline(ok, err) {
    state.pageError = ok ? null : err || true;
    state.connectionError = !ok;
    if (waitingForPassword) {
      closeMobileNav();
      const shell = $(".shell");
      if (shell) shell.inert = true;
      $("#gate-password")?.focus();
    }
    const note = $("#poll-note");
    if (note) note.textContent = ok ? "已同步" : waitingForPassword ? "等待输入口令" : "连接中断，正在重试";
  }

  const settingsViews = ["settings", "models", "egress", "mask"];
  const indexes = ["tasks", "reviews", "search"];
  const titles = {
    workspace: "首页", tasks: "任务列表", reviews: "交付验收", delivery: "交付验收", search: "搜索对话",
    operations: "作战室", range: "靶场", telemetry: "用量与历史", logs: "运行日志",
    settings: "设置", models: "模型接口", egress: "出口与转发", mask: "数据脱敏",
  };
  function go(hash) { location.hash = hash; }
  function parseHash() {
    const [path, arg] = location.hash.slice(1).split("/");
    const fallback = { view: document.documentElement.dataset.start || "overview" };
    let id;
    try { id = decodeURIComponent(arg || ""); } catch { return fallback; }
    if (path === "settings") return { view: settingsViews.includes(arg) ? arg : "settings" };
    if (path === "overview") return { view: "operations" };
    if (path === "new") return { view: "workspace", section: "new" };
    if (path === "chat" || path === "reviews") {
      if (!id) return { view: path === "reviews" ? "reviews" : "tasks" };
      return { view: path === "reviews" ? "delivery" : "workspace", id };
    }
    if (path !== "delivery" && Object.hasOwn(titles, path)) return { view: path };
    if (path === "challenge" && id) return { view: path, challenge: id };
    if (path === "graph") return { view: path, graphChallenge: id };
    if (path === "rooms") return { view: path, room: id || "global" };
    if (path === "challenges") return { view: path };
    return fallback;
  }
  function prepareIndex(view) {
    const query = $("#history-query"), filter = $("#history-filter");
    $("#history-title").textContent = titles[view];
    query.value = "";
    query.placeholder = view === "search" ? "搜索对话标题" : "搜索任务名称";
    query.setAttribute("aria-label", query.placeholder);
    filter.hidden = view === "search";
    filter.value = "";
    for (const option of filter.options) {
      option.hidden = view === "reviews" && !["", "awaiting_review", "completed"].includes(option.value);
    }
    if (view === "search") query.focus();
  }
  function navigate() {
    const target = parseHash();
    closeMobileNav();
    if ($("#toast")) $("#toast").hidden = true;
    const reset = state.chatSessionID !== (target.id || "") || state.view !== target.view;
    const v = state.view = target.view;
    state.section = target.section || "";
    state.chatSessionID = target.id || "";
    state.pageError = null;
    state.connectionError = false;
    if (reset) {
      state.chatDetail = state.taskDeliverables = state.taskChecklist = null;
      state.sessionError = "";
    }
    if (state.challenge !== (target.challenge || null)) {
      state.detail = null;
      state.tab = "graph";
    }
    state.challenge = target.challenge || null;
    if (target.room) state.room = target.room;
    if (target.graphChallenge) state.graphChallenge = target.graphChallenge;
    resetTranslateQueue(currentTranslateScope());

    const settings = settingsViews.includes(v);
    const index = indexes.includes(v);
    const section = v === "challenge" ? "challenges" : index ? "index" : v;
    const active = settings ? "preferences" : "view-" + section;
    for (const node of document.querySelectorAll(".view")) node.hidden = node.id !== active;
    const selected = settings ? "settings" : v === "delivery" ? "reviews" : v;
    for (const node of document.querySelectorAll("[data-route]")) {
      const on = node.dataset.route === selected && !(selected === "workspace" && state.chatSessionID);
      if (on) node.setAttribute("aria-current", "page");
      else node.removeAttribute("aria-current");
    }
    if (settings) {
      for (const key of settingsViews) $("#view-" + key).hidden = key !== v;
      for (const node of document.querySelectorAll("[data-panel]")) {
        if (node.dataset.panel === v) node.setAttribute("aria-current", "page");
        else node.removeAttribute("aria-current");
      }
    }
    if ($("#content")) $("#content").scrollTop = 0;
    if ($(".chat-bar")) $(".chat-bar").hidden = v !== "workspace";
    if ($("#crumb")) $("#crumb").textContent = "";
    document.title = titles[v] ? titles[v] + " · BlackLance" : "BlackLance";
    if (index) prepareIndex(v);
    const note = $("#page-status");
    if (note) {
      note.hidden = isWorkspace(v) || v === "delivery" || index || !!$("#view-" + v)?.childElementCount;
      note.textContent = "正在加载…";
    }
    if (isWorkspace(v) || index || v === "delivery") paint();
    else chatPage.recentChats?.();
    schedule();
  }

  const narrow = window.matchMedia("(max-width: 559px)");
  let collapsed = false, mobileNavOpen = false;
  function syncSidebar() {
    const shell = $(".shell"), toggle = $("#menu-btn");
    const expanded = narrow.matches && mobileNavOpen;
    const compact = narrow.matches ? !expanded : collapsed;
    shell.classList.toggle("compact", compact);
    shell.classList.toggle("expanded", expanded);
    $(".chat-main").inert = expanded;
    $("#side-shade").hidden = !expanded;
    toggle.setAttribute("aria-expanded", String(!compact));
    toggle.title = compact ? "展开侧栏" : "收起侧栏";
    toggle.setAttribute("aria-label", toggle.title);
  }
  function closeMobileNav() {
    if (!mobileNavOpen) return;
    mobileNavOpen = false;
    syncSidebar();
  }
  function initSidebar() {
    const sidebar = $("#sidebar");
    if (!sidebar) return;
    try { collapsed = localStorage.getItem("lance-nav-compact") === "1"; } catch {}
    syncSidebar();
    narrow.addEventListener("change", () => {
      mobileNavOpen = false;
      syncSidebar();
    });
    $("#menu-btn").addEventListener("click", () => {
      if (narrow.matches) mobileNavOpen = !mobileNavOpen;
      else {
        collapsed = !collapsed;
        try { localStorage.setItem("lance-nav-compact", collapsed ? "1" : "0"); } catch {}
      }
      syncSidebar();
    });
    $("#side-shade").addEventListener("click", closeMobileNav);
    sidebar.addEventListener("click", (event) => {
      if (event.target.closest("a")) closeMobileNav();
    });
    document.addEventListener("keydown", (event) => {
      if (event.key === "Escape" && mobileNavOpen) {
        closeMobileNav();
        $("#menu-btn").focus();
      }
    });
  }

  function initLayout() {
    if (!$("#sidebar") || !$("#history-query")) return;
    initSidebar();
    $("#history-filter").addEventListener("change", paint);
    $("#history-query").addEventListener("input", paint);
    $("#history-query").addEventListener("keydown", (event) => {
      if (event.isComposing) return;
      const first = $("#history-list a");
      if (event.key === "Enter") first?.click();
      if (event.key === "ArrowDown") first?.focus();
    });
    $("#new-task").addEventListener("click", () => {
      closeMobileNav();
      if (state.view === "workspace" && !state.chatSessionID && !state.section) {
        const input = $("#task-prompt");
        if (input?.value && !window.confirm("清空当前未发送的内容并开始新对话？")) return;
        input?.dispatchEvent(new Event("reset-composer"));
      } else go("#workspace");
    });
    document.addEventListener("keydown", (event) => {
      if (waitingForPassword || event.isComposing) return;
      const modal = $("#preferences:not([hidden]) section:not([hidden]) .modal-backdrop");
      if (modal) {
        if (event.key === "Escape") modal.click();
        return;
      }
      if (!event.metaKey && !event.ctrlKey) return;
      if (event.key.toLowerCase() === "k") {
        event.preventDefault();
        closeMobileNav();
        if (state.view === "search") $("#history-query").focus();
        else go("#search");
      } else if (event.key === ",") {
        event.preventDefault();
        go("#settings");
      }
    });
  }

  // Display local aggregate records only. No remote calls or task controls.
  function metricRow(entries) {
    const row = el("dl", "report-metrics");
    for (const [label, value] of entries) {
      const metric = el("div");
      metric.append(el("dt", null, label), el("dd", null, value));
      row.appendChild(metric);
    }
    return row;
  }
  function reportBlock(title) {
    const block = el("section", "report-block");
    block.appendChild(el("h2", null, title));
    return block;
  }
  function runHistory(arena) {
    const block = reportBlock(arena ? "历次评测" : "最近运行");
    const runs = state.runs.filter((run) => run.mode !== "aggregate" && run.id !== "all" &&
      (!arena || ["tsecbench", "alictf", "local"].includes(run.mode)))
      .sort((a, b) => b.started_at - a.started_at);
    if (!runs.length) {
      block.appendChild(el("p", "report-empty", state.historyUnavailable ? "暂时无法读取本地运行记录。" :
        arena ? "本地运行记录中暂无靶场评测。" : "暂无运行记录。"));
      return block;
    }
    const statuses = { running: "运行中", completed: "已完成", interrupted: "已中断", capped: "到达上限", archived: "已归档" };
    for (const run of runs.slice(0, 12)) {
      const row = el("div", "report-line");
      let summary;
      try { summary = JSON.parse(run.summary_json || "{}"); } catch {}
      const title = el("div");
      const duration = summary?.duration_sec ?? (run.started_at && run.ended_at ? run.ended_at - run.started_at : null);
      const label = run.label?.replace(/ · \d{4}\/\d{1,2}\/\d{1,2} \d{1,2}:\d{2}:\d{2}$/, "");
      title.append(el("b", null, label || run.id || "运行记录"),
        el("small", null, dateTime(run.started_at) + (duration == null ? "" : " · " + howLong(duration))));
      const info = arena && summary?.total != null && summary?.solved != null
        ? "完成 " + num(summary.solved) + " / " + num(summary.total)
        : summary?.tokens != null ? compact(summary.tokens) + " Token" : "";
      row.append(title, el("span", "muted", info), el("span", "run-state", statuses[run.status] || run.status || "—"));
      block.appendChild(row);
    }
    return block;
  }
  function paintSummary(root, arena) {
    const o = state.overview || {};
    const r = state.range || {};
    const key = JSON.stringify([o.mode, o.operators_active, o.operators_done, o.rooms, o.tokens, o.commander,
      r.name, r.challenges, r.completed, r.flags, r.flags_taken, r.over, state.historyUnavailable,
      state.runs.map(({ id, label, status, mode, started_at, ended_at, summary_json }) =>
        [id, label, status, mode, started_at, ended_at, summary_json])]);
    if (root.reportKey === key) return;
    root.reportKey = key;
    const head = el("div", "page-head");
    head.append(el("h1", null, arena ? "靶场" : "作战室"), el("span", "muted", "只读概览"));
    root.replaceChildren(head);
    if (arena) {
      const manual = r.name === "manual" || (!r.name && o.mode === "manual");
      const name = manual ? "手动模式" : rangePage.name() || "暂无靶场信息";
      const current = reportBlock("当前环境");
      const caption = el("div", "report-caption");
      caption.append(el("b", null, name), el("span", "muted", manual ? "未连接评测靶场" : r.over ? "已结束" : "本地记录"));
      current.appendChild(caption);
      if (manual || !r.challenges) {
        current.appendChild(el("p", "report-empty", manual ? "当前实例运行在手动模式，未载入靶场题目。" : "尚未同步到题目。"));
      } else {
        current.appendChild(metricRow([["题目总数", num(r.challenges)], ["已完成", num(r.completed)],
          ["已接受 Flag", num(r.flags_taken) + " / " + num(r.flags)]]));
        const progress = el("progress", "report-progress");
        progress.max = r.challenges;
        progress.value = r.completed || 0;
        progress.setAttribute("aria-label", "题目完成进度");
        current.appendChild(progress);
      }
      root.append(current, runHistory(true));
    } else {
      const rooms = Object.entries(o.rooms || {}).sort((a, b) => b[1] - a[1]);
      const messages = rooms.reduce((total, entry) => total + Number(entry[1] || 0), 0);
      const activity = reportBlock("协作概况");
      activity.appendChild(metricRow([["在线 Agent", num(o.operators_active)], ["已结束 Agent", num(o.operators_done)],
        ["讨论消息", num(messages)], ["Token 用量", compact(o.tokens)]]));
      const channels = reportBlock("讨论室");
      if (!rooms.length) channels.appendChild(el("p", "report-empty", "还没有协作消息。"));
      for (const [name, count] of rooms) {
        const row = el("div", "report-line");
        row.append(el("b", null, name === "global" ? "全局讨论" : name), el("span", "muted", num(count) + " 条消息"));
        channels.appendChild(row);
      }
      root.append(activity, channels, runHistory(false));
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
    const wait = $("#page-status");
    if (wait) {
      wait.hidden = !state.pageError || isWorkspace(v) || v === "delivery";
      if (!wait.hidden) {
        wait.textContent = state.pageError.status === 403
          ? (titles[v] || "当前页面") + " · 当前权限下无法读取数据。"
          : "数据加载失败，正在重试。";
        return;
      }
    }
    chatPage.recentChats?.();
    if (indexes.includes(v)) chatPage.history();
    else if (v === "operations" || v === "range") paintSummary($("#view-" + v), v === "range");
    else if ((isWorkspace(v) || v === "delivery") && paintChat) paintChat($("#view-" + v));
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

  }

  const shared = {
    state, $, el, svgEl, num, compact, money, clock, dateTime, howLong, flat, command, roleFromOperator,
    getJSON, getText, getBlob, postJSON, putJSON, deleteJSON, loadGraphFor, loadOperatorCalls, translateMessages, resetTranslateQueue, setChatLang,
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

  // ------------------------------------------------------------ 主题与侧栏
  const darkQuery = window.matchMedia("(prefers-color-scheme: dark)");
  function savedTheme() {
    try { return localStorage.getItem("lance-theme") || "light"; } catch (e) { return "light"; }
  }
  function applyTheme() {
    const saved = savedTheme();
    const theme = saved === "light" || saved === "dark" ? saved : (darkQuery.matches ? "dark" : "light");
    document.documentElement.dataset.theme = theme;
    document.documentElement.dataset.lanceTheme = saved;
  }
  window.applyTheme = applyTheme;
  darkQuery.addEventListener("change", () => { if (savedTheme() === "auto") { applyTheme(); paint(); } });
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
