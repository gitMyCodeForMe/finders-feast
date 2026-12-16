package main

// ff-client —— Finder's Feast 自动领取客户端
//
// 用法：
//   # 0) 浏览器登录活动页后，把 Cookie 导出来（DevTools > Network > 任一请求 > Cookie）
//   export FF_COOKIE='session=...; ...'
//
//   # 1) 看当前进度
//   ff-client -action status
//
//   # 2) 自动做（配方包从远端拉，跟账号进度走）
//   ff-client -action run -pack https://your.host/recipes.core.json -max 32
//
//   # 3) 只校验今天到底有没有到账
//   ff-client -action verify [-tx-api https://accounts.klei.com/api/...]
//
// 设计：规则全在配方包（JSON）里，客户端只实现 mode 的语义，所以加新题不用发版。

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

func main() {
	var (
		action  = flag.String("action", "status", "status | run | verify | recipes")
		cookie  = flag.String("cookie", os.Getenv("FF_COOKIE"), "Cookie 字符串（也可用环境变量 FF_COOKIE）")
		cookies = flag.String("cookies-file", "", "从文件读 Cookie（一行）")
		packSrc = flag.String("pack", "packs/recipes.core.json", "配方包：URL 或本地路径")
		packSHA = flag.String("pack-sha256", "", "可选：配方包 sha256 指纹，命中才用")
		cache   = flag.String("cache", ".cache", "配方包缓存目录")
		logDir  = flag.String("log-dir", "logs", "JSONL 日志目录")
		max     = flag.Int("max", 32, "最多连续处理几题")
		dry     = flag.Bool("dry-run", false, "只打印计划，不真的点击")
		gapMs   = flag.Int("gap", 2400, "每次点击后的等待毫秒（低于 2000 容易丢点）")
		txAPI   = flag.String("tx-api", "", "交易记录 JSON 接口（抓不到 HTML 时用）")
		addr    = flag.String("addr", "127.0.0.1:8787", "serve 模式下监听的地址")
		quiet   = flag.Bool("quiet", false, "控制台只输出结论")
	)
	flag.Parse()

	lg, err := NewLogger(*logDir, *quiet)
	if err != nil {
		fmt.Fprintln(os.Stderr, "日志初始化失败:", err)
		os.Exit(1)
	}
	defer lg.Close()

	ck := *cookie
	if *cookies != "" {
		b, err := os.ReadFile(*cookies)
		if err != nil {
			fatal(lg, "读 cookies 文件失败", err)
		}
		ck = string(b)
	}
	if ck == "" && *action != "recipes" {
		fatal(lg, "缺少 Cookie", fmt.Errorf("用 -cookie 或 FF_COOKIE 提供；浏览器 DevTools > Network > 任一请求里复制"))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()

	client, err := NewClient(ck, lg)
	if err != nil {
		fatal(lg, "构造客户端失败", err)
	}

	pack, err := LoadPack(ctx, *packSrc, *cache, *packSHA, lg)
	if err != nil {
		fatal(lg, "加载配方包失败", err)
	}

	if *action == "recipes" {
		fmt.Printf("配方包 %d 条（updated=%s）\n", len(pack.Recipes), pack.Updated)
		for _, k := range pack.Keys() {
			r := pack.Recipes[k]
			mark := ""
			if r.Unverified {
				mark = "  [未验证]"
			}
			fmt.Printf("  %-22s %-16s mode=%-14s arts=%d%s\n", k, r.Name, r.Mode, len(r.Arts), mark)
		}
		return
	}

	eng := NewEngine(client, pack, lg, Options{
		Panel:   "openmap",
		TableX:  50.02,
		TableY:  50.79,
		Gap:     time.Duration(*gapMs) * time.Millisecond,
		MaxPass: 4,
		MaxRoll: 60,
		Dry:     *dry,
	})

	switch *action {
	case "serve":
		w := NewWeb(eng, client, lg, pack, *packSrc, *packSHA, *cache)
		if err := w.Serve(*addr); err != nil {
			fatal(lg, "面板启动失败", err)
		}
	case "status":
		info, err := eng.Status(ctx)
		if err != nil {
			fatal(lg, "读取状态失败", err)
		}
		printStatus(info)
	case "verify":
		fact, err := client.VerifyTransactions(ctx, *txAPI)
		if err != nil {
			lg.Warn("校验失败", "err", err.Error())
			fmt.Println("⚠ 无法自动校验：", err)
			fmt.Println("  建议：用 -tx-api 指定交易页实际请求的 JSON 接口，或人工打开 https://accounts.klei.com/account/transactions 看最新一条「剧情互动」")
			return
		}
		if fact.Solved {
			fmt.Printf("✅ 今天（%s 温哥华）的奖励已到账，最新记录 %s\n", fact.Today, fact.LatestDate.Format("2006-01-02"))
		} else {
			fmt.Printf("⚠ 今天（%s 温哥华）还没看到到账记录，最新是 %s\n", fact.Today, fact.LatestDate.Format("2006-01-02"))
		}
	case "run":
		results, err := eng.Run(ctx, *max)
		if err != nil {
			lg.Error("运行中断", "err", err.Error())
		}
		printResults(results, lg.Path())

		// 收尾：自动做一次权威校验，把"到底成没成"说清楚
		if fact, err2 := client.VerifyTransactions(ctx, *txAPI); err2 == nil {
			if fact.Solved {
				fmt.Printf("✅ 权威校验：今天（%s）的奖励已到账（最新记录 %s）\n", fact.Today, fact.LatestDate.Format("2006-01-02"))
			} else {
				fmt.Printf("⚠ 权威校验：今天还没看到到账（最新 %s）—— 别只看页面箭头\n", fact.LatestDate.Format("2006-01-02"))
			}
		} else {
			fmt.Println("ℹ 权威校验跳过：", err2)
		}
	default:
		fmt.Fprintln(os.Stderr, "未知 action:", *action)
		os.Exit(2)
	}
}

func fatal(lg *Logger, msg string, err error) {
	lg.Error(msg, "err", err.Error())
	fmt.Fprintf(os.Stderr, "❌ %s: %v\n", msg, err)
	lg.Close()
	os.Exit(1)
}

func printStatus(i Info) {
	name := i.Name
	known := "已收录"
	if !i.Known {
		name, known = "(未收录)", "❌ 未收录"
	}
	fmt.Printf("📍 %s — %s（%s）\n", i.HintKey, name, known)
	fmt.Printf("   剩余目标：%d   右箭头：%s\n", i.Remain, boolWord(i.Arrow, "亮", "灭"))
	if i.Poem != "" {
		fmt.Printf("   诗句：%s\n", i.Poem)
	}
	fmt.Println("   注意：箭头只是 UI 提示，是否真到账请看 -action verify")
}

func printResults(rs []Result, logPath string) {
	fmt.Println("\n== 本次执行结果 ==")
	for _, r := range rs {
		fmt.Printf("  %-22s %-16s %-8s %s\n", r.HintKey, r.Name, r.Status, r.Detail)
	}
	fmt.Printf("\n日志：%s\n", logPath)
	fmt.Println("提示：status 里的 arrow 只是 UI 信号；以 verify 的交易记录为准。")
}

func boolWord(b bool, t, f string) string {
	if b {
		return t
	}
	return f
}

var _ = filepath.Join
