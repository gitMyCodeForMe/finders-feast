/* ============================================================================
 * hud.js —— 浮在活动页上的极简面板（由 Go 宿主注入）
 * 职责：把"现在做到第几题、哪些绿了"讲清楚，并接三个按钮。
 * 不碰网络、不碰配方：配方和执行都由宿主/引擎负责。
 * ========================================================================== */
(() => {
  if (window.__ffHudReady) return;
  window.__ffHudReady = true;

  const CSS = `
  #ffhud{position:fixed;right:16px;top:16px;width:340px;z-index:2147483647;
    background:#14181f;border:1px solid #2a323d;border-radius:14px;color:#e8eef5;
    font:13px/1.5 -apple-system,"Segoe UI","PingFang SC","Microsoft YaHei",sans-serif;
    box-shadow:0 12px 40px rgba(0,0,0,.55);overflow:hidden;-webkit-user-select:none;user-select:none}
  #ffhud *{box-sizing:border-box}
  #ffhud .hd{display:flex;align-items:center;justify-content:space-between;padding:12px 14px;border-bottom:1px solid #2a323d}
  #ffhud .brand{font-size:14px;font-weight:700}
  #ffhud .who{font-size:11px;color:#8b98a6}
  #ffhud .body{padding:12px 14px;max-height:392px;overflow:auto}
  #ffhud .body::-webkit-scrollbar{width:6px}
  #ffhud .body::-webkit-scrollbar-thumb{background:#2f3946;border-radius:3px}
  #ffhud .body::-webkit-scrollbar-track{background:transparent}
  #ffhud .grid{display:grid;grid-template-columns:1fr 1fr;gap:7px}
  #ffhud .chip{display:flex;align-items:center;gap:7px;padding:7px 9px;border-radius:9px;
    background:#1b212a;border:1px solid #2a323d;font-size:12px;transition:.25s}
  #ffhud .dot{width:7px;height:7px;border-radius:50%;background:#e5534b;flex:none;transition:.25s}
  #ffhud .chip.done{border-color:rgba(63,185,80,.45);background:rgba(63,185,80,.10)}
  #ffhud .chip.done .dot{background:#3fb950;box-shadow:0 0 7px rgba(63,185,80,.75)}
  #ffhud .chip.doing{border-color:rgba(76,141,255,.55);background:rgba(76,141,255,.10)}
  #ffhud .chip.doing .dot{background:#4c8dff;animation:ffp 1.1s infinite}
  #ffhud .chip.locked{opacity:.4}
  #ffhud .nm{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
  @keyframes ffp{0%,100%{opacity:1}50%{opacity:.25}}
  #ffhud .ft{padding:12px 14px;border-top:1px solid #2a323d;display:flex;flex-direction:column;gap:8px}
  #ffhud .go{width:100%;padding:11px;border-radius:10px;border:0;font-size:14px;font-weight:600;background:#4c8dff;color:#fff;cursor:pointer}
  #ffhud .go:disabled{background:#2a323d;color:#6c7784;cursor:not-allowed}
  #ffhud .st{font-size:11px;color:#8b98a6;text-align:center;min-height:16px}
  #ffhud .quota{font-size:11px;color:#8b98a6;text-align:center}
  #ffhud .quota b{color:#f0b429}
  #ffhud .mask{position:absolute;inset:0;background:rgba(8,10,14,.86);display:none;align-items:center;justify-content:center;padding:16px}
  #ffhud .mask.on{display:flex}
  #ffhud .pay{text-align:center}
  #ffhud .pay h3{margin:0 0 4px;font-size:14px}
  #ffhud .pay p{margin:0 0 12px;font-size:11px;color:#8b98a6}
  #ffhud .qr{width:150px;height:150px;margin:0 auto 10px;background:#fff;border-radius:8px;display:grid;place-items:center;color:#111;font-size:10px;overflow:hidden}
  #ffhud .qr img{width:100%;height:100%;object-fit:contain}
  #ffhud #ff-wxqr{width:200px;height:254px;padding:6px}
  #ffhud .pay button{width:100%;padding:9px;border-radius:8px;border:1px solid #2a323d;background:#212832;color:#e8eef5;cursor:pointer;font-size:12px}
  #ffhud .planbtn{display:block;width:100%;text-align:left;margin:0 0 8px;padding:10px 12px;border-radius:10px;border:1px solid #2a323d;background:#212832;color:#e8eef5;cursor:pointer}
  #ffhud .planbtn:hover{border-color:#4c8dff}
  #ffhud .planbtn b{font-size:13px}
  #ffhud .planbtn .pr{float:right;color:#f0b429;font-weight:700}
  #ffhud .planbtn span.d{display:block;font-size:11px;color:#8b98a6;margin-top:3px;clear:both}
  #ffhud .err{color:#f85149;font-size:11px;text-align:center;padding:0 4px 8px}
  #ffhud .oss{padding:7px 14px;font-size:12px;text-align:center;color:#9fd8ae;
    background:rgba(63,185,80,.12);border-bottom:1px solid rgba(63,185,80,.35)}
  #ffhud .oss a{color:#7ee2a0;text-decoration:none;font-weight:600}
  #ffhud .oss a:hover{color:#4c8dff;text-decoration:underline}
  #ffhud .promo{padding:7px 10px;font-size:12px;text-align:center;color:#ffd166;
    background:rgba(240,180,41,.12);border-bottom:1px solid rgba(240,180,41,.35);line-height:1.5}
  #ffhud .promo b{color:#fff}
  #ffhud .promo a{color:#ffd166;text-decoration:underline;cursor:pointer}
  `;

  /* 开源地址：改这一处即可 */
  const REPO = "https://github.com/gitMyCodeForMe/finders-feast";

  const HTML = `
  <div class="hd">
    <div class="brand">🦌 寻宝盛宴活动助手</div>
    <div class="who" id="ff-who">未登录</div>
  </div>
  <div class="oss">✅ 软件已开源 · <a id="ff-repo" target="_blank" rel="noreferrer">GitHub</a> · 请放心使用</div>
  <div class="promo" id="ff-promo">💰 推广赚佣金：每成功消费 1 单自动得 <b>1.5 元</b> · <a id="ff-promo-link">获取专属推广版</a></div>
  <div class="body"><div class="grid" id="ff-chips"></div></div>
  <div class="ft">
    <div class="quota" id="ff-quota">前 4 题免费 · 5.9 元永久解锁</div>
    <button class="go" id="ff-go" disabled>开始自动</button>
    <div class="st" id="ff-st">登录后自动加载进度</div>
    <div class="st" style="margin-top:-4px"><span id="ff-enterkey" style="color:#f0b429;cursor:pointer;text-decoration:underline">🎟 输入密钥</span> · <span id="ff-wx" style="color:#7ee2a0;cursor:pointer;text-decoration:underline">💬 联系作者微信</span></div>
  </div>
  <div class="mask" id="ff-mask">
    <div class="pay">
      <h3 id="ff-pay-title">解锁全部题目</h3>
      <p id="ff-pay-sub">免费额度已用完，扫码支付后继续</p>
      <div id="ff-qrbox">
        <div class="qr" id="ff-qr">二维码</div>
        <div class="err" id="ff-pay-err"></div>
        <button id="ff-paid">我已完成支付</button>
      </div>
      <div class="st" style="margin-top:8px"><span id="ff-havekey" style="color:#7ee2a0;cursor:pointer;text-decoration:underline">🎟 有密钥？点此输入</span></div>
    </div>
  </div>
  <div class="mask" id="ff-keymask">
    <div class="pay">
      <h3>输入密钥</h3>
      <p>输入你拿到的 CDKey（永久 FFP-… / 今日 FFT-…）</p>
      <input id="ff-keyinput" placeholder="FFP-XXXX-XXXX-XXXX" autocomplete="off"
        style="width:100%;padding:10px 12px;border-radius:8px;border:1px solid #2a323d;background:#0d1117;color:#e8eef5;font-size:13px;letter-spacing:.06em;text-align:center;text-transform:uppercase;margin-bottom:10px;outline:none">
      <div class="err" id="ff-keyerr"></div>
      <button id="ff-keyok" style="background:#4c8dff;border-color:#4c8dff;color:#fff;font-weight:600;padding:10px">兑换</button>
      <button id="ff-keyclose" style="margin-top:8px">关闭</button>
    </div>
  </div>
  <div class="mask" id="ff-wxmask">
    <div class="pay">
      <h3>联系作者</h3>
      <p>扫码加微信（备注：寻宝），有问题随时找我</p>
      <div class="qr" id="ff-wxqr"></div>
      <button id="ff-wxclose">关闭</button>
    </div>
  </div>`;

  const S = { loggedIn: false, user: "", quotaLeft: 4, items: [], running: false, status: "", plans: null, priceYuan: "5.9", unlocked: false, needPay: false };

  function mount() {
    const style = document.createElement("style");
    style.textContent = CSS;
    document.head.appendChild(style);
    const el = document.createElement("div");
    el.id = "ffhud";
    el.innerHTML = HTML;
    document.body.appendChild(el);

    el.querySelector("#ff-go").onclick = () => bridge("startAuto");
    el.querySelector("#ff-paid").onclick = () => bridge("paid");
    const a = el.querySelector("#ff-repo");
    if (a) { a.href = REPO; a.textContent = REPO.replace(/^https?:\/\//, ""); }
    const pbar = el.querySelector("#ff-promo");
    if (pbar && window.__ffPromo) {
      pbar.innerHTML = "💰 推广专属版 <b>" + esc(window.__ffPromo) + "</b> · 每成功消费 1 单自动得 <b>1.5 元</b> · <a id='ff-promo-link'>我的佣金</a>";
    }
    const plink = el.querySelector("#ff-promo-link");
    if (plink) plink.onclick = () => bridge("openPromo");
    const wx = el.querySelector("#ff-wx");
    if (wx) wx.onclick = () => {
      const q = el.querySelector("#ff-wxqr");
      if (q && !q.querySelector("img")) {
        const url = window.__ffWechat || "";
        q.innerHTML = url ? '<img src="' + url + '" alt="wechat">' : "未配置微信二维码";
      }
      el.querySelector("#ff-wxmask").classList.add("on");
    };
    const wxc = el.querySelector("#ff-wxclose");
    if (wxc) wxc.onclick = () => el.querySelector("#ff-wxmask").classList.remove("on");
    const hk = el.querySelector("#ff-havekey");
    if (hk) hk.onclick = () => window.hud.openKey();
    const ek = el.querySelector("#ff-enterkey");
    if (ek) ek.onclick = () => window.hud.openKey();
    const kc = el.querySelector("#ff-keyclose");
    if (kc) kc.onclick = () => window.hud.closeKey();
    const ko = el.querySelector("#ff-keyok");
    if (ko) ko.onclick = () => {
      const inp = el.querySelector("#ff-keyinput");
      const code = (inp && inp.value || "").trim().toUpperCase();
      if (!code) return;
      el.querySelector("#ff-keyerr").textContent = "兑换中…";
      bridge("redeem", code);
    };
    render();
  }

  function bridge(fn, arg) {
    if (window.hudHost && typeof window.hudHost[fn] === "function") return window.hudHost[fn](arg);
    console.log("[ffhud] 无宿主，忽略", fn, arg || "");
  }

  const esc = (s) => String(s).replace(/[<>&"]/g, (c) => ({ "<": "&lt;", ">": "&gt;", "&": "&amp;", '"': "&quot;" }[c]));

  function renderPlans() {
    const root = document.getElementById("ffhud");
    const box = root && root.querySelector("#ff-plans");
    if (!box || !S.plans) return;
    const one = (k) => {
      const p = S.plans[k];
      if (!p) return "";
      return '<button class="planbtn" data-plan="' + k + '"><b>' + esc(p.title) + '</b><span class="pr">￥' + (p.price / 100).toFixed(2) + '</span><span class="d">' + esc(p.desc || "") + '</span></button>';
    };
    box.innerHTML = one("today") + one("perm");
    box.querySelectorAll(".planbtn").forEach((b) => { b.onclick = () => bridge("buy", b.dataset.plan); });
  }

  function render() {
    const root = document.getElementById("ffhud");
    if (!root) return;
    root.querySelector("#ff-who").textContent = S.loggedIn ? S.user : "未登录";
    root.querySelector("#ff-quota").innerHTML = S.unlocked
      ? "已解锁永久版 · 含后续每天新题"
      : (S.loggedIn
        ? (S.quotaLeft > 0 ? "免费额度：<b>" + S.quotaLeft + "</b> 题 · " + S.priceYuan + " 元永久解锁" : "额度已用完 · " + S.priceYuan + " 元解锁全部（永久）")
        : "前 4 题免费 · " + S.priceYuan + " 元永久解锁");
    root.querySelector("#ff-chips").innerHTML = S.items.map((it) => {
      const cls = it.state === "done" ? "done" : it.state === "doing" ? "doing" : it.state === "locked" ? "locked" : "";
      return '<div class="chip ' + cls + '"><i class="dot"></i><span class="nm">' + esc(it.name) + "</span></div>";
    }).join("");
    const go = root.querySelector("#ff-go");
    go.disabled = !S.loggedIn || S.running || S.items.length === 0;
    go.textContent = S.running ? "执行中…" : (S.needPay ? "解锁全部（" + S.priceYuan + " 元）" : "开始自动");
    root.querySelector("#ff-st").textContent = S.status || (S.loggedIn ? "" : "登录后自动加载进度");
  }

  window.hud = {
    setLogin(user) { S.loggedIn = true; S.user = user || "已登录"; render(); },
    setQuota(n) { S.quotaLeft = n; render(); },
    setPaid(b) { S.unlocked = !!b; if (b) S.needPay = false; render(); },
    setNeedPay(b) { S.needPay = !!b; render(); },
    setItems(items) { S.items = items || []; render(); },
    setCurrent(name) {
      S.items.forEach((x) => { if (x.state === "doing") x.state = ""; });
      const it = S.items.find((x) => x.name === name);
      if (it) it.state = "doing";
      render();
    },
    markDone(name) {
      const it = S.items.find((x) => x.name === name);
      if (it) it.state = "done";
      render();
    },
    setStatus(t) { S.status = t || ""; render(); },
    setRunning(b) { S.running = !!b; render(); },
    setPlans(p) { S.plans = p; renderPlans(); },
    setPrice(cents) { S.priceYuan = (cents / 100).toFixed(1).replace(/\.0$/, ""); render(); },
    showPlans() {
      const m = document.getElementById("ff-mask");
      if (!m) return;
      const plans = document.getElementById("ff-plans");
      const qrbox = document.getElementById("ff-qrbox");
      if (plans) plans.style.display = "";
      if (qrbox) qrbox.style.display = "none";
      document.getElementById("ff-pay-title").textContent = "解锁全部题目";
      document.getElementById("ff-pay-sub").textContent = "请选择购买一种密钥";
      renderPlans();
      m.classList.add("on");
    },
    askPay(qrDataUrl, title, sub, err, qrText) {
      const m = document.getElementById("ff-mask");
      if (!m) return;
      const plans = document.getElementById("ff-plans");
      const qrbox = document.getElementById("ff-qrbox");
      if (plans) plans.style.display = "none";
      if (qrbox) qrbox.style.display = "";
      if (title) document.getElementById("ff-pay-title").textContent = title;
      if (sub) document.getElementById("ff-pay-sub").textContent = sub;
      document.getElementById("ff-pay-err").textContent = err || "";
      const qr = document.getElementById("ff-qr");
      if (qrText && window.qrcode) {
        try {
          const q = window.qrcode(0, "M");
          q.addData(qrText);
          q.make();
          qr.innerHTML = q.createSvgTag(5, 4);
          const svg = qr.querySelector("svg");
          if (svg) {
            svg.removeAttribute("width");
            svg.removeAttribute("height");
            svg.style.width = "100%";
            svg.style.height = "100%";
            svg.style.display = "block";
          }
        } catch (e) {
          qr.textContent = "二维码生成失败：" + (e && e.message || e);
        }
      } else if (qrDataUrl) {
        qr.innerHTML = '<img src="' + qrDataUrl + '" alt="pay">';
      } else if (qrText) {
        qr.textContent = qrText;
      }
      m.classList.add("on");
    },
    payErr(msg) { document.getElementById("ff-pay-err").textContent = msg || ""; },
    openKey() {
      const m = document.getElementById("ff-keymask");
      if (!m) return;
      document.getElementById("ff-keyerr").textContent = "";
      m.classList.add("on");
      setTimeout(() => { const i = document.getElementById("ff-keyinput"); if (i) i.focus(); }, 50);
    },
    closeKey() { document.getElementById("ff-keymask")?.classList.remove("on"); },
    keyErr(msg) { document.getElementById("ff-keyerr").textContent = msg || ""; },
    keyOk() { window.hud.closeKey(); },
    closePay() { document.getElementById("ff-mask")?.classList.remove("on"); },
  };

  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", mount);
  else mount();
})();
