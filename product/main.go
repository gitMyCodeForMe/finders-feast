package main

// 寻宝盛宴 · 客户端外壳（Windows 单 exe）
//
// 形态：一个 WebView2 窗口，直接打开官方活动页；页面上注入一层极简 HUD。
// 用户在窗口里完成 Steam 登录（等同内置浏览器），登录后自动拉配方包，
// 点「开始自动」就一题一题做，HUD 上的标签逐个由红变绿。
//
// 构建（Windows，需要 MSVC 或 mingw + CGO）：
//   go build -ldflags "-s -w -H windowsgui" -o FinderFeast.exe
//
// 说明：免费额度、支付、配方下发都在服务端；客户端只负责执行与呈现。

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	webview "github.com/webview/webview_go"
)

//go:embed ui/hud.js ui/engine.js ui/qrcode.js
var assets embed.FS

const eventURL = "https://findersfeast.klei.com/"

/* ------------------------------------------------------------------ 配方包 */

type Recipe struct {
	Name string `json:"name"`
}

type Pack struct {
	Schema  int               `json:"schema"`
	Updated string            `json:"updated"`
	Order   []string          `json:"order"`
	Recipes map[string]Recipe `json:"recipes"`
}

func loadPack(src string) (*Pack, error) { return fetchPack(src, "", "") }

// fetchPack 从授权服务取包：没 license 只能拿到免费题；有 license 时必须带 device 校验。
func fetchPack(base, license, device string) (*Pack, error) {
	u := base
	sep := "?"
	if strings.Contains(u, "?") {
		sep = "&"
	}
	if license != "" {
		u = u + sep + "license=" + license
		sep = "&"
	}
	if device != "" {
		u = u + sep + "device=" + device
	}
	raw, err := httpGet(u)
	if err != nil {
		return nil, err
	}
	var p Pack
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if len(p.Recipes) == 0 {
		return nil, fmt.Errorf("配方包是空的")
	}
	return &p, nil
}

func httpGet(u string) ([]byte, error) {
	c := &http.Client{Timeout: 20 * time.Second}
	res, err := c.Get(u)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s -> %d", u, res.StatusCode)
	}
	return io.ReadAll(io.LimitReader(res.Body, 4<<20))
}

func httpPostForm(u string) ([]byte, error) {
	c := &http.Client{Timeout: 20 * time.Second}
	res, err := c.Post(u, "application/json", strings.NewReader("{}"))
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	return io.ReadAll(io.LimitReader(res.Body, 1<<20))
}

/* ------------------------------------------------------------------ 额度 */

type quotaState struct {
	Free    int    `json:"free"`
	Paid    bool   `json:"paid"`
	Used    int    `json:"used"`
	License string `json:"license"`
	Device  string `json:"device"`
}

func statePath() string {
	base, err := os.UserConfigDir()
	if err != nil {
		base = "."
	}
	dir := filepath.Join(base, "FinderFeast")
	_ = os.MkdirAll(dir, 0o755)
	return filepath.Join(dir, "state.json")
}

func loadState() quotaState {
	st := quotaState{Free: 4}
	if b, err := os.ReadFile(statePath()); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	if st.Device == "" {
		buf := make([]byte, 12)
		_, _ = rand.Read(buf)
		st.Device = hex.EncodeToString(buf)
		st.save()
	}
	return st
}

func (q quotaState) save() {
	b, _ := json.MarshalIndent(q, "", "  ")
	_ = os.WriteFile(statePath(), b, 0o644)
}

/* ------------------------------------------------------------------ 宿主 */

type Host struct {
	mu    sync.Mutex
	w     webview.WebView
	pack  *Pack
	state quotaState
	base  string // 授权/配方服务
	order string // 当前待支付订单
	quota int
	url   string
	hint  string
	busy  bool
}

func (h *Host) pushChips() {
	h.mu.Lock()
	p, hint, st := h.pack, h.hint, h.state
	h.mu.Unlock()
	if p == nil {
		return
	}
	type chip struct {
		Name  string `json:"name"`
		State string `json:"state"`
	}
	var chips []chip
	seenCurrent := false
	for _, k := range p.Order {
		name := k
		if r, ok := p.Recipes[k]; ok && r.Name != "" {
			name = r.Name
		}
		state := ""
		if k == hint {
			state, seenCurrent = "doing", true
		} else if !seenCurrent {
			state = "done"
		} else if !st.Paid && st.Free <= 0 {
			state = "locked"
		}
		chips = append(chips, chip{Name: name, State: state})
	}
	b, _ := json.Marshal(chips)
	h.eval(fmt.Sprintf("window.hud&&window.hud.setItems(%s)", string(b)))
	h.eval(fmt.Sprintf("window.hud&&window.hud.setQuota(%d)", maxInt(st.Free, 0)))
	h.eval(`window.hud&&window.hud.setLogin("已登录")`)
}

