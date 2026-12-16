package main

// 日志：控制台可读 + JSONL 落盘（每次运行一个文件，方便事后对账）。

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type Logger struct {
	mu    sync.Mutex
	f     *os.File
	path  string
	quiet bool
	ring  []string // 最近若干条，给 Web 面板实时读
}

const ringCap = 500

func NewLogger(dir string, quiet bool) (*Logger, error) {
	if dir == "" {
		dir = "logs"
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	name := "run-" + time.Now().Format("20060102-150405") + ".jsonl"
	p := filepath.Join(dir, name)
	f, err := os.Create(p)
	if err != nil {
		return nil, err
	}
	lg := &Logger{f: f, path: p, quiet: quiet}
	lg.Info("logger ready", "file", p)
	return lg, nil
}

func (l *Logger) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil {
		_ = l.f.Close()
	}
}

func (l *Logger) Path() string { return l.path }

// Tail 返回最近 n 条日志（原始 JSON 行）。
func (l *Logger) Tail(n int) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n <= 0 || n > len(l.ring) {
		n = len(l.ring)
	}
	out := make([]string, n)
	copy(out, l.ring[len(l.ring)-n:])
	return out
}

func (l *Logger) write(level, msg string, kv map[string]any) {
	rec := map[string]any{
		"ts":    time.Now().Format(time.RFC3339Nano),
		"level": level,
		"msg":   msg,
	}
	for k, v := range kv {
		rec[k] = v
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if b, err := json.Marshal(rec); err == nil {
		line := string(b)
		if l.f != nil {
			_, _ = l.f.Write(append([]byte(line), '\n'))
		}
		l.ring = append(l.ring, line)
		if len(l.ring) > ringCap {
			l.ring = l.ring[len(l.ring)-ringCap:]
		}
	}
	if l.quiet {
		return
	}
	line := msg
	for k, v := range kv {
		line += fmt.Sprintf(" %s=%v", k, v)
	}
	fmt.Printf("[%s] %s\n", level, line)
}

func (l *Logger) Info(msg string, kv ...any)  { l.write("INFO", msg, kvMap(kv)) }
func (l *Logger) Warn(msg string, kv ...any)  { l.write("WARN", msg, kvMap(kv)) }
func (l *Logger) Error(msg string, kv ...any) { l.write("ERROR", msg, kvMap(kv)) }

// Click 单独一条，保证坐标可对账。
func (l *Logger) Click(riddle, id, art string, x, y float64, errCode string) {
	l.write("CLICK", "click", map[string]any{
		"riddle": riddle, "id": id, "art": art, "x": x, "y": y, "err": errCode,
	})
}

func kvMap(kv []any) map[string]any {
	m := map[string]any{}
	for i := 0; i+1 < len(kv); i += 2 {
		k, ok := kv[i].(string)
		if !ok {
			continue
		}
		m[k] = kv[i+1]
	}
	return m
}
