package main

// 权威校验：去 accounts.klei.com 的交易页确认"今天这天的奖励是否已发放"。
//
// 为什么必须走这里：页面上的右箭头（RightArrow.Enabled）只是 UI 提示，
// 历史上有过「箭头没亮但奖励已到账」的题（如采蘑菇日）；
// 而活动奖励是【立即入账】、卷轴提示要【次日换日】才推进。
//
// 页面是前端渲染的，所以本文件提供两种取数方式：
//   1) -tx-api 指定页面实际请求的 JSON 接口（推荐，最稳）
//   2) 直接抓 HTML 里能看到的日期（页面若是 SSR 才有效）

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

type TxFact struct {
	Source     string    `json:"source"`
	LatestDate time.Time `json:"latestDate"`
	Today      string    `json:"todayVancouver"`
	Solved     bool      `json:"solvedToday"`
	Raw        string    `json:"raw,omitempty"`
}

var (
	reCNDate   = regexp.MustCompile(`(20\d{2})\s*年\s*(\d{1,2})\s*月\s*(\d{1,2})\s*日`)
	reStoryTag = regexp.MustCompile(`剧情互动|story|Story`)
)

// Vancouver 是 Klei 的换日时区。
func Vancouver() *time.Location {
	if loc, err := time.LoadLocation("America/Vancouver"); err == nil {
		return loc
	}
	return time.FixedZone("PST", -8*3600)
}

func (c *Client) VerifyTransactions(ctx context.Context, txAPI string) (TxFact, error) {
	fact := TxFact{Today: time.Now().In(Vancouver()).Format("2006-01-02")}

	if txAPI != "" {
		body, err := c.fetch(ctx, txAPI)
		if err != nil {
			return fact, err
		}
		fact.Source = txAPI
		fact.Raw = truncate(body, 400)
		return fact, nil
	}

	body, err := c.fetch(ctx, acctBase+"/account/transactions")
	if err != nil {
		return fact, err
	}
	fact.Source = acctBase + "/account/transactions"

	// 找 "剧情互动" 附近最近的日期；找不到就退回全文找最大日期
	best := time.Time{}
	for _, m := range reCNDate.FindAllStringSubmatchIndex(body, -1) {
		if m[0] < 0 {
			continue
		}
		d := parseCNDate(body[m[2]:m[3]], body[m[4]:m[5]], body[m[6]:m[7]])
		if d.IsZero() {
			continue
		}
		// 前后 120 字符里有没有"剧情互动"
		lo := m[0] - 120
		if lo < 0 {
			lo = 0
		}
		hi := m[1] + 120
		if hi > len(body) {
			hi = len(body)
		}
		if reStoryTag.MatchString(body[lo:hi]) && d.After(best) {
			best = d
		}
	}
	if best.IsZero() {
		// 说明页面是纯前端渲染，HTML 里没数据
		return fact, fmt.Errorf("交易页是前端渲染，HTML 里没有记录；请用 -tx-api 指定接口，或在浏览器里人工确认")
	}
	fact.LatestDate = best
	fact.Solved = best.In(Vancouver()).Format("2006-01-02") == fact.Today
	return fact, nil
}

func parseCNDate(y, m, d string) time.Time {
	t, err := time.Parse("2006-1-2", fmt.Sprintf("%s-%s-%s", y, strings.TrimSpace(m), strings.TrimSpace(d)))
	if err != nil {
		return time.Time{}
	}
	return t
}

func (c *Client) fetch(ctx context.Context, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/html,application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return "", err
	}
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("http %d", res.StatusCode)
	}
	return string(b), nil
}
