/* BlackLance · 任务工作台。所有任务文本通过 textContent 显示。 */
window.makeChatPage = function (k) {
  "use strict";
  const { state, el, compact, money, dateTime, postJSON, deleteJSON, getText, getBlob, go, schedule, paint, toast } = k;

  const SESS_STATUS = { draft: "草案", running: "执行中", awaiting_review: "待验收", stopped: "已停止", completed: "已完成" };
  const DELIV_STATUS = { pending: "待产出", checking: "核验中", needs_revision: "需修订", awaiting_review: "待验收", accepted: "已验收交付", superseded: "历史版本" };
  const CHK_STATUS = { pending: "待查", testing: "排查中", finding: "发现问题", clean: "已核清", skipped: "跳过" };

  let launching = false, reviewing = false;
  let draftForm = null, draftDirty = false;
  let selectedDelivVersion = 0;
  let previewFileKey = "", previewFileText = "";
  let previewLoading = false, showChecklistTable = false;
  let headEl, progressEl, reviewWrapEl, threadEl, draftWrapEl;

  function missionPacks() {
    return (state.missions && Array.isArray(state.missions.packs)) ? state.missions.packs : [];
  }
  function packByKind(kind) {
    const k0 = String(kind || "").toLowerCase();
    return missionPacks().find((p) => String(p.kind || "").toLowerCase() === k0) || null;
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

  // Small, self-contained SVGs keep the console usable on an offline host.
  const symbols = {
    tiles: "M4 4h6v6H4zM14 4h6v6h-6zM4 14h6v6H4zM14 14h6v6h-6z",
    close: "m6 6 12 12M6 18 18 6",
    mark: "M4 19 10 5M10 19l4-9M16 19l4-9M16 6l.5-1",
    next: "m9 6 6 6-6 6",
    send: "M12 20V4m-7 7 7-7 7 7",
    edit: "M13 5H5a2 2 0 0 0-2 2v12a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-8M10 14l.6-3L19 2.6 21.4 5 13 13.4z",
    file: "M5 3h9l5 5v13H5zM14 3v6h5M9 13h6m-6 4h4",
    folder: "M3 19V5h7l2 3h9v11zM3 11h18",
    data: "M4 6c0-4 16-4 16 0s-16 4-16 0v12c0 4 16 4 16 0V6M4 12c0 4 16 4 16 0",
    trash: "M4 6h16M9 6V3h6v3m-9 0 1 15h10l1-15m-8 4v7m4-7v7",
  };
  function icon(key) {
    const node = k.svgEl("svg", { viewBox: "0 0 24 24", class: "nav-icon", "aria-hidden": true });
    node.appendChild(k.svgEl("path", { d: symbols[key] }));
    return node;
  }
  function link(label, href, cls, symbol) {
    const a = el("a", cls, label);
    a.href = href;
    if (symbol) a.appendChild(icon(symbol));
    return a;
  }
  function action(label, cls, handler) {
    const b = el("button", cls, label);
    b.type = "button";
    b.addEventListener("click", handler);
    return b;
  }
  function status(item) {
    const key = item.status || "draft";
    return el("span", "task-state state-" + key, SESS_STATUS[key] || key);
  }
  function byUpdate() {
    return (state.chatSessions || []).slice().sort((a, b) => b.updated_at - a.updated_at);
  }
  const buffers = new Map();
  const busy = new Set();
  const drafts = new Map();
  const reviews = new Map();
  const paths = new Map();
  let current = null;
  let manualSession = "";
  function routeKey() {
    return state.view + "/" + (state.section || "") + "/" + (state.chatSessionID || "");
  }
  function canSend() {
    return state.chatAvailable && !state.connectionError;
  }
  function notice() {
    if (state.connectionError) return "连接中断，正在重试。页面保留了上一次同步的内容。";
    if (!state.chatReady) return "正在连接…";
    if (state.sessionError) return state.sessionError;
    if (!state.chatAvailable) return "";
    if (!state.chatCanLaunch) return "当前可以整理需求，暂时无法启动任务。";
    return "";
  }
  function refreshNotice() {
    const msg = notice();
    current.banner.hidden = !msg;
    current.banner.textContent = msg;
    current.banner.title = state.chatReason || "";
  }
  async function removeSession(item) {
    if (!window.confirm("确定删除「" + (item.title || "未命名任务") + "」的对话记录？删除后无法恢复。")) return;
    try {
      await deleteJSON("/api/chat/sessions/" + encodeURIComponent(item.id));
      buffers.delete(item.id);
      paths.delete(item.id);
      if (item.id === state.chatSessionID) go("#workspace");
      drafts.delete(item.id);
      reviews.delete(item.task_id);
      toast("已删除任务对话");
      schedule();
    } catch (e) { toast("删除失败：" + e.message, true); }
  }
  async function sendMessage(id, text) {
    if (!text || busy.has(id) || !canSend()) return;
    if (!id && state.section === "new" && !window.confirm("发送消息会另开一段对话，手动草案只保留在本页。继续吗？")) return;
    if (id && drafts.has(id) && !window.confirm("重新生成草案会替换本页尚未提交的修改。确认发送吗？")) return;
    busy.add(id);
    paint();
    const origin = routeKey();
    let sid = id;
    try {
      if (!sid) {
        const created = await postJSON("/api/chat/sessions", { title: Array.from(text).slice(0, 28).join("") });
        sid = created.session.id;
        buffers.delete("");
        paths.delete("");
        buffers.set(sid, text);
        busy.add(sid);
        if (origin === routeKey()) go("#chat/" + encodeURIComponent(sid));
      }
      const result = await postJSON("/api/chat/sessions/" + encodeURIComponent(sid) + "/send", { message: text });
      buffers.delete(sid);
      paths.delete(sid);
      if (result.draft) drafts.delete(sid);
      if (sid === state.chatSessionID) {
        state.chatDetail = result;
        if (result.draft) {
          draftForm = cloneDraft(result.draft);
          draftDirty = false;
          current.fold();
        }
      }
    } catch (e) {
      toast("发送失败，输入已保留。" + e.message, true);
    } finally {
      busy.delete(id);
      busy.delete(sid);
      schedule();
      paint();
    }
  }
  // A continuous ribbon drawn in the client's own palette, with no remote assets.
  function emblem() {
    const svg = k.svgEl("svg", { class: "emblem", viewBox: "-65 -65 130 130", "aria-hidden": "true" });
    const defs = k.svgEl("defs", {});
    const gradient = k.svgEl("linearGradient", { id: "silk", x1: "12%", y1: "14%", x2: "82%", y2: "94%" });
    for (const [offset, color] of [[0, "#ffb35f"], [.4, "#ff673d"], [.8, "#ea4731"], [1, "#a12931"]]) {
      gradient.appendChild(k.svgEl("stop", { offset, "stop-color": color }));
    }
    defs.appendChild(gradient);
    svg.appendChild(defs);
    for (let i = 0; i < 24; i++) {
      const u = i / 23;
      let path = "";
      for (let j = 0; j <= 120; j++) {
        const t = j * Math.PI / 60;
        const r = 25 + 22 * u + 9 * Math.sin(3 * t - 3.5 * u) + 3 * Math.cos(2 * t + 2 * u);
        const x = r * Math.cos(t);
        const y = r * Math.sin(t);
        path += (j ? "L" : "M") + x.toFixed(2) + " " + y.toFixed(2);
      }
      svg.appendChild(k.svgEl("path", { d: path + "Z", fill: "none", stroke: "url(#silk)", "stroke-width": 1.35, opacity: .94 }));
    }
    return svg;
  }

  // Keep the recent list independent of the currently displayed page.
  let recentSnapshot;
  function recentChats() {
    const list = document.querySelector?.("#recent-chats");
    if (!list || !list.replaceChildren) return;
    const items = state.chatSessions || [];
    const key = JSON.stringify([items, state.chatSessionID, state.view, state.chatReady]);
    if (key === recentSnapshot) return;
    recentSnapshot = key;
    const count = items.filter((s) => s.task_id && s.status === "awaiting_review").length;
    const badge = document.querySelector("#nav-reviews");
    badge.hidden = !count;
    badge.textContent = String(count);
    badge.setAttribute("aria-label", count + " 个任务待验收");
    const recent = byUpdate().slice(0, 15);
    const children = [];
    if (!recent.length) {
      const msg = state.chatReady ? "暂无对话" : "正在读取…";
      children.push(el("p", "empty-recent", msg));
    }
    for (const item of recent) {
      const title = item.title || "新对话";
      const row = link("", "#chat/" + encodeURIComponent(item.id), "recent-link");
      if (state.view === "workspace" && item.id === state.chatSessionID) row.setAttribute("aria-current", "page");
      row.appendChild(el("span", "recent-title", title));
      row.title = title + " · " + (SESS_STATUS[item.status] || "草案");
      if (["running", "awaiting_review"].includes(item.status)) {
        const dot = status(item);
        dot.replaceChildren(el("span", "sr-only", dot.textContent));
        row.appendChild(dot);
      }
      children.push(row);
    }
    list.replaceChildren(...children);
  }

  let historySnapshot;
  function history() {
    const mode = state.view;
    if (!["tasks", "reviews", "search"].includes(mode)) return;
    const query = document.querySelector("#history-query").value.toLowerCase().trim();
    const list = document.querySelector("#history-list");
    const review = mode === "reviews";
    const filter = document.querySelector("#history-filter").value;
    const all = byUpdate().filter((item) => {
      if (review && !(item.task_id && ["awaiting_review", "completed"].includes(item.status))) return false;
      if (filter && item.status !== filter) return false;
      return (item.title || "新对话").toLowerCase().includes(query);
    });
    if (review) all.sort((a, b) => Number(b.status === "awaiting_review") - Number(a.status === "awaiting_review"));
    const key = JSON.stringify([all, state.chatSessionID, query, filter, mode, state.chatReady, state.chatAvailable]);
    if (key === historySnapshot) return;
    historySnapshot = key;
    document.querySelector("#history-count").textContent = state.chatReady ? all.length + (mode === "search" ? " 个对话" : " 项任务") : "";
    list.replaceChildren();
    if (!all.length) {
      const empty = !state.chatReady ? "正在读取…" : query || filter ? "没有匹配的结果"
        : review ? "暂无待验收或已完成的任务" : mode === "tasks" ? "暂无任务" : "暂无对话";
      const placeholder = el("div", "index-empty");
      placeholder.append(icon(review ? "file" : "folder"), el("b", null, empty));
      if (!query && !filter && state.chatReady) {
        const hint = review ? "待验收和已完成的任务会显示在这里。" : "从首页开始一段新对话。";
        placeholder.append(el("p", "muted", hint), link(review ? "查看任务列表" : "返回首页", review ? "#tasks" : "#workspace", "btn"));
      }
      list.appendChild(placeholder);
      return;
    }
    let group = "";
    const midnight = new Date().setHours(0, 0, 0, 0);
    for (const item of all) {
      const age = midnight - item.updated_at * 1000;
      const label = review ? SESS_STATUS[item.status] : age <= 0 ? "今天" : age <= 604800000 ? "过去 7 天" : "更早";
      if (label !== group) {
        group = label;
        list.appendChild(el("h3", null, label));
      }
      const row = el("div", "history-item");
      const a = link("", (review ? "#reviews/" : "#chat/") + encodeURIComponent(item.id), "history-link");
      if (item.id === state.chatSessionID) a.setAttribute("aria-current", "page");
      const title = el("span", null, item.title || "新对话");
      title.title = title.textContent;
      const words = el("span", "history-words");
      words.append(title, el("small", "muted", "更新于 " + dateTime(item.updated_at)));
      a.append(icon(review ? "file" : "edit"), words, status(item), icon("next"));
      row.appendChild(a);
      if (!review && state.chatAvailable) {
        const del = action("", "top-btn", () => removeSession(item));
        del.appendChild(icon("trash"));
        del.setAttribute("aria-label", "删除对话 " + title.textContent);
        del.title = "删除对话";
        row.appendChild(del);
      }
      list.appendChild(row);
    }
  }
  function composer(id, deliveryOnly = false) {
    const box = el("div", "composer");
    const input = el("textarea", "prompt");
    input.rows = 1;
    input.id = deliveryOnly ? "review-feedback" : "task-prompt";
    input.setAttribute("aria-label", "消息");
    input.placeholder = "给 BlackLance 发消息…";
    const bar = el("div", "composer-tools");
    const directory = action("", "tool-btn", () => showTools("directory"));
    const template = action("", "tool-btn", () => showTools("template"));
    directory.append(icon("folder"), el("span", null, "工作目录"));
    template.append(icon("tiles"), el("span", null, "模板"));
    const tools = el("div", "composer-pop");
    tools.hidden = true;
    const attachment = el("div", "attached-path");
    const pathLabel = el("span");
    const remove = action("", "mini-btn", () => {
      paths.delete(id);
      sync();
      input.focus();
    });
    remove.setAttribute("aria-label", "移除工作目录");
    remove.appendChild(icon("close"));
    attachment.append(icon("folder"), pathLabel, remove);

    function hideTools() {
      tools.hidden = true;
      directory.setAttribute("aria-expanded", "false");
      template.setAttribute("aria-expanded", "false");
    }
    function showTools(which) {
      const toggling = !tools.hidden && tools.dataset.which === which;
      hideTools();
      if (toggling) return;
      tools.dataset.which = which;
      tools.replaceChildren();
      tools.hidden = false;
      const button = which === "directory" ? directory : template;
      button.setAttribute("aria-expanded", "true");
      if (which === "directory") {
        const field = el("input");
        field.type = "text";
        field.placeholder = "/path/to/workspace";
        field.value = paths.get(id) || "";
        field.setAttribute("aria-label", "工作目录的绝对路径");
        const apply = () => {
          const path = field.value.trim();
          if (path) paths.set(id, path);
          else paths.delete(id);
          hideTools();
          sync();
          input.focus();
        };
        const line = el("div", "path-line");
        line.append(field, action("确定", "btn btn-solid", apply));
        tools.append(el("b", null, "工作目录"), el("small", "muted", "输入运行引擎所在机器上的目录路径。发送时会附在消息里。"), line);
        field.addEventListener("keydown", (e) => {
          if (!e.isComposing && e.key === "Enter") { e.preventDefault(); apply(); }
        });
        field.focus();
      } else {
        for (const item of presets()) {
          const pick = action(item.label, "menu-option", () => {
            if (input.value.trim() && !window.confirm("用模板替换当前输入？")) return;
            const sample = paths.has(id) ? item.prompt.replace(/\/path\/to\/[\w-]+/, () => paths.get(id)) : item.prompt;
            buffers.set(id, sample);
            hideTools();
            sync();
            input.focus();
            const path = /\/path\/to\/[\w-]+/.exec(sample);
            if (path) input.setSelectionRange(path.index, path.index + path[0].length);
          });
          pick.prepend(icon(item.kind === "workflow" ? "data" : "file"));
          tools.appendChild(pick);
        }
        const manual = action("手动填写草案", "menu-option manual-option", () => {
          hideTools();
          if (id) current.edit();
          else go("#new");
        });
        manual.prepend(icon("edit"));
        tools.appendChild(manual);
        tools.querySelector("button")?.focus();
      }
    }
    box.addEventListener("keydown", (e) => {
      if (e.key === "Escape" && !tools.hidden) { hideTools(); input.focus(); }
    });
    box.addEventListener("focusout", (e) => {
      if (e.relatedTarget && !box.contains(e.relatedTarget)) hideTools();
    });
    input.addEventListener("focus", hideTools);
    const hint = el("small", "send-hint");
    hint.setAttribute("role", "status");
    const send = action("", "send", submit);
    send.setAttribute("aria-label", "发送");
    send.title = "发送 (Enter) · 换行 (Shift + Enter)";
    send.appendChild(icon("send"));
    bar.append(directory, template, hint, send);
    // Review uses the same editor, with its own version-bound buffer and explicit actions.
    let review = null;
    const reviewBar = el("div", "review-bar");
    const reviewLabel = el("b");
    const cancel = action("取消", "btn btn-ghost", () => setReview(null));
    const reject = action("退回修订", "btn btn-bad", () => decide("reject"));
    const accept = action("确认交付", "btn btn-solid", () => decide("accept"));
    reviewBar.append(reviewLabel, cancel, reject, accept);
    function setReview(target, focus = true) {
      if (!review && !target) return;
      review = target;
      sync();
      if (focus) input.focus();
    }
    function decide(decision) {
      if (!review || reviewing || !canSend()) return;
      const { task, version, sha } = review;
      submitDeliverableReview(task, version, sha, decision, input.value.trim());
    }
    box.append(attachment, input, bar, reviewBar, tools);
    function fit() {
      input.style.height = "auto";
      input.style.height = Math.min(190, input.scrollHeight) + "px";
    }
    function sync() {
      const pending = busy.has(id);
      const dlv = state.taskDeliverables;
      const verdict = dlv?.verdict;
      if (review && (review.task !== dlv?.task_id || review.version !== verdict?.latest_version ||
          verdict?.status === "accepted" || (selectedDelivVersion && selectedDelivVersion !== review.version))) {
        review = null;
      }
      box.hidden = deliveryOnly && !review;
      const saved = review && reviews.get(review.task);
      const val = review ? (saved?.version === review.version ? saved.value : "") : (buffers.get(id) || "");
      if (input.value !== val) { input.value = val; fit(); }
      const path = paths.get(id);
      pathLabel.textContent = path || "";
      pathLabel.title = path || "";
      attachment.hidden = !path || !!review;
      bar.hidden = !!review;
      reviewBar.hidden = !review;
      input.setAttribute("aria-label", review ? "验收意见" : "消息");
      if (review) {
        hideTools();
        input.placeholder = "填写验收备注或修订要求…";
        input.readOnly = reviewing;
        reviewLabel.textContent = "验收 v" + review.version;
        cancel.disabled = reviewing;
        reject.disabled = reviewing || !canSend();
        accept.disabled = reject.disabled || verdict.failed_auto > 0 || verdict.stale_checks > 0;
        return;
      }
      const running = !!state.chatDetail?.session?.task_id;
      template.hidden = directory.hidden = running;
      if (running || pending) hideTools();
      template.disabled = directory.disabled = pending;
      input.readOnly = pending;
      send.disabled = pending || !canSend() || !val.trim() || !!(id && !state.chatDetail);
      hint.textContent = pending ? "正在发送…" : state.chatReady && !state.chatAvailable ? "只读" : "";
      hint.title = state.chatReason || "";
      input.placeholder = running ? "补充说明或提出修改意见…" : "给 BlackLance 发消息…";
    }
    function submit() {
      if (deliveryOnly || review || send.disabled) return;
      hideTools();
      const val = input.value.trim(), path = paths.get(id);
      sendMessage(id, path && !val.includes(path) ? val + "\n\n工作目录：" + path : val);
    }
    input.addEventListener("input", () => {
      if (review) reviews.set(review.task, { version: review.version, value: input.value });
      else buffers.set(id, input.value);
      fit();
      sync();
    });
    input.addEventListener("reset-composer", () => {
      if (busy.has(id)) return;
      paths.delete(id);
      buffers.delete(id);
      hideTools();
      sync();
      input.focus();
    });
    input.addEventListener("keydown", (e) => {
      if (review) {
        if (e.key === "Escape" && !reviewing && !e.isComposing) setReview(null);
        return;
      }
      if (e.key !== "Enter" || e.shiftKey || e.isComposing || e.keyCode === 229) return;
      if (window.matchMedia("(pointer: coarse)").matches && !e.ctrlKey && !e.metaKey) return;
      e.preventDefault();
      submit();
    });
    sync();
    return { box, input, sync, hideTools, setReview };
  }


  function presets() {
    const packs = missionPacks().filter((p) => !p.launcher_hidden && (["workbench", "workflow"].includes(p.kind) || p.policy_name === "workbench"));
    const items = packs.flatMap((p) => (p.chat_presets || []).filter((it) => it.label && it.prompt).map((it) => ({ ...it, kind: p.kind })));
    if (missionPacks().length) return items;
    return [
      { label: "月度经营报表", prompt: "请汇总 /path/to/reports 目录下的销售与退货数据，输出 monthly.csv 和 summary.md，列出异常项并保留原始文件。" },
      { label: "会议纪要整理", prompt: "请整理 /path/to/notes 下的会议记录，生成 minutes.md，列出结论、责任人、行动项和截止日期。" },
      { label: "本地日志与数据分析", kind: "workflow", prompt: "请分析 /path/to/workspace 下的日志与数据表，整理时间线并输出 report.md。" },
    ];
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
      const blob = await getBlob("/api/tasks/" + encodeURIComponent(taskID) + "/deliverables/" + encodeURIComponent(String(ver)) + "/file?name=" + encodeURIComponent(name));
      if (previewFileKey !== key) return;
      if (!/\.(txt|csv|md|json|log|yaml|yml|tsv|xml|html)$/i.test(name) && !/^text\//i.test(blob.type)) {
        previewFileText = "此文件请下载后查看。";
        return;
      }
      const txt = await blob.slice(0, 240000).text();
      if (previewFileKey !== key) return;
      previewFileText = txt.length > 60000 ? txt.slice(0, 60000) + "\n\n…（内容过长，请点击下载查看完整文件）" : txt;
    } catch (e) {
      if (previewFileKey !== key) return;
      previewFileText = "预览失败：" + (e.message || e);
    } finally {
      if (previewFileKey === key) {
        previewLoading = false;
        renderReviewPanel();
      }
    }
  }

  async function downloadDeliverableFile(taskID, ver, name) {
    try {
      const blob = await getBlob("/api/tasks/" + encodeURIComponent(taskID) + "/deliverables/" + encodeURIComponent(String(ver)) + "/file?download=1&name=" + encodeURIComponent(name));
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

  async function submitDeliverableReview(taskID, ver, expectedSHA, action, feedback) {
    if (!taskID || !ver || reviewing) return;
    reviewing = true;
    paint();
    try {
      await postJSON("/api/tasks/" + encodeURIComponent(taskID) + "/deliverables/" + encodeURIComponent(String(ver)) + "/review", {
        action,
        expected_sha256: expectedSHA || "",
        feedback,
      });
      reviews.delete(taskID);
      if (state.chatDetail?.session?.task_id === taskID) {
        current.writer.setReview(null, false);
        selectedDelivVersion = 0;
      }
      toast(action === "accept" ? ("已确认交付 v" + ver) : ("已退回 v" + ver + "，等待修订"));
      schedule();
    } catch (e) {
      if (e && e.status === 409) {
        if (toast) toast("检测到已有更新的交付版本，已自动刷新为最新版本，请重新确认", true);
        if (state.chatDetail?.session?.task_id === taskID) {
          selectedDelivVersion = 0;
          current.writer.setReview(null, false);
        }
        schedule();
      } else if (toast) {
        toast("验收操作失败：" + (e.message || e), true);
      }
    } finally {
      reviewing = false;
      paint();
    }
  }

  function renderPaneHeader(det) {
    if (!headEl) return;
    headEl.replaceChildren();
    const s = det?.session;
    if (s?.task_id) {
      const right = el("div", "btn-row");
      const repBtn = el("button", "btn btn-small", "下载报告");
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
      right.appendChild(repBtn);
      if (state.chatAvailable && s.status === "running") {
        const stopBtn = el("button", "btn btn-small btn-bad", "停止任务");
        stopBtn.type = "button";
        stopBtn.addEventListener("click", () => stopOrResume(true));
        right.appendChild(stopBtn);
      } else if (state.chatAvailable && s.status === "stopped") {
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
      const phase = phases.find((item) => item.id === prog.phase);
      if (phase?.description && pack.policy_name === "workbench") {
        const guide = el("div", "phase-guide");
        guide.append(el("b", null, phase.label), el("span", null, phase.description));
        progressEl.appendChild(guide);
      }
    }

    const strip = el("div", "chat-prog-grid");
    const metric = (lbl, val) => {
      const box = el("div", "chat-prog-cell");
      box.append(el("span", "muted", lbl), el("b", null, String(val)));
      strip.appendChild(box);
    };
    if (pack?.policy_name === "workbench" && phases.length) {
      metric("任务目标", prog.goals_total ? (prog.goals_reached || 0) + " / " + prog.goals_total : "按交付验收");
    } else metric("当前阶段", prog.phase_label || prog.phase || prog.status || "—");
    const capTxt = prog.max_operators_cap > 0 ? (" / 上限 " + prog.max_operators_cap) : "";
    metric("活跃 Agent", (prog.active_operators || 0) + capTxt + "（累计 " + (prog.total_operators || 0) + "）");
    if (pack?.policy_name === "workbench") {
      metric("自动校验", (prog.passed_auto || 0) + " 通过 · " + (prog.failed_auto || 0) + " 失败");
    } else metric("确认事实", prog.facts_count || 0);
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
      if (pack?.policy_name !== "workbench" || !phases.length) metric("目标进度", (prog.goals_total || 0) > 0 ? (prog.goals_reached || 0) + " / " + prog.goals_total : "交付驱动");
    }
    const delivP = (prog.deliverables_present || []).length;
    const delivM = (prog.deliverables_missing || []).length;
    if (delivP + delivM > 0) {
      metric("预期文件", delivM === 0 ? ("已就绪 " + delivP + "/" + (delivP + delivM)) : ("缺失 " + delivM + " 项"));
    }
    progressEl.appendChild(strip);

    const files = [...(prog.deliverables_present || []), ...(prog.deliverables_missing || [])];
    if (prog.workspace_dir || files.length) {
      const area = el("div", "chat-highlights");
      area.appendChild(el("h3", null, "工作目录与交付文件"));
      if (prog.workspace_dir) area.appendChild(el("div", "mono muted", prog.workspace_dir));
      for (const file of files) {
        const row = el("div", "file-line");
        const present = prog.deliverables_present?.includes(file);
        row.append(icon("file"), el("span", null, file), el("span", "chip " + (present ? "solved" : ""), present ? "已生成" : "待生成"));
        area.appendChild(row);
      }
      progressEl.appendChild(area);
    }
    if (prog.highlights && prog.highlights.length) {
      const hl = el("div", "chat-highlights");
      hl.appendChild(el("h3", null, "最新进展"));
      for (const f of prog.highlights.slice(0, 5)) {
        const row = el("div", "chat-hl-row");
        row.append(
          el("span", "chip " + (f.kind === "vuln" || f.kind === "goal_met" ? "solved" : ""), f.kind === "note" ? "记录" : f.kind || "进展"),
          el("b", null, f.title || ""),
          el("span", "muted", f.summary ? " — " + f.summary : "")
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
    reviewWrapEl.hidden = false;
    reviewWrapEl.replaceChildren();

    // 1. Deliverable Version & Acceptance Review Card
    if (hasDeliv) {
      const verdict = dlv.verdict;
      const latestVer = verdict.latest_version;
      const history = Array.isArray(dlv.history) ? dlv.history : [];
      const versions = [latestVer];
      for (const h of history) {
        if (versions.indexOf(h.version) < 0) versions.push(h.version);
      }
      versions.sort((a, b) => b - a);
      const viewVer = (selectedDelivVersion > 0 && versions.indexOf(selectedDelivVersion) >= 0) ? selectedDelivVersion : latestVer;
      const filesOfVer = viewVer === latestVer && verdict.files?.length
        ? verdict.files : history.filter((h) => h.version === viewVer);
      const checksOfVer = (Array.isArray(dlv.all_checks) ? dlv.all_checks : verdict.checks || []).filter((c) => c.deliverable_version === viewVer);

      const box = el("div", "dlv-card");
      const top = el("div", "dlv-card-head");
      const titleRow = el("div", "btn-row");
      titleRow.appendChild(el("b", null, viewVer === latestVer ? "交付文件" : "历史版本 · 只读"));
      const stCls = verdict.status === "accepted" ? "solved" : verdict.status === "awaiting_review" ? "warn" : verdict.status === "needs_revision" ? "bad" : "";
      if (viewVer === latestVer) titleRow.appendChild(el("span", "chip " + stCls, DELIV_STATUS[verdict.status] || verdict.status));
      if (viewVer === latestVer && verdict.reason) titleRow.appendChild(el("span", "muted", verdict.reason));
      top.appendChild(titleRow);

      if (versions.length > 1) {
        const verSel = el("select", "dlv-ver-sel");
        verSel.setAttribute("aria-label", "交付版本");
        for (const v of versions) {
          const opt = el("option", null, "版本 v" + v + (v === latestVer ? "（最新）" : ""));
          opt.value = String(v);
          verSel.appendChild(opt);
        }
        verSel.value = String(viewVer);
        verSel.addEventListener("change", () => {
          selectedDelivVersion = Number(verSel.value) || latestVer;
          current.writer.sync();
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
            el("span", "muted", "  ·  " + k.num(f.size_bytes || 0) + " B"),
            f.change_summary ? el("div", "muted", f.change_summary) : el("span", null, "")
          );
          if (f.sha256) left.title = "SHA-256 " + f.sha256;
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
      if (viewVer === latestVer && verdict.status !== "accepted" && state.chatAvailable) {
        const actWrap = el("div", "dlv-actions");
        const start = action("验收与修订", "btn btn-solid", () => {
          current.writer.setReview({ task: taskID, version: latestVer, sha: filesOfVer[0]?.sha256 || "" });
        });
        start.disabled = reviewing || !canSend() || busy.has(state.chatSessionID);
        if (verdict.failed_auto > 0 || verdict.stale_checks > 0) {
          actWrap.appendChild(el("div", "workspace-note", verdict.failed_auto > 0 ? "自动校验未通过，请先退回修订。" : "校验结果已过期，等待新结果后才能确认。"));
        }
        actWrap.appendChild(start);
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

  function renderDraftCard() {
    if (!draftWrapEl) return;
    const f = draftForm;
    draftWrapEl.hidden = false;
    draftWrapEl.replaceChildren();

    const card = el("div", "chat-draft-card");
    const head = el("div", "chat-draft-head");
    head.appendChild(el("b", null, "任务草案"));
    head.appendChild(el("span", "muted", "确认后才会启动 · 未提交的编辑仅保留在本页"));
    card.appendChild(head);

    const grid = el("fieldset", "form-grid");
    grid.disabled = launching || busy.has(state.chatSessionID);
    function edited() {
      draftDirty = true;
      drafts.set(state.chatSessionID, f);
    }
    const addField = (label, nodeEl, wide = false) => {
      const box = el("label", wide ? "field wide" : "field");
      box.append(el("span", null, label), nodeEl);
      grid.appendChild(box);
    };
    const mkText = (val, ph, onChange) => {
      const inp = el("input");
      inp.type = "text";
      inp.value = val || "";
      inp.placeholder = ph || "";
      inp.addEventListener("input", () => { edited(); onChange(inp.value); });
      return inp;
    };
    const mkArea = (val, ph, rows, onChange) => {
      const ta = el("textarea");
      ta.rows = rows || 2;
      ta.value = val || "";
      ta.placeholder = ph || "";
      ta.addEventListener("input", () => { edited(); onChange(ta.value); });
      return ta;
    };
    const kindSel = el("select");
    const kindOpts = [];
    const visPacks = missionPacks().filter((p) => !p.launcher_hidden && (p.policy_name === "workbench" || ["workbench", "workflow", f.kind].includes(p.kind)));
    if (visPacks.length) {
      for (const p of visPacks) kindOpts.push([p.kind, p.name + " (" + p.kind + ")"]);
    } else {
      kindOpts.push(
        ["workbench", "日常办公工作台 (workbench)"],
        ["workflow", "本地工作流分析 (workflow)"],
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
    kindSel.addEventListener("change", () => {
      const next = kindSel.value;
      if (next === f.kind) return;
      if ((f.credentials.length || f.addresses.length) && !window.confirm("切换场景将清除原场景的地址和凭据，确定继续？")) {
        kindSel.value = f.kind;
        return;
      }
      edited();
      f.kind = next;
      f.addresses = [];
      f.credentials = [];
      f.write_policy = "";
      renderDraftCard();
    });
    const local = ["workbench", "workflow"].includes(curKind) || packByKind(curKind)?.policy_name === "workbench";

    addField("任务标题", mkText(f.title, "例如 12 月经营报表汇总", (v) => { f.title = v; }));
    addField("任务模式", kindSel);
    if (!local || f.addresses.length) addField("授权目标地址（每行一个 URL / IP:Port，纯本地任务可留空）", mkArea((f.addresses || []).join("\n"), "https://10.0.0.15:8443", 2, (v) => { f.addresses = linesToList(v); }));
    addField("工作目录（引擎所在机器的绝对路径）", mkText(f.workspace_dir, "/path/to/workspace", (v) => { f.workspace_dir = v.trim(); }), true);
    addField("背景与要求", mkArea(f.role, "输入资料、数据结构和业务口径", 2, (v) => { f.role = v; }), true);
    addField("任务目标（每行一项）", mkArea(goalsToText(f.goals), "汇总报表并核对总额一致", 2, (v) => { f.goals = textToGoals(v); }));
    addField("交付文件（每行一个相对路径）", mkArea((f.deliverables || []).join("\n"), "monthly.csv\nsummary.md", 2, (v) => { f.deliverables = linesToList(v); }));
    addField("处理规则（每行一条）", mkArea((f.rules || []).join("\n"), "金额统一保留两位小数", 2, (v) => { f.rules = linesToList(v); }));
    addField("限制条件（每行一条）", mkArea((f.forbidden || []).join("\n"), "不得覆盖原始文件", 2, (v) => { f.forbidden = linesToList(v); }));
    if (!local || f.credentials.length) addField("已授权凭据 / 补充说明（可选，每行一条）", mkArea((f.credentials || []).join("\n"), "demo_user / DemoPass2026!", 2, (v) => { f.credentials = linesToList(v); }));

    card.appendChild(grid);
    const foot = el("div", "btn-row");
    foot.classList.add("launch-row");
    const launchBtn = el("button", "btn btn-solid", launching ? "正在启动…" : "确认并启动任务");
    launchBtn.type = "button";
    launchBtn.disabled = launching || busy.has(state.chatSessionID) || !state.chatCanLaunch || !canSend();
    launchBtn.addEventListener("click", launchDraft);
    const fold = state.section === "new"
      ? action("返回对话", "btn btn-ghost", () => go("#workspace"))
      : action("收起", "btn btn-ghost", () => current.fold());
    foot.append(fold, launchBtn);
    card.appendChild(foot);
    draftWrapEl.appendChild(card);
  }

  async function launchDraft() {
    if (!draftForm || launching || !state.chatCanLaunch || !canSend()) return;
    const origin = routeKey();
    const manual = state.section === "new";
    const draft = cloneDraft(draftForm);
    if (["workbench", "workflow"].includes(draft.kind) && !draft.workspace_dir) {
      toast("请填写引擎可访问的工作目录", true);
      return;
    }
    let sid = state.chatSessionID || manualSession;
    launching = true;
    paint();
    try {
      if (!sid) {
        const created = await postJSON("/api/chat/sessions", { title: draft.title || "新任务" });
        sid = manualSession = created.session.id;
      }
      const result = await postJSON("/api/chat/sessions/" + encodeURIComponent(sid) + "/launch", { draft });
      drafts.delete(manual ? "" : sid);
      if (manual) {
        manualSession = "";
        buffers.delete("");
        paths.delete("");
      }
      if (origin === routeKey()) {
        draftDirty = false;
        if (manual) go("#chat/" + encodeURIComponent(sid));
        else {
          state.chatDetail = result;
          current.fold();
        }
      }
      toast("任务已启动");
      schedule();
    } catch (e) {
      toast("启动失败：" + e.message, true);
    } finally {
      launching = false;
      paint();
    }
  }
  async function stopOrResume(stop) {
    const sid = state.chatSessionID;
    if (!sid || busy.has(sid)) return;
    if (stop && !window.confirm("确定要停止当前任务吗？")) return;
    busy.add(sid);
    try {
      const url = "/api/chat/sessions/" + encodeURIComponent(sid) + (stop ? "/stop" : "/resume");
      const result = await postJSON(url, {});
      if (sid === state.chatSessionID) state.chatDetail = result;
      toast(stop ? "已请求停止任务" : "已恢复任务执行");
      schedule();
    } catch (e) { toast(e.message || "操作失败", true); }
    finally { busy.delete(sid); paint(); }
  }

  function message(role, text, time) {
    const item = el("article", "message message-" + role);
    if (role === "assistant") {
      const author = el("div", "message-author");
      author.append(icon("mark"), el("b", null, "BlackLance"));
      item.appendChild(author);
    }
    const body = el("div", "message-body");
    if (role !== "assistant") body.textContent = text;
    else {
      // Display common formatting with text nodes only. Never interpret model HTML.
      for (const token of text.split(/(\x60\x60\x60[\s\S]*?\x60\x60\x60|\x60[^\x60\n]+\x60|\*\*[^*\n]+\*\*)/g)) {
        if (token.startsWith("\x60\x60\x60") && token.endsWith("\x60\x60\x60")) {
          body.appendChild(el("pre", null, token.slice(3, -3).replace(/^\w*\n/, "")));
        } else if (token.startsWith("\x60") && token.endsWith("\x60")) {
          body.appendChild(el("code", null, token.slice(1, -1)));
        } else if (token.startsWith("**") && token.endsWith("**")) {
          body.appendChild(el("b", null, token.slice(2, -2)));
        } else if (token) body.appendChild(document.createTextNode(token));
      }
    }
    if (time) item.title = dateTime(time);
    item.appendChild(body);
    return item;
  }
  function renderThread(det, pending) {
    threadEl.replaceChildren();
    const msgs = det?.messages || [];
    for (const m of msgs) {
      if (m === msgs[0] && m.role === "assistant" && m.body?.startsWith("你好！告诉我你想开展的任务")) continue;
      threadEl.appendChild(message(m.role || "assistant", m.body || "", m.created_at));
    }
    if (pending) {
      const last = msgs[msgs.length - 1];
      if (!last || last.role !== "user" || last.body !== pending) threadEl.appendChild(message("user", pending));
      const reply = message("assistant", "正在整理…");
      reply.classList.add("pending-reply");
      threadEl.appendChild(reply);
    }
  }

  function conversation(root) {
    const id = state.chatSessionID;
    const view = current;
    const manual = state.section === "new";
    const welcome = !id && !manual;
    const scroll = el("div", "conversation-scroll");
    const column = el("div", "message-column");
    const intro = el("div", "salute");
    if (welcome) intro.append(emblem(), el("h1", null, "有什么可以帮你？"));
    const writer = composer(id);
    view.writer = writer;
    threadEl = el("div", "messages");
    threadEl.setAttribute("role", "log");
    const brief = el("article", "brief");
    const summary = el("div", "brief-summary");
    draftWrapEl = el("div", "chat-draft-wrap");
    brief.append(summary, draftWrapEl);
    const live = el("div", "task-live");
    const progress = el("details", "progress-details");
    const progressTitle = el("summary");
    progressEl = el("div", "chat-progress");
    progress.append(progressTitle, progressEl);
    headEl = el("div", "run-actions");
    live.append(progress, headEl);
    reviewWrapEl = el("div", "chat-review-wrap");
    const jump = action("↓", "jump", () => { scroll.scrollTop = scroll.scrollHeight; });
    jump.hidden = true;
    jump.setAttribute("aria-label", "回到最新消息");
    scroll.addEventListener("scroll", () => {
      jump.hidden = scroll.scrollHeight - scroll.scrollTop - scroll.clientHeight < 100;
    });
    const footer = el("div", "compose-area");
    footer.append(jump, writer.box, view.banner);
    column.append(threadEl, brief, live, reviewWrapEl);
    scroll.appendChild(column);
    root.classList.toggle("fresh", welcome);
    root.append(intro, scroll, footer);
    scroll.hidden = welcome;
    intro.hidden = !welcome;
    if (!manual && !document.querySelector?.("dialog[open]") && window.matchMedia?.("(pointer: fine)").matches) {
      writer.input.focus();
    }
    draftForm = drafts.get(id) || null;
    draftDirty = !!draftForm;
    if (manual && !draftForm) {
      draftForm = blankDraft("workbench");
      draftForm.workspace_dir = paths.get("") || "";
      draftForm.role = buffers.get("") || "";
    }
    selectedDelivVersion = 0;
    previewFileKey = previewFileText = "";
    showChecklistTable = previewLoading = false;
    let editing = manual, lastMessages, lastHead, lastProgress, lastReview, lastBrief;
    view.edit = () => {
      editing = true;
      if (!draftForm) draftForm = blankDraft("workbench");
      lastBrief = "";
      view.update();
      draftWrapEl.querySelector("input")?.focus();
    };
    function updateBrief(det) {
      const saved = det?.draft;
      const launched = !!det?.session?.task_id;
      if (!draftDirty && saved) draftForm = cloneDraft(saved);
      brief.hidden = launched || !draftForm || busy.has(id) || (!manual && !id);
      if (brief.hidden) return;
      const key = JSON.stringify([editing, draftDirty ? null : draftForm, state.chatCanLaunch, canSend(), launching, missionPacks().map((p) => p.kind)]);
      if (lastBrief === key) return;
      const focused = draftWrapEl.contains?.(document.activeElement) && document.activeElement?.matches?.("input,select,textarea");
      if (focused && draftDirty && !launching && editing) return;
      lastBrief = key;
      summary.hidden = editing;
      draftWrapEl.hidden = !editing;
      if (editing) { renderDraftCard(); return; }
      const top = el("div", "brief-heading");
      top.append(icon("file"), el("b", null, draftForm.title || "任务草案"));
      const buttons = el("div", "btn-row");
      const run = action(launching ? "正在启动…" : "确认并启动", "btn btn-solid", launchDraft);
      run.disabled = launching || !state.chatCanLaunch || !canSend();
      buttons.append(action("编辑草案", "btn btn-ghost", view.edit), run);
      summary.replaceChildren(top);
      for (const [label, value] of [
        ["目标", draftForm.goals.map((g) => g.text).join("、") || draftForm.role],
        ["目录", draftForm.workspace_dir], ["交付", draftForm.deliverables.join("、")],
        ["规则", [...draftForm.rules, ...draftForm.forbidden].join("、")],
      ]) {
        if (!value) continue;
        const line = el("div", "brief-line");
        line.append(el("span", "muted", label), el("span", null, value));
        summary.appendChild(line);
      }
      summary.appendChild(buttons);
    }
    view.fold = () => {
      editing = false;
      lastBrief = "";
      view.update();
    };
    return () => {
      writer.sync();
      const det = state.chatDetail, s = det?.session;
      const title = s?.title || (manual ? "新草案" : "");
      const crumb = document.querySelector?.("#crumb");
      if (crumb && crumb.textContent !== title) crumb.textContent = title;
      document.title = title ? title + " · BlackLance" : "BlackLance";
      if (welcome) return;
      const atBottom = scroll.scrollHeight - scroll.clientHeight - scroll.scrollTop < 90;
      const pending = busy.has(id) ? buffers.get(id) : "";
      const msgsKey = JSON.stringify([det?.messages, pending, state.sessionError]);
      const initial = lastMessages === undefined || (!view.received && !!s);
      if (s) view.received = true;
      if (msgsKey !== lastMessages) {
        lastMessages = msgsKey;
        renderThread(det, pending);
        if (id && !s && !pending && !state.sessionError) threadEl.appendChild(el("p", "muted", "正在加载对话…"));
      }
      updateBrief(det);
      live.hidden = !s?.task_id;
      if (!live.hidden) {
        const key = JSON.stringify([s.task_id, s.status, det.progress?.phase_label, state.chatAvailable]);
        if (key !== lastHead) {
          lastHead = key;
          const phase = s.status === "running" ? det.progress?.phase_label : "";
          progressTitle.replaceChildren(status(s), el("span", null, phase || "查看进度"), icon("next"));
          renderPaneHeader(det);
        }
        const progressKey = JSON.stringify(det.progress || null);
        if (lastProgress !== progressKey) {
          if (det.progress) renderProgress(det.progress);
          else progressEl.replaceChildren(el("p", "muted", "等待进度更新…"));
          lastProgress = progressKey;
        }
        const revKey = JSON.stringify([state.taskDeliverables, state.taskChecklist, reviewing, canSend(), busy.has(id)]);
        if (revKey !== lastReview) {
          renderReviewPanel();
          lastReview = revKey;
        }
      } else reviewWrapEl.hidden = true;
      if ((initial && !manual) || (atBottom && !editing && !column.contains?.(document.activeElement))) {
        scroll.scrollTop = scroll.scrollHeight;
      }
    };
  }

  function delivery(root) {
    const id = state.chatSessionID;
    const head = el("div", "page-head");
    const heading = el("h1", null, "交付验收");
    const back = link("返回验收列表", "#reviews", "btn");
    head.append(heading, back);
    const notice = el("p", "muted");
    reviewWrapEl = el("div", "chat-review-wrap");
    const writer = composer(id, true);
    current.writer = writer;
    selectedDelivVersion = 0;
    previewFileKey = previewFileText = "";
    showChecklistTable = previewLoading = false;
    root.append(head, current.banner, notice, reviewWrapEl, writer.box);
    let last;
    return () => {
      writer.sync();
      const session = state.chatDetail?.session;
      heading.textContent = session?.title || "交付验收";
      const key = JSON.stringify([session?.task_id, state.taskDeliverables, state.taskChecklist, reviewing, canSend(), state.sessionError]);
      if (last === key) return;
      last = key;
      renderReviewPanel();
      notice.hidden = !!state.sessionError || !reviewWrapEl.hidden;
      notice.textContent = session ? "这项任务暂无交付文件。" : "正在读取交付记录…";
    };
  }

  function page(root) {
    if (!root) return;
    const key = routeKey();
    if (!current || current.key !== key || current.root !== root) {
      root.replaceChildren();
      current = { key, root, banner: el("div", "chat-note") };
      current.banner.setAttribute("role", "status");
      current.update = state.view === "delivery" ? delivery(root) : conversation(root);
    }
    refreshNotice();
    current.update();
  }
  document.addEventListener?.("pointerdown", (event) => {
    const writer = current?.writer;
    if (writer && !writer.box.contains(event.target)) writer.hideTools();
  });
  return { page, recentChats, history };
};
