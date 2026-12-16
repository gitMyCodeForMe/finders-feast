package main

// 配方包（补充脚本）的下载、校验与缓存。
//
// 设计目标：谜题规则每周都在长，客户端不该跟着发版。
// 所以规则全部是数据（JSON），客户端只实现"模式"（mode）语义。
//
// 包来源优先级：
//   1) -pack 指向的 URL（每次运行都拉最新，失败则退回缓存）
//   2) -pack 指向的本地文件
//   3) 缓存目录里上一次成功拉取的副本

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"time"
)

type Recipe struct {
	Name       string   `json:"name"`
	Mode       string   `json:"mode"`
	Arts       []string `json:"arts"`
	Clicks     int      `json:"clicks"`
	Count      int      `json:"count"`
	UseCenter  bool     `json:"useCenter"`
	DoorBias   *float64 `json:"doorBias"`
	ToolArts   []string `json:"toolArts"`
	SlotArt    string   `json:"slotArt"`
	DoneArt    string   `json:"doneArt"`
	BeeClass   string   `json:"beeClass"`
	BeeTarget  int      `json:"beeTarget"`
	SpawnArt   string   `json:"spawnArt"`
	Unverified bool     `json:"unverified"`
	Notes      string   `json:"notes"`
}

type Pack struct {
	Schema  int               `json:"schema"`
	Kind    string            `json:"kind"`
	Updated string            `json:"updated"`
	Site    string            `json:"site"`
	Recipes map[string]Recipe `json:"recipes"`
}

// Keys 返回排好序的配方 key（日志里好读）。
func (p *Pack) Keys() []string {
	out := make([]string, 0, len(p.Recipes))
	for k := range p.Recipes {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

type packMeta struct {
	Source string    `json:"source"`
	SHA256 string    `json:"sha256"`
	Fetched time.Time `json:"fetched"`
}

// LoadPack 按优先级加载配方包，并把它落盘缓存。
func LoadPack(ctx context.Context, src, cacheDir, wantSHA string, lg *Logger) (*Pack, error) {
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return nil, err
	}
	cachePath := filepath.Join(cacheDir, "recipes.cache.json")

	var raw []byte
	var origin string

	tryRemote := func(u string) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", userAgent)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("pack http %d", res.StatusCode)
		}
		return io.ReadAll(io.LimitReader(res.Body, 4<<20))
	}

	if len(src) > 4 && (src[:4] == "http") {
		b, err := tryRemote(src)
		if err != nil {
			lg.Warn("配方包下载失败，尝试用缓存", "err", err.Error())
			if b2, err2 := os.ReadFile(cachePath); err2 == nil {
				raw, origin = b2, cachePath+" (cached)"
			} else {
				return nil, fmt.Errorf("下载失败且无缓存：%w", err)
			}
		} else {
			raw, origin = b, src
		}
	} else {
		b, err := os.ReadFile(src)
		if err != nil {
			return nil, fmt.Errorf("读本地配方包失败：%w", err)
		}
		raw, origin = b, src
	}

	sum := sha256.Sum256(raw)
	got := hex.EncodeToString(sum[:])
	if wantSHA != "" && wantSHA != got {
		return nil, fmt.Errorf("配方包指纹不匹配：期望 %s，实际 %s", wantSHA, got)
	}

	var p Pack
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("配方包 JSON 解析失败：%w", err)
	}
	if p.Schema != 1 {
		return nil, fmt.Errorf("不支持的 schema=%d（本程序只认 1）", p.Schema)
	}
	if len(p.Recipes) == 0 {
		return nil, fmt.Errorf("配方包是空的")
	}

	// 缓存 + 元信息
	_ = os.WriteFile(cachePath, raw, 0o644)
	meta, _ := json.MarshalIndent(packMeta{Source: origin, SHA256: got, Fetched: time.Now()}, "", "  ")
	_ = os.WriteFile(filepath.Join(cacheDir, "recipes.cache.meta.json"), meta, 0o644)

	lg.Info("配方包已加载", "source", origin, "sha256", got[:12], "recipes", len(p.Recipes), "updated", p.Updated)
	return &p, nil
}
