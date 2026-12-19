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
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	webview "github.com/webview/webview_go"
)

//go:embed ui/hud.js ui/engine.js ui/qrcode.js ui/wechat.jpg ui/skins/*.png
var assets embed.FS

const eventURL = "https://findersfeast.klei.com/"

// 专属推广客户端占位符：服务端下载时把 REF-________ 替换成推广码 REF-XXXXXXXX。
// 注意：保持 12 个字符不变（服务端按等长字节替换）。
const embeddedRef = "REF-________"

func promoRef() string {
	if embeddedRef == "" || strings.Contains(embeddedRef, "_") {
		return ""
	}
	return embeddedRef
}

func openURL(u string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	case "darwin":
		cmd = exec.Command("open", u)
	default:
		cmd = exec.Command("xdg-open", u)
	}
	if cmd != nil {
		_ = cmd.Start()
	}
}

/* ------------------------------------------------------------------ 配方包 */

type Pack struct {
	Schema  int                        `json:"schema"`
	Updated string                     `json:"updated"`
	Order   []string                   `json:"order"`
	Recipes map[string]json.RawMessage `json:"recipes"` // 必须原样保留，注入给 JS 引擎执行
}

// recipeName 从配方 JSON 里取显示名（读不到就退回 key）。
func (p *Pack) recipeName(k string) string {
	if p != nil {
		if raw, ok := p.Recipes[k]; ok {
			var r struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(raw, &r) == nil && r.Name != "" {
				return r.Name
			}
		}
	}
	return k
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
	c := &http.Client{Timeout: 60 * time.Second}
	res, err := c.Get(u)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s -> %d", u, res.StatusCode)
	}
	// 下载 exe 用，上限给足（以前 4MB 会把 5.9MB 的 exe 截断）
	return io.ReadAll(io.LimitReader(res.Body, 64<<20))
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
	Free    int      `json:"free"`
	Paid    bool     `json:"paid"`
	Used    int      `json:"used"`
	License string   `json:"license"`
	Device  string   `json:"device"`
	Solved  []string `json:"solved,omitempty"` // 本机完成过的题（用于判断免费额度进度）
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
	hint    string
	busy    bool
	autoing bool
}

// freeStatus 根据当前题目 hint 判断免费额度：
//
//	hint 在免费包里 -> 按顺序数 hint 之后还没做过的免费题（含本地已做的）
//	hint 不在免费包里 -> 已经越过前 N 题，免费额度用完
//	hint 为空（还没读到题目）-> 退回本地计数
//
// 返回 remaining=剩余免费题数，exhausted=是否必须解锁。
func freeStatus(p *Pack, hint string, st quotaState) (remaining int, exhausted bool) {
	if st.Paid {
		return 999, false
	}
	if p == nil {
		if st.Free <= 0 {
			return 0, true
		}
		return st.Free, false
	}
	if hint == "" {
		if st.Free <= 0 {
			return 0, true
		}
		return st.Free, false
	}
	idx := -1
	for i, k := range p.Order {
		if k == hint {
			idx = i
			break
		}
	}
	if idx < 0 {
		return 0, true // 当前题已超出免费配方包
	}
	solved := map[string]bool{}
	for _, k := range st.Solved {
		solved[k] = true
	}
	for _, k := range p.Order[idx:] {
		if !solved[k] {
			remaining++
		}
	}
	if remaining <= 0 {
		return 0, true
	}
	return remaining, false
}