func (h *Host) eval(js string) {
	if h.w != nil {
		h.w.Eval(js)
	}
}

/* 以下方法由页面调用（webview.Bind） */

func (h *Host) OnReady(url string) {
	h.mu.Lock()
	h.url = url
	h.mu.Unlock()
	h.pushChips()
}

func (h *Host) OnHint(key string) {
	h.mu.Lock()
	changed := key != h.hint
	h.hint = key
	h.mu.Unlock()
	if changed {
		h.pushChips()
	}
}

func (h *Host) OnRiddle(key, status string) {
	h.mu.Lock()
	st := h.state
	if !st.Paid && st.Free > 0 {
		st.Free--
	}
	st.Used++
	h.state = st
	h.busy = false
	p, hint := h.pack, h.hint
	h.mu.Unlock()

	st.save()
	name := key
	if p != nil {
		if r, ok := p.Recipes[key]; ok && r.Name != "" {
			name = r.Name
		}
	}
	h.eval(fmt.Sprintf("window.hud&&window.hud.markDone(%q)", name))
	h.eval(`window.hud&&window.hud.setRunning(false)`)
	if status != "done" {
		h.eval(fmt.Sprintf("window.hud&&window.hud.setStatus(%q)", "这一题没做成功，可再点一次"))
	}
	_ = hint
	h.pushChips()
}

func (h *Host) OnLog(msg string) { /* 留给控制台/后续日志面板 */ }

func (h *Host) StartAuto() {
	h.mu.Lock()
	if h.busy {
		h.mu.Unlock()
		return
	}
	st, hint := h.state, h.hint
	h.mu.Unlock()

	if !st.Paid && st.Free <= 0 {
		h.askPay()
		return
	}
	if hint == "" {
		h.eval(`window.hud&&window.hud.setStatus("还没读到题目，稍等")`)
		return
	}

	h.mu.Lock()
	h.busy = true
	p := h.pack
	h.mu.Unlock()
	if p == nil {
		return
	}
	pb, _ := json.Marshal(p)

	h.eval(`window.hud&&window.hud.setRunning(true)`)
	h.eval(fmt.Sprintf("window.FF&&window.FF.load(%s)", string(pb)))
	h.eval(`window.FF&&window.FF.solveOne()`)
}

func (h *Host) askPay() {
	h.mu.Lock()
	device, base := h.state.Device, h.base
	h.mu.Unlock()

	var resp struct {
		Order   string `json:"order"`
		Amount  int    `json:"amount"`
		Mode    string `json:"mode"`
		QR      string `json:"qr"`
		CodeURL string `json:"codeUrl"`
		Err     string `json:"error"`
	}
	if raw, err := httpPostForm(base + "/api/pay/create?device=" + device); err == nil {
		_ = json.Unmarshal(raw, &resp)
	}
	if resp.Order == "" {
		h.eval(`window.hud&&window.hud.askPay("", "解锁全部题目", "下单失败，请检查网络或联系客服", "")`)
		return
	}

	h.mu.Lock()
	h.order = resp.Order
	h.mu.Unlock()

	sub := fmt.Sprintf("订单 %s · ￥%.2f", resp.Order, float64(resp.Amount)/100)
	qr := resp.QR
	qrText := resp.CodeURL
	errText := ""
	if resp.Mode == "auto" && resp.CodeURL != "" {
		sub += " · 请用微信扫码"
	}
	if qr == "" && resp.Mode != "auto" {
		errText = "收款码未配置，请联系客服报订单号"
	}
	h.eval(fmt.Sprintf("window.hud&&window.hud.askPay(%q, %q, %q, %q, %q)", qr, "解锁全部题目", sub, errText, qrText))
	h.eval(`window.hud&&window.hud.setStatus("等待支付…")`)
	go h.pollOrder(resp.Order)
}

