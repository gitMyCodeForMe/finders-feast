/* ============================================================================
 * Finder's Feast · 浏览器端引擎（只做执行，不含配方数据）
 * ----------------------------------------------------------------------------
 * 配方来自 packs/recipes.core.json（可被服务端下发覆盖）。
 *
 * 用法（在活动页控制台）：
 *   fetch("http://localhost:8787/pack.json").then(r => r.json()).then(p => FF.load(p))
 *   FF.status()        // 诊断：第几题 / 进度 / 是否已解
 *   FF.start()         // 按配方执行，一题一题推进
 *   FF.stop()
 *   FF.exportLog()     // 导出点击记录（含每次的坐标与结果）
 * ========================================================================== */
(() => {
  "use strict";

  const CFG = {
    panel: "openmap",
    table: { x: 50.02, y: 50.79 },
    gap: 2400,        // 点击后等待（1.75s 会丢点）
    slowGap: 2600,
    maxPass: 4,
    maxRoll: 60,
  };

  const S = {
    pack: null,
    cen: {},
    log: [],
    running: false,
    abort: false,
    active: null,
  };

  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const out = (m) => {
    console.log("%c[FF]%c " + m, "color:#c62828;font-weight:700", "color:inherit");
    try { window.hudHost && window.hudHost.onLog && window.hudHost.onLog(m); } catch (e) { /* 宿主不在就只打印 */ }
  };
  const warn = (m) => console.warn("[FF] " + m);

  /* ------------------------------------------------------------ 服务端接口 */
  async function getState() {
    for (let i = 0; i < 3; i++) {
      const res = await fetch("/State", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        credentials: "include",
        body: JSON.stringify({ StateCount: i + 1 }),
      });
      const j = await res.json();
      if (j && j.State) return j.State;
      await sleep(800);
    }
    throw new Error("拿不到 State（掉登录或并发写冲突）");
  }

  async function clickAt(x, y, meta) {
    const page = Number(document.body.getAttribute("page") || 0);
    const res = await fetch("/Clickamajob", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      credentials: "include",
      body: JSON.stringify({ Click: { Page: page, PanelID: CFG.panel, X: +(+x).toFixed(2), Y: +(+y).toFixed(2) } }),
    });
    const j = await res.json().catch(() => null);
    S.log.push({
      t: new Date().toISOString(),
      riddle: S.active,
      x: +(+x).toFixed(2),
      y: +(+y).toFixed(2),
      err: j && j.ErrorCode ? j.ErrorCode : null,
      ...meta,
    });
    if (j && (j.ErrorCode === "E_AUTH_FAILURE" || j.ErrorCode === "E_RELOAD")) {
      warn("服务端要求刷新：" + j.ErrorCode);
      location.reload();
      throw new Error("need reload");
    }
    return j && j.State ? j.State : null;
  }

  const tap = async (x, y, gap = CFG.gap, meta) => (await clickAt(x, y, meta), await sleep(gap), getState());

  /* ---------------------------------------------------------------- 读状态 */
  const shortArt = (fn) => String(fn || "").split("/").pop().slice(0, 8);
  const pick = (list, arts) => Array.isArray(arts) ? list.filter((e) => arts.includes(shortArt(e.Filename))) : [];
  const hintOf = (st) => (/"HintKey":"([^"]+)"/.exec(st.JS || "") || [])[1] || null;
  const arrowOn = (st) => /"RightArrow":\{"Shown":true,\s*"Enabled":true/.test(st.JS || "");

  /* ------------------------------------------------------------- 落点计算 */
  async function centroid(fn) {
    if (S.cen[fn]) return S.cen[fn];
    const img = new Image();
    img.src = fn;
    await new Promise((r) => { img.onload = r; img.onerror = r; });
    if (!img.naturalWidth) return (S.cen[fn] = { u: 0.5, v: 0.5 });
    const cv = document.createElement("canvas");
    cv.width = img.naturalWidth;
    cv.height = img.naturalHeight;
    const ctx = cv.getContext("2d");
    ctx.drawImage(img, 0, 0);
    let sx = 0, sy = 0, n = 0;
    try {
      const d = ctx.getImageData(0, 0, cv.width, cv.height).data;
      for (let y = 0; y < cv.height; y++) for (let x = 0; x < cv.width; x++) {
        if (d[(y * cv.width + x) * 4 + 3] > 200) { sx += x; sy += y; n++; }
      }
    } catch (e) { /* ignore */ }
    return (S.cen[fn] = n ? { u: sx / n / cv.width, v: sy / n / cv.height } : { u: 0.5, v: 0.5 });
  }

  async function pointOf(el, r) {
    if (r && r.useCenter) return { x: +(el.X + el.W / 2).toFixed(2), y: +(el.Y + el.H / 2).toFixed(2) };
    const c = await centroid(el.Filename);
    const v = r && r.doorBias != null ? r.doorBias : c.v;
    return { x: +(el.X + c.u * el.W).toFixed(2), y: +(el.Y + v * el.H).toFixed(2) };
  }

  /* ------------------------------------------------------------- 执行器 */
  const MODES = {
    /** 每件点 N 下；图变了就提前停手 */
    async click(st, r, targets) {
      for (const t of targets) {
        if (S.abort) return;
        const p = await pointOf(t, r);
        const before = shortArt(t.Filename);
        for (let i = 0; i < (r.clicks || 1); i++) {
          out(`  点 ${t.ID} (${before}) ${i + 1}/${r.clicks || 1} @${p.x},${p.y}`);
          const s2 = await tap(p.x, p.y, CFG.gap, { id: t.ID, art: before });
          const a = s2 && (s2.DynamicElements.find((q) => q.ID === t.ID) || null);
          if (!a || shortArt(a.Filename) !== before) {
            out(`   ↳ ${a ? shortArt(a.Filename) : "消失"}`);
            break;
          }
        }
      }
    },

    /** 点一次就消失的物件（发声物件等） */
    async consume(st, r, targets) {
      for (const t of targets) {
        if (S.abort) return;
        const p = await pointOf(t, r);
        out(`  触发 ${t.ID} (${shortArt(t.Filename)}) @${p.x},${p.y}`);
        await tap(p.x, p.y, CFG.gap, { id: t.ID, art: shortArt(t.Filename) });
      }
    },

    /** 每件之前先取一次工具 */
    async tool(st, r, targets) {
      for (const t of targets) {
        if (S.abort) return;
        const cur = await getState();
        const tool = pick(cur.DynamicElements, r.toolArts || [])[0];
        if (tool) {
          const tp = await pointOf(tool, r);
          out(`  取工具 ${tool.ID} @${tp.x},${tp.y}`);
          await tap(tp.x, tp.y, CFG.gap, { id: tool.ID, art: shortArt(tool.Filename) });
        }
        const p = await pointOf(t, r);
        const before = shortArt(t.Filename);
        for (let i = 0; i < (r.clicks || 1); i++) {
          out(`  敲 ${t.ID} ${i + 1}/${r.clicks || 1} @${p.x},${p.y}`);
          const s2 = await tap(p.x, p.y, CFG.gap, { id: t.ID, art: before });
          const a = s2 && s2.DynamicElements.find((q) => q.ID === t.ID);
          if (!a || shortArt(a.Filename) !== before) break;
        }
      }
    },

    /** 拿起 -> 放进槽位 */
    async pickThenPlace(st, r, targets) {
      for (const t of targets) {
        if (S.abort) return;
        const p = await pointOf(t, r);
        out(`  拿起 ${t.ID} @${p.x},${p.y}`);
        await tap(p.x, p.y, CFG.gap, { id: t.ID, art: shortArt(t.Filename) });
        const cur = await getState();
        const slot = pick(cur.DynamicElements, [r.slotArt])[0];
        if (!slot) { warn("没有可用槽位"); return; }
        const q = await pointOf(slot, r);
        out(`  放入 ${slot.ID} @${q.x},${q.y}`);
        await tap(q.x, q.y, CFG.gap, { id: slot.ID, art: r.slotArt });
      }
    },

    /** 多态循环，点到目标形态 */
    async cycle(st, r, targets) {
      for (let i = 0; i < 60 && !S.abort; i++) {
        const cur = await getState();
        const list = pick(cur.DynamicElements, r.arts);
        const bad = list.find((e) => shortArt(e.Filename) !== r.doneArt);
        const status = list.map((e) => shortArt(e.Filename).slice(0, 4)).join(",");
        if (!bad) { out(`  全部到位：${status}`); return; }
        const p = await pointOf(bad, r);
        out(`  ${bad.ID} ${shortArt(bad.Filename)} -> 点一下（${status}）`);
        await tap(p.x, p.y, CFG.gap, { id: bad.ID, art: shortArt(bad.Filename) });
      }
    },

    /** 蜂巢：每巢摇到正好 N 只蜜蜂（轮转，不要死磕同一个巢） */
    async bees(st, r, targets) {
      let i = 0;
      for (; i < CFG.maxRoll && !S.abort; i++) {
        const cur = await getState();
        const bees = cur.DynamicElements.filter((e) => e.Class === r.beeClass);
        const hives = pick(cur.DynamicElements, r.arts);
        const stat = hives.map((h) => bees.filter((b) => b.ID.startsWith(h.ID)).length);
        if (stat.every((n) => n === r.beeTarget)) { out(`  ✅ 每巢 ${r.beeTarget} 只：${stat.join(",")}`); return; }
        const idx = stat.findIndex((n) => n < r.beeTarget);
        const h = hives[idx < 0 ? stat.findIndex((n) => n !== r.beeTarget) : idx];
        const p = await pointOf(h, r);
        out(`  当前 ${stat.join(",")} -> 摇 ${h.ID}`);
        await tap(p.x, p.y, CFG.gap, { id: h.ID });
      }
      warn(`蜂巢摇满 ${CFG.maxRoll} 次仍未达标，交给人处理`);
    },

    /** 逐件点，直到目标物出现 */
    async find(st, r, targets) {
      for (const t of targets) {
        if (S.abort) return;
        const p = await pointOf(t, r);
        out(`  翻 ${t.ID} @${p.x},${p.y}`);
        const s2 = await tap(p.x, p.y, CFG.gap, { id: t.ID, art: shortArt(t.Filename) });
        const hit = s2.DynamicElements.filter((e) => shortArt(e.Filename) === r.spawnArt);
        if (hit.length) {
          const q = await pointOf(hit[0], r);
          out(`  ✅ 出现 ${hit[0].ID} @${q.x},${q.y}`);
          await tap(q.x, q.y, CFG.gap, { id: hit[0].ID, art: r.spawnArt });
          return;
        }
      }
    },
    /** 连续点击同一批物件直到变形（草垛 → 被解救的小牛） */
    async uncover(st, r, targets) {
      const gap = r.gap || CFG.gap;
      for (const t of targets) {
        if (S.abort) return;
        for (let i = 0; i < (r.maxClicks || 12); i++) {
          const cur = await getState();
          const el = cur.DynamicElements.find((q) => q.ID === t.ID);
          if (!el || !r.arts.includes(shortArt(el.Filename))) break;
          const p = await pointOf(el, r);
          out(`  解救 ${el.ID} (${shortArt(el.Filename)}) 第 ${i + 1} 次 @${p.x},${p.y}`);
          const s2 = await tap(p.x, p.y, gap, { id: el.ID, art: shortArt(el.Filename) });
          const a = s2 && s2.DynamicElements.find((q) => q.ID === t.ID);
          if (!a || !r.arts.includes(shortArt(a.Filename))) {
            out(`   ↳ ${a ? shortArt(a.Filename) : "消失"}`);
            break;
          }
        }
      }
    },
  };

  /* ------------------------------------------------------------- 单题/主循环 */
  const giftOf = (st, r) => {
    if (!r || !Array.isArray(r.giftArts) || !r.giftArts.length) return null;
    return (st.DynamicElements || []).find((e) => r.giftArts.includes(shortArt(e.Filename)));
  };

  async function clickGift(st, r) {
    const g = giftOf(st, r);
    if (!g) return false;
    const p = await pointOf(g, r);
    out(`  🎁 点击礼包 ${g.ID} (${shortArt(g.Filename)}) @${p.x},${p.y}`);
    await tap(p.x, p.y, CFG.gap, { id: g.ID, art: shortArt(g.Filename) });
    return true;
  }

  async function solveSteps(key, r) {
    S.active = key;
    out(`▶ ${key} — ${r.name || ""}`);
    for (const step of r.steps || []) {
      if (S.abort) break;
      let st = await getState();
      if (Array.isArray(step.skipIf) && step.skipIf.length && pick(st.DynamicElements, step.skipIf).length) {
        out(`  跳过：${step.label || step.mode}`);
        continue;
      }
      const targets = pick(st.DynamicElements, step.arts);
      if (!targets.length) {
        out(`  未出现/已完成：${step.label || (step.arts || []).join(",")}`);
        continue;
      }
      const sub = Object.assign({}, r, step);
      out(`  ▶ ${step.label || step.mode}（${targets.length} 个）`);
      if (sub.mode === "uncover") await MODES.uncover(st, sub, targets);
      else if (sub.mode === "consume") await MODES.consume(st, sub, targets);
      else await MODES.click(st, sub, targets);
    }
    S.active = null;
    return { ok: true, reason: "steps" };
  }

  async function solve(key) {
    const r = S.pack && S.pack.recipes && S.pack.recipes[key];
    if (!r) { warn(`配方包里没有 ${key}`); return { ok: false, reason: "no-recipe" }; }
    if (r.mode === "steps") return solveSteps(key, r);
    const fn = MODES[r.mode];
    if (!fn) { warn(`未知 mode: ${r.mode}`); return { ok: false, reason: "bad-mode" }; }
    S.active = key;
    out(`▶ ${key} — ${r.name || ""}`);

    for (let pass = 0; pass < CFG.maxPass && !S.abort; pass++) {
      const st = await getState();
      if (giftOf(st, r)) { await clickGift(st, r); return { ok: true, reason: "gift" }; }
      if (arrowOn(st)) { out("  ✅ 右箭头已亮"); return { ok: true, reason: "arrow" }; }
      const targets = pick(st.DynamicElements, r.arts);
      if (!targets.length) { out("  目标已清空"); return { ok: true, reason: "cleared" }; }
      out(`  第 ${pass + 1} 轮，目标 ${targets.length} 个`);
      await fn(st, r, targets);
    }
    return { ok: true, reason: "max-pass" };
  }

  async function advance() {
    S.active = "advance";
    out(`  结算 / 下一题 @${CFG.table.x},${CFG.table.y}`);
    const before = hintOf(await getState());
    await tap(CFG.table.x, CFG.table.y, CFG.slowGap, { id: "table" });
    let st = await getState();
    if (hintOf(st) === before) {
      // 可能需要点两次卷轴：第一次打开/合上卷轴，第二次才切到下一题
      out(`  再点一次卷轴推进 @${CFG.table.x},${CFG.table.y}`);
      await tap(CFG.table.x, CFG.table.y, CFG.slowGap, { id: "table" });
      st = await getState();
    }
    S.active = null;
    return hintOf(st);
  }

  async function inspect() {
    const st = await getState();
    const key = hintOf(st);
    const r = (S.pack && S.pack.recipes && S.pack.recipes[key]) || null;
    const info = {
      key,
      name: r ? r.name : null,
      known: !!r,
      arrow: arrowOn(st),
      remain: r && Array.isArray(r.arts) ? pick(st.DynamicElements, r.arts).length : null,
      poem: ((st.JS.match(/"HintText":"([^"]*)"/) || [])[1] || "").replace(/\\n/g, " "),
    };
    console.log(`%c[FF] 📍 ${key} — ${info.name || "(未收录)"} · 剩 ${info.remain} · 箭头 ${info.arrow ? "亮" : "灭"}\n    ${info.poem}`, "color:#1565c0;font-weight:700");
    return info;
  }

  async function main(maxRiddles = 32) {
    if (S.running) return out("已在运行");
    if (!S.pack) return warn("还没加载配方包：FF.load(pack)");
    S.running = true;
    S.abort = false;
    try {
      for (let i = 0; i < maxRiddles && !S.abort; i++) {
        const info = await inspect();
        if (!info.key) { warn("读不到 HintKey"); break; }
        if (!info.known) { warn("未收录，跳过并停止"); break; }
        if (info.arrow) { await advance(); continue; }
        const res = await solve(info.key);
        if (!res.ok) break;
        await advance();
        const next = hintOf(await getState());
        if (next === info.key) {
          warn("提示没变 —— 这题可能只差【权威校验】，请在交易页确认后手动推进");
          break;
        }
        out(`✅ ${info.key} -> ${next}`);
      }
    } catch (e) {
      warn("出错：" + (e && e.message));
    } finally {
      S.running = false;
      out(`🏁 结束，记录 ${S.log.length} 次点击（FF.exportLog() 导出）`);
    }
  }

  window.FF = {
    CFG,
    load: (pack) => { S.pack = pack; out(`配方包已载入：${Object.keys(pack.recipes || {}).length} 条`); return pack; },
    status: inspect,
    start: main,
    /** 只做当前这一题（HUD 用：一题一题来，方便标签逐个变绿） */
    solveOne: async (key) => {
      let k = key || "";
      try {
        const info = await inspect();
        k = key || info.key;
        if (!k) return { ok: false, reason: "no-hint" };
        const r = await solve(k);
        if (r.ok) { await advance(); }
        try { window.hudHost && window.hudHost.onRiddle && window.hudHost.onRiddle(k, r.ok ? "done" : "fail"); } catch (e) {}
        return r;
      } catch (e) {
        warn("出错：" + (e && e.message));
        try { window.hudHost && window.hudHost.onRiddle && window.hudHost.onRiddle(k || "unknown", "fail"); } catch (e2) {}
        return { ok: false, reason: "error" };
      }
    },
    /** 开始自动：把当前所有可做的题连续做完，全部完成后再停 */
    solveAll: async () => {
      let solved = 0;
      let reason = "";
      try {
        for (let i = 0; i < 32 && !S.abort; i++) {
          const info = await inspect();
          if (!info.key) { reason = "没有更多题目"; break; }
          if (!info.known) { reason = "未收录题目：" + info.key; break; }
          const k = info.key;
          out(`▶ ${k} — ${info.name || ""}`);
          const r = await solve(k);
          if (!r.ok) {
            try { window.hudHost && window.hudHost.onRiddle && window.hudHost.onRiddle(k, "fail"); } catch (e) {}
            reason = "这一题没做成功，可再点一次";
            break;
          }
          try { window.hudHost && window.hudHost.onRiddle && window.hudHost.onRiddle(k, "done"); } catch (e) {}
          solved++;
          await advance();
          const nh = hintOf(await getState());
          if (!nh) { reason = "今日全部完成"; break; }
          if (nh === k) { reason = "这题已完成，暂时没有下一题"; break; }
        }
      } catch (e) {
        warn("出错：" + (e && e.message));
        reason = "执行出错：" + (e && e.message || e);
        try { window.hudHost && window.hudHost.onAutoEnd && window.hudHost.onAutoEnd("fail", reason); } catch (e2) {}
        return { ok: false, solved: solved, reason: reason };
      }
      out(`🏁 自动结束：${reason}（完成 ${solved} 题）`);
      try { window.hudHost && window.hudHost.onAutoEnd && window.hudHost.onAutoEnd(solved > 0 ? "done" : "idle", reason); } catch (e) {}
      return { ok: true, solved: solved, reason: reason };
    },
    stop: () => { S.abort = true; out("收到停止"); },
    state: getState,
    hint: async () => hintOf(await getState()),
    log: () => S.log,
    exportLog: () => {
      const blob = new Blob([JSON.stringify({ at: new Date().toISOString(), clicks: S.log }, null, 2)], { type: "application/json" });
      const a = document.createElement("a");
      a.href = URL.createObjectURL(blob);
      a.download = "ff-clicks.json";
      a.click();
      return S.log.length;
    },
  };
  out("引擎已加载。先 FF.load(pack) 再 FF.status() / FF.start()");
})();