func (h *Host) pushChips() {
	h.mu.Lock()
	p, hint, st := h.pack, h.hint, h.state
	remaining, exhausted := freeStatus(p, hint, st)
	if p != nil {
		if !st.Paid {
			if newFree := remaining; newFree != st.Free || (exhausted && st.Free != 0) {
				st.Free = newFree
				h.state = st
				h.mu.Unlock()
				st.save()
				h.mu.Lock()
			}
		}
	}
	h.mu.Unlock()
	if p == nil {
		return
	}
	type chip struct {
		Name  string `json:"name"`
		State string `json:"state"`
	}
	solved := map[string]bool{}
	for _, k := range st.Solved {
		solved[k] = true
	}
	var chips []chip
	seenCurrent := hint == ""
	for _, k := range p.Order {
		name := p.recipeName(k)
		state := ""
		if hint == "" {
			/* 还没读到 HintKey：谁也不算完成，别乱标绿 */
		} else if k == hint {
			if solved[k] {
				state = "done" // 今天这题已领完（HintKey 可能要到明天才变）
			} else {
				state = "doing"
			}
			seenCurrent = true
		} else if !seenCurrent {
			state = "done"
		} else if !st.Paid && exhausted {
			state = "locked"
		}
		chips = append(chips, chip{Name: name, State: state})
	}
	b, _ := json.Marshal(chips)
	h.eval(fmt.Sprintf("window.hud&&window.hud.setItems(%s)", string(b)))
	h.eval(fmt.Sprintf("window.hud&&window.hud.setQuota(%d)", remaining))
	h.eval(fmt.Sprintf("window.hud&&window.hud.setPaid(%v)", st.Paid))
	h.eval(fmt.Sprintf("window.hud&&window.hud.setNeedPay(%v)", exhausted && !st.Paid))
	h.eval(`window.hud&&window.hud.setLogin("已登录")`)
	if exhausted && !st.Paid {
		h.eval(`window.hud&&window.hud.setStatus("免费额度已用完，点击解锁后继续")`)
	}
}

func (h *Host) eval(js string) {
	if h.w != nil {
		h.w.Eval(js)
	}
}

/* 以下方法由页面调用（webview.Bind） */

func (h *Host) OnReady(url string) {
	dbg("OnReady url=%s", url)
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
	dbg("OnHint %s changed=%v", key, changed)
	if changed {
		h.pushChips()
	}
}

// Login 由落地页按钮触发：跳去活动页（会重定向到 Klei/Steam 登录）
func (h *Host) Login() {
	dbg("Login clicked -> navigate %s", eventURL)
	if h.w != nil {
		h.w.Navigate(eventURL)
	}
}

// OpenPromo 打开推广网页（普通客户端打开推广申请页；专属客户端打开我的推广中心）。
func (h *Host) OpenPromo() {
	base := strings.TrimRight(h.base, "/")
	u := base + "/promo"
	if rc := promoRef(); rc != "" {
		u = base + "/promo/me?code=" + url.QueryEscape(rc)
	}
	dbg("OpenPromo -> %s", u)
	openURL(u)
}

func (h *Host) OnRiddle(key, status string) {
	dbg("OnRiddle key=%s status=%s", key, status)
	h.mu.Lock()
	st := h.state
	if status == "done" {
		dup := false
		for _, k := range st.Solved {
			if k == key {
				dup = true
				break
			}
		}
		if !dup {
			st.Solved = append(st.Solved, key)
		}
		if !st.Paid && st.Free > 0 {
			st.Free--
		}
	}
	st.Used++
	h.state = st
	autoing := h.autoing
	if !autoing {
		h.busy = false
	}
	p, hint := h.pack, h.hint
	h.mu.Unlock()

	st.save()
	name := key
	if p != nil {
		name = p.recipeName(key)
	}
	h.eval(fmt.Sprintf("window.hud&&window.hud.markDone(%q)", name))
	if !autoing {
		h.eval(`window.hud&&window.hud.setRunning(false)`)
	}
	if status != "done" {
		h.eval(fmt.Sprintf("window.hud&&window.hud.setStatus(%q)", "这一题没做成功，可再点一次"))
	} else {
		h.eval(fmt.Sprintf("window.hud&&window.hud.setStatus(%q)", "✅ "+name+" 已完成"))
	}
	_ = hint
	h.pushChips()
}

// OnAutoEnd 是「开始自动」整轮结束回调：解除 busy/执行中状态并显示结果。
func (h *Host) OnAutoEnd(status, msg string) {
	dbg("OnAutoEnd status=%s msg=%s", status, msg)
	h.mu.Lock()
	h.busy = false
	h.autoing = false
	h.mu.Unlock()
	h.eval(`window.hud&&window.hud.setRunning(false)`)
	if msg != "" {
		h.eval(fmt.Sprintf("window.hud&&window.hud.setStatus(%q)", msg))
	}
	h.pushChips()
}

func (h *Host) OnLog(msg string) { dbg("FF: %s", msg) }

// OnError 是页面 JS 报错（window.onerror / unhandledrejection）回调。
func (h *Host) OnError(msg string) { h.reportError("js", msg) }