// pollOrder 每 3 秒查一次，付款成功就换 license 并重新取包。
func (h *Host) pollOrder(order string) {
	for i := 0; i < 200; i++ {
		time.Sleep(3 * time.Second)
		h.mu.Lock()
		base, cur, device := h.base, h.order, h.state.Device
		h.mu.Unlock()
		if cur != order {
			return // 已换单或已取消
		}
		raw, err := httpGet(base + "/api/pay/status?order=" + order + "&device=" + device)
		if err != nil {
			continue
		}
		var st struct {
			Status  string `json:"status"`
			License string `json:"license"`
		}
		if json.Unmarshal(raw, &st) != nil {
			continue
		}
		if st.Status == "paid" {
			h.unlock(st.License)
			return
		}
	}
}

func (h *Host) unlock(license string) {
	h.mu.Lock()
	st := h.state
	st.Paid, st.License, st.Free = true, license, 999
	h.state = st
	h.order = ""
	base := h.base
	h.mu.Unlock()
	st.save()

	if p, err := fetchPack(base, license, st.Device); err == nil {
		h.mu.Lock()
		h.pack = p
		h.mu.Unlock()
	}
	h.eval(`window.hud&&window.hud.closePay()`)
	h.eval(`window.hud&&window.hud.setStatus("已解锁，可以继续了")`)
	h.pushChips()
}

// Paid 是 HUD 上「我已完成支付」：立即查一次，避免等轮询。
func (h *Host) Paid() {
	h.mu.Lock()
	order, base, device := h.order, h.base, h.state.Device
	h.mu.Unlock()
	if order == "" {
		return
	}
	if raw, err := httpGet(base + "/api/pay/status?order=" + order + "&device=" + device); err == nil {
		var st struct {
			Status  string `json:"status"`
			License string `json:"license"`
		}
		if json.Unmarshal(raw, &st) == nil && st.Status == "paid" {
			h.unlock(st.License)
			return
		}
	}
	h.eval(`window.hud&&window.hud.payErr("还没查到付款记录，付款后稍等几秒")`)
}

/* ------------------------------------------------------------------ main */

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func dbg(format string, a ...any) {
	base, err := os.UserConfigDir()
	if err != nil {
		base = "."
	}
	dir := filepath.Join(base, "FinderFeast")
	_ = os.MkdirAll(dir, 0o755)
	f, err := os.OpenFile(filepath.Join(dir, "client.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = fmt.Fprintf(f, "%s "+format+"\n", append([]any{time.Now().Format("2006-01-02 15:04:05.000")}, a...)...)
}

func main() {
	base := flag.String("base", "https://zhforweb.work/ff", "授权 / 配方服务地址")
	flag.Parse()
	dbg("---- start args=%v ----", os.Args)

	st := loadState()
	dbg("state loaded device=%s license=%v", st.Device, st.License != "")
	h := &Host{state: st, base: *base}
	// 先按未付费拉一次（服务端只会给免费题）
	if p, err := fetchPack(*base+"/pack", st.License, st.Device); err == nil {
		h.pack = p
		dbg("pack ok recipes=%d", len(p.Recipes))
	} else {
		dbg("pack fail: %v", err)
		fmt.Println("配方包加载失败：", err)
	}

	hudJS, _ := assets.ReadFile("ui/hud.js")
	engineJS, _ := assets.ReadFile("ui/engine.js")
	qrJS, _ := assets.ReadFile("ui/qrcode.js")
	dbg("assets hud=%d engine=%d qr=%d", len(hudJS), len(engineJS), len(qrJS))

	dbg("creating webview...")
	w := webview.New(false)
	dbg("webview created")
	defer w.Destroy()
	h.w = w

	w.SetTitle("寻宝盛宴")
	w.SetSize(1280, 820, webview.HintNone)
	w.Bind("hudHost", h)

	// 每次页面加载都会执行：只在活动页注入，别污染登录页
	glue := string(qrJS) + "\n" + string(hudJS) + "\n" + string(engineJS) + `
;(function(){
  if (location.hostname !== "findersfeast.klei.com") return;
  if (window.__ffGlue) return;
  window.__ffGlue = true;
  try { window.hudHost && window.hudHost.OnReady(location.href); } catch(e){}
  setInterval(async function(){
    try {
      var k = await window.FF.hint();
      if (k) window.hudHost && window.hudHost.OnHint(k);
    } catch(e){}
  }, 2500);
})();`
	dbg("binding + init, navigating...")
	w.Init(glue)
	dbg("init done, navigate")
	w.Navigate(eventURL)
	dbg("navigate returned, entering Run()")
	w.Run()
	dbg("Run() returned")
}
