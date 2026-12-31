// Package logx 提供带内存环形缓冲、文件轮转与脱敏的日志。
package logx

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	maxLogBytes = 2 << 20
	ringSize    = 500
)

// Entry 是展示给界面的一条日志。
type Entry struct {
	Time  string `json:"time"`
	Level string `json:"level"`
	Msg   string `json:"msg"`
}

// Logger 同时写入文件与内存环形缓冲，供界面查看/导出。
type Logger struct {
	mu   sync.Mutex
	path string
	f    *os.File
	ring []Entry
	pos  int
	cap  int
	echo io.Writer
}

// secretRe 同时覆盖 key=value、key: value、JSON（"key":"value"）与 URL query（?key=value&）形态：
// 键名两侧可选引号，值支持带引号字符串或到空白/逗号/分号/& 为止的裸字符串。
var secretRe = regexp.MustCompile(`(?i)(["']?(?:token|psk|password|secret|authorization)["']?\s*[:=]\s*)("[^"]*"|'[^']*'|[^\s,;&]+)`)

// Redact 屏蔽文本中的疑似凭据，避免敏感信息进入日志。
func Redact(s string) string {
	return secretRe.ReplaceAllString(s, "${1}***")
}

// New 在给定目录创建日志器；失败时退化为仅内存日志。
func New(dir string) *Logger {
	l := &Logger{cap: ringSize, path: filepath.Join(dir, "app.log")}
	if dir != "" {
		if err := os.MkdirAll(dir, 0o700); err == nil {
			f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
			if err == nil {
				l.f = f
			}
		}
	}
	return l
}

// SetEcho 设置额外的输出目标（例如控制台）。
func (l *Logger) SetEcho(w io.Writer) {
	l.mu.Lock()
	l.echo = w
	l.mu.Unlock()
}

// Path 返回日志文件路径。
func (l *Logger) Path() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.path
}

// appendLocked 写入内存环形缓冲；调用方必须持有 l.mu。
func (l *Logger) appendLocked(e Entry) {
	if l.cap == 0 {
		l.cap = ringSize
	}
	if len(l.ring) < l.cap {
		l.ring = append(l.ring, e)
	} else {
		l.ring[l.pos] = e
		l.pos = (l.pos + 1) % l.cap
	}
}

// warnFileLocked 在文件日志降级时写入一条内存告警（不再尝试写文件，避免递归失败）。
func (l *Logger) warnFileLocked(format string, args ...any) {
	l.appendLocked(Entry{
		Time:  time.Now().Format("2006-01-02 15:04:05"),
		Level: "WARN",
		Msg:   Redact(fmt.Sprintf(format, args...)),
	})
}

// rotateLocked 轮转日志文件；调用方必须持有 l.mu。
// 关闭/重命名/重新打开任一步失败都不阻断后续日志：优先退化为仅内存日志并留下告警。
func (l *Logger) rotateLocked() {
	if l.f != nil {
		_ = l.f.Close()
		l.f = nil
	}
	if err := os.Rename(l.path, l.path+".1"); err != nil {
		// 重命名失败（例如 .1 被占用/权限不足）：清空当前文件继续追加，避免无限增长。
		if terr := os.Truncate(l.path, 0); terr != nil {
			l.warnFileLocked("日志轮转失败（重命名：%v，清空：%v），已停用文件日志，仅保留内存日志", err, terr)
			return
		}
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		l.warnFileLocked("日志轮转后重新打开文件失败：%v，已停用文件日志，仅保留内存日志", err)
		return
	}
	l.f = f
}

func (l *Logger) logf(level, format string, args ...any) {
	msg := Redact(fmt.Sprintf(format, args...))
	e := Entry{Time: time.Now().Format("2006-01-02 15:04:05"), Level: level, Msg: msg}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.appendLocked(e)
	if l.echo != nil {
		// 控制台输出失败（管道已关闭等）时停止回显，不影响内存/文件日志。
		if _, err := fmt.Fprintf(l.echo, "[%s] %s %s\n", e.Time, e.Level, e.Msg); err != nil {
			l.echo = nil
		}
	}
	if l.f == nil {
		return
	}
	if st, err := l.f.Stat(); err != nil {
		_ = l.f.Close()
		l.f = nil
		l.warnFileLocked("读取日志文件状态失败：%v，已停用文件日志，仅保留内存日志", err)
		return
	} else if st.Size() > maxLogBytes {
		l.rotateLocked()
		if l.f == nil {
			return
		}
	}
	if _, err := fmt.Fprintf(l.f, "[%s] %-5s %s\n", e.Time, e.Level, msg); err != nil {
		// 写入失败（磁盘满/句柄失效）：关闭句柄退化为仅内存日志，避免每条日志重复失败。
		_ = l.f.Close()
		l.f = nil
		l.warnFileLocked("日志文件写入失败：%v，已停用文件日志，仅保留内存日志", err)
	}
}

// Infof 记录普通信息。
func (l *Logger) Infof(format string, args ...any) { l.logf("INFO", format, args...) }

// Warnf 记录警告。
func (l *Logger) Warnf(format string, args ...any) { l.logf("WARN", format, args...) }

// Errorf 记录错误。
func (l *Logger) Errorf(format string, args ...any) { l.logf("ERROR", format, args...) }

// Entries 返回按时间顺序排列的日志副本。
func (l *Logger) Entries() []Entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.ring) < l.cap {
		out := make([]Entry, len(l.ring))
		copy(out, l.ring)
		return out
	}
	out := make([]Entry, 0, len(l.ring))
	out = append(out, l.ring[l.pos:]...)
	out = append(out, l.ring[:l.pos]...)
	return out
}

// Clear 清空内存与文件日志；文件截断/重开失败时返回错误供调用方提示。
// 注意：Windows 上对以追加方式打开的句柄调用 Truncate 会返回 Access denied，
// 因此这里关闭旧句柄后用 O_TRUNC 重新打开（并保留 O_APPEND 语义）。
func (l *Logger) Clear() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ring = nil
	l.pos = 0
	if l.f == nil {
		return nil
	}
	_ = l.f.Close()
	l.f = nil
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		l.warnFileLocked("清空日志后重新打开日志文件失败：%v，已停用文件日志，仅保留内存日志", err)
		return fmt.Errorf("清空日志文件失败：%w", err)
	}
	l.f = f
	return nil
}

// WriteTo 导出全部日志内容。
func (l *Logger) WriteTo(w io.Writer) (int64, error) {
	entries := l.Entries()
	var n int64
	for _, e := range entries {
		line := fmt.Sprintf("[%s] %-5s %s\n", e.Time, e.Level, strings.TrimRight(e.Msg, "\n"))
		k, err := io.WriteString(w, line)
		n += int64(k)
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

// Close 关闭日志文件。
func (l *Logger) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil {
		_ = l.f.Close()
		l.f = nil
	}
}