// reportError 把错误上报给服务端（best-effort，失败也不影响用户）。
func (h *Host) reportError(kind, msg string) {
	if len(msg) > 2000 {
		msg = msg[:2000]
	}
	dbg("report %s: %s", kind, msg)
	b, _ := json.Marshal(map[string]any{
		"device":  h.state.Device,
		"version": appVersion,
		"kind":    kind,
		"msg":     msg,
		"url":     h.url,
	})
	go func() {
		c := &http.Client{Timeout: 8 * time.Second}
		req, err := http.NewRequest(http.MethodPost, strings.TrimRight(h.base, "/")+"/api/report", strings.NewReader(string(b)))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		if res, err := c.Do(req); err == nil {
			_ = res.Body.Close()
		}
	}()
}

func (h *Host) StartAuto() {
	h.mu.Lock()
	if h.busy {
		h.mu.Unlock()
		return
	}
	st, hint := h.state, h.hint
	h.mu.Unlock()

	h.mu.Lock()
	p := h.pack
	h.mu.Unlock()
	if !st.Paid {
		remaining, exhausted := freeStatus(p, hint, st)
		if exhausted || remaining <= 0 {
			h.askPay()
			return
		}
	}
	if hint == "" {
		h.eval(`window.hud&&window.hud.setStatus("还没读到题目，稍等")`)
		return
	}
	for _, k := range st.Solved {
		if k == hint {
			h.eval(`window.hud&&window.hud.setStatus("这题今天已完成，明天再来")`)
			return
		}
	}
	if p == nil {
		return
	}
	pb, _ := json.Marshal(p)

	h.mu.Lock()
	h.busy = true
	h.autoing = true
	h.mu.Unlock()
	h.eval(`window.hud&&window.hud.setRunning(true)`)
	h.eval(`window.hud&&window.hud.setStatus("自动执行中…")`)
	h.eval(fmt.Sprintf("window.FF&&window.FF.load(%s)", string(pb)))
	h.eval(`window.FF&&window.FF.solveAll()`)
}

// askPay：用完了额度 → 直接下单（价格由服务端 /api/plans 返回，支付成功 = 永久授权）。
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
	}
	payURL := base + "/api/pay/create?device=" + device
	if rc := promoRef(); rc != "" {
		payURL += "&ref=" + url.QueryEscape(rc)
	}
	if raw, err := httpPostForm(payURL); err == nil {
		_ = json.Unmarshal(raw, &resp)
	}
	if resp.Order == "" {
		h.eval(`window.hud&&window.hud.askPay("", "解锁全部题目", "下单失败，请检查网络或联系客服", "")`)
		return
	}
	h.mu.Lock()
	h.order = resp.Order
	h.mu.Unlock()

	sub := fmt.Sprintf("￥%.2f · 一次付费，永久解锁（含后续新题） · 订单 %s", float64(resp.Amount)/100, resp.Order)
	qr, qrText, errText := resp.QR, resp.CodeURL, ""
	title := "解锁全部题目"
	if resp.Mode == "auto" && resp.CodeURL != "" {
		title = fmt.Sprintf("微信支付 ￥%.2f", float64(resp.Amount)/100)
		sub = fmt.Sprintf("请打开微信「扫一扫」，扫描下方二维码支付 · 支付后自动解锁 · 订单 %s", resp.Order)
	}
	if qr == "" && resp.Mode != "auto" {
		errText = "收款码未配置，请联系客服报订单号"
	}
	h.eval(fmt.Sprintf("window.hud&&window.hud.askPay(%q, %q, %q, %q, %q)", qr, title, sub, errText, qrText))
	h.eval(`window.hud&&window.hud.setStatus("等待支付…")`)
	go h.pollOrder(resp.Order)
}

// Redeem：输入 CDKey（永久 FFP-… / 今日 FFT-…）兑换授权。
func (h *Host) Redeem(code string) {
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "" {
		return
	}
	base := strings.TrimRight(h.base, "/")
	raw, err := httpPostForm(base + "/api/redeem?key=" + url.QueryEscape(code) + "&device=" + url.QueryEscape(h.state.Device))
	if err != nil {
		h.eval(fmt.Sprintf("window.hud&&window.hud.keyErr(%q)", "网络错误："+err.Error()))
		return
	}
	var r struct {
		OK      string `json:"ok"`
		License string `json:"license"`
		Plan    string `json:"plan"`
		Error   string `json:"error"`
	}
	if json.Unmarshal(raw, &r) != nil || r.License == "" {
		msg := r.Error
		if msg == "" {
			msg = "密钥无效"
		}
		h.eval(fmt.Sprintf("window.hud&&window.hud.keyErr(%q)", msg))
		return
	}
	h.eval(`window.hud&&window.hud.keyOk()`)
	h.unlock(r.License)
}

