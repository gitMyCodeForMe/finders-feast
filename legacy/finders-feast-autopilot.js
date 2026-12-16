/* ============================================================================
 * Finder's Feast 2026 · 自动解谜 / 领取皮肤
 * 目标站点：https://findersfeast.klei.com/
 * ----------------------------------------------------------------------------
 * 【怎么用】
 *   1. 浏览器打开 https://findersfeast.klei.com/ ，用 Steam(或其它平台)登录，等地图出来
 *   2. F12 → Console → 粘贴本文件全部内容 → 回车
 *   3. 先看计划：   FF.plan()        // 只打印，不点击
 *   4. 开始自动：   FF.start()       // 解完一题自动点餐桌进下一题
 *   5. 停止：       FF.stop()
 *   6. 导出点击记录：FF.exportLog()  // 下载 click-log.json
 *
 * 【原理】（从页面自身代码读出来的，不是猜的）
 *   · 整张地图是一个 4000×4000 的 panel(id="openmap")，状态在服务端
 *   · 点击   POST /Clickamajob  {Click:{Page,PanelID,X,Y}}   X/Y = 面板百分比(0~100)
 *   · 取状态 POST /State        -> {State:{DynamicElements[],Panels[],JS}}
 *   · 当前谜题 = State.JS 里 findersfeast2026Scroll.render({"HintKey":...})
 *   · 点中央餐桌(table @50.02,50.79) 结算当前题并放出下一题
 *   · 奖励由服务端直接发到已关联的 Klei 账户，没有手动"领取"按钮
 *
 * 【极其重要的时序（2026-12 实测）】
 *   · 完成当天谜题后，奖励是【立即】发放的
 *   · 但页面上的卷轴提示 / 下一题要【次日换日】才推进（Klei 按温哥华时间）
 *   · 所以「目标物已清空但 HintKey 没变」= 这题已经做完了，不是卡住！
 *   · 想核实去：https://accounts.klei.com/account/transactions
 *     最新一条「剧情互动 日期 +600」就是当天奖励到账
 *
 * 【已验证可以自动完成的谜题】
 *   rabbitholes  兔子回洞      9 只 · 各点 1 下
 *   gingerbread  姜饼屋        5 座 · 各敲 3 下（必须点门，点屋顶无效）
 *   goldveins    金矿脉        12 块 · 每块先点镐再敲 2 下（镐每块消耗一次）
 *   spiderlogs   木头里的蜘蛛  翻倒木直到蜘蛛出现，再点蜘蛛
 *   snowballs    雪球桶        9 桶 · 各点 1 下
 *   pighouses    猪人房点灯    7 座 · 各点 1 下
 * 【实验性 / 未完全验证】
 *   beehives     大蜂巢        5 个 · 各点 2 下（计数很挑，可能不通过）
 * ========================================================================== */

