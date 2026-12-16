package main

// 执行引擎：把配方包里的 mode 翻译成具体点击序列。
// 与浏览器版引擎一一对应，但落点是自己算的（下载 sprite 算 alpha 质心）。

import (
	"bytes"
	"context"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"net/http"
	"strings"
	"time"
)

type Options struct {
	Panel    string
	TableX   float64
	TableY   float64
	Gap      time.Duration
	MaxPass  int
	MaxRoll  int
	Dry      bool
}

func DefaultOptions() Options {
	return Options{Panel: "openmap", TableX: 50.02, TableY: 50.79, Gap: 2400 * time.Millisecond, MaxPass: 4, MaxRoll: 60}
}

type Engine struct {
	c    *Client
	pack *Pack
	lg   *Logger
	opt  Options
	cen  map[string]uv
}

type uv struct {
	U, V float64
}

func NewEngine(c *Client, p *Pack, lg *Logger, opt Options) *Engine {
	return &Engine{c: c, pack: p, lg: lg, opt: opt, cen: map[string]uv{}}
}

// Info 是单题诊断结果。
type Info struct {
	HintKey string   `json:"hintKey"`
	Name    string   `json:"name"`
	Known   bool     `json:"known"`
	Arrow   bool     `json:"arrow"`
	Remain  int      `json:"remain"`
	Poem    string   `json:"poem"`
	Arts    []string `json:"arts"`
}

// Status 读一次状态并给出诊断。
func (e *Engine) Status(ctx context.Context) (Info, error) {
	st, err := e.c.State(ctx)
	if err != nil {
		return Info{}, err
	}
	key := st.HintKey()
	r, ok := e.pack.Recipes[key]
	info := Info{HintKey: key, Arrow: st.ArrowOn(), Poem: st.HintText()}
	if ok {
		info.Name, info.Known, info.Arts = r.Name, true, r.Arts
		info.Remain = len(pick(st.DynamicElements, r.Arts))
	}
	return info, nil
}

/* ------------------------------------------------------------ 落点计算 */

// centroid 下载 sprite 并算不透明像素质心（带缓存）。
func (e *Engine) centroid(ctx context.Context, filename string) uv {
	if c, ok := e.cen[filename]; ok {
		return c
	}
	c := uv{0.5, 0.5}
	url := filename
	if !strings.HasPrefix(url, "http") {
		url = eventBase + filename
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err == nil {
		req.Header.Set("User-Agent", userAgent)
		if res, err2 := http.DefaultClient.Do(req); err2 == nil {
			b, _ := readAll(res.Body)
			res.Body.Close()
			if img, _, err3 := image.Decode(bytes.NewReader(b)); err3 == nil {
				c = alphaCentroid(img)
			}
		}
	}
	e.cen[filename] = c
	return c
}

func alphaCentroid(img image.Image) uv {
	b := img.Bounds()
	var sx, sy, n float64
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			_, _, _, a := img.At(x, y).RGBA()
			if a > 0x9000 { // 约 alpha>140
				sx += float64(x - b.Min.X)
				sy += float64(y - b.Min.Y)
				n++
			}
		}
	}
	if n == 0 {
		return uv{0.5, 0.5}
	}
	return uv{U: sx / n / float64(b.Dx()), V: sy / n / float64(b.Dy())}
}

func (e *Engine) pointOf(ctx context.Context, el Element, r Recipe) (float64, float64) {
	if r.UseCenter {
		return el.X + el.W/2, el.Y + el.H/2
	}
	c := e.centroid(ctx, el.Filename)
	v := c.V
	if r.DoorBias != nil {
		v = *r.DoorBias
	}
	return el.X + c.U*el.W, el.Y + v*el.H
}

/* ------------------------------------------------------------ 点击封装 */