// Buy 由 HUD 的密钥选项按钮触发，plan = today | perm。
func (h *Host) Buy(plan string) {
	if plan != "perm" {
		plan = "today"
	}
	h.mu.Lock()
	device, base := h.state.Device, h.base
	h.mu.Unlock()

	var resp struct {
		Order   string `json:"order"`
		Amount  int    `json:"amount"`
		Plan    string `json:"plan"`
		Mode    string `json:"mode"`
		QR      string `json:"qr"`
		CodeURL string `json:"codeUrl"`
		Err     string `json:"error"`
	}
	payURL := base + "/api/pay/create?device=" + device + "&plan=" + plan
	if rc := promoRef(); rc != "" {
		payURL += "&ref=" + url.QueryEscape(rc)
	}
	if raw, err := httpPostForm(payURL); err == nil {
		_ = json.Unmarshal(raw, &resp)
	}
	if resp.Order == "" {
		h.eval(`window.hud&&window.hud.askPay("", "解锁全部题目", "下单失败，请检查网络或联系客服", "")`)
		return
	}

	h.mu.Lock()
	h.order = resp.Order
	h.mu.Unlock()

	title := "今日密钥"
	if plan == "perm" {
		title = "永久密钥"
	}
	sub := fmt.Sprintf("%s · 订单 %s · ￥%.2f", title, resp.Order, float64(resp.Amount)/100)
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

	p, perr := fetchPack(strings.TrimRight(base, "/")+"/pack", license, st.Device)
	if perr == nil {
		h.mu.Lock()
		h.pack = p
		h.mu.Unlock()
		dbg("unlock pack ok recipes=%d", len(p.Recipes))
	} else {
		dbg("unlock pack fail: %v", perr)
		h.reportError("unlock-pack", perr.Error())
	}
	h.eval(`window.hud&&window.hud.closePay()`)
	h.pushChips()
	if perr != nil {
		h.eval(`window.hud&&window.hud.setStatus("解锁成功，但配方包加载失败，请重启软件")`)
		return
	}
	h.eval(`window.hud&&window.hud.setStatus("已解锁，可以继续了")`)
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
	if exe, err := os.Executable(); err == nil {
		_ = os.Remove(exe + ".old") // 上次更新留下的旧 exe
	}

	st := loadState()
	dbg("state loaded device=%s license=%v", st.Device, st.License != "")
	h := &Host{state: st, base: *base}
	// 先按未付费拉一次（服务端只会给免费题）
	if p, err := fetchPack(*base+"/pack", st.License, st.Device); err == nil {
		h.pack = p
		dbg("pack ok recipes=%d", len(p.Recipes))
	} else {
		dbg("pack fail: %v", err)
		h.reportError("pack", err.Error())
		fmt.Println("配方包加载失败：", err)
	}

	hudJS, _ := assets.ReadFile("ui/hud.js")
	engineJS, _ := assets.ReadFile("ui/engine.js")
	qrJS, _ := assets.ReadFile("ui/qrcode.js")
	wechatJPG, _ := assets.ReadFile("ui/wechat.jpg")
	wechatURL := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(wechatJPG)
	skinList := []struct{ file, label string }{
		{"pepperminted-axe.png", "Pepperminted Axe"},
		{"pepperminted-pickaxe.png", "Pepperminted Pickaxe"},
		{"pepperminted-pitchfork.png", "Pepperminted Pitchfork"},
		{"pepperminted-garden-hoe.png", "Pepperminted Garden Hoe"},
		{"festive-fireplace.png", "Festive Fireplace"},
		{"holiday-punch-table.png", "Holiday Punch Table"},
		{"gingerbread-gramophone.png", "Gingerbread Gramophone"},
		{"festive-fluff-cat-cap.png", "Festive Fluff Cat Cap"},
	}
	var skinHTML strings.Builder
	for _, sk := range skinList {
		if b, err := assets.ReadFile("ui/skins/" + sk.file); err == nil && len(b) > 0 {
			fmt.Fprintf(&skinHTML, `<div class="skincard"><img src="data:image/png;base64,%s" alt="%s"><div>%s</div></div>`,
				base64.StdEncoding.EncodeToString(b), sk.label, sk.label)
		}
	}
	dbg("assets hud=%d engine=%d qr=%d wechat=%d", len(hudJS), len(engineJS), len(qrJS), len(wechatJPG))

	dbg("creating webview...")
	w := webview.New(false)
	dbg("webview created")
	defer w.Destroy()
	h.w = w

	w.SetTitle("饥荒寻宝盛宴活动助手")
	w.SetSize(1280, 820, webview.HintNone)

	// webview_go 的 Bind 只接受「函数」，传结构体会静默失败 —— 所以逐个绑。
	bind := func(name string, fn any) {
		if err := w.Bind(name, fn); err != nil {
			dbg("bind %s failed: %v", name, err)
		}
	}
	bind("__ffOnReady", func(u string) { h.OnReady(u) })
	bind("__ffOnHint", func(k string) { h.OnHint(k) })
	bind("__ffOnRiddle", func(k, s string) { h.OnRiddle(k, s) })
	bind("__ffOnLog", func(m string) { h.OnLog(m) })
	bind("__ffStartAuto", func() { h.StartAuto() })
	bind("__ffPaid", func() { h.Paid() })
	bind("__ffLogin", func() { h.Login() })
	bind("__ffOnError", func(m string) { h.OnError(m) })
	bind("__ffBuy", func(p string) { h.Buy(p) })
	bind("__ffRedeem", func(c string) { h.Redeem(c) })
	bind("__ffOnAutoEnd", func(s, m string) { h.OnAutoEnd(s, m) })
	bind("__ffOpenPromo", func() { h.OpenPromo() })

	// 每次页面加载都会执行：
	// 1) 先挂 window.hudHost（页面 JS 只认这个对象）
	// 2) 只有活动页才注入 HUD / 引擎
	glue := `
window.__ffWechat = "` + wechatURL + `";
window.__ffPromo = "` + promoRef() + `";
window.hudHost = {
  onReady:   function(u){ return window.__ffOnReady(u); },
  onHint:    function(k){ return window.__ffOnHint(k); },
  onRiddle:  function(k,s){ return window.__ffOnRiddle(k,s); },
  onLog:     function(m){ return window.__ffOnLog(m); },
  onError:   function(m){ try { return window.__ffOnError(String(m).slice(0, 1500)); } catch(e){} },
  startAuto: function(){ return window.__ffStartAuto(); },
  paid:      function(){ return window.__ffPaid(); },
  login:     function(){ return window.__ffLogin(); },
  buy:       function(p){ return window.__ffBuy(p); },
  redeem:    function(c){ return window.__ffRedeem(c); },
  onAutoEnd: function(s,m){ return window.__ffOnAutoEnd(s, m||""); },
  openPromo: function(){ return window.__ffOpenPromo(); }
};
window.addEventListener("error", function(ev){
  try { window.hudHost.onError((ev.message || "error") + " @ " + (ev.filename || "") + ":" + (ev.lineno || 0)); } catch(e){}
}, true);
window.addEventListener("unhandledrejection", function(ev){
  try { window.hudHost.onError("unhandledrejection: " + ((ev.reason && (ev.reason.stack || ev.reason.message)) || ev.reason)); } catch(e){}
});
(function(){
  if (location.hostname === "findersfeast.klei.com") {
    if (window.__ffGlue) return;
    window.__ffGlue = true;
` + string(qrJS) + "\nwindow.qrcode = qrcode;\n" + string(hudJS) + "\n" + string(engineJS) + `
    try { window.hudHost.onReady(location.href); } catch(e){}
    setInterval(async function(){
      try {
        var k = await window.FF.hint();
        if (k) window.hudHost.onHint(k);
      } catch(e){}
    }, 2500);
    return;
  }
  /* 登录相关页面（accounts.klei.com / steamcommunity.com）：挂一个右上角状态角标，
     提醒用户"还在登录中"，别以为软件退了 */
  if (location.protocol !== "https:") return;
  function mountBadge(){
    if (document.getElementById("ff-badge")) return;
    var d = document.createElement("div");
    d.id = "ff-badge";
    d.textContent = "🦌 寻宝盛宴活动助手 · 等待 Steam 登录…";
    d.style.cssText = "position:fixed;top:12px;right:12px;z-index:2147483647;background:#14181f;color:#e8eef5;" +
      "border:1px solid rgba(63,185,80,.45);border-radius:10px;padding:8px 12px;" +
      "font:13px/1.4 -apple-system,'Segoe UI','PingFang SC','Microsoft YaHei',sans-serif;" +
      "box-shadow:0 6px 24px rgba(0,0,0,.45);pointer-events:none";
    (document.body || document.documentElement).appendChild(d);
  }
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", mountBadge);
  else mountBadge();
})();`
	dbg("binding + init, showing landing...")
	w.Init(glue)
	promoLine := "输入邮箱即可获取专属推广客户端；每成功推广并消费 1 单，自动奖励 <b>1.5 元</b>。"
	if rc := promoRef(); rc != "" {
		promoLine = "你的专属推广码：<b>" + rc + "</b> · 每成功推广并消费 1 单，自动奖励 <b>1.5 元</b>。"
	}
	landing := strings.ReplaceAll(landingHTML, "__WECHAT__", wechatURL)
	landing = strings.ReplaceAll(landing, "__PROMO_LINE__", promoLine)
	landing = strings.ReplaceAll(landing, "__SKINS__", skinHTML.String())
	w.SetHtml(landing)
	dbg("landing set, entering Run()")
	go h.checkUpdate()
	go func() {
		if raw, err := httpGet(strings.TrimRight(h.base, "/") + "/api/plans"); err == nil {
			var p struct {
				Price int `json:"price"`
			}
			if json.Unmarshal(raw, &p) == nil && p.Price > 0 {
				h.eval(fmt.Sprintf("window.hud&&window.hud.setPrice(%d)", p.Price))
			}
		}
	}()
	w.Run()
	dbg("Run() returned")
}

