/* 靶场：引擎此刻对靶场的读数。数据来自 /api/range，全部是引擎自己已经
   持有的（上一次靶场清单、黑板、时钟），页面轮询不会去问靶场。 */
window.makeRangePage = function (k) {
  "use strict";
  const { state, el, howLong, clock } = k;

  // 靶场的名字：配置里的说法，和界面上其他地方一致。
  const RANGE_NAME = { tsecbench: "TSecBench 靶场", alictf: "竞赛平台", manual: "人工渗透", local: "内置靶场" };
  const TARGET_STATE = { available: "目标已开", pending: "启动中", stop_pending: "关闭中", waiting: "排队中", stopped: "未开" };
  // 每个槽位一个方块。开着的用实心琥珀色，空的是空心边框。状态不单靠颜色：
  // 每个方块有文字说明，旁边还有「n / m」的读数。
  function slots(n, total) {
    const box = el("div", "slots");
    box.setAttribute("role", "img");
    box.setAttribute("aria-label", "目标槽位：" + n + " 个在用，共 " + total + " 个");
    for (let i = 0; i < total; i++) {
      const s = el("i", i < n ? "on" : "");
      s.title = i < n ? "在用" : "空闲";
      box.appendChild(s);
    }
    return box;
  }

  // 一张卡片：靶场的进度、槽位、时限，和现在开着的每个目标。
  function rangeCard(o, r) {
    const c = el("div", "card range-card");
    const t = el("div", "card-title", RANGE_NAME[r.name] || r.name || "靶场");
    c.appendChild(t);
    const body = el("div", "card-pad");
    c.appendChild(body);

    // Flag 进度：这一场一共要拿几面，已经拿了几面。一道题可能有多面。
    const flagLine = el("div", "range-flags");
    const flagNum = el("div", "range-num");
    flagNum.appendChild(el("b", null, String(r.flags_taken)));
    flagNum.appendChild(el("span", null, " / " + r.flags + " 面"));
    flagLine.appendChild(flagNum);
    const flagMeter = el("div", "meter");
    const fill = el("i", r.flags_taken >= r.flags && r.flags > 0 ? "done" : "");
    fill.style.width = (r.flags > 0 ? Math.round(r.flags_taken / r.flags * 100) : 0) + "%";
    flagMeter.appendChild(fill);
    flagLine.appendChild(flagMeter);
    // 两个数口径不同，都是实情：Flag 是引擎已被接受的，完成是靶场清单上的。
    // 清单隔一阵才同步，所以刚拿到的 Flag 还不算在「完成」里。
    flagLine.appendChild(el("div", "range-sub", "靶场判定完成 " + r.completed + " / " + r.challenges + " 道（清单隔一阵同步，刚接受的 Flag 稍后才算进去）"));
    body.appendChild(flagLine);

    // 槽位：同时最多开几个目标。
    if (r.slots > 0) {
      const slotLine = el("div", "range-line");
      const words = el("div");
      words.appendChild(el("div", "range-label", "目标槽位"));
      words.appendChild(el("div", "range-sub", r.waiting > 0 ? r.waiting + " 道题在排队" : "槽位有空"));
      slotLine.appendChild(words);
      slotLine.appendChild(slots(r.started, r.slots));
      slotLine.appendChild(el("span", "range-count", r.started + " / " + r.slots));
      body.appendChild(slotLine);
    }

    // 时限：这场任务还有多久结束。只剩十分钟以内时标出来。
    if (r.deadline_sec > 0) {
      const timeLine = el("div", "range-line");
      const words = el("div");
      words.appendChild(el("div", "range-label", "任务时限"));
      if (r.over) {
        words.appendChild(el("div", "range-sub bad-ink", "靶场说这场任务已经结束"));
      } else {
        const left = howLong(r.seconds_left);
        words.appendChild(el("div", "range-sub" + (r.seconds_left <= 600 ? " bad-ink" : ""), "还剩 " + left + "，到 " + clock(r.ends_at)));
      }
      timeLine.appendChild(words);
      timeLine.appendChild(el("span", "range-count", r.over ? "已结束" : howLong(r.deadline_sec)));
      body.appendChild(timeLine);
    }

    // 规矩：这三个读数说明引擎在这个靶场上怎么行事。
    const rules = el("div", "range-rules");
    rules.appendChild(el("span", "chip", r.penalises ? "错交或重复提交按扣分处理" : "提交不扣分"));
    rules.appendChild(el("span", "chip", r.capture_path ? "工具输出里见到 Flag 就提交" : "只由工蜂主动提交 Flag"));
    rules.appendChild(el("span", "chip", r.hints === "never" ? "不读靶场提示" : "提示只在最后关头读"));
    body.appendChild(rules);

    // 开着的每个目标一行：题目、状态、地址。点题目进它的详情。排队的不占行：
    // 它们只是等一个槽位，名字列在一行里。
    const open = (r.targets || []).filter((tg) => tg.state !== "waiting");
    const queued = (r.targets || []).filter((tg) => tg.state === "waiting");
    if (open.length) {
      const list = el("div", "list range-targets");
      for (const tg of open) {
        const a = el("a", "mini-row");
        a.href = "#challenge/" + encodeURIComponent(tg.id);
        const words = el("div", "mini-words");
        words.appendChild(el("div", "title", tg.title || tg.id));
        const sub = el("div", "sub", TARGET_STATE[tg.state] || tg.state);
        if (tg.addresses && tg.addresses.length) sub.textContent += " · " + tg.addresses.join("  ");
        words.appendChild(sub);
        a.appendChild(words);
        list.appendChild(a);
      }
      body.appendChild(list);
    }
    if (queued.length) {
      const line = el("div", "range-queue");
      line.appendChild(el("span", "range-label", queued.length + " 道题在排队，等一个空槽："));
      queued.forEach((tg, i) => {
        if (i) line.appendChild(document.createTextNode("、"));
        const a = el("a", null, tg.title || tg.id);
        a.href = "#challenge/" + encodeURIComponent(tg.id);
        a.title = tg.id;
        line.appendChild(a);
      });
      body.appendChild(line);
    }
    return c;
  }

  // 运行设置页里靶场的几行读数；没有靶场的引擎一行也不加。
  function intoSettings(dl, row) {
    const r = state.range;
    if (!r || !r.lifecycle) return;
    row("靶场", RANGE_NAME[r.name] || r.name || "—");
    row("Flag", "已接受 " + r.flags_taken + " / " + r.flags + " 面，靶场判定完成 " + r.completed + " / " + r.challenges + " 道");
    row("目标", r.started + " 个在开，" + r.waiting + " 道题在排队，最多同时开 " + r.slots + " 个");
    row("任务时限", r.deadline_sec > 0 ? (r.over ? "靶场说已经结束" : "还剩 " + howLong(r.seconds_left)) : "没有时限");
    row("提交", r.penalises ? "错交或重复按扣分处理" : "提交不扣分");
    row("提示", r.hints === "never" ? "不读靶场提示" : "只在工作过三分之二之后、一道题一面 Flag 都没拿到时读一次");
  }
  return { rangeCard, intoSettings };
};
