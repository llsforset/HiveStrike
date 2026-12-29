/* 出口代理与跳板机命令转发页面（移植自 ARTEX egress 体系）。
   所有监听仅绑定 127.0.0.1；SSH 凭据在服务端 AES-256-GCM 加密落盘，永不回显明文。 */
window.makeEgressPage = function (k) {
  "use strict";
  const { state, el, postJSON, putJSON, deleteJSON, schedule, paint, toast } = k;

  const KIND_INFO = [
    ["llm", "模型网关 (LLM)", "将调用上游大模型 API 的流量经跳板机出口转发"],
    ["http", "HTTP/HTTPS 代理", "干员通过 ScopeProxy 发起的 Web 请求（仍严格受防火墙 Scope 限制）"],
    ["shell", "SOCKS5 代理", "干员经 SOCKS5 发起的 TCP 探测与工具流量"],
    ["browser", "浏览器流量", "MCP 浏览器流量策略标签"],
    ["dns", "DNS 中继", "将 DNS 查询经跳板机 TCP 隧道中继"],
  ];

  let draftCfg = null;
  let dirtyCfg = false;
  let savingCfg = false;
  let editingServer = null;   // { isNew, id, form }
  let serverTests = {};       // id -> { busy, ok, latency_ms, missing, error }
  let editingList = null;     // { isNew, id, name, commandsText, is_default }

  function cloneEgressCfg(cfg) {
    cfg = cfg || {};
    const tools = {};
    if (cfg.tools) {
      for (const kk in cfg.tools) tools[kk] = Object.assign({}, cfg.tools[kk]);
    }
    return {
      enabled: !!cfg.enabled,
      server_id: cfg.server_id || "",
      local_port: Number(cfg.local_port) || 0,
      dns_port: Number(cfg.dns_port) || 0,
      tools,
      remote_exec: !!cfg.remote_exec,
      command_list_id: cfg.command_list_id || "",
      explicit_commands: Array.isArray(cfg.explicit_commands) ? cfg.explicit_commands.slice() : [],
    };
  }

  function blankServer() {
    return { name: "", host: "", port: 22, username: "root", auth_type: "password", secret: "", passphrase: "" };
  }

  async function saveEgressConfig() {
    if (!draftCfg || savingCfg) return;
    savingCfg = true;
    paint();
    try {
      const res = await putJSON("/api/egress", draftCfg);
      if (res && res.active) {
        state.egressActive = res.active;
        draftCfg = cloneEgressCfg(res.active.config);
      }
      dirtyCfg = false;
      if (toast) toast("出口代理与命令转发配置已保存并生效");
      schedule();
    } catch (e) {
      if (toast) toast("保存失败：" + (e.message || e), true);
    } finally {
      savingCfg = false;
      paint();
    }
  }

  async function testServer(srv, withProbe) {
    serverTests[srv.id] = { busy: true };
    paint();
    try {
      const body = {};
      if (withProbe && state.egressActive && state.egressActive.effective_commands) {
        body.probe_commands = state.egressActive.effective_commands;
      }
      const res = await postJSON("/api/servers/" + encodeURIComponent(srv.id) + "/test", body);
      serverTests[srv.id] = {
        busy: false,
        ok: !!(res && res.ok),
        latency_ms: res && res.latency_ms,
        missing: (res && res.missing) || [],
        error: res && res.error,
      };
    } catch (e) {
      serverTests[srv.id] = { busy: false, ok: false, error: e.message || "连接测试失败" };
    }
    paint();
  }

  async function deleteServer(id) {
    try {
      await deleteJSON("/api/servers/" + encodeURIComponent(id));
      if (toast) toast("已删除跳板机");
      schedule();
    } catch (e) {
      if (toast) toast("删除失败：" + (e.message || e), true);
    }
  }

  async function activateProfile(id) {
    try {
      const res = await postJSON("/api/egress/profiles/" + encodeURIComponent(id) + "/activate", {});
      if (res && res.item) {
        state.egressActive = res.item;
        draftCfg = cloneEgressCfg(res.item.config);
        dirtyCfg = false;
      }
      if (toast) toast("已切换出口方案");
      schedule();
    } catch (e) {
      if (toast) toast("切换失败：" + (e.message || e), true);
    }
  }

  async function createProfileCopy() {
    const name = "方案-" + new Date().toLocaleTimeString("zh-CN", { hour12: false });
    try {
      await postJSON("/api/egress/profiles", { name, active: true, config: draftCfg || cloneEgressCfg() });
      dirtyCfg = false;
      if (toast) toast("已另存为新方案：" + name);
      schedule();
    } catch (e) {
      if (toast) toast("保存新方案失败：" + (e.message || e), true);
    }
  }

  function renderServerModal() {
    if (!editingServer) return null;
    const f = editingServer.form;
    const backdrop = el("div", "modal-backdrop");
    backdrop.addEventListener("click", (ev) => { if (ev.target === backdrop) { editingServer = null; paint(); } });
    const modal = el("div", "card modal-card");
    const head = el("div", "card-title");
    head.appendChild(el("span", null, editingServer.isNew ? "新增 SSH 跳板机" : "编辑跳板机：" + (f.name || f.host)));
    const xBtn = el("button", "btn btn-ghost btn-small", "×");
    xBtn.type = "button";
    xBtn.addEventListener("click", () => { editingServer = null; paint(); });
    head.appendChild(xBtn);
    modal.appendChild(head);

    const body = el("div", "card-pad");
    const grid = el("div", "form-grid");
    const addField = (label, nodeEl) => {
      const box = el("label", "field");
      box.append(el("span", null, label), nodeEl);
      grid.appendChild(box);
    };
    const mkInp = (type, key, ph) => {
      const i = el("input"); i.type = type; i.placeholder = ph || "";
      i.value = f[key] == null ? "" : String(f[key]);
      i.addEventListener("input", () => { f[key] = type === "number" ? Number(i.value) : i.value; });
      return i;
    };
    const authSel = el("select");
    for (const [v, t] of [["password", "密码认证 (password)"], ["key", "私钥认证 (PEM key)"]]) {
      const o = el("option", null, t); o.value = v; authSel.appendChild(o);
    }
    authSel.value = f.auth_type || "password";
    authSel.addEventListener("change", () => { f.auth_type = authSel.value; paint(); });

    addField("名称", mkInp("text", "name", "例如 内网跳板机-01"));
    addField("主机 IP / 域名 *", mkInp("text", "host", "10.10.0.5"));
    addField("SSH 端口", mkInp("number", "port", "22"));
    addField("登录用户名", mkInp("text", "username", "root"));
    addField("认证方式", authSel);
    if (f.auth_type === "key") {
      const keyArea = el("textarea");
      keyArea.rows = 4;
      keyArea.placeholder = editingServer.isNew ? "粘贴 PEM 私钥内容" : "留空保留原有私钥";
      keyArea.value = f.secret || "";
      keyArea.addEventListener("input", () => { f.secret = keyArea.value; });
      addField("SSH 私钥（AES-256-GCM 加密存储）", keyArea);
      addField("私钥口令（如无留空）", mkInp("password", "passphrase", "可选"));
    } else {
      addField("登录密码（AES-256-GCM 加密存储）", mkInp("password", "secret", editingServer.isNew ? "输入 SSH 密码" : "留空保留原密码"));
    }
    body.appendChild(grid);

    const errBox = el("p", "gate-error"); errBox.hidden = true;
    body.appendChild(errBox);

    const foot = el("div", "btn-row");
    foot.style.marginTop = "16px";
    foot.style.justifyContent = "flex-end";
    const cancelBtn = el("button", "btn", "取消"); cancelBtn.type = "button";
    cancelBtn.addEventListener("click", () => { editingServer = null; paint(); });
    const saveBtn = el("button", "btn btn-solid", "保存跳板机"); saveBtn.type = "button";
    saveBtn.addEventListener("click", async () => {
      if (!String(f.host || "").trim()) { errBox.textContent = "请填写主机地址"; errBox.hidden = false; return; }
      saveBtn.disabled = true; errBox.hidden = true;
      try {
        if (editingServer.isNew) await postJSON("/api/servers", f);
        else await putJSON("/api/servers/" + encodeURIComponent(editingServer.id), f);
        if (toast) toast("跳板机已保存");
        editingServer = null;
        schedule();
      } catch (e) {
        errBox.textContent = e.message || "保存失败"; errBox.hidden = false;
      } finally {
        saveBtn.disabled = false;
      }
    });
    foot.append(cancelBtn, saveBtn);
    body.appendChild(foot);
    modal.appendChild(body);
    backdrop.appendChild(modal);
    return backdrop;
  }

  function renderListModal() {
    if (!editingList) return null;
    const f = editingList;
    const backdrop = el("div", "modal-backdrop");
    backdrop.addEventListener("click", (ev) => { if (ev.target === backdrop) { editingList = null; paint(); } });
    const modal = el("div", "card modal-card");
    const head = el("div", "card-title");
    head.appendChild(el("span", null, f.isNew ? "新建命令转发列表" : "编辑命令列表：" + f.name));
    const xBtn = el("button", "btn btn-ghost btn-small", "×"); xBtn.type = "button";
    xBtn.addEventListener("click", () => { editingList = null; paint(); });
    head.appendChild(xBtn);
    modal.appendChild(head);

    const body = el("div", "card-pad");
    const nameInp = el("input"); nameInp.type = "text"; nameInp.placeholder = "例如 内网扫描工具集"; nameInp.value = f.name || "";
    nameInp.addEventListener("input", () => { f.name = nameInp.value; });
    const cmdArea = el("textarea", "mask-textarea"); cmdArea.rows = 3;
    cmdArea.placeholder = "逗号或空格分隔命令名，例如：nmap, masscan, naabu, ping";
    cmdArea.value = f.commandsText || "";
    cmdArea.addEventListener("input", () => { f.commandsText = cmdArea.value; });
    const lbl1 = el("label", "field"); lbl1.append(el("span", null, "列表名称"), nameInp);
    const lbl2 = el("label", "field"); lbl2.style.marginTop = "10px"; lbl2.append(el("span", null, "要转发到跳板机执行的命令名"), cmdArea);
    body.append(lbl1, lbl2);

    const foot = el("div", "btn-row");
    foot.style.marginTop = "14px"; foot.style.justifyContent = "flex-end";
    const cancelBtn = el("button", "btn", "取消"); cancelBtn.type = "button";
    cancelBtn.addEventListener("click", () => { editingList = null; paint(); });
    const saveBtn = el("button", "btn btn-solid", "保存列表"); saveBtn.type = "button";
    saveBtn.addEventListener("click", async () => {
      const cmds = String(f.commandsText || "").split(/[\s,]+/).map((s) => s.trim()).filter(Boolean);
      try {
        const payload = { name: f.name, commands: cmds, is_default: !!f.is_default };
        if (f.isNew) await postJSON("/api/egress/command-lists", payload);
        else await putJSON("/api/egress/command-lists/" + encodeURIComponent(f.id), payload);
        if (toast) toast("命令列表已保存");
        editingList = null;
        schedule();
      } catch (e) {
        if (toast) toast("保存失败：" + (e.message || e), true);
      }
    });
    foot.append(cancelBtn, saveBtn);
    body.appendChild(foot);
    modal.appendChild(body);
    backdrop.appendChild(modal);
    return backdrop;
  }

  function page(root) {
    if (!root) return;
    if (!editingServer && !editingList && typeof document !== "undefined" && document.activeElement && typeof root.contains === "function" && root.contains(document.activeElement)) {
      const tag = String(document.activeElement.tagName || "").toUpperCase();
      if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") return;
    }
    const active = state.egressActive || { config: {}, effective_commands: [] };
    if (!dirtyCfg || !draftCfg) draftCfg = cloneEgressCfg(active.config);
    const cfg = draftCfg;
    const servers = state.egressServers || [];
    const profiles = state.egressProfiles || [];
    const cmdLists = state.egressCommandLists || [];

    root.replaceChildren();

    const head = el("div", "page-head");
    const hl = el("div");
    hl.append(
      el("h1", null, "出口代理与命令转发"),
      el("p", "muted", "配置 SSH 跳板机隧道（127.0.0.1 SOCKS5 / DNS 中继）与指定扫描命令透明远程转发。出站连接始终先经 BlackLance Scope 防火墙白名单校验。")
    );
    const hr = el("div", "btn-row");
    hr.appendChild(el("span", "chip " + (cfg.enabled ? "solved" : ""), cfg.enabled ? "代理出口已开启" : "当前直连本机"));
    if (cfg.remote_exec) hr.appendChild(el("span", "chip violet", "命令转发已开启"));
    const saveBtn = el("button", "btn btn-solid", savingCfg ? "保存中…" : (dirtyCfg ? "保存配置 *" : "保存配置"));
    saveBtn.type = "button";
    saveBtn.disabled = savingCfg || state.egressAvailable === false;
    saveBtn.addEventListener("click", saveEgressConfig);
    hr.appendChild(saveBtn);
    head.append(hl, hr);
    root.appendChild(head);

    if (state.egressAvailable === false) {
      root.appendChild(el("div", "card card-pad", "当前为只读模式，出口代理与跳板机管理仅在可控制 `-mode ui` 模式下可用。"));
      return;
    }

    // Card 1: Global Egress & Per-Kind Overrides
    const c1 = el("div", "card settings-card");
    const c1Head = el("div", "card-title");
    c1Head.appendChild(el("span", null, "出口路由与分流方案"));
    const pBar = el("div", "btn-row");
    if (profiles.length > 0) {
      const pSel = el("select");
      for (const p of profiles) {
        const o = el("option", null, (p.active ? "★ " : "") + p.name);
        o.value = p.id;
        pSel.appendChild(o);
      }
      pSel.value = active.id || profiles[0].id;
      pSel.addEventListener("change", () => activateProfile(pSel.value));
      pBar.appendChild(pSel);
    }
    const copyBtn = el("button", "btn btn-small", "另存为新方案");
    copyBtn.type = "button";
    copyBtn.addEventListener("click", createProfileCopy);
    pBar.appendChild(copyBtn);
    c1Head.appendChild(pBar);
    c1.appendChild(c1Head);

    const c1Body = el("div", "card-pad");
    const topGrid = el("div", "form-grid");
    const enBox = el("label", "mask-switch-box");
    const enCb = el("input"); enCb.type = "checkbox"; enCb.checked = !!cfg.enabled;
    enCb.addEventListener("change", () => { dirtyCfg = true; cfg.enabled = enCb.checked; paint(); });
    const enTxt = el("div");
    enTxt.append(el("div", "name", "启用全局跳板机出口"), el("div", "why", "开启后，未单独覆盖的流量均经所选跳板机的本地 SOCKS5 隧道出站。"));
    enBox.append(enCb, enTxt);
    topGrid.appendChild(enBox);

    const srvSel = el("select");
    const noneOpt = el("option", null, "— 请选择跳板机 —"); noneOpt.value = ""; srvSel.appendChild(noneOpt);
    for (const s of servers) {
      const o = el("option", null, (s.name || s.host) + " (" + s.username + "@" + s.host + ":" + s.port + ")");
      o.value = s.id;
      srvSel.appendChild(o);
    }
    srvSel.value = cfg.server_id || "";
    srvSel.addEventListener("change", () => { dirtyCfg = true; cfg.server_id = srvSel.value; });
    const srvField = el("label", "field"); srvField.append(el("span", null, "默认跳板机"), srvSel);
    topGrid.appendChild(srvField);

    const lpInp = el("input"); lpInp.type = "number"; lpInp.placeholder = "0（自动分配）"; lpInp.value = String(cfg.local_port || 0);
    lpInp.addEventListener("input", () => { dirtyCfg = true; cfg.local_port = Number(lpInp.value) || 0; });
    const lpField = el("label", "field"); lpField.append(el("span", null, "本地 SOCKS5 端口（仅 127.0.0.1，0=自动）"), lpInp);
    topGrid.appendChild(lpField);

    c1Body.appendChild(topGrid);

    c1Body.appendChild(el("div", "section-title", "按流量类型独立分流（开启后优先于全局开关）"));
    const kindGrid = el("div", "egress-kind-list");
    for (const [kid, kname, kdesc] of KIND_INFO) {
      const cur = (cfg.tools && cfg.tools[kid]) || { on: false, server_id: "" };
      const row = el("div", "egress-kind-row");
      const left = el("label", "check");
      const cb = el("input"); cb.type = "checkbox"; cb.checked = !!cur.on;
      cb.addEventListener("change", () => {
        dirtyCfg = true;
        cfg.tools[kid] = { on: cb.checked, server_id: cur.server_id || "" };
        paint();
      });
      const txt = el("div");
      txt.append(el("div", "name", kname), el("div", "why", kdesc));
      left.append(cb, txt);

      const sel = el("select");
      sel.disabled = !cur.on;
      const dOpt = el("option", null, "直连本机（不走跳板机）"); dOpt.value = ""; sel.appendChild(dOpt);
      for (const s of servers) {
        const o = el("option", null, "经跳板机：" + (s.name || s.host)); o.value = s.id; sel.appendChild(o);
      }
      sel.value = cur.server_id || "";
      sel.addEventListener("change", () => {
        dirtyCfg = true;
        cfg.tools[kid] = { on: true, server_id: sel.value };
      });
      row.append(left, sel);
      kindGrid.appendChild(row);
    }
    c1Body.appendChild(kindGrid);
    c1.appendChild(c1Body);
    root.appendChild(c1);

    // Card 2: Command Forwarding (Remote Exec)
    const c2 = el("div", "card settings-card");
    const c2Head = el("div", "card-title");
    c2Head.appendChild(el("span", null, "跳板机命令转发 (Remote Exec)"));
    const newListBtn = el("button", "btn btn-small", "+ 新建命令预设");
    newListBtn.type = "button";
    newListBtn.addEventListener("click", () => { editingList = { isNew: true, id: "", name: "", commandsText: "nmap, masscan, naabu", is_default: false }; paint(); });
    c2Head.appendChild(newListBtn);
    c2.appendChild(c2Head);

    const c2Body = el("div", "card-pad");
    const rfBox = el("label", "mask-switch-box");
    const rfCb = el("input"); rfCb.type = "checkbox"; rfCb.checked = !!cfg.remote_exec;
    rfCb.addEventListener("change", () => { dirtyCfg = true; cfg.remote_exec = rfCb.checked; paint(); });
    const rfTxt = el("div");
    rfTxt.append(
      el("div", "name", "启用指定命令透明转发到跳板机执行"),
      el("div", "why", "适合 nmap / masscan / ping 等不走 SOCKS 的原生发包工具；命令列表中的工具会自动通过 SSH 复用通道在跳板机执行并回传输出，其余命令留在本地。")
    );
    rfBox.append(rfCb, rfTxt);
    c2Body.appendChild(rfBox);

    const rfGrid = el("div", "form-grid");
    rfGrid.style.marginTop = "12px";
    const listSel = el("select");
    const defOpt = el("option", null, "使用默认预设列表"); defOpt.value = ""; listSel.appendChild(defOpt);
    for (const l of cmdLists) {
      const o = el("option", null, l.name + " (" + (l.commands || []).length + " 项)" + (l.is_default ? " [默认]" : ""));
      o.value = l.id;
      listSel.appendChild(o);
    }
    listSel.value = cfg.command_list_id || "";
    listSel.addEventListener("change", () => { dirtyCfg = true; cfg.command_list_id = listSel.value; });
    const lf = el("label", "field"); lf.append(el("span", null, "命令预设列表"), listSel);

    const expInp = el("input"); expInp.type = "text";
    expInp.placeholder = "留空则使用所选预设；填写如 nmap, naabu, ping 将优先覆盖";
    expInp.value = (cfg.explicit_commands || []).join(", ");
    expInp.addEventListener("input", () => {
      dirtyCfg = true;
      cfg.explicit_commands = expInp.value.split(/[\s,]+/).map((s) => s.trim()).filter(Boolean);
    });
    const ef = el("label", "field"); ef.append(el("span", null, "自定义覆盖命令（逗号或空格分隔）"), expInp);
    rfGrid.append(lf, ef);
    c2Body.appendChild(rfGrid);

    const eff = active.effective_commands || [];
    if (eff.length) {
      const effRow = el("div", "btn-row");
      effRow.style.marginTop = "10px";
      effRow.appendChild(el("span", "muted", "当前生效转发命令："));
      for (const name of eff) effRow.appendChild(el("span", "chip mono", name));
      c2Body.appendChild(effRow);
    }

    if (cmdLists.length) {
      const lWrap = el("div", "btn-row");
      lWrap.style.marginTop = "10px";
      for (const l of cmdLists) {
        const editB = el("button", "btn btn-small btn-ghost", "编辑「" + l.name + "」");
        editB.type = "button";
        editB.addEventListener("click", () => {
          editingList = { isNew: false, id: l.id, name: l.name, commandsText: (l.commands || []).join(", "), is_default: !!l.is_default };
          paint();
        });
        lWrap.appendChild(editB);
      }
      c2Body.appendChild(lWrap);
    }
    c2.appendChild(c2Body);
    root.appendChild(c2);

    // Card 3: Jump Hosts (SSH Servers)
    const c3 = el("div", "card settings-card");
    const c3Head = el("div", "card-title");
    c3Head.appendChild(el("span", null, "SSH 跳板机列表"));
    const addSrvBtn = el("button", "btn btn-small btn-solid", "+ 添加跳板机");
    addSrvBtn.type = "button";
    addSrvBtn.addEventListener("click", () => { editingServer = { isNew: true, id: "", form: blankServer() }; paint(); });
    c3Head.appendChild(addSrvBtn);
    c3.appendChild(c3Head);

    const c3Body = el("div", "card-pad");
    if (!servers.length) {
      c3Body.appendChild(el("div", "empty", "暂未配置跳板机", "点击右上角「+ 添加跳板机」录入 SSH 节点（支持密码或 PEM 私钥，TOFU 主机密钥指纹校验）。"));
    } else {
      const grid = el("div", "model-grid");
      for (const s of servers) {
        const sc = el("div", "card model-card");
        const sh = el("div", "model-card-head");
        const sl = el("div");
        sl.append(el("div", "model-card-id", s.name || s.host), el("div", "model-card-name", (s.username || "root") + "@" + s.host + ":" + (s.port || 22)));
        const sb = el("div", "btn-row");
        sb.appendChild(el("span", "chip " + (s.has_secret ? "solved" : "warn"), s.auth_type === "key" ? "私钥认证" : "密码认证"));
        if (s.tunnel) sb.appendChild(el("span", "chip ok", "隧道活跃"));
        sh.append(sl, sb);
        sc.appendChild(sh);

        if (s.tunnel) sc.appendChild(el("div", "mono muted", "本地 SOCKS5: " + s.tunnel));

        const tr = serverTests[s.id];
        if (tr) {
          const cls = tr.busy ? "" : (tr.ok ? " ok" : " bad");
          let msg = tr.busy ? "正在测试 SSH 连通性…" : tr.ok ? "✓ SSH 连通正常 · " + tr.latency_ms + " ms" : "✕ " + (tr.error || "连接失败");
          if (!tr.busy && tr.missing && tr.missing.length) msg += "（跳板机缺少工具：" + tr.missing.join(", ") + "）";
          sc.appendChild(el("div", "model-test-res" + cls, msg));
        }

        const acts = el("div", "btn-row");
        const tBtn = el("button", "btn btn-small", "测试 SSH"); tBtn.type = "button";
        tBtn.addEventListener("click", () => testServer(s, false));
        const pBtn = el("button", "btn btn-small", "探测转发命令"); pBtn.type = "button";
        pBtn.addEventListener("click", () => testServer(s, true));
        const eBtn = el("button", "btn btn-small", "编辑"); eBtn.type = "button";
        eBtn.addEventListener("click", () => {
          editingServer = { isNew: false, id: s.id, form: { name: s.name, host: s.host, port: s.port, username: s.username, auth_type: s.auth_type, secret: "", passphrase: "" } };
          paint();
        });
        const dBtn = el("button", "btn btn-small btn-bad", "删除"); dBtn.type = "button";
        dBtn.addEventListener("click", () => deleteServer(s.id));
        acts.append(tBtn, pBtn, eBtn, dBtn);
        sc.appendChild(acts);
        grid.appendChild(sc);
      }
      c3Body.appendChild(grid);
    }
    c3.appendChild(c3Body);
    root.appendChild(c3);

    const sm = renderServerModal();
    if (sm) root.appendChild(sm);
    const lm = renderListModal();
    if (lm) root.appendChild(lm);
  }

  return { page };
};
