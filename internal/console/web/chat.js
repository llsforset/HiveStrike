/* 任务对话启动器（非 CTF 多模式：授权渗透、源码审计、本地工作流）。
   所有文本均经 textContent 写入，绝不使用 innerHTML。 */
window.makeChatPage = function (k) {
  "use strict";
  const { state, el, compact, money, clock, dateTime, postJSON, deleteJSON, getJSON, getText, go, schedule, paint, toast } = k;

  const KIND_LABEL = { workbench: "日常办公工作台", workflow: "本地工作流", pentest: "授权安全评估", audit: "源码安全审计" };
  const SESS_STATUS = { draft: "草案沟通中", running: "小队执行中", awaiting_review: "等待验收", stopped: "已停止", completed: "已完成" };
  const DELIV_STATUS = { pending: "待产出", checking: "核验中", needs_revision: "需修订", awaiting_review: "等待验收", accepted: "已验收交付", superseded: "历史版本" };
  const CHK_STATUS = { pending: "待查", testing: "排查中", finding: "发现问题", clean: "已核清", skipped: "跳过" };

  let composerText = "";
  let sending = false;
  let launching = false;
  let reviewing = false;
  let draftForm = null;        // editable local copy of draft
  let draftForSession = "";    // session ID draftForm belongs to
  let draftDirty = false;
  let showManualDraft = false;
  let reviewFeedback = "";
  let reviewFeedbackTask = "";
  let selectedDelivVersion = 0;
  let previewFileKey = "";
  let previewFileText = "";
  let previewLoading = false;
  let showChecklistTable = false;

  // Persistent DOM refs so polling never steals focus from the composer, draft, or review inputs.
  let mountedRoot = null;
  let railListEl = null;
  let headEl = null;
  let bannerEl = null;
  let progressEl = null;
  let reviewWrapEl = null;
  let threadEl = null;
  let draftWrapEl = null;
  let composerInput = null;
  let sendBtn = null;
  let quickRowEl = null;

  function missionPacks() {
    return (state.missions && Array.isArray(state.missions.packs)) ? state.missions.packs : [];
  }
  function packByKind(kind) {
    const k0 = String(kind || "").toLowerCase();
    return missionPacks().find((p) => String(p.kind || "").toLowerCase() === k0) || null;
  }
  function kindDisplayName(kind) {
    const p = packByKind(kind);
    return (p && p.name) || KIND_LABEL[kind] || kind || "";
  }

  function blankDraft(kind) {
    return {
      title: "",
      kind: kind || "workbench",
      write_policy: "",
      addresses: [],
      workspace_dir: "",
      role: "",
      goals: [],
      rules: [],
      forbidden: [],
      credentials: [],
      deliverables: [],
    };
  }

  function cloneDraft(d) {
    if (!d) return null;
    return {
      title: d.title || "",
      kind: d.kind || "workbench",
      write_policy: d.write_policy || "",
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
    selectedDelivVersion = 0;
    previewFileKey = "";
    previewFileText = "";
    reviewFeedback = "";
    reviewFeedbackTask = "";
    if (!id) {
      state.chatDetail = null;
      state.taskDeliverables = null;
      state.taskChecklist = null;
      paint();
      return;
    }
    try {
      state.chatDetail = await getJSON("/api/chat/sessions/" + encodeURIComponent(id));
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
    } catch (e) {
      if (toast) toast("加载对话失败：" + (e.message || e), true);
    }
    paint();
  }

  async function refreshTaskPanels(taskID) {
    if (!taskID) return;
    const [dRes, cRes] = await Promise.all([
      getJSON("/api/tasks/" + encodeURIComponent(taskID) + "/deliverables").catch(() => null),
      getJSON("/api/tasks/" + encodeURIComponent(taskID) + "/checklist").catch(() => null),
    ]);
    state.taskDeliverables = dRes;
    state.taskChecklist = cRes;
  }

  async function togglePreviewFile(taskID, ver, name) {
    const key = taskID + ":v" + ver + ":" + name;
    if (previewFileKey === key && !previewLoading) {
      previewFileKey = "";
      previewFileText = "";
      renderReviewPanel();
      return;
    }
    previewFileKey = key;
    previewFileText = "正在加载预览…";
    previewLoading = true;
    renderReviewPanel();
    try {
      const txt = await getText("/api/tasks/" + encodeURIComponent(taskID) + "/deliverables/" + encodeURIComponent(String(ver)) + "/file?name=" + encodeURIComponent(name));
      previewFileText = txt.length > 60000 ? txt.slice(0, 60000) + "\n\n…（内容过长，请点击下载查看完整文件）" : txt;
    } catch (e) {
      previewFileText = "预览失败：" + (e.message || e);
    } finally {
      previewLoading = false;
      renderReviewPanel();
    }
  }

  async function downloadDeliverableFile(taskID, ver, name) {
    try {
      const txt = await getText("/api/tasks/" + encodeURIComponent(taskID) + "/deliverables/" + encodeURIComponent(String(ver)) + "/file?download=1&name=" + encodeURIComponent(name));
      const blob = new Blob([txt], { type: "application/octet-stream" });
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.setAttribute("download", name.split("/").pop() || "deliverable");
      document.body.appendChild(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
    } catch (e) {
      if (toast) toast("下载失败：" + (e.message || e), true);
    }
  }

  async function submitDeliverableReview(taskID, ver, expectedSHA, action) {
    if (!taskID || !ver || reviewing) return;
    reviewing = true;
    renderReviewPanel();
    try {
      await postJSON("/api/tasks/" + encodeURIComponent(taskID) + "/deliverables/" + encodeURIComponent(String(ver)) + "/review", {
        action,
        expected_sha256: expectedSHA || "",
        feedback: reviewFeedback.trim(),
      });
      reviewFeedback = "";
      selectedDelivVersion = 0;
      if (toast) toast(action === "accept" ? ("已确认交付 v" + ver) : ("已退回 v" + ver + "，正在启动新一轮修订"));
      await refreshTaskPanels(taskID);
      if (state.chatSessionID) {
        state.chatDetail = await getJSON("/api/chat/sessions/" + encodeURIComponent(state.chatSessionID)).catch(() => state.chatDetail);
      }
      schedule();
    } catch (e) {
      if (e && e.status === 409) {
        if (toast) toast("检测到已有更新的交付版本，已自动刷新为最新版本，请重新确认", true);
        selectedDelivVersion = 0;
        await refreshTaskPanels(taskID);
      } else if (toast) {
        toast("验收操作失败：" + (e.message || e), true);
      }
    } finally {
      reviewing = false;
      paint();
    }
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
      el("p", "muted", "通用多智能体协作工作台：默认支持日常办公文档与报表交付验收，也可按需切换本地工作流、授权安全评估与源码审计场景包。")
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
    reviewWrapEl = el("div", "chat-review-wrap");
    reviewWrapEl.hidden = true;
    threadEl = el("div", "chat-thread");
    draftWrapEl = el("div", "chat-draft-wrap");
    draftWrapEl.hidden = true;

    const foot = el("div", "chat-composer");
    quickRowEl = el("div", "chat-quick-row");
    rebuildQuickPresets();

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

    pane.append(headEl, progressEl, reviewWrapEl, threadEl, draftWrapEl, foot);
    layout.append(rail, pane);
    root.appendChild(layout);
    mountedRoot = root;
  }

  let presetsKey = "";
  function rebuildQuickPresets() {
    if (!quickRowEl) return;
    const packs = missionPacks().filter((p) => !p.launcher_hidden);
    const items = [];
    for (const p of packs) {
      for (const pre of (p.chat_presets || [])) {
        if (pre && pre.label && pre.prompt) items.push([pre.label, pre.prompt]);
      }
    }
    if (!items.length) {
      items.push(
        ["月度经营报表", "请把 /path/to/reports 目录下的销售与退货 CSV 汇总为月度经营报表 monthly.csv 和 summary.md，金额统一保留两位小数，不要覆写原始文件。"],
        ["会议纪要整理", "请整理 /path/to/notes 目录下的会议文档，输出 minutes.md，包含决议、行动项和责任人，业务口径由我最终确认。"],
        ["Web 授权评估示例", "帮我对 https://10.0.0.15:8443 做一次授权安全评估，重点排查越权读取和输入校验问题，禁止拒绝服务(DoS)。"],
        ["源码审计示例", "帮我审计 /path/to/repo 目录下的后端源码，重点排查鉴权绕过、数据库查询构造和文件读取，给出精确文件行号。"]
      );
    }
    const nextKey = items.map((x) => x[0]).join("|");
    if (nextKey === presetsKey && quickRowEl.children && quickRowEl.children.length > 0) return;
    presetsKey = nextKey;
    quickRowEl.replaceChildren();
    for (const [label, sample] of items.slice(0, 6)) {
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
      if (!draftForm) draftForm = blankDraft("workbench");
      draftForSession = state.chatSessionID;
      draftDirty = true;
      renderDraftCard();
    });
    quickRowEl.appendChild(manualBtn);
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
      if (s.task_kind) meta.appendChild(el("span", "chip violet", kindDisplayName(s.task_kind)));
      const stCls = s.status === "running" ? "ok" : s.status === "completed" ? "solved" : (s.status === "stopped" || s.status === "awaiting_review") ? "warn" : "";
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
    if (s.task_kind) left.appendChild(el("span", "chip violet", kindDisplayName(s.task_kind)));
    left.appendChild(el("span", "chip " + (s.status === "running" ? "ok" : s.status === "completed" ? "solved" : s.status === "awaiting_review" ? "warn" : ""), SESS_STATUS[s.status] || s.status));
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

    // Orthogonal (Round x Phase x Deliverable Version) header bar.
    const pack = packByKind(prog.kind);
    const phases = (pack && Array.isArray(pack.phases)) ? pack.phases : [];
    if (prog.round || prog.phase || phases.length || prog.latest_version) {
      const pStrip = el("div", "phase-strip");
      if (prog.round > 0) pStrip.appendChild(el("span", "chip violet", "第 " + prog.round + " 轮"));
      if (prog.latest_version > 0) {
        const dCls = prog.deliverable_status === "accepted" ? "solved" : prog.deliverable_status === "awaiting_review" ? "warn" : prog.deliverable_status === "needs_revision" ? "bad" : "";
        pStrip.appendChild(el("span", "chip " + dCls, "交付 v" + prog.latest_version + " · " + (DELIV_STATUS[prog.deliverable_status] || prog.deliverable_status || "进行中")));
      }
      if (phases.length) {
        const idxNow = phases.findIndex((p) => p.id === prog.phase);
        for (let i = 0; i < phases.length; i++) {
          const ph = phases[i];
          const cls = "phase-pill" + (i === idxNow ? " active" : (idxNow >= 0 && i < idxNow ? " done" : ""));
          const pill = el("span", cls, ph.label || ph.id);
          if (ph.description) pill.title = ph.description;
          pStrip.appendChild(pill);
        }
      } else if (prog.phase_label || prog.phase) {
        pStrip.appendChild(el("span", "phase-pill active", prog.phase_label || prog.phase));
      }
      progressEl.appendChild(pStrip);
    }

    const strip = el("div", "chat-prog-grid");
    const metric = (lbl, val) => {
      const box = el("div", "chat-prog-cell");
      box.append(el("span", "muted", lbl), el("b", null, String(val)));
      strip.appendChild(box);
    };
    metric("当前阶段", prog.phase_label || prog.phase || prog.status || "—");
    const capTxt = prog.max_operators_cap > 0 ? (" / 上限 " + prog.max_operators_cap) : "";
    metric("并发干员", (prog.active_operators || 0) + capTxt + "（累计 " + (prog.total_operators || 0) + "）");
    metric("确认事实", prog.facts_count || 0);
    if (prog.checklist_stats && prog.checklist_stats.total > 0) {
      const cs = prog.checklist_stats;
      const done = (cs.clean || 0) + (cs.finding || 0) + (cs.skipped || 0);
      metric("覆盖清单", done + " / " + cs.total + (cs.finding ? ("（发现 " + cs.finding + "）") : ""));
    } else if (prog.vulns_count > 0 || prog.kind === "pentest" || prog.kind === "audit") {
      metric("发现问题", prog.vulns_count || 0);
    }
    if (prog.tokens_total > 0) {
      const costStr = prog.cost_usd > 0 ? (" · " + money(prog.cost_usd)) : "";
      metric("Token 用量", compact(prog.tokens_total) + costStr);
    } else {
      metric("目标进度", (prog.goals_total || 0) > 0 ? (prog.goals_reached || 0) + " / " + prog.goals_total : "交付驱动");
    }
    const delivP = (prog.deliverables_present || []).length;
    const delivM = (prog.deliverables_missing || []).length;
    if (delivP + delivM > 0) {
      metric("预期文件", delivM === 0 ? ("已就绪 " + delivP + "/" + (delivP + delivM)) : ("缺失 " + delivM + " 项"));
    }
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

  function renderReviewPanel() {
    if (!reviewWrapEl) return;
    const det = state.chatDetail;
    const taskID = det && det.session && det.session.task_id;
    const dlv = state.taskDeliverables && state.taskDeliverables.task_id === taskID ? state.taskDeliverables : null;
    const chk = state.taskChecklist && state.taskChecklist.task_id === taskID ? state.taskChecklist : null;
    const hasDeliv = !!(dlv && dlv.verdict && dlv.verdict.latest_version > 0);
    const hasChk = !!(chk && Array.isArray(chk.items) && chk.items.length > 0);

    if (!taskID || (!hasDeliv && !hasChk)) {
      reviewWrapEl.hidden = true;
      reviewWrapEl.replaceChildren();
      return;
    }
    if (typeof document !== "undefined" && document.activeElement && typeof reviewWrapEl.contains === "function" && reviewWrapEl.contains(document.activeElement) && document.activeElement.tagName === "TEXTAREA") {
      return;
    }
    if (reviewFeedbackTask !== taskID) {
      reviewFeedbackTask = taskID;
      reviewFeedback = "";
    }

    reviewWrapEl.hidden = false;
    reviewWrapEl.replaceChildren();

    // 1. Deliverable Version & Acceptance Review Card
    if (hasDeliv) {
      const verdict = dlv.verdict;
      const latestVer = verdict.latest_version;
      const history = Array.isArray(dlv.history) ? dlv.history : [];
      const versions = [];
      for (const h of history) {
        if (versions.indexOf(h.version) < 0) versions.push(h.version);
      }
      versions.sort((a, b) => b - a);
      const viewVer = (selectedDelivVersion > 0 && versions.indexOf(selectedDelivVersion) >= 0) ? selectedDelivVersion : latestVer;
      const filesOfVer = history.filter((h) => h.version === viewVer);
      const checksOfVer = (Array.isArray(dlv.all_checks) ? dlv.all_checks : verdict.checks || []).filter((c) => c.deliverable_version === viewVer);

      const box = el("div", "dlv-card");
      const top = el("div", "dlv-card-head");
      const titleRow = el("div", "btn-row");
      titleRow.appendChild(el("b", null, "交付物与验收结果"));
      const stCls = verdict.status === "accepted" ? "solved" : verdict.status === "awaiting_review" ? "warn" : verdict.status === "needs_revision" ? "bad" : "";
      titleRow.appendChild(el("span", "chip " + stCls, DELIV_STATUS[verdict.status] || verdict.status));
      if (verdict.reason) titleRow.appendChild(el("span", "muted", verdict.reason));
      top.appendChild(titleRow);

      if (versions.length > 1) {
        const verSel = el("select", "dlv-ver-sel");
        for (const v of versions) {
          const opt = el("option", null, "版本 v" + v + (v === latestVer ? "（最新）" : ""));
          opt.value = String(v);
          verSel.appendChild(opt);
        }
        verSel.value = String(viewVer);
        verSel.addEventListener("change", () => {
          selectedDelivVersion = Number(verSel.value) || latestVer;
          previewFileKey = "";
          previewFileText = "";
          renderReviewPanel();
        });
        top.appendChild(verSel);
      } else {
        top.appendChild(el("span", "chip", "版本 v" + viewVer));
      }
      box.appendChild(top);

      // Files of selected version
      if (filesOfVer.length) {
        const fl = el("div", "dlv-files");
        for (const f of filesOfVer) {
          const row = el("div", "dlv-file-row");
          const left = el("div", "dlv-file-info");
          left.append(
            el("b", null, f.logical_name),
            el("span", "muted", "  " + (f.size_bytes || 0) + " B · sha256:" + String(f.sha256 || "").slice(0, 10)),
            f.change_summary ? el("div", "muted", f.change_summary) : el("span", null, "")
          );
          const acts = el("div", "btn-row");
          const pKey = taskID + ":v" + f.version + ":" + f.logical_name;
          const prevBtn = el("button", "btn btn-small btn-ghost", previewFileKey === pKey ? "收起预览" : "查看文件");
          prevBtn.type = "button";
          prevBtn.addEventListener("click", () => togglePreviewFile(taskID, f.version, f.logical_name));
          const dlBtn = el("button", "btn btn-small", "下载");
          dlBtn.type = "button";
          dlBtn.addEventListener("click", () => downloadDeliverableFile(taskID, f.version, f.logical_name));
          acts.append(prevBtn, dlBtn);
          row.append(left, acts);
          fl.appendChild(row);
        }
        box.appendChild(fl);
      }

      if (previewFileKey && previewFileKey.indexOf(taskID + ":v" + viewVer + ":") === 0) {
        const pre = el("pre", "dlv-preview", previewFileText || "");
        box.appendChild(pre);
      }

      // Checks of selected version
      if (checksOfVer.length) {
        const cl = el("div", "dlv-checks");
        for (const c of checksOfVer) {
          const icon = c.status === "pass" ? "✓" : c.status === "fail" ? "✗" : c.status === "pending_human" ? "○" : "↻";
          const iCls = c.status === "pass" ? "ok" : c.status === "fail" ? "bad" : c.status === "pending_human" ? "warn" : "muted";
          const row = el("div", "dlv-check-row");
          row.append(
            el("span", "dlv-check-mark " + iCls, icon),
            el("span", "dlv-check-label", c.label || c.check_key),
            el("span", "chip", c.kind === "human" ? "人工" : "自动"),
            el("span", "muted", c.detail || "")
          );
          cl.appendChild(row);
        }
        box.appendChild(cl);
      }

      // Human Review Actions (latest version only, while not yet accepted)
      if (viewVer === latestVer && verdict.status !== "accepted") {
        const actWrap = el("div", "dlv-actions");
        const fb = el("textarea", "dlv-feedback");
        fb.rows = 2;
        fb.placeholder = "可选：填写人工复核意见（退回修订时会直接传给多干员小队进行新一轮修正；确认交付时记为验收备注）…";
        fb.value = reviewFeedback;
        fb.addEventListener("input", () => { reviewFeedback = fb.value; });
        const btns = el("div", "btn-row");
        const expectedSHA = (filesOfVer[0] && filesOfVer[0].sha256) || "";
        const rejectBtn = el("button", "btn btn-small btn-bad", reviewing ? "处理中…" : "退回修订");
        rejectBtn.type = "button";
        rejectBtn.disabled = reviewing;
        rejectBtn.addEventListener("click", () => submitDeliverableReview(taskID, latestVer, expectedSHA, "reject"));

        const acceptDisabled = reviewing || (verdict.failed_auto > 0) || (verdict.stale_checks > 0);
        const acceptBtn = el("button", "btn btn-small btn-solid", reviewing ? "处理中…" : "确认交付 v" + latestVer);
        acceptBtn.type = "button";
        acceptBtn.disabled = acceptDisabled;
        if (verdict.failed_auto > 0) acceptBtn.title = "存在未通过的自动校验项，需退回修订后才能确认交付";
        acceptBtn.addEventListener("click", () => submitDeliverableReview(taskID, latestVer, expectedSHA, "accept"));

        btns.append(rejectBtn, acceptBtn);
        actWrap.append(fb, btns);
        box.appendChild(actWrap);
      }
      reviewWrapEl.appendChild(box);
    }

    // 2. Coverage Checklist Panel (pentest / audit / workbench sub-tasks)
    if (hasChk) {
      const box = el("div", "dlv-card");
      const top = el("div", "dlv-card-head");
      const left = el("div", "btn-row");
      const st = chk.stats || {};
      left.append(
        el("b", null, "覆盖清单（" + (st.total || chk.items.length) + " 项）"),
        el("span", "chip solved", "已核清 " + (st.clean || 0)),
        el("span", "chip bad", "发现 " + (st.finding || 0)),
        el("span", "chip warn", "排查中 " + (st.testing || 0)),
        el("span", "chip", "待查 " + (st.pending || 0))
      );
      const toggleBtn = el("button", "btn btn-small btn-ghost", showChecklistTable ? "收起明细" : "展开明细");
      toggleBtn.type = "button";
      toggleBtn.addEventListener("click", () => { showChecklistTable = !showChecklistTable; renderReviewPanel(); });
      top.append(left, toggleBtn);
      box.appendChild(top);

      if (showChecklistTable) {
        const wrap = el("div", "chk-table-wrap");
        const tbl = el("table", "data-table");
        const thead = el("thead");
        const hr = el("tr");
        for (const h of ["目标 / 检查项", "分类", "状态", "证据", "备注"]) hr.appendChild(el("th", null, h));
        thead.appendChild(hr);
        const tbody = el("tbody");
        for (const it of chk.items) {
          const tr = el("tr");
          tr.appendChild(el("td", null, it.title || it.item_key));
          tr.appendChild(el("td", null, it.category || "—"));
          const sCls = it.status === "finding" ? "bad" : it.status === "clean" ? "solved" : it.status === "testing" ? "warn" : "";
          const tdSt = el("td");
          tdSt.appendChild(el("span", "chip " + sCls, CHK_STATUS[it.status] || it.status));
          tr.appendChild(tdSt);
          tr.appendChild(el("td", "mono", it.evidence_artifact_id || "—"));
          tr.appendChild(el("td", "muted", it.notes || ""));
          tbody.appendChild(tr);
        }
        tbl.append(thead, tbody);
        wrap.appendChild(tbl);
        box.appendChild(wrap);
      }
      reviewWrapEl.appendChild(box);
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
    const kindOpts = [];
    const visPacks = missionPacks().filter((p) => !p.launcher_hidden);
    if (visPacks.length) {
      for (const p of visPacks) kindOpts.push([p.kind, p.name + " (" + p.kind + ")"]);
    } else {
      kindOpts.push(
        ["workbench", "日常办公工作台 (workbench)"],
        ["workflow", "本地工作流分析 (workflow)"],
        ["pentest", "授权安全评估 (pentest)"],
        ["audit", "源码安全审计 (audit)"]
      );
    }
    const curKind = (f.kind || "workbench").trim();
    if (curKind && !kindOpts.some(([v]) => v === curKind)) {
      kindOpts.push([curKind, "自定义模板 (" + curKind + ")"]);
    }
    for (const [v, lbl] of kindOpts) {
      const o = el("option", null, lbl); o.value = v; kindSel.appendChild(o);
    }
    kindSel.value = curKind;
    kindSel.addEventListener("change", () => { draftDirty = true; f.kind = kindSel.value; });

    addField("任务标题", mkText(f.title, "例如 月度经营报表汇总 / Staging 渗透评估", (v) => { f.title = v; }));
    addField("任务模式", kindSel);
    addField("授权目标地址（每行一个 URL / IP:Port，纯本地任务可留空）", mkArea((f.addresses || []).join("\n"), "https://10.0.0.15:8443", 2, (v) => { f.addresses = linesToList(v); }));
    addField("本地源码 / 工作目录（绝对路径，办公/审计必填）", mkText(f.workspace_dir, "/path/to/workspace", (v) => { f.workspace_dir = v.trim(); }));
    addField("预期交付文件（每行一个路径，文件缺失前不会标完成）", mkArea((f.deliverables || []).join("\n"), "monthly.xlsx\nsummary.md", 2, (v) => { f.deliverables = linesToList(v); }));
    addField("任务专属规则（每行一条，仅对当前任务生效、绝不串味）", mkArea((f.rules || []).join("\n"), "金额统一保留两位小数\n不覆写原始 CSV 文件", 2, (v) => { f.rules = linesToList(v); }));
    addField("目标说明与背景", mkArea(f.role, "输入数据结构、口径要求或测试重点", 2, (v) => { f.role = v; }));
    addField("任务目标（每行一条，可选 id: 描述）", mkArea(goalsToText(f.goals), "monthly-report: 生成汇总报表并核对总额一致", 2, (v) => { f.goals = textToGoals(v); }));
    addField("任务禁止项（每行一条，仅对当前任务生效）", mkArea((f.forbidden || []).join("\n"), "denial of service", 2, (v) => { f.forbidden = linesToList(v); }));
    addField("已授权凭据 / 补充说明（可选，每行一条）", mkArea((f.credentials || []).join("\n"), "demo_user / DemoPass2026!", 2, (v) => { f.credentials = linesToList(v); }));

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
      rebuildQuickPresets();
      quickRowEl.hidden = !!(det && det.session && det.session.task_id);
    }
    renderRail();
    renderPaneHeader(det);
    renderProgress(det && det.progress);
    renderReviewPanel();
    renderThread(det);
    renderDraftCard();
    updateComposerState();
  }

  return { page };
};
