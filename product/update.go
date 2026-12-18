package main

// 客户端自动更新
//
// 流程（每次启动后在后台跑一次，不阻塞界面）：
//   1. GET {base}/version.json            -> {version, url, sha256, notes}
//   2. 版本比当前大才继续
//   3. 下载新 exe 到 %TEMP%，校验 sha256
//   4. 把自己改名为 .old，把新 exe 放到原位，启动新进程并退出自己
//      （Windows 允许重命名正在运行的 exe，所以不需要额外 helper）
//
// 服务端只需放两个东西：/root/ff/version.json 和 /root/ff/releases/*.exe

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// 每次发版改这里（并同步更新服务端的 version.json）
const appVersion = "1.1.5"

type versionInfo struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	SHA256  string `json:"sha256"`
	Notes   string `json:"notes"`
}

// versionNewer 比较 a 是否比 b 新（点分数字，忽略 v 前缀）。
func versionNewer(a, b string) bool {
	pa := strings.Split(strings.TrimPrefix(a, "v"), ".")
	pb := strings.Split(strings.TrimPrefix(b, "v"), ".")
	for i := 0; i < 3; i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			return x > y
		}
	}
	return false
}

func (h *Host) checkUpdate() {
	if runtime.GOOS != "windows" {
		return
	}
	time.Sleep(2 * time.Second) // 等窗口先出来
	base := strings.TrimRight(h.base, "/")
	raw, err := httpGet(base + "/version.json")
	if err != nil {
		dbg("update: check failed: %v", err)
		return
	}
	var vi versionInfo
	if err := json.Unmarshal(raw, &vi); err != nil || vi.Version == "" {
		dbg("update: bad version json")
		return
	}
	if !versionNewer(vi.Version, appVersion) {
		dbg("update: up to date (%s)", appVersion)
		return
	}
	dbg("update: found %s (current %s) -> %s", vi.Version, appVersion, vi.URL)
	data, err := httpGet(vi.URL)
	if err != nil {
		dbg("update: download failed: %v", err)
		h.reportError("update", "download failed: "+err.Error())
		return
	}
	if vi.SHA256 != "" {
		sum := sha256.Sum256(data)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), vi.SHA256) {
			dbg("update: sha256 mismatch, abort")
			h.reportError("update", "sha256 mismatch")
			return
		}
	}
	tmp := filepath.Join(os.TempDir(), "FinderFeast-update.exe")
	if err := os.WriteFile(tmp, data, 0o755); err != nil {
		dbg("update: write temp failed: %v", err)
		h.reportError("update", "write temp: "+err.Error())
		return
	}
	self, err := os.Executable()
	if err != nil {
		dbg("update: executable path failed: %v", err)
		return
	}
	// 运行中的 exe 可能被占用，给一点时间再试
	time.Sleep(500 * time.Millisecond)
	if err := applyUpdate(self, tmp); err != nil {
		dbg("update: apply failed: %v", err)
		h.reportError("update", "apply failed: "+err.Error())
	}
}

func applyUpdate(self, newExe string) error {
	old := self + ".old"
	_ = os.Remove(old)
	if err := os.Rename(self, old); err != nil {
		return fmt.Errorf("rename self: %w", err)
	}
	if err := os.Rename(newExe, self); err != nil {
		_ = os.Rename(old, self)
		return fmt.Errorf("place new exe: %w", err)
	}
	dbg("update: replaced, restarting")
	_ = exec.Command(self).Start()
	os.Exit(0)
	return nil
}
