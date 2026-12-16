package main

// 本地网页面板：ff-client -action serve
// 只用标准库，打开 http://127.0.0.1:8787 即可看到进度、结果、日志。
// 目的：把"现在第几题 / 进度 / 今天到账没"摊开给人看，而不是滚终端。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

type Web struct {
	eng     *Engine
	client  *Client
	lg      *Logger
	pack    *Pack
	packSrc string
	packSHA string
	cache   string

	mu      sync.Mutex
	running bool
	cancel  context.CancelFunc
	info    Info
	results []Result
	verify  *TxFact
	lastErr string
}

func NewWeb(eng *Engine, c *Client, lg *Logger, pack *Pack, packSrc, packSHA, cache string) *Web {
	return &Web{eng: eng, client: c, lg: lg, pack: pack, packSrc: packSrc, packSHA: packSHA, cache: cache}
}

func (w *Web) Serve(addr string) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/", w.index)
	mux.HandleFunc("/api/state", w.state)
	mux.HandleFunc("/api/run", w.run)
	mux.HandleFunc("/api/stop", w.stop)
	mux.HandleFunc("/api/verify", w.doVerify)
	mux.HandleFunc("/api/pack/reload", w.reloadPack)

	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	fmt.Printf("\n🖥  面板已启动： http://%s\n    （Ctrl+C 退出；日志 %s）\n\n", addr, w.lg.Path())
	return srv.ListenAndServe()
}

func (w *Web) index(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = rw.Write([]byte(pageHTML))
}

type packView struct {
	Source  string `json:"source"`
	Updated string `json:"updated"`
	Count   int    `json:"count"`
}

func (w *Web) state(rw http.ResponseWriter, r *http.Request) {
	if info, err := w.eng.Status(r.Context()); err == nil {
		w.mu.Lock()
		w.info = info
		w.lastErr = ""
		w.mu.Unlock()
	} else {
		w.mu.Lock()
		w.lastErr = err.Error()
		w.mu.Unlock()
	}

	w.mu.Lock()
	payload := map[string]any{
		"running": w.running,
		"info":    w.info,
		"results": w.results,
		"verify":  w.verify,
		"error":   w.lastErr,
		"pack":    packView{Source: w.packSrc, Updated: w.pack.Updated, Count: len(w.pack.Recipes)},
		"logFile": w.lg.Path(),
	}
	w.mu.Unlock()
	payload["log"] = w.lg.Tail(120)

	rw.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(rw).Encode(payload)
}

func (w *Web) run(rw http.ResponseWriter, r *http.Request) {
	max := 32
	if v := r.URL.Query().Get("max"); v != "" {
		if n, err := parseIntSafe(v); err == nil {
			max = n
		}
	}
	w.mu.Lock()
	if w.running {
		w.mu.Unlock()
		http.Error(rw, "已经在跑了", http.StatusConflict)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	w.running = true
	w.results = nil
	w.verify = nil
	w.mu.Unlock()

	w.lg.Info("面板触发自动执行", "max", max)
	go func() {
		defer cancel()
		results, err := w.eng.Run(ctx, max)
		if err != nil {
			w.lg.Error("执行出错", "err", err.Error())
		}
		fact, verr := w.client.VerifyTransactions(ctx, "")
		w.mu.Lock()
		w.results = results
		if verr == nil {
			w.verify = &fact
		}
		w.running = false
		w.mu.Unlock()
		if verr != nil {
			w.lg.Warn("权威校验不可用", "err", verr.Error())
		} else if fact.Solved {
			w.lg.Info("权威校验通过：今天已到账", "date", fact.Today)
		} else {
			w.lg.Warn("权威校验：今天还没到账", "latest", fact.LatestDate.Format("2006-01-02"))
		}
	}()

	rw.Header().Set("Content-Type", "application/json")
	_, _ = rw.Write([]byte(`{"ok":true}`))
}

func (w *Web) stop(rw http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	c := w.cancel
	w.mu.Unlock()
	if c != nil {
		c()
		w.lg.Warn("面板请求停止")
	}
	_, _ = rw.Write([]byte(`{"ok":true}`))
}

func (w *Web) doVerify(rw http.ResponseWriter, r *http.Request) {
	fact, err := w.client.VerifyTransactions(r.Context(), "")
	if err != nil {
		w.lg.Warn("校验失败", "err", err.Error())
		http.Error(rw, err.Error(), http.StatusServiceUnavailable)
		return
	}
	w.mu.Lock()
	w.verify = &fact
	w.mu.Unlock()
	_ = json.NewEncoder(rw).Encode(fact)
}

func (w *Web) reloadPack(rw http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	running := w.running
	w.mu.Unlock()
	if running {
		http.Error(rw, "执行中不能换配方包，先停止", http.StatusConflict)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p, err := LoadPack(ctx, w.packSrc, w.cache, w.packSHA, w.lg)
	if err != nil {
		http.Error(rw, err.Error(), http.StatusBadGateway)
		return
	}
	w.mu.Lock()
	w.pack = p
	*w.eng = *NewEngine(w.eng.c, p, w.lg, w.eng.opt)
	w.mu.Unlock()
	_ = json.NewEncoder(rw).Encode(packView{Source: w.packSrc, Updated: p.Updated, Count: len(p.Recipes)})
}

func parseIntSafe(s string) (int, error) {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("bad int")
		}
		n = n*10 + int(c-'0')
	}
	return n, nil
}