func (e *Engine) tap(ctx context.Context, riddle, id, panel string, page int, x, y float64) (*State, error) {
	if e.opt.Dry {
		e.lg.Info("dry-run click", "riddle", riddle, "id", id, "x", round2(x), "y", round2(y))
		return nil, nil
	}
	st, err := e.c.ClickAt(ctx, page, panel, x, y)
	code := ""
	if err != nil {
		code = err.Error()
	}
	e.lg.Click(riddle, id, "", round2(x), round2(y), code)
	time.Sleep(e.opt.Gap)
	if st == nil && err == nil {
		if st2, err2 := e.c.State(ctx); err2 == nil {
			return st2, nil
		}
	}
	return st, err
}

/* ------------------------------------------------------------ 各 mode */

func (e *Engine) run(ctx context.Context, key string, r Recipe) error {
	st, err := e.c.State(ctx)
	if err != nil {
		return err
	}
	targets := pick(st.DynamicElements, r.Arts)
	if len(targets) == 0 {
		e.lg.Info("目标已清空，跳过", "riddle", key)
		return nil
	}
	switch r.Mode {
	case "click":
		return e.modeClick(ctx, key, r, st, targets)
	case "consume":
		return e.modeConsume(ctx, key, r, st, targets)
	case "tool":
		return e.modeTool(ctx, key, r, st, targets)
	case "pickThenPlace":
		return e.modePickPlace(ctx, key, r, st, targets)
	case "cycle":
		return e.modeCycle(ctx, key, r)
	case "bees":
		return e.modeBees(ctx, key, r)
	case "find":
		return e.modeFind(ctx, key, r, st, targets)
	default:
		return fmt.Errorf("未知 mode: %s", r.Mode)
	}
}

func (e *Engine) modeClick(ctx context.Context, key string, r Recipe, st *State, targets []Element) error {
	page := st.PageID
	for _, t := range targets {
		x, y := e.pointOf(ctx, t, r)
		before := t.Art()
		for i := 0; i < maxInt(r.Clicks, 1); i++ {
			e.lg.Info("点击", "riddle", key, "id", t.ID, "art", before, "hit", i+1, "of", maxInt(r.Clicks, 1), "x", round2(x), "y", round2(y))
			s2, err := e.tap(ctx, key, t.ID, e.opt.Panel, page, x, y)
			if err != nil {
				return err
			}
			if s2 == nil {
				continue
			}
			now := findEl(s2, t.ID)
			if now == nil || now.Art() != before {
				e.lg.Info("目标已变化", "id", t.ID, "art", artOrGone(now))
				break
			}
		}
	}
	return nil
}

