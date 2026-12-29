/* 任务对话启动器（非 CTF 多模式：授权渗透、源码审计、本地工作流）。
   所有文本均经 textContent 写入，绝不使用 innerHTML。 */
window.makeChatPage = function (k) {
  "use strict";
  const { state, el, clock, dateTime, postJSON, deleteJSON, getJSON, getText, go, schedule, paint, toast } = k;

  const KIND_LABEL = { pentest: "授权渗透", audit: "源码审计", workflow: "本地工作流" };
  const SESS_STATUS = { draft: "草案沟通中", running: "小队执行中", stopped: "已停止", completed: "已完成" };

  let composerText = "";
  let sending = false;
  let launching = false;
  let draftForm = null;        // editable local copy of draft
  let draftForSession = "";    // session ID draftForm belongs to
  let draftDirty = false;
  let showManualDraft = false;

  // Persistent DOM refs so polling never steals focus from the composer or draft inputs.
  let mountedRoot = null;
  let railListEl = null;
  let headEl = null;
  let bannerEl = null;
  let progressEl = null;
  let threadEl = null;
  let draftWrapEl = null;
  let composerInput = null;
  let sendBtn = null;
  let quickRowEl = null;

  function blankDraft(kind) {
    return {
      title: "",
      kind: kind || "pentest",
      addresses: [],
      workspace_dir: "",
      role: "",
      goals: [],
      rules: [],
      forbidden: ["denial of service"],
      credentials: [],
      deliverables: [],
    };
  }

  function cloneDraft(d) {
    if (!d) return null;
    return {
      title: d.title || "",
      kind: d.kind || "pentest",
      addresses: Array.isArray(d.addresses) ? d.addresses.slice() : [],
      workspace_dir: d.workspace_dir || "",
      role: d.role || "",
      goals: Array.isArray(d.goals) ? d.goals.map((g) => ({ id: g.id || "", text: g.text || "" })) : [],
      rules: Array.isArray(d.rules) ? d.rules.slice() : [],
      forbidden: Array.isArray(d.forbidden) ? d.forbidden.slice() : [],
      credentials: Array.isArray(d.credentials) ? d.credentials.slice() : [],
      deliverables: Array.isArray(d.deliverables) ? d.deliverables.slice() : [],
    };
  }

  function linesToList(text) {
    return String(text || "").split(/\r?\n/).map((s) => s.trim()).filter(Boolean);
  }
  function goalsToText(goals) {
    return (goals || []).map((g) => (g.id ? g.id + ": " + g.text : g.text)).join("\n");
  }
  function textToGoals(text) {
    const out = [];
    const lines = linesToList(text);
    for (let i = 0; i < lines.length; i++) {
      const line = lines[i];
      const idx = line.indexOf(":");
      const idxCN = line.indexOf("：");
      let splitAt = idx;
      if (splitAt < 0 || (idxCN >= 0 && idxCN < splitAt)) splitAt = idxCN;
      if (splitAt > 0 && splitAt < 32 && /^[A-Za-z0-9._-]+$/.test(line.slice(0, splitAt).trim())) {
        out.push({ id: line.slice(0, splitAt).trim(), text: line.slice(splitAt + 1).trim() });
      } else {
        out.push({ id: "goal-" + (i + 1), text: line });
      }
    }
    return out;
  }

  async function selectSession(id) {
    state.chatSessionID = id;
    draftDirty = false;
    draftForm = null;
    draftForSession = "";
    showManualDraft = false;
    if (!id) {
      state.chatDetail = null;
      paint();
      return;
    }
    try {
      state.chatDetail = await getJSON("/api/chat/sessions/" + encodeURIComponent(id));
    } catch (e) {
      if (toast) toast("加载对话失败：" + (e.message || e), true);
    }
    paint();
  }

  async function createNewSession() {
    try {
      const det = await postJSON("/api/chat/sessions", { title: "新建任务对话" });
      if (det && det.session) {
        state.chatSessionID = det.session.id;
        state.chatDetail = det;
        draftDirty = false;
        draftForm = cloneDraft(det.draft);
        draftForSession = det.session.id;
        showManualDraft = false;
      }
      schedule();
    } catch (e) {
      if (toast) toast("新建对话失败：" + (e.message || e), true);
    }
  }

  async function sendCurrent() {
    const text = (composerInput ? composerInput.value : composerText).trim();
    if (!text || sending) return;
    sending = true;
    updateComposerState();
    try {
      if (!state.chatSessionID) {
        const created = await postJSON("/api/chat/sessions", { title: text.slice(0, 28) });
        if (created && created.session) {
          state.chatSessionID = created.session.id;
          state.chatDetail = created;
        }
      }
      const det = await postJSON("/api/chat/sessions/" + encodeURIComponent(state.chatSessionID) + "/send", { message: text });
      composerText = "";
      if (composerInput) composerInput.value = "";
      state.chatDetail = det;
      if (det && det.draft) {
        draftForm = cloneDraft(det.draft);
        draftForSession = det.session ? det.session.id : state.chatSessionID;
        draftDirty = false;
      }
      schedule();
    } catch (e) {
      if (toast) toast("发送失败：" + (e.message || e), true);
    } finally {
      sending = false;
      updateComposerState();
      paint();
    }
  }

  async function launchDraft() {
    if (!state.chatSessionID || !draftForm || launching) return;
    launching = true;
    paint();
    try {
      const det = await postJSON("/api/chat/sessions/" + encodeURIComponent(state.chatSessionID) + "/launch", { draft: draftForm });
      state.chatDetail = det;
      draftDirty = false;
      showManualDraft = false;
      if (toast) toast("任务已启动，多干员小队正在投入执行");
      schedule();
    } catch (e) {
      if (toast) toast("启动失败：" + (e.message || e), true);
    } finally {
      launching = false;
      paint();
    }
  }

  async function stopOrResume(stop) {
    if (!state.chatSessionID) return;
    try {
      const url = "/api/chat/sessions/" + encodeURIComponent(state.chatSessionID) + (stop ? "/stop" : "/resume");
      state.chatDetail = await postJSON(url, {});
      if (toast) toast(stop ? "已发送收尾停止信号" : "已恢复任务执行");
      schedule();
    } catch (e) {
      if (toast) toast(e.message || "操作失败", true);
    }
  }

  async function removeSession(id) {
    try {
      await deleteJSON("/api/chat/sessions/" + encodeURIComponent(id));
      if (state.chatSessionID === id) {
        state.chatSessionID = "";
        state.chatDetail = null;
        draftForm = null;
        draftDirty = false;
      }
      if (toast) toast("已删除任务对话");
      schedule();
    } catch (e) {
      if (toast) toast("删除失败：" + (e.message || e), true);
    }
  }

  function updateComposerState() {
    const det = state.chatDetail;
    const running = !!(det && det.session && det.session.task_id);
    if (composerInput) {
      composerInput.placeholder = running
        ? "任务执行中：输入补充线索、优先排查方向或测试账号，将实时推送给在途干员…（Ctrl/Cmd+Enter 发送）"
        : "用自然语言描述任务，例如：「对 https://10.0.0.15:8443 做授权 Web 渗透，排查越权和文件上传，禁止 DoS」…（Ctrl/Cmd+Enter 发送）";
      composerInput.disabled = sending;
    }
    if (sendBtn) {
      sendBtn.disabled = sending;
      sendBtn.textContent = sending ? "解析中…" : (running ? "发送指令" : "发送");
    }
  }

  function mountShell(root) {
    root.replaceChildren();
    const head = el("div", "page-head");
    const left = el("div");
    left.append(
      el("h1", null, "任务对话"),
      el("p", "muted", "像聊天一样下达非 CTF 任务（授权渗透测试、源码安全审计、本地工作流），AI 先解析草案确认范围，再派发多干员小队执行并持续汇报。")
    );
    const actions = el("div", "btn-row");
    const newBtn = el("button", "btn btn-solid", "+ 新建任务对话");
    newBtn.type = "button";
    newBtn.addEventListener("click", createNewSession);
    actions.appendChild(newBtn);
    head.append(left, actions);
    root.appendChild(head);

    bannerEl = el("div", "card card-pad chat-banner");
    bannerEl.hidden = true;
    root.appendChild(bannerEl);

    const layout = el("div", "chat-layout");

    // Left rail
    const rail = el("div", "card chat-rail");
    const railHead = el("div", "card-title");
    railHead.appendChild(el("span", null, "历史任务对话"));
    rail.appendChild(railHead);
    railListEl = el("div", "chat-rail-list");
    rail.appendChild(railListEl);

    // Right pane
    const pane = el("div", "card chat-pane");
    headEl = el("div", "card-title chat-pane-head");
    progressEl = el("div", "chat-progress");
    progressEl.hidden = true;
    threadEl = el("div", "chat-thread");
    draftWrapEl = el("div", "chat-draft-wrap");
    draftWrapEl.hidden = true;

    const foot = el("div", "chat-composer");
    quickRowEl = el("div", "chat-quick-row");
    const presets = [
      ["Web 渗透示例", "帮我对 https://10.0.0.15:8443 做一次授权渗透测试，重点排查越权读取、SQL 注入和文件上传漏洞，禁止拒绝服务(DoS)。"],
      ["源码审计示例", "帮我审计 /path/to/repo 目录下的后端源码，重点排查鉴权绕过、SQL 注入和任意文件读取，给出精确文件行号。"],
      ["本地分析示例", "帮我分析 /path/to/workspace 目录下的日志和 SQLite 数据库，整理时间线并输出核验后的报告文件。"],
    ];
    for (const [label, sample] of presets) {
      const b = el("button", "btn btn-small btn-ghost", label);
      b.type = "button";
      b.addEventListener("click", () => {
        composerText = sample;
        if (composerInput) { composerInput.value = sample; composerInput.focus(); }
      });
      quickRowEl.appendChild(b);
    }
    const manualBtn = el("button", "btn btn-small", "手动填写任务表");
    manualBtn.type = "button";
    manualBtn.addEventListener("click", async () => {
      if (!state.chatSessionID) await createNewSession();
      showManualDraft = true;
      if (!draftForm) draftForm = blankDraft("pentest");
      draftForSession = state.chatSessionID;
      draftDirty = true;
      renderDraftCard();
    });
    quickRowEl.appendChild(manualBtn);

    const row = el("div", "chat-composer-row");
    composerInput = el("textarea", "chat-input");
    composerInput.rows = 3;
    composerInput.value = composerText;
    composerInput.addEventListener("input", () => { composerText = composerInput.value; });
    composerInput.addEventListener("keydown", (ev) => {
      if ((ev.ctrlKey || ev.metaKey) && ev.key === "Enter") {
        ev.preventDefault();
        sendCurrent();
      }
    });
    sendBtn = el("button", "btn btn-solid chat-send-btn", "发送");
    sendBtn.type = "button";
    sendBtn.addEventListener("click", sendCurrent);
    row.append(composerInput, sendBtn);
    foot.append(quickRowEl, row);

    pane.append(headEl, progressEl, threadEl, draftWrapEl, foot);
    layout.append(rail, pane);
    root.appendChild(layout);
    mountedRoot = root;
  }

  function renderRail() {
    if (!railListEl) return;
    railListEl.replaceChildren();
    const list = state.chatSessions || [];
    if (!list.length) {
      railListEl.appendChild(el("div", "empty", "暂无任务对话", "点击右上角「新建任务对话」或在右侧直接输入需求即可开始。"));
      return;
    }
    for (const s of list) {
      const item = el("div", "chat-rail-item" + (s.id === state.chatSessionID ? " active" : ""));
      const main = el("div", "chat-rail-main");
      main.addEventListener("click", () => selectSession(s.id));
      main.appendChild(el("div", "chat-rail-title", s.title || "未命名对话"));
      const meta = el("div", "chat-rail-meta");
      if (s.task_kind) meta.appendChild(el("span", "chip violet", KIND_LABEL[s.task_kind] || s.task_kind));
      const stCls = s.status === "running" ? "ok" : s.status === "completed" ? "solved" : s.status === "stopped" ? "warn" : "";
      meta.appendChild(el("span", "chip " + stCls, SESS_STATUS[s.status] || s.status || "草案"));
      meta.appendChild(el("span", "muted", s.updated_at ? clock(s.updated_at) : ""));
      main.appendChild(meta);

      const delBtn = el("button", "btn btn-ghost btn-small", "×");
      delBtn.type = "button";
      delBtn.title = "删除对话";
      delBtn.addEventListener("click", (ev) => { ev.stopPropagation(); removeSession(s.id); });
      item.append(main, delBtn);
      railListEl.appendChild(item);
    }
  }

  function renderPaneHeader(det) {
    if (!headEl) return;
    headEl.replaceChildren();
    if (!det || !det.session) {
      headEl.appendChild(el("span", null, "直接输入任务需求开始新对话"));
      return;
    }
    const s = det.session;
    const left = el("div", "btn-row");
    left.appendChild(el("span", null, s.title || "任务对话"));
    if (s.task_kind) left.appendChild(el("span", "chip violet", KIND_LABEL[s.task_kind] || s.task_kind));
    left.appendChild(el("span", "chip " + (s.status === "running" ? "ok" : s.status === "completed" ? "solved" : ""), SESS_STATUS[s.status] || s.status));
    headEl.appendChild(left);

    if (s.task_id) {
      const right = el("div", "btn-row");
      const graphBtn = el("button", "btn btn-small", "攻击图谱");
      graphBtn.type = "button";
      graphBtn.addEventListener("click", () => go("#graph/" + encodeURIComponent(s.task_id)));
      const detailBtn = el("button", "btn btn-small", "任务详情");
      detailBtn.type = "button";
      detailBtn.addEventListener("click", () => go("#challenge/" + encodeURIComponent(s.task_id)));
      const repBtn = el("button", "btn btn-small", "下载报告 (.md)");
      repBtn.type = "button";
      repBtn.addEventListener("click", async () => {
        try {
          const md = await getText("/api/tasks/" + encodeURIComponent(s.task_id) + "/report.md");
          const blob = new Blob([md], { type: "text/markdown;charset=utf-8" });
          const url = URL.createObjectURL(blob);
          const a = document.createElement("a");
          a.href = url;
          a.setAttribute("download", "report-" + s.task_id + ".md");
          document.body.appendChild(a);
          a.click();
          a.remove();
          setTimeout(() => URL.revokeObjectURL(url), 1000);
        } catch (e) {
          toast("下载报告失败：" + e.message, true);
        }
      });
      right.append(graphBtn, detailBtn, repBtn);
      if (s.status === "running") {
        const stopBtn = el("button", "btn btn-small btn-bad", "停止任务");
        stopBtn.type = "button";
        stopBtn.addEventListener("click", () => stopOrResume(true));
        right.appendChild(stopBtn);
      } else if (s.status === "stopped") {
        const resBtn = el("button", "btn btn-small btn-solid", "恢复执行");
        resBtn.type = "button";
        resBtn.addEventListener("click", () => stopOrResume(false));
        right.appendChild(resBtn);
      }
      headEl.appendChild(right);
    }
  }

  function renderProgress(prog) {
    if (!progressEl) return;
    if (!prog) {
      progressEl.hidden = true;
      progressEl.replaceChildren();
      return;
    }
    progressEl.hidden = false;
    progressEl.replaceChildren();
    const strip = el("div", "chat-prog-grid");
    const metric = (lbl, val) => {
      const box = el("div", "chat-prog-cell");
      box.append(el("span", "muted", lbl), el("b", null, String(val)));
      strip.appendChild(box);
    };
    metric("任务状态", prog.status || "—");
    metric("在途干员", (prog.active_operators || 0) + " / 累计 " + (prog.total_operators || 0));
    metric("确认事实", prog.facts_count || 0);
    metric("发现漏洞", prog.vulns_count || 0);
    metric("目标进度", (prog.goals_total || 0) > 0 ? (prog.goals_reached || 0) + " / " + prog.goals_total : "开放探索");
    metric("已排除死路", prog.dead_ends_count || 0);
    progressEl.appendChild(strip);

    if (prog.highlights && prog.highlights.length) {
      const hl = el("div", "chat-highlights");
      hl.appendChild(el("div", "section-title", "最新进展与发现"));
      for (const f of prog.highlights.slice(0, 5)) {
        const row = el("div", "chat-hl-row");
        row.append(
          el("span", "chip " + (f.kind === "vuln" || f.kind === "goal_met" ? "solved" : ""), f.kind || "fact"),
          el("b", null, f.title || ""),
          el("span", "muted", f.summary ? " — " + f.summary.slice(0, 140) : "")
        );
        hl.appendChild(row);
      }
      progressEl.appendChild(hl);
    }
  }

  function renderThread(det) {
    if (!threadEl) return;
    threadEl.replaceChildren();
    const msgs = (det && det.messages) || [];
    if (!msgs.length) {
      threadEl.appendChild(el("div", "empty", "开始对话以创建任务", "直接描述你的授权渗透目标 URL/IP、本地源码目录，或点击下方示例快速体验。"));
      return;
    }
    for (const m of msgs) {
      const bubble = el("div", "chat-msg chat-msg-" + (m.role || "assistant"));
      const who = m.role === "user" ? "我" : m.role === "system" ? "系统" : "BlackLance 助手";
      const meta = el("div", "chat-msg-meta");
      meta.append(el("b", null, who), el("span", "muted", m.created_at ? dateTime(m.created_at) : ""));
      const body = el("div", "chat-msg-body", m.body || "");
      bubble.append(meta, body);
      threadEl.appendChild(bubble);
    }
  }

  function renderDraftCard() {
    if (!draftWrapEl) return;
    const det = state.chatDetail;
    const launched = !!(det && det.session && det.session.task_id);
    if (launched || (!draftForm && !showManualDraft)) {
      draftWrapEl.hidden = true;
      draftWrapEl.replaceChildren();
      return;
    }
    if (typeof document !== "undefined" && document.activeElement && typeof draftWrapEl.contains === "function" && draftWrapEl.contains(document.activeElement)) {
      // Do not clobber user's cursor while editing the draft card.
      return;
    }
    const f = draftForm || blankDraft("pentest");
    draftForm = f;
    draftWrapEl.hidden = false;
    draftWrapEl.replaceChildren();

    const card = el("div", "chat-draft-card");
    const head = el("div", "chat-draft-head");
    head.appendChild(el("b", null, "待确认任务草案（可编辑后一键启动多干员小队）"));
    const hideBtn = el("button", "btn btn-ghost btn-small", "收起");
    hideBtn.type = "button";
    hideBtn.addEventListener("click", () => { showManualDraft = false; draftForm = null; draftDirty = false; renderDraftCard(); });
    head.appendChild(hideBtn);
    card.appendChild(head);

    const grid = el("div", "form-grid");
    const addField = (label, nodeEl) => {
      const box = el("label", "field");
      box.append(el("span", null, label), nodeEl);
      grid.appendChild(box);
    };
    const mkText = (val, ph, onChange) => {
      const inp = el("input");
      inp.type = "text";
      inp.value = val || "";
      inp.placeholder = ph || "";
      inp.addEventListener("input", () => { draftDirty = true; onChange(inp.value); });
      return inp;
    };
    const mkArea = (val, ph, rows, onChange) => {
      const ta = el("textarea");
      ta.rows = rows || 2;
      ta.value = val || "";
      ta.placeholder = ph || "";
      ta.addEventListener("input", () => { draftDirty = true; onChange(ta.value); });
      return ta;
    };
    const kindSel = el("select");
    for (const [v, lbl] of [["pentest", "授权渗透测试 (pentest)"], ["audit", "源码安全审计 (audit)"], ["workflow", "本地工作流分析 (workflow)"]]) {
      const o = el("option", null, lbl); o.value = v; kindSel.appendChild(o);
    }
    kindSel.value = f.kind || "pentest";
    kindSel.addEventListener("change", () => { draftDirty = true; f.kind = kindSel.value; });

    addField("任务标题", mkText(f.title, "例如 Staging 门户渗透评估", (v) => { f.title = v; }));
    addField("任务模式", kindSel);
    addField("授权目标地址（每行一个 URL / IP:Port）", mkArea((f.addresses || []).join("\n"), "https://10.0.0.15:8443", 2, (v) => { f.addresses = linesToList(v); }));
    addField("本地源码 / 工作目录（绝对路径，审计/工作流必填）", mkText(f.workspace_dir, "/path/to/repo", (v) => { f.workspace_dir = v.trim(); }));
    addField("目标说明与背景", mkArea(f.role, "系统架构、测试重点等", 2, (v) => { f.role = v; }));
    addField("任务目标（每行一条，可选 id: 描述）", mkArea(goalsToText(f.goals), "auth-bypass: 检查越权与鉴权绕过", 2, (v) => { f.goals = textToGoals(v); }));
    addField("禁止项（每行一条，命中命令将立即拦截）", mkArea((f.forbidden || []).join("\n"), "denial of service", 2, (v) => { f.forbidden = linesToList(v); }));
    addField("已授权凭据 / 规则（可选，每行一条）", mkArea((f.credentials || []).join("\n"), "demo_user / DemoPass2026!", 2, (v) => { f.credentials = linesToList(v); }));

    card.appendChild(grid);
    const foot = el("div", "btn-row");
    foot.style.marginTop = "12px";
    foot.style.justifyContent = "flex-end";
    const launchBtn = el("button", "btn btn-solid", launching ? "正在启动小队…" : "确认并启动小队");
    launchBtn.type = "button";
    launchBtn.disabled = launching || state.chatCanLaunch === false;
    launchBtn.addEventListener("click", launchDraft);
    foot.appendChild(launchBtn);
    card.appendChild(foot);
    draftWrapEl.appendChild(card);
  }

  function page(root) {
    if (!root) return;
    if (mountedRoot !== root) mountShell(root);

    if (state.chatAvailable === false || state.chatCanLaunch === false) {
      bannerEl.hidden = false;
      bannerEl.replaceChildren(
        el("b", null, "提示："),
        el("span", "muted", state.chatReason || "当前以只读/平台靶场模式运行；如需通过对话启动非 CTF 任务，请使用 `-mode ui -target manual` 启动引擎。")
      );
    } else {
      bannerEl.hidden = true;
    }

    const det = state.chatDetail;
    const sid = det && det.session ? det.session.id : "";
    if (!draftDirty && sid && sid !== draftForSession) {
      draftForm = cloneDraft(det.draft);
      draftForSession = sid;
    } else if (!draftDirty && det && det.draft && !draftForm) {
      draftForm = cloneDraft(det.draft);
      draftForSession = sid;
    }

    if (quickRowEl) {
      quickRowEl.hidden = !!(det && det.session && det.session.task_id);
    }
    renderRail();
    renderPaneHeader(det);
    renderProgress(det && det.progress);
    renderThread(det);
    renderDraftCard();
    updateComposerState();
  }

  return { page };
};
