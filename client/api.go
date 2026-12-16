package main

// 与 Klei 活动页 / 账户页通信的全部 HTTP 细节。
// 关键事实（逆向所得）：
//   取状态  POST /State         {"StateCount":n}          -> {"State":{...}}
//   点击    POST /Clickamajob   {"Click":{Page,PanelID,X,Y}} -> {"State":{...}}
//   X/Y 是面板百分比（0~100），不是像素。
//   并发写会被拒：{"ErrorCode":"E_CONCURRENT_WRITE"}，所以必须串行。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	eventBase = "https://findersfeast.klei.com"
	acctBase  = "https://accounts.klei.com"
	userAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0 Safari/537.36"
)

// Element 对应页面 DynamicElements 里的一项。
type Element struct {
	PageID   int     `json:"PageID"`
	PanelID  string  `json:"PanelID"`
	ID       string  `json:"ID"`
	Filename string  `json:"Filename"`
	X        float64 `json:"X"`
	Y        float64 `json:"Y"`
	W        float64 `json:"W"`
	H        float64 `json:"H"`
	Z        int     `json:"Z"`
	Class    string  `json:"Class"`
	CSS      string  `json:"CSS"`
	Text     string  `json:"Text"`
}

// Art 返回图片哈希前 8 位（= 内容哈希，跨账号稳定）。
func (e Element) Art() string {
	parts := strings.Split(e.Filename, "/")
	if len(parts) == 0 {
		return ""
	}
	s := parts[len(parts)-1]
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

type Panel struct {
	ID    string  `json:"ID"`
	Mode  string  `json:"Mode"`
	Width float64 `json:"Width"`
}

type State struct {
	PageID          int       `json:"PageID"`
	Panels          []Panel   `json:"Panels"`
	DynamicElements []Element `json:"DynamicElements"`
	JS              string    `json:"JS"`
}

// HintKey 从服务端下发的 JS 里抠出当前谜题 key。
func (s *State) HintKey() string { return matchOne(s.JS, `"HintKey":"([^"]+)"`) }

// HintText 是谜题诗句（英文），用于日志里给人类看。
func (s *State) HintText() string { return matchOne(s.JS, `"HintText":"([^"]*)"`) }

// ArrowOn 是"卷轴右箭头亮起"。注意：它只是页面侧提示，
// 历史上有过 false 但奖励已发放的情况，不能当唯一判据。
func (s *State) ArrowOn() bool {
	return strings.Contains(s.JS, `"RightArrow":{"Shown":true,"Enabled":true`)
}

type resp struct {
	Error     bool   `json:"Error"`
	ErrorCode string `json:"ErrorCode"`
	State     *State `json:"State"`
}

type Click struct {
	Page    int     `json:"Page"`
	PanelID string  `json:"PanelID"`
	X       float64 `json:"X"`
	Y       float64 `json:"Y"`
}

type Client struct {
	http *http.Client
	log  *Logger
}

// NewClient 用浏览器里导出的 Cookie 字符串建立会话，例如：
//
//	"session=xxx; __Host-klei=yyy"
func NewClient(cookie string, lg *Logger) (*Client, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	cookies := parseCookies(cookie)
	for _, base := range []string{eventBase, acctBase} {
		u, err := url.Parse(base)
		if err != nil {
			continue
		}
		jar.SetCookies(u, cookies)
	}
	return &Client{
		http: &http.Client{
			Timeout: 25 * time.Second,
			Jar:     jar,
		},
		log: lg,
	}, nil
}

func parseCookies(s string) []*http.Cookie {
	var out []*http.Cookie
	for _, part := range strings.Split(s, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			continue
		}
		out = append(out, &http.Cookie{Name: strings.TrimSpace(kv[0]), Value: strings.TrimSpace(kv[1])})
	}
	return out
}

func (c *Client) doJSON(ctx context.Context, method, rawurl string, body any, out any) error {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawurl, rdr)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Origin", eventBase)
	req.Header.Set("Referer", eventBase+"/")

	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("http %d: %s", res.StatusCode, truncate(string(data), 200))
	}
	return json.Unmarshal(data, out)
}

// State 拉一次服务端状态。
func (c *Client) State(ctx context.Context) (*State, error) {
	var r resp
	if err := c.doJSON(ctx, http.MethodPost, eventBase+"/State", map[string]int{"StateCount": 1}, &r); err != nil {
		return nil, err
	}
	if r.State == nil {
		return nil, fmt.Errorf("no state (code=%s) —— 可能掉登录，或被并发写挡住", r.ErrorCode)
	}
	return r.State, nil
}

// ClickAt 发一次点击，返回点击后的状态。
func (c *Client) ClickAt(ctx context.Context, page int, panel string, x, y float64) (*State, error) {
	var r resp
	payload := map[string]Click{"Click": {Page: page, PanelID: panel, X: round2(x), Y: round2(y)}}
	if err := c.doJSON(ctx, http.MethodPost, eventBase+"/Clickamajob", payload, &r); err != nil {
		return nil, err
	}
	if r.ErrorCode != "" {
		return r.State, fmt.Errorf("%s", r.ErrorCode)
	}
	return r.State, nil
}

func round2(f float64) float64 {
	return float64(int64(f*100+0.5)) / 100
}

var reCache = map[string]*regexp.Regexp{}

// matchOne 取正则第一个捕获组（编译结果缓存）。
func matchOne(s, pattern string) string {
	re, ok := reCache[pattern]
	if !ok {
		var err error
		re, err = regexp.Compile(pattern)
		if err != nil {
			return ""
		}
		reCache[pattern] = re
	}
	m := re.FindStringSubmatch(s)
	if len(m) > 1 {
		return m[1]
	}
	return ""
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