func (e *Engine) modeConsume(ctx context.Context, key string, r Recipe, st *State, targets []Element) error {
	for _, t := range targets {
		x, y := e.pointOf(ctx, t, r)
		e.lg.Info("触发一次性物件", "riddle", key, "id", t.ID, "art", t.Art(), "x", round2(x), "y", round2(y))
		if _, err := e.tap(ctx, key, t.ID, e.opt.Panel, st.PageID, x, y); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) modeTool(ctx context.Context, key string, r Recipe, st *State, targets []Element) error {
	for _, t := range targets {
		cur, err := e.c.State(ctx)
		if err != nil {
			return err
		}
		if tool := pick(cur.DynamicElements, r.ToolArts); len(tool) > 0 {
			tx, ty := e.pointOf(ctx, tool[0], r)
			e.lg.Info("取工具", "riddle", key, "id", tool[0].ID, "x", round2(tx), "y", round2(ty))
			if _, err := e.tap(ctx, key, tool[0].ID, e.opt.Panel, cur.PageID, tx, ty); err != nil {
				return err
			}
		}
		x, y := e.pointOf(ctx, t, r)
		before := t.Art()
		for i := 0; i < maxInt(r.Clicks, 1); i++ {
			s2, err := e.tap(ctx, key, t.ID, e.opt.Panel, cur.PageID, x, y)
			if err != nil {
				return err
			}
			if s2 == nil {
				continue
			}
			now := findEl(s2, t.ID)
			if now == nil || now.Art() != before {
				break
			}
		}
	}
	return nil
}

func (e *Engine) modePickPlace(ctx context.Context, key string, r Recipe, st *State, targets []Element) error {
	for _, t := range targets {
		x, y := e.pointOf(ctx, t, r)
		e.lg.Info("拿起", "riddle", key, "id", t.ID, "x", round2(x), "y", round2(y))
		if _, err := e.tap(ctx, key, t.ID, e.opt.Panel, st.PageID, x, y); err != nil {
			return err
		}
		cur, err := e.c.State(ctx)
		if err != nil {
			return err
		}
		slots := pick(cur.DynamicElements, []string{r.SlotArt})
		if len(slots) == 0 {
			e.lg.Warn("没有可用槽位", "riddle", key)
			return nil
		}
		sx, sy := e.pointOf(ctx, slots[0], r)
		e.lg.Info("放入", "riddle", key, "id", slots[0].ID, "x", round2(sx), "y", round2(sy))
		if _, err := e.tap(ctx, key, slots[0].ID, e.opt.Panel, cur.PageID, sx, sy); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) modeCycle(ctx context.Context, key string, r Recipe) error {
	for i := 0; i < 60; i++ {
		cur, err := e.c.State(ctx)
		if err != nil {
			return err
		}
		list := pick(cur.DynamicElements, r.Arts)
		var bad *Element
		var stat []string
		for j := range list {
			stat = append(stat, list[j].Art()[:minInt(4, len(list[j].Art()))])
			if list[j].Art() != r.DoneArt && bad == nil {
				bad = &list[j]
			}
		}
		if bad == nil {
			e.lg.Info("全部到位", "riddle", key, "state", strings.Join(stat, ","))
			return nil
		}
		x, y := e.pointOf(ctx, *bad, r)
		e.lg.Info("循环推进", "riddle", key, "id", bad.ID, "art", bad.Art(), "state", strings.Join(stat, ","))
		if _, err := e.tap(ctx, key, bad.ID, e.opt.Panel, cur.PageID, x, y); err != nil {
			return err
		}
	}
	return fmt.Errorf("cycle 超过 60 次未收敛")
}

func (e *Engine) modeBees(ctx context.Context, key string, r Recipe) error {
	target := maxInt(r.BeeTarget, 2)
	for i := 0; i < e.opt.MaxRoll; i++ {
		cur, err := e.c.State(ctx)
		if err != nil {
			return err
		}
		var bees []Element
		for _, el := range cur.DynamicElements {
			if el.Class == r.BeeClass {
				bees = append(bees, el)
			}
		}
		hives := pick(cur.DynamicElements, r.Arts)
		var stat []int
		ok := true
		pickIdx := -1
		for idx, h := range hives {
			n := 0
			for _, b := range bees {
				if strings.HasPrefix(b.ID, h.ID) {
					n++
				}
			}
			stat = append(stat, n)
			if n != target {
				ok = false
				if pickIdx < 0 && n < target {
					pickIdx = idx
				}
			}
		}
		if ok {
			e.lg.Info("每巢正好达标", "riddle", key, "counts", fmt.Sprint(stat))
			return nil
		}
		if pickIdx < 0 {
			for idx, n := range stat {
				if n != target {
					pickIdx = idx
					break
				}
			}
		}
		x, y := e.pointOf(ctx, hives[pickIdx], r)
		e.lg.Info("摇蜂巢", "riddle", key, "id", hives[pickIdx].ID, "counts", fmt.Sprint(stat))
		if _, err := e.tap(ctx, key, hives[pickIdx].ID, e.opt.Panel, cur.PageID, x, y); err != nil {
			return err
		}
	}
	return fmt.Errorf("蜂巢摇满 %d 次仍未达标", e.opt.MaxRoll)
}

func (e *Engine) modeFind(ctx context.Context, key string, r Recipe, st *State, targets []Element) error {
	for _, t := range targets {
		x, y := e.pointOf(ctx, t, r)
		e.lg.Info("翻找", "riddle", key, "id", t.ID, "x", round2(x), "y", round2(y))
		s2, err := e.tap(ctx, key, t.ID, e.opt.Panel, st.PageID, x, y)
		if err != nil {
			return err
		}
		if s2 == nil {
			continue
		}
		for _, el := range s2.DynamicElements {
			if el.Art() == r.SpawnArt {
				sx, sy := e.pointOf(ctx, el, r)
				e.lg.Info("目标出现，点它", "id", el.ID, "x", round2(sx), "y", round2(sy))
				_, err := e.tap(ctx, key, el.ID, e.opt.Panel, s2.PageID, sx, sy)
				return err
			}
		}
	}
	return nil
}

/* ------------------------------------------------------------ 主流程 */

type Result struct {
	HintKey string `json:"hintKey"`
	Name    string `json:"name"`
	Status  string `json:"status"` // solved / cleared / arrow / skipped / failed
	Detail  string `json:"detail"`
}

func (e *Engine) Advance(ctx context.Context) error {
	st, err := e.c.State(ctx)
	if err != nil {
		return err
	}
	e.lg.Info("结算 / 进入下一题", "x", e.opt.TableX, "y", e.opt.TableY)
	_, err = e.tap(ctx, "advance", "table", e.opt.Panel, st.PageID, e.opt.TableX, e.opt.TableY)
	return err
}

// Run 从当前题开始，最多跑 max 题。
func (e *Engine) Run(ctx context.Context, max int) ([]Result, error) {
	var results []Result
	for i := 0; i < max; i++ {
		st, err := e.c.State(ctx)
		if err != nil {
			return results, err
		}
		key := st.HintKey()
		if key == "" {
			return results, fmt.Errorf("读不到 HintKey")
		}
		r, ok := e.pack.Recipes[key]
		if !ok {
			e.lg.Warn("配方包里没有这一题，停止", "riddle", key)
			results = append(results, Result{HintKey: key, Status: "skipped", Detail: "no-recipe"})
			return results, nil
		}
		e.lg.Info("开始一题", "riddle", key, "name", r.Name, "mode", r.Mode, "remain", len(pick(st.DynamicElements, r.Arts)))

		if st.ArrowOn() {
			e.lg.Info("右箭头已亮，直接推进", "riddle", key)
			results = append(results, Result{HintKey: key, Name: r.Name, Status: "arrow"})
			if err := e.Advance(ctx); err != nil {
				return results, err
			}
			continue
		}

		if err := e.run(ctx, key, r); err != nil {
			e.lg.Error("执行失败", "riddle", key, "err", err.Error())
			results = append(results, Result{HintKey: key, Name: r.Name, Status: "failed", Detail: err.Error()})
			return results, nil
		}

		if !e.opt.Dry {
			if err := e.Advance(ctx); err != nil {
				return results, err
			}
		}
		after, err := e.c.State(ctx)
		if err != nil {
			return results, err
		}
		next := after.HintKey()
		if next == key {
			// 提示没变：可能只是"权威校验"才认（交易页到账），也可能真没过
			status := "cleared"
			if after.ArrowOn() {
				status = "arrow"
			}
			e.lg.Warn("提示未推进 —— 需用 verify 查交易页确认", "riddle", key)
			results = append(results, Result{HintKey: key, Name: r.Name, Status: status, Detail: "hint-unchanged"})
			return results, nil
		}
		e.lg.Info("通过", "from", key, "to", next)
		results = append(results, Result{HintKey: key, Name: r.Name, Status: "solved"})
	}
	return results, nil
}

/* ------------------------------------------------------------ 工具函数 */

func pick(list []Element, arts []string) []Element {
	set := map[string]bool{}
	for _, a := range arts {
		set[a] = true
	}
	var out []Element
	for _, e := range list {
		if set[e.Art()] {
			out = append(out, e)
		}
	}
	return out
}

func findEl(st *State, id string) *Element {
	for i := range st.DynamicElements {
		if st.DynamicElements[i].ID == id {
			return &st.DynamicElements[i]
		}
	}
	return nil
}

func artOrGone(e *Element) string {
	if e == nil {
		return "gone"
	}
	return e.Art()
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func readAll(r interface{ Read([]byte) (int, error) }) ([]byte, error) {
	var buf bytes.Buffer
	_, err := buf.ReadFrom(r)
	return buf.Bytes(), err
}

var _ = math.Abs // 保持 math 引用（后续做像素容差时用）
