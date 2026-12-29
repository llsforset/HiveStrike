/* 模型配置与热更新页面。
   安全：GET /api/models 永不返回明文 API Key；仅展示 has_api_key 状态。
   编辑时留空 api_key 保留原有内联密钥；勾选清除或填入新密钥才覆盖。 */
window.makeModelsPage = function (k) {
  "use strict";
  const { state, el, num, postJSON, putJSON, deleteJSON, schedule, paint, toast, TIER } = k;

  const TIERS = ["fast", "code", "reason"];
  const testResults = {}; // id -> { busy, ok, latency_ms, error }
  let editing = null;     // { isNew, origID, form }

  function blankForm(tier) {
    return {
      id: "", tier: tier || "code", model: "", base_url: "", api_key_env: "", api_key: "", clear_api_key: false,
      family: "deepseek", context_window: 1048576, max_tokens: 1048576, max_concurrency: 16,
      thinking_type: "", reasoning_effort: "", enable_thinking: "", input_cost_per_1m: 0, output_cost_per_1m: 0, stream_usage: true,
    };
  }
  function formFromProfile(p, asCopy) {
    return {
      id: asCopy ? p.id + "-copy" : p.id,
      tier: p.tier || "code",
      model: p.model || "",
      base_url: p.base_url || "",
      api_key_env: p.api_key_env || "",
      api_key: "",
      clear_api_key: false,
      family: p.family || "other",
      context_window: p.context_window || 0,
      max_tokens: p.max_tokens || 0,
      max_concurrency: p.max_concurrency || 16,
      thinking_type: p.thinking_type || "",
      reasoning_effort: p.reasoning_effort || "",
      enable_thinking: p.enable_thinking === true ? "true" : p.enable_thinking === false ? "false" : "",
      input_cost_per_1m: p.input_cost_per_1m || 0,
      output_cost_per_1m: p.output_cost_per_1m || 0,
      stream_usage: !!p.stream_usage,
    };
  }
  function payloadFromForm(f) {
    const out = {
      id: String(f.id || "").trim(),
      tier: String(f.tier || "code").trim(),
      model: String(f.model || "").trim(),
      base_url: String(f.base_url || "").trim(),
      api_key_env: String(f.api_key_env || "").trim(),
      family: String(f.family || "other").trim(),
      context_window: Number(f.context_window) || 0,
      max_tokens: Number(f.max_tokens) || 0,
      max_concurrency: Number(f.max_concurrency) || 0,
      thinking_type: String(f.thinking_type || "").trim(),
      reasoning_effort: String(f.reasoning_effort || "").trim(),
      input_cost_per_1m: Number(f.input_cost_per_1m) || 0,
      output_cost_per_1m: Number(f.output_cost_per_1m) || 0,
      stream_usage: !!f.stream_usage,
      clear_api_key: !!f.clear_api_key,
    };
    if (f.enable_thinking === "true") out.enable_thinking = true;
    else if (f.enable_thinking === "false") out.enable_thinking = false;
    if (f.api_key && f.api_key.trim() !== "") out.api_key = f.api_key.trim();
    return out;
  }

  async function runTest(id, override) {
    testResults[id] = { busy: true };
    paint();
    try {
      const res = await postJSON("/api/models/" + encodeURIComponent(id) + "/test", override || {});
      testResults[id] = { busy: false, ok: !!(res && res.ok), latency_ms: res && res.latency_ms, error: res && res.error };
    } catch (e) {
      testResults[id] = { busy: false, ok: false, error: e && e.message ? e.message : "测试失败" };
    }
    paint();
  }

  function renderModal(root) {
    if (!editing) return null;
    const f = editing.form;
    const backdrop = el("div", "modal-backdrop");
    backdrop.addEventListener("click", (ev) => { if (ev.target === backdrop) { editing = null; paint(); } });
    const modal = el("div", "card modal-card");
    modal.setAttribute("role", "dialog");
    modal.setAttribute("aria-modal", "true");
    modal.setAttribute("aria-label", editing.isNew ? "新增模型配置" : "编辑模型");
    const head = el("div", "card-title");
    head.appendChild(el("span", null, editing.isNew ? "新增模型配置" : "编辑模型：" + editing.origID));
    const closeBtn = el("button", "btn btn-ghost btn-small", "×");
    closeBtn.type = "button";
    closeBtn.setAttribute("aria-label", "关闭");
    modal.addEventListener("keydown", (event) => {
      if (event.key === "Escape") { event.preventDefault(); event.stopPropagation(); closeBtn.click(); }
      if (event.key !== "Tab") return;
      const fields = modal.querySelectorAll("button:enabled, input:enabled, select:enabled");
      const first = fields[0], last = fields[fields.length - 1];
      if (event.shiftKey && document.activeElement === first) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault();
        first.focus();
      }
    });
    closeBtn.addEventListener("click", () => { editing = null; paint(); });
    head.appendChild(closeBtn);
    modal.appendChild(head);

    const body = el("div", "card-pad");
    let grid;
    const group = (name) => {
      grid = el("div", "form-grid");
      body.append(el("h3", "form-section", name), grid);
    };
    const field = (label, inputEl) => {
      const box = el("label", "field");
      box.append(el("span", null, label), inputEl);
      grid.appendChild(box);
    };
    const mkInput = (type, key, ph, step) => {
      const inp = el("input");
      inp.type = type;
      if (ph) inp.placeholder = ph;
      if (step) inp.step = step;
      inp.value = f[key] == null ? "" : String(f[key]);
      inp.addEventListener("input", () => { f[key] = inp.value; });
      return inp;
    };
    const mkSelect = (key, opts) => {
      const sel = el("select");
      for (const [v, lbl] of opts) {
        const o = el("option", null, lbl); o.value = v; sel.appendChild(o);
      }
      sel.value = f[key] || "";
      sel.addEventListener("change", () => { f[key] = sel.value; });
      return sel;
    };

    group("基础信息");
    field("配置 ID *", mkInput("text", "id", "例如 ds-code-1"));
    field("档位 (Tier) *", mkSelect("tier", [["fast", "快速档 (fast)"], ["code", "代码档 (code)"], ["reason", "推理档 (reason)"]]));
    field("模型名 (Model) *", mkInput("text", "model", "deepseek-v4.1-flash-1017-a"));
    field("家族 (Family)", mkSelect("family", [["deepseek", "deepseek"], ["qwen", "qwen"], ["glm", "glm"], ["kimi", "kimi"], ["openai", "openai"], ["anthropic", "anthropic"], ["other", "other"]]));
    group("连接与凭据");
    field("Base URL", mkInput("url", "base_url", "https://api.example.com/v1"));
    field("API Key 环境变量名", mkInput("text", "api_key_env", "DEEPSEEK_API_KEY"));
    field("内联 API Key（仅写入，留空保留原值）", mkInput("password", "api_key", "留空保留现有密钥"));
    group("用量与限制");
    field("最大并发", mkInput("number", "max_concurrency", "16"));
    field("上下文窗口", mkInput("number", "context_window", "1048576"));
    field("最大输出 Tokens（自动按剩余上下文适配）", mkInput("number", "max_tokens", "1048576"));
    group("模型参数");
    field("thinking_type", mkSelect("thinking_type", [["", "默认（不发送）"], ["enabled", "enabled"], ["disabled", "disabled"]]));
    field("enable_thinking", mkSelect("enable_thinking", [["", "默认（不发送）"], ["true", "true"], ["false", "false"]]));
    field("reasoning_effort", mkSelect("reasoning_effort", [["", "默认（不发送）"], ["low", "low"], ["medium", "medium"], ["high", "high"]]));
    field("输入单价 (/1M)", mkInput("number", "input_cost_per_1m", "0", "0.01"));
    field("输出单价 (/1M)", mkInput("number", "output_cost_per_1m", "0", "0.01"));



    const checks = el("div", "btn-row");
    checks.style.marginTop = "12px";
    const mkCheck = (label, key) => {
      const lbl = el("label", "check");
      const cb = el("input");
      cb.type = "checkbox";
      cb.checked = !!f[key];
      cb.addEventListener("change", () => { f[key] = cb.checked; });
      lbl.append(cb, el("span", null, label));
      checks.appendChild(lbl);
    };
    mkCheck("启用 stream_usage", "stream_usage");
    if (!editing.isNew) mkCheck("清除已保存的内联 API Key", "clear_api_key");
    body.appendChild(checks);

    const errBox = el("p", "gate-error");
    errBox.hidden = true;
    body.appendChild(errBox);

    const foot = el("div", "btn-row modal-footer");
    const testBtn = el("button", "btn", "保存前测试");
    testBtn.type = "button";
    const cancelBtn = el("button", "btn", "取消");
    cancelBtn.type = "button";
    const saveBtn = el("button", "btn btn-solid", "保存并热更新");
    saveBtn.type = "button";
    cancelBtn.addEventListener("click", () => { editing = null; paint(); });
    testBtn.addEventListener("click", async () => {
      const payload = payloadFromForm(f);
      const tid = payload.id || editing.origID || "draft";
      testBtn.disabled = true;
      errBox.hidden = true;
      try {
        const res = await postJSON("/api/models/" + encodeURIComponent(tid) + "/test", payload);
        if (res && res.ok) {
          if (toast) toast("连通性测试通过 · " + res.latency_ms + " ms");
        } else {
          errBox.textContent = "测试失败：" + ((res && res.error) || "未知错误");
          errBox.hidden = false;
        }
      } catch (e) {
        errBox.textContent = e.message;
        errBox.hidden = false;
      } finally {
        testBtn.disabled = false;
      }
    });
    saveBtn.addEventListener("click", async () => {
      const payload = payloadFromForm(f);
      if (!payload.id || !payload.model) {
        errBox.textContent = "请填写 Profile ID 与模型名";
        errBox.hidden = false;
        return;
      }
      saveBtn.disabled = true;
      errBox.hidden = true;
      try {
        const res = editing.isNew
          ? await postJSON("/api/models", payload)
          : await putJSON("/api/models/" + encodeURIComponent(editing.origID), payload);
        if (toast) toast("已热更新" + (res && res.saved_path ? "（写入 " + res.saved_path + "）" : ""));
        editing = null;
        schedule();
      } catch (e) {
        errBox.textContent = e.message;
        errBox.hidden = false;
      } finally {
        saveBtn.disabled = false;
      }
    });
    foot.append(testBtn, cancelBtn, saveBtn);
    modal.append(body, foot);
    backdrop.appendChild(modal);
    return backdrop;
  }

  function renderCard(p, canControl) {
    const c = el("div", "card model-card");
    const head = el("div", "model-card-head");
    const left = el("div");
    left.appendChild(el("div", "model-card-id", p.id));
    left.appendChild(el("div", "model-card-name", p.model || "—"));
    const badges = el("div", "btn-row");
    if (p.family) badges.appendChild(el("span", "chip violet", p.family));
    badges.appendChild(el("span", "chip " + (p.has_api_key ? "solved" : "warn"), p.has_api_key ? "Key 已配置" : "未配 Key"));
    if (p.cooldown_sec > 0) badges.appendChild(el("span", "chip stuck", "冷却 " + p.cooldown_sec + "s"));
    head.append(left, badges);
    c.appendChild(head);

    const meta = el("div", "model-meta");
    const kv = (label, val) => {
      const box = el("div");
      box.appendChild(el("span", "muted", label + "："));
      box.appendChild(el("b", null, val));
      meta.appendChild(box);
    };
    kv("并发", String(p.max_concurrency || 16));
    kv("输出上限", num(p.max_tokens || 0));
    kv("上下文", num(p.context_window || 0));
    kv("密钥变量", p.api_key_env || (p.has_api_key ? "仅内联" : "—"));
    const think = p.thinking_type || (p.enable_thinking === true ? "enabled" : p.enable_thinking === false ? "disabled" : "默认");
    kv("思考模式", think + (p.reasoning_effort ? " / " + p.reasoning_effort : ""));
    kv("单价 /1M", (p.input_cost_per_1m || 0) + " / " + (p.output_cost_per_1m || 0));
    c.appendChild(meta);

    if (p.base_url) c.appendChild(el("div", "mono muted", p.base_url));

    const tr = testResults[p.id];
    if (tr) {
      const cls = tr.busy ? "" : (tr.ok ? " ok" : " bad");
      const msg = tr.busy ? "正在测试连通性…" : tr.ok ? "✓ 连通正常 · " + tr.latency_ms + " ms" : "✕ " + (tr.error || "连接失败");
      c.appendChild(el("div", "model-test-res" + cls, msg));
    }

    if (canControl) {
      const acts = el("div", "btn-row");
      const bTest = el("button", "btn btn-small", "测试连通性");
      bTest.type = "button";
      bTest.disabled = !!(tr && tr.busy);
      bTest.addEventListener("click", () => runTest(p.id));
      const bEdit = el("button", "btn btn-small", "编辑");
      bEdit.type = "button";
      bEdit.addEventListener("click", () => { editing = { isNew: false, origID: p.id, form: formFromProfile(p, false) }; paint(); });
      const bCopy = el("button", "btn btn-small", "复制");
      bCopy.type = "button";
      bCopy.addEventListener("click", () => { editing = { isNew: true, origID: "", form: formFromProfile(p, true) }; paint(); });
      const bDel = el("button", "btn btn-danger btn-small", "删除");
      bDel.type = "button";
      bDel.addEventListener("click", async () => {
        if (typeof window.confirm === "function" && !window.confirm("确认删除模型配置 " + p.id + "？")) return;
        try {
          await deleteJSON("/api/models/" + encodeURIComponent(p.id));
          if (toast) toast("已删除 " + p.id);
          schedule();
        } catch (e) {
          if (toast) toast(e.message, true);
        }
      });
      acts.append(bTest, bEdit, bCopy, bDel);
      c.appendChild(acts);
    }
    return c;
  }

  function page(root) {
    if (!root) return;
    // 打开弹窗编辑时暂停 DOM 重建，避免丢弃正在编辑的表单字段
    if (editing && root._modalOpen) return;
    root.replaceChildren();
    root._modalOpen = !!editing;
    const canControl = !!state.modelsCanControl;
    const head = el("div", "page-head");
    const words = el("div");
    words.appendChild(el("h1", null, "模型接口"));
    words.appendChild(el("p", "muted", "按档位管理模型连接。保存后生效，已保存的密钥不会显示在页面上。"));
    head.appendChild(words);
    if (canControl) {
      const addBtn = el("button", "btn btn-solid", "+ 新增模型");
      addBtn.type = "button";
      addBtn.addEventListener("click", () => { editing = { isNew: true, origID: "", form: blankForm("code") }; paint(); });
      head.appendChild(addBtn);
    }
    root.appendChild(head);

    if (!canControl) {
      root.appendChild(el("div", "banner", "当前为只读模式，无法修改或测试模型配置。"));
    }

    const list = state.models || [];
    if (!list.length) {
      root.appendChild(el("div", "empty", "暂无模型配置", canControl ? "点击右上角「新增模型」添加（至少需要一个 fast 档位）。" : ""));
    } else {
      for (const tier of TIERS) {
        const items = list.filter((p) => p.tier === tier);
        root.appendChild(el("h2", "section", (TIER[tier] || tier) + " (" + tier + ")", items.length + " 个配置"));
        if (!items.length) {
          root.appendChild(el("p", "muted", "该档位暂无配置。"));
          continue;
        }
        const grid = el("div", "model-grid");
        for (const p of items) grid.appendChild(renderCard(p, canControl));
        root.appendChild(grid);
      }
    }
    const modal = renderModal(root);
    if (modal) {
      root.appendChild(modal);
      modal.querySelector("input")?.focus();
    }
  }

  return { page };
};