(() => {
  "use strict";

  /* ------------------------------------------------------------------ 配置 */
  const CFG = {
    panel: "openmap",
    table: { x: 50.02, y: 50.79 }, // 中央餐桌（结算/进入下一题）
    gap: 2400,                     // 每次点击后的等待：服务端 RTT 约 1.5~2s，太快会被吞（实测 1.75s 会被丢点）
    slowGap: 2400,                 // 结算时的等待
    maxPass: 4,                    // 单题最多扫几轮
    reloadOnAuthFail: true,
  };

  /* -------------------------------------------------------------- 谜题配方 */
  const LOG_ARTS = ["C7BC4703", "B18AA679", "2BE35C88", "62DEE3DC", "F7AC8816", "EECE4566"];

  const RECIPES = {
    "beachcrates-hint": {
      name: "沙滩木箱（每个敲 2 下才碎）",
      arts: ["594DB595"],   // 未碎的木箱；D71124E4 是碎掉后的样子，不能当目标
      hits: 2,
      count: 11,
    },
    "pickableberries-hint": {
      name: "浆果（16 颗，各点 1 下）",
      arts: ["DC2CEB0F"],   // 未摘的浆果丛；A3EB41CC 是摘空后的样子
      hits: 1,
      count: 16,
    },
    "tallbirdeggs-hint": {
      name: "高鸟蛋（拿起蛋 → 放进空巢）",
      arts: ["B95A3769"],        // 地上的蛋；点一下就消失（被拿起）
      pickThenPlace: "8583FA9A",  // 空巢；放进去后变 D3FE5E17
      count: 7,
    },
    "rabbitholes-hint": {
      name: "兔子回洞",
      arts: ["EB3DE215"],
      hits: 1,
    },
    "gingerbread-hint": {
      name: "姜饼屋（敲 3 下门）",
      /* 5 座房子是 4 种不同外形（跨账号一致，哈希 = 图片内容）：
       * 47D8181A ×2 / 126B0595 / 1DAADB20 / E3F1BFFA
       * 敲完 3 下会变成 20DF1D18 / B677D13C / 854308AA / E88832D3 */
      arts: ["47D8181A", "126B0595", "1DAADB20", "E3F1BFFA", "5BA8861A", "33EC4C79", "D16C5185", "91D71017"],
      hits: 3,
      vBias: 0.86, // 落点下移到门的位置，点屋顶不计数
      count: 5,
    },
    "goldveins-hint": {
      name: "金矿脉（取镐 → 敲碎）",
      /* 12 块矿。规则：每块都要「先点镐（镐会消失）→ 再敲矿」，
       * 取镐后 1 下就碎；没取镐怎么点都不动。
       * 落点用包围盒中心（像素质心会偏到阴影上）。
       * 取镐位置从状态里动态查，查不到就用坐标兜底。 */
      arts: ["3B46838A", "BF417195", "E9B5E512"],
      hits: 4,
      count: 12,
      useCenter: true,
      perItemTool: true,
      toolArts: ["07F3DD65"],
      toolPoint: { x: 95.35, y: 43.01 },
    },
    "spiderlogs-hint": {
      name: "木头里的蜘蛛",
      arts: LOG_ARTS,
      findUntil: ["774587567"], // 出现蜘蛛就点它，然后收工
    },
    "snowballs-hint": {
      name: "雪球桶",
      arts: ["24C94383"],
      hits: 1,
    },
    "pighouses-hint": {
      name: "猪人房点灯",
      arts: ["1BDBCB37"],
      hits: 1,
    },
    "beehives-hint": {
      name: "大蜂巢（每巢摇到正好 2 只蜜蜂）",
      arts: ["C79C01B0", "D7ACB8A2"],
      /* 实测 2026-12-15 已通关：
       * 每次点蜂巢是随机的——可能掉 0 只、1 只、2 只、3 只蜜蜂。
       * 目标：5 个蜂巢每个都"正好 2 只"。所以对每个巢反复点，直到它的蜜蜂数 == 2，
       * 达标后立刻别碰它（多点会清零/爆数）。
       * 蜜蜂元素：Class="floating-bee"，ID = 蜂巢ID + 序号，纯装饰不可点。 */
      rollBees: true,
      beeClass: "floating-bee",
      beeTarget: 2,
    },
    "standingmerms-hint": {
      name: "鱼人站直（三态循环）",
      /* 每只鱼人三态循环：F4B92939(躺) -> 886D26E1(蹲) -> A123E099(站) -> 回到躺。
       * 目标：6 只全部 A123E099。逐个点，每点一次进一档。 */
      arts: ["F4B92939", "886D26E1", "A123E099"],
      cycleTo: "A123E099",
      cycleArts: ["F4B92939", "886D26E1", "A123E099"],
    },
    "sleepinghounds-hint": {
      name: "只点睡着的猎犬",
      arts: ["92F59F5D"],   // 躺着的 6 只；站着的是 9E18243D / F30F09CE，别点
      hits: 1,
    },
    "campfires-hint": {
      name: "点亮篝火",
      arts: ["C7BC4703"],   // 未点燃的 8 个（Class=campfire，点燃后变 64FEC2E3）
      hits: 1,
    },
    "mushrooms-hint": {
      name: "采蘑菇（官方答案 11 个）",
      /* 2026-12-16 在新账号上二次验证并【通关】：
       *  · 页面共 12 个可点元素：9F8EB8B7（成对）x6 + E28341E0（单个）x6
       *  · 每个点一次 -> 变成 D08E961A（摘下），右箭头随即变亮
       *  · 所以就是"全部点一遍"，之前我误判成 11 个才卡住，已验证无需限量 */
      arts: ["9F8EB8B7", "E28341E0"],
      hits: 1,
      count: 12,
      pickedArt: "D08E961A",
    },
    "bearger-hint": {
      name: "叫醒熊獾（3 个一次性发声物件）",
      /* 2026-12-16 推断：点这 3 个散落的"发声物件"各一次，它们会消失（只剩影子），
       * 随后奖励到账。旧号就是这样过的（见 B6FD0BEC / 5A92E710 / D237BD0F 三个影子）。 */
      arts: ["131F78F6", "B05D443C", "B8AE8A65"],
      hits: 1,
      count: 3,
    },
  };

  /* ------------------------------------------------------------ 运行时状态 */
  const cenCache = {};
  const clickLog = [];
  let running = false;
  let abortFlag = false;
  let activeRiddle = null;

  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const log = (m) => console.log("%c[FF]%c " + m, "color:#c62828;font-weight:700", "color:inherit");
  const warns = (m) => console.warn("[FF] " + m);

  /* -------------------------------------------------------- 状态 / 点击层 */
  async function getState() {
    const res = await fetch("/State", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      credentials: "include",
      body: JSON.stringify({ StateCount: 1 }),
    });
    const j = await res.json();
    if (!j || !j.State) throw new Error("拿不到 State —— 可能掉登录了，请刷新页面重新登录");
    return j.State;
  }

  async function clickAt(x, y) {
    const page = Number(document.body.getAttribute("page") || 0);
    const res = await fetch("/Clickamajob", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      credentials: "include",
      body: JSON.stringify({ Click: { Page: page, PanelID: CFG.panel, X: +(+x).toFixed(2), Y: +(+y).toFixed(2) } }),
    });
    const j = await res.json().catch(() => null);
    if (j && (j.ErrorCode === "E_AUTH_FAILURE" || j.ErrorCode === "E_RELOAD")) {
      warns("服务端要求刷新页面：" + j.ErrorCode);
      if (CFG.reloadOnAuthFail) location.reload();
      throw new Error("需要刷新");
    }
    clickLog.push({
      riddle: activeRiddle || "unknown",
      panel: CFG.panel,
      page,
      x: +(+x).toFixed(2),
      y: +(+y).toFixed(2),
      at: new Date().toISOString(),
      response: j && j.ErrorCode ? j.ErrorCode : j && j.State ? "state" : "no-state",
    });
    return j && j.State ? j.State : null;
  }

  /** 点一下并等待，返回最新 State（拿不到就再拉一次） */
  async function tap(x, y, gap = CFG.gap) {
    const s = await clickAt(x, y);
    await sleep(gap);
    return s || (await getState());
  }

  /* ------------------------------------- 用图片 alpha 质心算"真实像素"落点 */
  async function alphaCentroid(fn) {
    if (cenCache[fn]) return cenCache[fn];
    const img = new Image();
    img.src = fn;
    await new Promise((r) => { img.onload = r; img.onerror = r; });
    if (!img.naturalWidth) return (cenCache[fn] = { u: 0.5, v: 0.5 });
    const cv = document.createElement("canvas");
    cv.width = img.naturalWidth;
    cv.height = img.naturalHeight;
    const ctx = cv.getContext("2d");
    ctx.drawImage(img, 0, 0);
    let sx = 0, sy = 0, n = 0;
    try {
      const d = ctx.getImageData(0, 0, cv.width, cv.height).data;
      for (let y = 0; y < cv.height; y++) {
        for (let x = 0; x < cv.width; x++) {
          if (d[(y * cv.width + x) * 4 + 3] > 200) { sx += x; sy += y; n++; }
        }
      }
    } catch (e) { /* 跨域就退回中心点 */ }
    return (cenCache[fn] = n ? { u: sx / n / cv.width, v: sy / n / cv.height } : { u: 0.5, v: 0.5 });
  }

  async function pointOf(el, vBias) {
    const c = await alphaCentroid(el.Filename);
    return {
      x: +(el.X + c.u * el.W).toFixed(2),
      y: +(el.Y + (vBias != null ? vBias : c.v) * el.H).toFixed(2),
    };
  }

  const shortArt = (fn) => fn.split("/").pop().slice(0, 8);
  const pick = (list, arts) => list.filter((e) => arts.includes(shortArt(e.Filename)));
  const hintOf = (st) => (/"HintKey":"([^"]+)"/.exec(st.JS || "") || [])[1] || null;
  /* 卷轴右箭头 Enabled=true 就代表「当前这道题已经解了」——这是最可靠的判定信号 */
  const solvedOf = (st) => /"RightArrow":\{"Shown":true,\s*"Enabled":true/.test(st.JS || "");

  /* ------------------------------------------------------ 单题执行 / 计划 */
  /** dry=true 时只打印坐标，不点击 */
  async function solve(key, dry) {
    const r = RECIPES[key];
    if (!r) {
      warns(`未收录谜题 ${key}，跳过。可在 RECIPES 里补一条。`);
      return { ok: false, reason: "no-recipe" };
    }
    log(`${dry ? "📋 计划" : "▶ 执行"}：${key} — ${r.name}`);
    if (!dry) activeRiddle = key;

    let st = await getState();
    for (let pass = 0; pass < CFG.maxPass && !abortFlag; pass++) {
      st = await getState();
      const targets = pick(st.DynamicElements, r.arts);
      if (!targets.length) return { ok: true, reason: "nothing-left" };

      if (r.findUntil) {
        /* 逐件点，直到目标物出现 */
        for (const t of targets) {
          if (abortFlag) return { ok: false, reason: "abort" };
          const p = await pointOf(t);
          log(`  翻 ${t.ID} (${shortArt(t.Filename)}) @${p.x}, ${p.y}`);
          if (dry) continue;
          const s2 = await tap(p.x, p.y);
          const spawned = s2.DynamicElements.filter((e) => r.findUntil.includes(shortArt(e.Filename)));
          if (spawned.length) {
            const sp = spawned[0];
            const q = await pointOf(sp);
            log(`  ✅ 目标出现 ${sp.ID} @${q.x}, ${q.y}`);
            await tap(q.x, q.y);
            return { ok: true, reason: "found" };
          }
        }
      } else if (r.rollBees) {
        /* 蜂巢：每次点击随机掉 0/1/2/3 只蜜蜂 -> 对每个巢反复点，直到正好 beeTarget 只 */
        for (let iter = 0; iter < 40 && !abortFlag; iter++) {
          const cur = await getState();
          const bees = cur.DynamicElements.filter((e) => e.Class === r.beeClass);
          const hives = pick(cur.DynamicElements, r.arts);
          const bad = hives.find((h) => bees.filter((b) => b.ID.startsWith(h.ID)).length !== r.beeTarget);
          const status = hives.map((h) => h.ID + ":" + bees.filter((b) => b.ID.startsWith(h.ID)).length).join(" ");
          if (!bad) { log(`  ✅ 全部达标：${status}`); break; }
          log(`  当前 ${status} -> 摇 ${bad.ID}`);
          if (dry) break;
          const p = await pointOf(bad);
          await tap(p.x, p.y);
        }
        if (!dry) return { ok: true, reason: "bees-rolled" };
      } else if (r.cycleTo) {
        /* 鱼人：三态循环，逐个点到目标形态为止 */
        for (let iter = 0; iter < 40 && !abortFlag; iter++) {
          const cur = await getState();
          const list = pick(cur.DynamicElements, r.cycleArts);
          const bad = list.find((e) => shortArt(e.Filename) !== r.cycleTo);
          const status = list.map((e) => shortArt(e.Filename).slice(0, 4)).join(",");
          if (!bad) { log(`  ✅ 全部到位：${status}`); break; }
          log(`  ${bad.ID} ${shortArt(bad.Filename)} -> 点一下（${status}）`);
          if (dry) break;
          const p = await pointOf(bad);
          await tap(p.x, p.y);
        }
        if (!dry) return { ok: true, reason: "cycled" };
      } else if (r.pickThenPlace) {
        /* 高鸟蛋类：点一下拿起（元素消失），再点空巢放进去 */
        for (const t of targets) {
          if (abortFlag) return { ok: false, reason: "abort" };
          if (solvedOf(await getState())) { log("  ✅ 右箭头已亮"); break; }
          const p = await pointOf(t);
          log(`  拿蛋 ${t.ID} @${p.x}, ${p.y}`);
          if (dry) continue;
          await tap(p.x, p.y);
          const cur = await getState();
          const slot = pick(cur.DynamicElements, [r.pickThenPlace])[0];
          if (!slot) { warns("  没有空巢了"); break; }
          const q = await pointOf(slot);
          log(`  放进空巢 ${slot.ID} @${q.x}, ${q.y}`);
          await tap(q.x, q.y);
        }
        if (!dry) return { ok: true, reason: "placed" };
      } else {
        let done = 0;
        for (const t of targets) {
          if (abortFlag) return { ok: false, reason: "abort" };
          /* 有固定目标数量的谜题（如蘑菇 11 朵）：攒够就停，多点会导致数量不对而不判定 */
          if (r.stopAt && done >= r.stopAt) {
            log(`  已点满 ${r.stopAt} 个，停手`);
            break;
          }
          /* 需要工具的谜题：每件之前先取一次工具 */
          if (r.perItemTool) {
            const cur = await getState();
            const tool = pick(cur.DynamicElements, r.toolArts)[0];
            const tp = tool ? await pointOf(tool) : r.toolPoint;
            log(`  取工具 ${tool ? tool.ID : "(坐标兜底)"} @${tp.x}, ${tp.y}`);
            if (!dry) await tap(tp.x, tp.y);
          }
          const p = r.useCenter
            ? { x: +(t.X + t.W / 2).toFixed(2), y: +(t.Y + t.H / 2).toFixed(2) }
            : await pointOf(t, r.vBias);
          const original = shortArt(t.Filename);
          for (let i = 0; i < (r.hits || 1); i++) {
            if (r.stopAt && done >= r.stopAt) break;
            log(`  点 ${t.ID} (${original}) ${i + 1}/${r.hits || 1} @${p.x}, ${p.y}`);
            if (dry) continue;
            const s2 = await tap(p.x, p.y);
            done++;
            /* 点到"图变了"就停：不同账号/有没有工具，需要的次数不一样（箱子 2 下、矿石 3~4 下） */
            const after = s2 && s2.DynamicElements.find((q) => q.ID === t.ID);
            if (!after || shortArt(after.Filename) !== original) {
              log(`   ↳ 变成 ${after ? shortArt(after.Filename) : "消失"}，停手`);
              break;
            }
          }
        }
      }
      if (dry) return { ok: true, reason: "planned" };
      const now = await getState();
      if (solvedOf(now)) {
        log("  ✅ 右箭头已亮 = 本题解开了");
        return { ok: true, reason: "solved" };
      }
      const left = pick(now.DynamicElements, r.arts).length;
      if (!left) return { ok: true, reason: "cleared" };
      log(`  第 ${pass + 1} 轮后还剩 ${left} 个，再来一轮`);
    }
    return { ok: true, reason: "max-pass" };
  }

  async function advance() {
    log(`结算 / 下一题（点餐桌 @${CFG.table.x}, ${CFG.table.y}）`);
    activeRiddle = "advance";
    await tap(CFG.table.x, CFG.table.y, CFG.slowGap);
    activeRiddle = null;
  }

  /* ------------------------------------------------ 诊断：现在卡在哪一题、卡多深 */
  async function inspect() {
    const st = await getState();
    const key = hintOf(st);
    const r = RECIPES[key];
    const info = {
      key,
      title: r ? r.name : "（未收录）",
      poem: ((st.JS.match(/"HintText":"([^"]*)"/) || [])[1] || "").replace(/\\n/g, " "),
      elements: st.DynamicElements.length,
      stage: "",
      remain: null,
      solved: solvedOf(st),  // 右箭头亮了 = 这题已经解开
      done: false,      // 目标已清空 = 本题已完成（奖励即时到账，提示次日才推进）
      stuck: false,     // 真正的异常（目标清空但明显不对劲）
      advice: "",
    };
    if (info.solved) {
      info.done = true;
      info.advice = "右箭头已亮 —— 这题已经解开了，直接点餐桌推进下一题即可（奖励即时到账）";
      return info;
    }
    if (!r) {
      info.advice = "这个词条还没收录，需要先 FF.dump(图片哈希) 找出目标物，再往 RECIPES 里加一条";
      return info;
    }

    if (r.beeClass) {
      const bees = st.DynamicElements.filter((e) => e.Class === r.beeClass);
      const hives = pick(st.DynamicElements, r.arts);
      info.stage = hives.map((h) => h.ID + ":" + bees.filter((b) => b.ID.startsWith(h.ID)).length).join(" ");
      const okAll = hives.every((h) => bees.filter((b) => b.ID.startsWith(h.ID)).length === r.beeTarget);
      info.remain = hives.filter((h) => bees.filter((b) => b.ID.startsWith(h.ID)).length !== r.beeTarget).length;
      info.done = okAll;
      info.advice = okAll ? "每个巢都正好 2 只 —— 本题应已完成（奖励即时到账，提示次日推进）" : "缺口的巢继续摇，摇到正好 2 只立刻停手";
      return info;
    }

    if (r.cycleTo) {
      const list = pick(st.DynamicElements, r.cycleArts);
      const cnt = {};
      list.forEach((e) => { const a = shortArt(e.Filename); cnt[a] = (cnt[a] || 0) + 1; });
      info.stage = Object.entries(cnt).map(([k, v]) => k.slice(0, 4) + "×" + v).join(" ");
      info.remain = list.filter((e) => shortArt(e.Filename) !== r.cycleTo).length;
      info.done = list.length > 0 && info.remain === 0;
      info.advice = info.remain ? `还有 ${info.remain} 只没站直` : "全部站直了 —— 本题应已完成（奖励即时到账，提示次日推进）";
      return info;
    }

    const targets = pick(st.DynamicElements, r.arts);
    info.remain = targets.length;
    info.stage = r.arts.map((a) => a.slice(0, 4) + "×" + targets.filter((t) => shortArt(t.Filename) === a).length).join(" ");
    if (r.pickedArt) {
      info.picked = st.DynamicElements.filter((e) => shortArt(e.Filename) === r.pickedArt).length;
      info.stage += ` | 已完成 ${info.picked}/${r.need || "?"}`;
    }
    if (r.findUntil) {
      const found = st.DynamicElements.filter((e) => r.findUntil.includes(shortArt(e.Filename)));
      info.stage += ` | 目标物 ${found.length ? "已出现" : "未出现"}`;
      info.stuck = found.length > 0 && targets.length === 0;
    } else {
      info.done = targets.length === 0;
    }
    if (info.done) {
      info.advice = "目标已清空 = 本题应已完成。奖励是【即时到账】的，只是页面提示要次日换日才推进；可去 accounts.klei.com/account/transactions 核对最新一笔「剧情互动」";
    } else if (r.stopAt) {
      info.advice = `目标 ${r.stopAt} 个；现在剩 ${targets.length} 个可点，最多再点 ${Math.max(0, r.stopAt - (info.picked || 0))} 个`;
    } else {
      info.advice = `还剩 ${targets.length} 个目标，直接跑 FF.start()`;
    }
    return info;
  }

  async function main(maxRiddles = 12, opts = {}) {
    if (running) return log("已经在跑了");
    running = true;
    abortFlag = false;
    log("🦌 自动托管启动（Ctrl+C 无效，用 FF.stop() 停）");
    try {
      for (let i = 0; i < maxRiddles && !abortFlag; i++) {
        const key = hintOf(await getState());
        if (!key) { warns("读不到 HintKey，停止"); break; }
        log(`— 当前谜题 ${key} —`);
        if (!RECIPES[key]) { warns("这道题没收录，停止"); break; }
        activeRiddle = key;
        /* 实验性配方默认跳过：实测没过就别空点，确认可用后 FF.start(n,{allowExperimental:true}) */
        if (RECIPES[key].experimental && !opts.allowExperimental) {
          warns(`⚠ ${key} 是实验性配方（尚未验证通过），默认跳过。确认要试：FF.start(1,{allowExperimental:true})`);
          break;
        }

        /* 先诊断：卡在哪一题、卡到什么程度 */
        const info = await inspect();
        log(`📍 当前第几题：${info.key}（${info.title}）`);
        log(`   进度：${info.stage || "-"}${info.remain != null ? " · 剩 " + info.remain + " 个" : ""}`);
        if (info.solved) {
          /* 右箭头亮了：这题早解开了，直接推进下一题 */
          log(`✅ ${info.advice}`);
          await advance();
          const nx = hintOf(await getState());
          if (nx === key) { warns("推进失败，停止"); break; }
          log(`➡ 下一题 ${nx}`);
          continue;
        }
        if (info.done) {
          log(`✅ ${info.advice}`);
          break;
        }
        if (info.stuck) {
          warns(`🛑 ${info.advice}`);
          break;
        }

        const res = await solve(key);
        if (!res.ok) { warns("中断：" + res.reason); break; }

        await advance();
        const next = hintOf(await getState());
        if (next === key) {
          warns(`❗ ${key} 没通过（提示没变）。已停止，避免空点。`);
          break;
        }
        log(`✅ ${key} 完成 → 下一题 ${next}`);
      }
    } catch (e) {
      warns("出错：" + (e && e.message));
    } finally {
      running = false;
      activeRiddle = null;
      log(`🏁 结束，共记录 ${clickLog.length} 次点击，用 FF.exportLog() 导出`);
    }
  }

  /* ------------------------------------------------------------ 对外接口 */
  const FF = {
    start: (n, opts) => main(n, opts || {}),
    stop: () => { abortFlag = true; log("收到停止"); },
    plan: async () => {
      const key = hintOf(await getState());
      if (!key) return warns("读不到当前谜题");
      await solve(key, true);
      return key;
    },
    state: getState,
    hint: async () => hintOf(await getState()),
    /** 诊断：现在卡在哪一题、进度多少、是否已卡死（推荐先跑这个） */
    status: async () => {
      const info = await inspect();
      console.log(
        `%c[FF] 📍 ${info.key} — ${info.title}\n` +
        `    进度：${info.stage || "-"}${info.remain != null ? " · 剩 " + info.remain + " 个" : ""}\n` +
        `    ${info.done ? "✅" : info.stuck ? "🛑" : "➡"} ${info.advice}`,
        "color:#1565c0;font-weight:700"
      );
      return info;
    },
    recipes: RECIPES,
    /** 打印某类物件的所有坐标（探索新题用）：FF.dump("C79C01B0") */
    dump: async (artOrRegex) => {
      const st = await getState();
      const test = (a) => (artOrRegex instanceof RegExp ? artOrRegex.test(a) : a.includes(artOrRegex));
      const list = st.DynamicElements.filter((e) => test(shortArt(e.Filename)));
      const rows = [];
      for (const e of list) rows.push({ id: e.ID, art: shortArt(e.Filename), ...(await pointOf(e)) });
      console.table(rows);
      return rows;
    },
    /**
     * 探索模式（新题不知道点啥时用）：
     * 把范围内每个元素点一次，报告"点完会变化"的物件。
     * 变空/变图 = 可交互目标；全图扫一遍约 6~8 分钟（每次点击约 1.8s）。
     * 用法：FF.discover()            扫全图
     *      FF.discover({max:20})     只扫前 20 个，先探探路
     *      FF.discover({near:"7234634679", radius:15})  只扫某个物件周围
     */
    discover: async (opts = {}) => {
      const st = await getState();
      const skipArt = opts.skip || ["A7E469FA", "D23E9F4C", "D9D5F016", "FF6CDE88", "E430AE60", "8F19039C", "D08E961A", "B0CDD9BD"];
      let list = st.DynamicElements.filter((e) => !skipArt.includes(shortArt(e.Filename)));
      if (opts.near) {
        const c = st.DynamicElements.find((e) => e.ID === opts.near);
        if (c) {
          const cx = c.X + c.W / 2, cy = c.Y + c.H / 2, R = opts.radius || 15;
          list = list.map((e) => ({ e, d: Math.hypot(e.X + e.W / 2 - cx, e.Y + e.H / 2 - cy) }))
            .filter((x) => x.d < R).sort((a, b) => a.d - b.d).map((x) => x.e);
        }
      }
      if (opts.max) list = list.slice(0, opts.max);
      log(`🔍 开始探索：${list.length} 个元素`);
      const changed = [];
      for (const e of list) {
        if (abortFlag) break;
        const p = await pointOf(e);
        let s2 = null;
        try { s2 = await clickAt(p.x, p.y); } catch (err) { warns("点击中断：" + err.message); break; }
        await sleep(1100);
        const e2 = s2 && s2.DynamicElements.find((q) => q.ID === e.ID);
        const before = shortArt(e.Filename), after = e2 ? shortArt(e2.Filename) : "gone";
        if (before !== after) changed.push({ id: e.ID, from: before, to: after, x: p.x, y: p.y });
      }
      if (changed.length) console.table(changed);
      else warns("全都没有反应 —— 目标多半需要「两段式」交互（先拿工具/先唤醒），或者要点几下才生效");
      log(`🔍 探索结束：${list.length} 个里 ${changed.length} 个有反应`);
      return changed;
    },
    /** 下载点击记录 */
    exportLog: () => {
      const blob = new Blob([JSON.stringify({ site: location.href, exportedAt: new Date().toISOString(), clicks: clickLog }, null, 2)], { type: "application/json" });
      const a = document.createElement("a");
      a.href = URL.createObjectURL(blob);
      a.download = "click-log.json";
      a.click();
      setTimeout(() => URL.revokeObjectURL(a.href), 3000);
      return clickLog.length;
    },
    log: () => clickLog,
  };

  window.FF = FF;
  log("已加载 ✅  FF.plan() 看计划 / FF.start() 开始 / FF.stop() 停止 / FF.exportLog() 导出坐标记录");
})();
