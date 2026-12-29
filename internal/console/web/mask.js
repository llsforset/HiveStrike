/* 数据脱敏与敏感词过滤配置页面（移植自 ARTEX / magpie redact 引擎）。
   发送给大模型前自动替换为稳定占位符，流式返回和工具调用参数自动还原。 */
window.makeMaskPage = function (k) {
  "use strict";
  const { state, el, dateTime, postJSON, putJSON, deleteJSON, getJSON, schedule, paint, toast } = k;

  let draft = null;
  let dirty = false;
  let saving = false;
  let previewText = "Authorization: Bearer sk-testsecret1234567890abcd\n联系邮箱 alice@example-corp.cn，手机 13800138000";
  let previewRes = null;
  let previewBusy = false;
  let hitFilterKind = "";
  let hitFilterQuery = "";
  let revealedHits = {}; // hit.id -> bool

  function cloneConfig(cfg) {
    cfg = cfg || {};
    return {
      enabled: !!cfg.enabled,
      secrets: cfg.secrets !== false,
      personal: cfg.personal !== false,
      kinds: Object.assign({}, cfg.kinds || {}),
      actions: Object.assign({}, cfg.actions || {}),
      words: Array.isArray(cfg.words) ? cfg.words.slice() : [],
      words_any_case: !!cfg.words_any_case,
      words_whole: cfg.words_whole !== false,
      rules: Array.isArray(cfg.rules) ? cfg.rules.map((r) => Object.assign({}, r)) : [],
      allow: Array.isArray(cfg.allow) ? cfg.allow.slice() : [],
    };
  }

  function linesToList(text) {
    return String(text || "").split(/\r?\n/).map((s) => s.trim()).filter(Boolean);
  }

  async function saveConfig() {
    if (!draft || saving) return;
    saving = true;
    paint();
    try {
      const res = await putJSON("/api/data-mask", draft);
      if (res && res.config) {
        state.maskConfig = res.config;
        draft = cloneConfig(res.config);
      }
      dirty = false;
      if (toast) toast(draft.enabled ? "数据脱敏已保存并生效" : "数据脱敏配置已保存（当前关闭）");
      schedule();
    } catch (e) {
      if (toast) toast("保存失败：" + (e.message || e), true);
    } finally {
      saving = false;
      paint();
    }
  }

  async function runPreview() {
    if (previewBusy) return;
    previewBusy = true;
    paint();
    try {
      previewRes = await postJSON("/api/data-mask/preview", { text: previewText, config: draft || state.maskConfig });
    } catch (e) {
      if (toast) toast("预览失败：" + (e.message || e), true);
    } finally {
      previewBusy = false;
      paint();
    }
  }

  async function refreshHits() {
    try {
      const params = [];
      if (hitFilterKind) params.push("kind=" + encodeURIComponent(hitFilterKind));
      if (hitFilterQuery) params.push("q=" + encodeURIComponent(hitFilterQuery));
      const url = "/api/data-mask/hits" + (params.length ? "?" + params.join("&") : "");
      const res = await getJSON(url);
      state.maskHits = (res && res.hits) || [];
      paint();
    } catch (e) {
      if (toast) toast("刷新拦截记录失败：" + (e.message || e), true);
    }
  }

  async function clearHits() {
    if (!window.confirm("确定清空全部拦截记录吗？此操作无法撤销。")) return;
    try {
      await deleteJSON("/api/data-mask/hits");
      state.maskHits = [];
      revealedHits = {};
      if (toast) toast("已清空敏感数据拦截记录");
      paint();
    } catch (e) {
      if (toast) toast("清空失败：" + (e.message || e), true);
    }
  }

  function page(root) {
    if (!root) return;
    if (typeof document !== "undefined" && document.activeElement && typeof root.contains === "function" && root.contains(document.activeElement)) {
      const tag = String(document.activeElement.tagName || "").toUpperCase();
      if ((tag === "INPUT" && document.activeElement.type !== "checkbox") || tag === "TEXTAREA" || tag === "SELECT") return;
    }
    if (!dirty || !draft) {
      draft = cloneConfig(state.maskConfig);
    }
    const cfg = draft;
    const cat = state.maskCatalog || { secrets: [], personal: [], categories: [], kinds: [] };
    root.replaceChildren();

    // Header
    const head = el("div", "page-head");
    const hl = el("div");
    hl.append(
      el("h1", null, "数据脱敏"),
      el("p", "muted", "管理模型请求中的敏感信息，设置替换、告警或拦截规则。")
    );
    const hr = el("div", "btn-row");
    hr.appendChild(el("span", "chip " + (cfg.enabled ? "solved" : ""), cfg.enabled ? "脱敏已开启" : "脱敏已关闭"));
    const saveBtn = el("button", "btn btn-solid", saving ? "保存中…" : (dirty ? "保存更改 *" : "保存配置"));
    saveBtn.type = "button";
    saveBtn.disabled = saving;
    saveBtn.addEventListener("click", saveConfig);
    hr.appendChild(saveBtn);
    head.append(hl, hr);
    root.appendChild(head);

    // Card 1: Master switches & categories
    const c1 = el("div", "card settings-card");
    c1.appendChild(el("div", "card-title", "总开关与内置识别分类"));
    const c1Body = el("div", "card-pad");
    const topChecks = el("div", "mask-switch-grid");
    const mkSwitch = (title, desc, checked, onChange) => {
      const box = el("label", "mask-switch-box");
      const cb = el("input");
      cb.type = "checkbox";
      cb.checked = !!checked;
      cb.addEventListener("change", () => { dirty = true; onChange(cb.checked); paint(); });
      const txt = el("div");
      txt.append(el("div", "name", title), el("div", "why", desc));
      box.append(cb, txt);
      return box;
    };
    topChecks.append(
      mkSwitch("启用外发数据脱敏（总开关）", "开启后，所有经 LLM 网关发出的请求都会经过脱敏/敏感词检测，并在返回流中自动还原。", cfg.enabled, (v) => { cfg.enabled = v; }),
      mkSwitch("密钥与凭据检测 (Secrets)", "自动识别私钥、API Key、JWT Token、数据库/登录密码与通用凭据。", cfg.secrets, (v) => { cfg.secrets = v; }),
      mkSwitch("个人信息检测 (Personal PII)", "自动识别电子邮箱、中国大陆手机号、身份证号与银行卡号。", cfg.personal, (v) => { cfg.personal = v; })
    );
    c1Body.appendChild(topChecks);

    if (cat.categories && cat.categories.length) {
      c1Body.appendChild(el("div", "section-title", "细粒度识别类别"));
      const catGrid = el("div", "mask-cat-grid");
      for (const item of cat.categories) {
        const on = cfg.kinds[item.id] !== undefined ? !!cfg.kinds[item.id] : !!item.default_on;
        catGrid.appendChild(mkSwitch(item.label || item.id, item.detail || "", on, (v) => { cfg.kinds[item.id] = v; }));
      }
      c1Body.appendChild(catGrid);
    }

    // Per-kind action matrix
    const actionKinds = (cat.kinds && cat.kinds.length) ? cat.kinds : [
      { id: "PRIVATE_KEY", label: "私钥" }, { id: "API_KEY", label: "API 密钥" }, { id: "TOKEN", label: "JWT / Token" },
      { id: "PASSWORD", label: "口令 / 密码" }, { id: "EMAIL", label: "电子邮箱" }, { id: "PHONE", label: "手机号" },
      { id: "ID_CARD", label: "身份证号" }, { id: "TERM", label: "自定义敏感词" }, { id: "CUSTOM", label: "自定义正则规则" },
    ];
    c1Body.appendChild(el("div", "section-title", "按类型动作策略（脱敏替换 / 仅告警 / 拦截阻断）"));
    const actGrid = el("div", "mask-action-grid");
    for (const kind of actionKinds) {
      const row = el("div", "mask-action-row");
      const lbl = el("div");
      lbl.append(el("span", "mono", kind.id), el("span", "muted", " · " + (kind.label || kind.id)));
      const sel = el("select");
      for (const [val, txt] of [["mask", "自动脱敏 (mask)"], ["warn", "放行并记录 (warn)"], ["block", "直接拦截 (block)"]]) {
        const o = el("option", null, txt); o.value = val; sel.appendChild(o);
      }
      sel.value = cfg.actions[kind.id] || "mask";
      sel.addEventListener("change", () => {
        dirty = true;
        if (sel.value === "mask") delete cfg.actions[kind.id];
        else cfg.actions[kind.id] = sel.value;
      });
      row.append(lbl, sel);
      actGrid.appendChild(row);
    }
    c1Body.appendChild(actGrid);
    c1.appendChild(c1Body);
    root.appendChild(c1);

    // Card 2: Custom sensitive words, regex rules, allowlist
    const c2 = el("div", "card settings-card");
    c2.appendChild(el("div", "card-title", "自定义敏感词、正则规则与白名单"));
    const c2Body = el("div", "card-pad");
    const split = el("div", "two");

    const wordCol = el("div");
    wordCol.appendChild(el("div", "name", "自定义敏感词列表（每行一个）"));
    wordCol.appendChild(el("div", "why", "适合填写客户公司名、内部项目代号、核心域名或业务专有词，命中后按 TERM 策略脱敏或拦截。"));
    const wordArea = el("textarea", "mask-textarea");
    wordArea.rows = 5;
    wordArea.placeholder = "例如：\nAcmeCorp\nProjectPhoenix\ninternal.corp.local";
    wordArea.value = (cfg.words || []).join("\n");
    wordArea.addEventListener("input", () => { dirty = true; cfg.words = linesToList(wordArea.value); });
    wordCol.appendChild(wordArea);
    const wordOpts = el("div", "btn-row");
    wordOpts.style.marginTop = "8px";
    const mkSmallCheck = (lbl, val, fn) => {
      const l = el("label", "check");
      const cb = el("input"); cb.type = "checkbox"; cb.checked = !!val;
      cb.addEventListener("change", () => { dirty = true; fn(cb.checked); });
      l.append(cb, el("span", null, lbl));
      return l;
    };
    wordOpts.append(
      mkSmallCheck("忽略大小写", cfg.words_any_case, (v) => { cfg.words_any_case = v; }),
      mkSmallCheck("整词匹配", cfg.words_whole, (v) => { cfg.words_whole = v; })
    );
    wordCol.appendChild(wordOpts);

    const allowCol = el("div");
    allowCol.appendChild(el("div", "name", "免脱敏白名单（每行一个）"));
    allowCol.appendChild(el("div", "why", "列入白名单的示例邮箱、占位 Token 或公开测试地址将保持原样，不会被误脱敏。"));
    const allowArea = el("textarea", "mask-textarea");
    allowArea.rows = 5;
    allowArea.placeholder = "例如：\nadmin@example.com\n127.0.0.1";
    allowArea.value = (cfg.allow || []).join("\n");
    allowArea.addEventListener("input", () => { dirty = true; cfg.allow = linesToList(allowArea.value); });
    allowCol.appendChild(allowArea);

    split.append(wordCol, allowCol);
    c2Body.appendChild(split);

    // Custom regex rules
    const ruleHead = el("div", "btn-row");
    ruleHead.style.marginTop = "16px";
    ruleHead.style.justifyContent = "space-between";
    ruleHead.appendChild(el("div", "section-title", "自定义正则规则 (Regex)"));
    const addRuleBtn = el("button", "btn btn-small", "+ 添加正则规则");
    addRuleBtn.type = "button";
    addRuleBtn.addEventListener("click", () => {
      dirty = true;
      cfg.rules.push({ kind: "CUSTOM", pattern: "", label: "", action: "" });
      paint();
    });
    ruleHead.appendChild(addRuleBtn);
    c2Body.appendChild(ruleHead);

    if (!cfg.rules.length) {
      c2Body.appendChild(el("p", "muted", "暂无自定义正则规则。可添加如内部工单号、专属 Token 前缀等正则。"));
    } else {
      for (let i = 0; i < cfg.rules.length; i++) {
        const rule = cfg.rules[i];
        const rRow = el("div", "mask-rule-row");
        const kInp = el("input"); kInp.type = "text"; kInp.placeholder = "类型名 (如 CUSTOM)"; kInp.value = rule.kind || "CUSTOM";
        kInp.addEventListener("input", () => { dirty = true; rule.kind = kInp.value.toUpperCase(); });
        const pInp = el("input"); pInp.type = "text"; pInp.placeholder = "正则表达式 (Go RE2)，例如 CORP-[0-9]{8}"; pInp.value = rule.pattern || "";
        pInp.addEventListener("input", () => { dirty = true; rule.pattern = pInp.value; });
        const aSel = el("select");
        for (const [v, t] of [["", "默认脱敏"], ["warn", "告警"], ["block", "拦截"]]) {
          const o = el("option", null, t); o.value = v; aSel.appendChild(o);
        }
        aSel.value = rule.action || "";
        aSel.addEventListener("change", () => { dirty = true; rule.action = aSel.value; });
        const delBtn = el("button", "btn btn-small btn-bad", "删除");
        delBtn.type = "button";
        delBtn.addEventListener("click", () => { dirty = true; cfg.rules.splice(i, 1); paint(); });
        rRow.append(kInp, pInp, aSel, delBtn);
        c2Body.appendChild(rRow);
      }
    }
    c2.appendChild(c2Body);
    root.appendChild(c2);

    // Card 3: Live preview tester
    const c3 = el("div", "card settings-card");
    const c3Head = el("div", "card-title");
    c3Head.appendChild(el("span", null, "实时脱敏预览测试（使用当前编辑中的规则）"));
    const prevBtn = el("button", "btn btn-small btn-solid", previewBusy ? "检测中…" : "运行预览测试");
    prevBtn.type = "button";
    prevBtn.disabled = previewBusy;
    prevBtn.addEventListener("click", runPreview);
    c3Head.appendChild(prevBtn);
    c3.appendChild(c3Head);
    const c3Body = el("div", "card-pad");
    const pGrid = el("div", "two");
    const inBox = el("div");
    inBox.appendChild(el("div", "muted", "输入测试文本："));
    const pIn = el("textarea", "mask-textarea");
    pIn.rows = 4;
    pIn.value = previewText;
    pIn.addEventListener("input", () => { previewText = pIn.value; });
    inBox.appendChild(pIn);

    const outBox = el("div");
    outBox.appendChild(el("div", "muted", "脱敏后发给模型的文本："));
    const pOut = el("pre", "mask-preview-out", previewRes ? (previewRes.output || "") : "点击右上角「运行预览测试」查看占位符替换效果…");
    outBox.appendChild(pOut);
    if (previewRes && previewRes.hits && previewRes.hits.length) {
      const hitChips = el("div", "btn-row");
      hitChips.style.marginTop = "8px";
      for (const h of previewRes.hits) {
        const cls = h.action === "block" ? "stuck" : h.action === "warn" ? "warn" : "solved";
        hitChips.appendChild(el("span", "chip " + cls, h.kind + " [" + h.action + "] → " + (h.placeholder || h.head)));
      }
      outBox.appendChild(hitChips);
    }
    pGrid.append(inBox, outBox);
    c3Body.appendChild(pGrid);
    c3.appendChild(c3Body);
    root.appendChild(c3);

    // Card 4: Intercepted hits audit log
    const c4 = el("div", "card settings-card");
    const c4Head = el("div", "card-title");
    c4Head.appendChild(el("span", null, "已拦截敏感数据审计记录"));
    const c4Tools = el("div", "btn-row");
    const fSel = el("select");
    const allOpt = el("option", null, "全部类型"); allOpt.value = ""; fSel.appendChild(allOpt);
    for (const kinfo of actionKinds) {
      const o = el("option", null, kinfo.id); o.value = kinfo.id; fSel.appendChild(o);
    }
    fSel.value = hitFilterKind;
    fSel.addEventListener("change", () => { hitFilterKind = fSel.value; refreshHits(); });
    const qInp = el("input");
    qInp.type = "search"; qInp.placeholder = "搜索占位符/会话…"; qInp.value = hitFilterQuery;
    qInp.addEventListener("input", () => { hitFilterQuery = qInp.value; });
    qInp.addEventListener("keydown", (ev) => { if (ev.key === "Enter") refreshHits(); });
    const refBtn = el("button", "btn btn-small", "刷新"); refBtn.type = "button"; refBtn.addEventListener("click", refreshHits);
    const clrBtn = el("button", "btn btn-small btn-bad", "清空记录"); clrBtn.type = "button"; clrBtn.addEventListener("click", clearHits);
    c4Tools.append(fSel, qInp, refBtn, clrBtn);
    c4Head.appendChild(c4Tools);
    c4.appendChild(c4Head);

    const hits = state.maskHits || [];
    if (!hits.length) {
      c4.appendChild(el("div", "empty", "暂无拦截记录", "开启数据脱敏后，所有命中密钥、PII 或自定义敏感词的外发记录都会在此留痕。"));
    } else {
      const tblWrap = el("div", "card-pad");
      const tbl = el("table", "data-table");
      const thead = el("thead");
      const htr = el("tr");
      for (const col of ["时间", "类型", "动作", "占位符", "所属会话", "原文（仅本机可见）"]) htr.appendChild(el("th", null, col));
      thead.appendChild(htr);
      const tbody = el("tbody");
      for (const h of hits) {
        const tr = el("tr");
        tr.append(
          el("td", "mono muted", h.created_at ? dateTime(h.created_at) : "—"),
          el("td", "mono", h.kind || "—"),
          el("td", null, h.action || "mask"),
          el("td", "mono", h.placeholder || "—"),
          el("td", "mono muted", h.session_id || "—")
        );
        const valTd = el("td");
        const shown = !!revealedHits[h.id];
        const valSpan = el("span", "mono", shown ? (h.value || h.head || "—") : ((h.head || "•••") + "••••"));
        const eyeBtn = el("button", "btn btn-ghost btn-small", shown ? "隐藏" : "显示");
        eyeBtn.type = "button";
        eyeBtn.style.marginLeft = "8px";
        eyeBtn.addEventListener("click", () => { revealedHits[h.id] = !revealedHits[h.id]; paint(); });
        valTd.append(valSpan, eyeBtn);
        tr.appendChild(valTd);
        tbody.appendChild(tr);
      }
      tbl.append(thead, tbody);
      tblWrap.appendChild(tbl);
      c4.appendChild(tblWrap);
    }
    root.appendChild(c4);
  }

  return { page };
};