const pageHTML = `<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8">
<title>Finder's Feast 面板</title>
<style>
  :root{--bg:#12161c;--card:#1a2029;--line:#2b3440;--fg:#e6edf3;--dim:#8b98a5;--ok:#3fb950;--warn:#d29922;--err:#f85149;--acc:#58a6ff}
  *{box-sizing:border-box}
  body{margin:0;background:var(--bg);color:var(--fg);font:14px/1.5 -apple-system,BlinkMacSystemFont,"PingFang SC",Segoe UI,sans-serif}
  .wrap{max-width:1040px;margin:0 auto;padding:24px}
  h1{font-size:17px;margin:0 0 4px}
  .sub{color:var(--dim);font-size:12px;margin-bottom:18px}
  .grid{display:grid;grid-template-columns:1fr 1fr;gap:14px}
  .card{background:var(--card);border:1px solid var(--line);border-radius:10px;padding:14px 16px}
  .card h2{font-size:12px;color:var(--dim);margin:0 0 8px;font-weight:600;letter-spacing:.04em;text-transform:uppercase}
  .big{font-size:20px;font-weight:600}
  .row{display:flex;gap:8px;align-items:center;flex-wrap:wrap}
  .pill{display:inline-block;padding:2px 8px;border-radius:999px;font-size:12px;border:1px solid var(--line)}
  .ok{color:var(--ok);border-color:#21502c;background:#0f2417}
  .warn{color:var(--warn);border-color:#4a3a10;background:#231a06}
  .err{color:var(--err);border-color:#5c1f1a;background:#2a0f0d}
  button{background:#21262d;color:var(--fg);border:1px solid var(--line);border-radius:8px;padding:8px 14px;font-size:13px;cursor:pointer}
  button:hover{border-color:var(--acc)}
  button:disabled{opacity:.45;cursor:not-allowed}
  button.primary{background:#1f6feb;border-color:#1f6feb}
  table{width:100%;border-collapse:collapse;font-size:13px}
  th,td{text-align:left;padding:6px 8px;border-bottom:1px solid var(--line)}
  th{color:var(--dim);font-weight:600;font-size:12px}
  pre{background:#0d1117;border:1px solid var(--line);border-radius:8px;padding:10px;height:260px;overflow:auto;font-size:12px;margin:0}
  .logline{white-space:pre-wrap;word-break:break-all}
  .L-CLICK{color:#79c0ff}.L-WARN{color:var(--warn)}.L-ERROR{color:var(--err)}.L-INFO{color:var(--dim)}
  .bar{height:6px;background:#0d1117;border-radius:99px;overflow:hidden;margin-top:8px}
  .bar>i{display:block;height:100%;background:var(--acc);width:0;transition:width .4s}
</style></head>
<body><div class="wrap">
  <h1>🦌 Finder's Feast 控制台</h1>
  <div class="sub" id="sub">连接中…</div>

  <div class="grid">
    <div class="card">
      <h2>当前进度</h2>
      <div class="big" id="hint">—</div>
      <div class="row" style="margin-top:6px">
        <span class="pill" id="known">—</span>
        <span class="pill" id="arrow">—</span>
        <span class="pill" id="remain">—</span>
      </div>
      <div class="bar"><i id="prog"></i></div>
      <div class="sub" id="poem" style="margin:10px 0 0"></div>
    </div>

    <div class="card">
      <h2>自动执行</h2>
      <div class="row">
        <button class="primary" id="btnRun">开始自动</button>
        <button id="btnStop">停止</button>
        <button id="btnVerify">校验到账</button>
      </div>
      <div class="row" style="margin-top:12px">
        <span class="pill" id="runState">空闲</span>
        <span class="pill" id="verifyState">未校验</span>
      </div>
      <div class="sub" id="packinfo" style="margin-top:12px"></div>
      <button id="btnPack" style="margin-top:8px">重新拉取配方包</button>
    </div>

    <div class="card" style="grid-column:1/-1">
      <h2>本次结果</h2>
      <table><thead><tr><th>题</th><th>名称</th><th>状态</th><th>说明</th></tr></thead>
      <tbody id="results"><tr><td colspan="4" style="color:#8b98a5">还没有执行记录</td></tr></tbody></table>
    </div>

    <div class="card" style="grid-column:1/-1">
      <h2>实时日志</h2>
      <pre id="log"></pre>
    </div>
  </div>
</div>
<script>
const $ = (id) => document.getElementById(id);
const fmt = (raw) => {
  try {
    const o = JSON.parse(raw);
    const t = (o.ts || "").slice(11, 19);
    const kv = Object.entries(o).filter(([k]) => !["ts","level","msg"].includes(k)).map(([k,v]) => k + "=" + v).join(" ");
    return [t, o.level, o.msg, kv].join(" ");
  } catch (e) { return raw; }
};
async function refresh() {
  try {
    const r = await fetch("/api/state");
    const s = await r.json();
    $("sub").textContent = "日志：" + s.logFile + (s.error ? "  ｜ 错误：" + s.error : "");
    const i = s.info || {};
    $("hint").textContent = i.hintKey ? (i.hintKey + "  " + (i.name || "")) : "—";
    $("known").textContent = i.known ? "已收录" : "未收录";
    $("known").className = "pill " + (i.known ? "ok" : "warn");
    $("arrow").textContent = "右箭头 " + (i.arrow ? "亮" : "灭");
    $("arrow").className = "pill " + (i.arrow ? "ok" : "warn");
    $("remain").textContent = "剩余 " + (i.remain ?? "-");
    $("poem").textContent = i.poem || "";
    $("prog").style.width = s.running ? "100%" : "0";
    $("runState").textContent = s.running ? "执行中…" : "空闲";
    $("runState").className = "pill " + (s.running ? "warn" : "");
    $("btnRun").disabled = s.running;
    if (s.verify) {
      const v = s.verify;
      $("verifyState").textContent = v.solvedToday ? "今日已到账" : "今日未见记录";
      $("verifyState").className = "pill " + (v.solvedToday ? "ok" : "warn");
    }
    $("packinfo").textContent = s.pack ? ("配方包 " + s.pack.count + " 条 · 更新于 " + s.pack.updated + " · " + s.pack.source) : "";
    const tb = $("results");
    if (s.results && s.results.length) {
      tb.innerHTML = s.results.map(r => "<tr><td>" + r.hintKey + "</td><td>" + (r.name||"") + "</td><td>" +
        '<span class="pill ' + (r.status === "solved" || r.status === "arrow" ? "ok" : r.status === "failed" ? "err" : "warn") + '">' + r.status + "</span></td><td>" + (r.detail||"") + "</td></tr>").join("");
    }
    if (s.log && s.log.length) {
      $("log").innerHTML = s.log.slice().reverse().map(l => {
        let lv = "INFO";
        try { lv = JSON.parse(l).level || "INFO"; } catch(e){}
        return '<div class="logline L-' + lv + '">' + fmt(l).replace(/[<>&]/g, c => ({"<":"&lt;",">":"&gt;","&":"&amp;"}[c])) + "</div>";
      }).join("");
    }
  } catch (e) {
    $("sub").textContent = "面板连不上后端：" + e;
  }
}
$("btnRun").onclick = async () => { await fetch("/api/run", {method:"POST"}); refresh(); };
$("btnStop").onclick = async () => { await fetch("/api/stop", {method:"POST"}); refresh(); };
$("btnVerify").onclick = async () => { await fetch("/api/verify", {method:"POST"}).catch(()=>{}); refresh(); };
$("btnPack").onclick = async () => { await fetch("/api/pack/reload", {method:"POST"}).catch(()=>{}); refresh(); };
refresh();
setInterval(refresh, 1500);
</script>
</body></html>`