const landingHTML = `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>饥荒寻宝盛宴活动助手</title>
<style>
  :root{--bg:#0f1319;--card:#1b212a;--line:#2a323d;--fg:#e8eef5;--dim:#8b98a6;--blue:#4c8dff}
  *{box-sizing:border-box}
  html,body{margin:0;min-height:100%;background:radial-gradient(1200px 600px at 50% 0%,#223247,transparent),var(--bg);color:var(--fg);
    font:14px/1.55 -apple-system,"Segoe UI","PingFang SC","Microsoft YaHei",sans-serif;-webkit-user-select:none;user-select:none}
  body{overflow-y:auto}
  .wrap{min-height:100%;display:flex;flex-direction:column;align-items:center;justify-content:center;gap:9px;padding:56px 20px 18px;text-align:center}
  .logo{font-size:38px;line-height:1}
  h1{margin:0;font-size:30px;letter-spacing:.02em}
  p{margin:0;color:var(--dim);font-size:14px;max-width:600px}
  .safe{margin-top:2px;background:rgba(63,185,80,.10);border:1px solid rgba(63,185,80,.45);border-radius:12px;
    padding:9px 14px;font-size:13px;color:#c8e6cf;max-width:640px;text-align:left;line-height:1.6}
  .safe b{color:#7ee2a0}
  .btn{margin-top:4px;padding:15px 52px;border:0;border-radius:14px;background:var(--blue);color:#fff;font-size:20px;font-weight:700;cursor:pointer;
    box-shadow:0 10px 36px rgba(76,141,255,.4);letter-spacing:.02em}
  .btn:hover{filter:brightness(1.08)}
  .hint{margin-top:0;font-size:12px;color:#6c7a89}
  .steps{display:flex;gap:10px;margin-top:4px;flex-wrap:wrap;justify-content:center}
  .step{background:var(--card);border:1px solid var(--line);border-radius:10px;padding:8px 12px;font-size:12px;color:var(--dim)}
  .showcase{width:100%;max-width:640px;background:var(--card);border:1px solid rgba(240,180,41,.4);border-radius:12px;padding:9px 12px}
  .showcase .st{font-size:14px;font-weight:800;color:#ffd166;margin-bottom:5px}
  .showcase .st b{color:#fff}
  .skins{display:flex;gap:7px;justify-content:center;flex-wrap:wrap}
  .skincard{width:68px;text-align:center;font-size:9px;color:var(--dim);line-height:1.25}
  .skincard img{width:52px;height:52px;object-fit:contain;display:block;margin:0 auto 1px}
  .step b{color:var(--fg);display:block;font-size:14px;margin-bottom:2px}
  .topbar{position:fixed;left:0;right:0;top:0;padding:11px 16px;text-align:center;font-size:17px;font-weight:700;
    color:#c8e6cf;background:rgba(63,185,80,.15);border-bottom:1px solid rgba(63,185,80,.45);letter-spacing:.01em}
  .topbar a{color:#7ee2a0;text-decoration:none}
  .topbar a:hover{text-decoration:underline}
  p b{color:var(--fg)}
  .pkg{margin-top:2px;padding:7px 12px;border:1px solid var(--line);background:var(--card);border-radius:10px;font-size:11px;color:var(--dim);max-width:640px}
  .pkg b{color:#7ee2a0}
  .promo{margin-top:2px;padding:11px 16px;border-radius:12px;max-width:640px;text-align:left;
    background:linear-gradient(135deg,rgba(240,180,41,.16),rgba(240,180,41,.05));border:1px solid rgba(240,180,41,.55);
    box-shadow:0 8px 30px rgba(240,180,41,.10)}
  .promo .pt{font-size:15px;font-weight:800;color:#ffd166;margin-bottom:2px}
  .promo .pt b{color:#fff}
  .promo .pd{font-size:12px;color:#c8d2dd;line-height:1.55}
  .promo .pd b{color:#ffd166}
  .promo .pb{margin-top:7px;padding:8px 16px;border:0;border-radius:9px;background:#f0b429;color:#1a1200;font-size:13px;font-weight:800;cursor:pointer}
  .promo .pb:hover{filter:brightness(1.06)}
  .wxcard{position:fixed;right:18px;bottom:18px;background:var(--card);border:1px solid var(--line);border-radius:12px;
    padding:10px;text-align:center;font-size:11px;color:var(--dim);line-height:1.5}
  .wxcard img{width:120px;height:auto;display:block;border-radius:8px;background:#fff;margin:0 0 6px}
  .wxcard b{color:var(--fg);font-size:12px}
</style></head><body>
<div class="topbar">✅ 软件已开源 · 源码公开可查 · <a href="https://github.com/gitMyCodeForMe/finders-feast" target="_blank" rel="noreferrer">github.com/gitMyCodeForMe/finders-feast</a> · 请放心使用</div>
<div class="wrap">
  <div class="logo">🦌</div>
  <h1>饥荒寻宝盛宴活动助手</h1>
  <p>每天新题自动跟进 · <b>前 4 题免费</b> · 一次付费 <b>5.9 元</b> 永久解锁（含后续每天新题）<br><b style="color:#ffd166">🎁 寻宝盛宴的好处 · 31 个皮肤极速领！</b></p>
  <div class="showcase">
    <div class="st">🎁 寻宝盛宴奖励展示 · <b>31 个皮肤极速领</b></div>
    <div class="skins">__SKINS__</div>
  </div>
  <div class="safe">🔒 <b>放心登录</b>：点下面按钮后会打开 <b>Klei 官方登录页</b>（accounts.klei.com），走 <b>Steam 官方授权</b>。<br>本软件看不到、也不会保存你的账号和密码。</div>
  <div class="promo">
    <div class="pt">💰 推广赚佣金 · 每成功消费 1 单自动获取 <b>1.5 元</b></div>
    <div class="pd">__PROMO_LINE__ 好友通过你的专属客户端付费 <b>5.9 元</b> 永久解锁，佣金自动到账，可在推广中心查看明细并申请提现。</div>
    <button class="pb" onclick="window.hudHost && window.hudHost.openPromo()">获取专属推广客户端 / 我的推广中心</button>
  </div>
  <button class="btn" autofocus onclick="window.hudHost && window.hudHost.login()">使用 Steam 登录（打开官方页面）</button>
  <div class="hint">登录全程在 Klei / Steam 官方页面里完成，凭据不经过本软件</div>
  <div class="steps">
    <div class="step"><b>1</b>点上方按钮登录</div>
    <div class="step"><b>2</b>回到活动页后点「开始自动」</div>
    <div class="step"><b>3</b>标签逐个变绿</div>
  </div>
  <div class="pkg">📦 <b>配方包持续更新</b>：活动每天出新题，出题即同步；一次付费<b>永久有效</b>。已有密钥（CDKey）？可在活动面板点「输入密钥」兑换</div>
</div>
<div class="wxcard">
  <img src="__WECHAT__" alt="wechat">
  扫码加微信<br><b>张洪硕</b><br>问题 / 售后
</div>
</body></html>`
