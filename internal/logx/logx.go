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

var secretRe = regexp.MustCompile(`(?i)(token|psk|password|secret|authorization)\s*[:=]\s*[^\s,;]+`)

// Redact 屏蔽文本中的疑似凭据，避免敏感信息进入日志。
func Redact(s string) string {
	return secretRe.ReplaceAllString(s, "$1=***")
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

func (l *Logger) logf(level, format string, args ...any) {
	msg := Redact(fmt.Sprintf(format, args...))
	e := Entry{Time: time.Now().Format("2006-01-02 15:04:05"), Level: level, Msg: msg}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cap == 0 {
		l.cap = ringSize
	}
	if len(l.ring) < l.cap {
		l.ring = append(l.ring, e)
	} else {
		l.ring[l.pos] = e
		l.pos = (l.pos + 1) % l.cap
	}
	if l.echo != nil {
		fmt.Fprintf(l.echo, "[%s] %s %s\n", e.Time, e.Level, e.Msg)
	}
	if l.f == nil {
		return
	}
	if st, err := l.f.Stat(); err == nil && st.Size() > maxLogBytes {
		l.f.Close()
		_ = os.Rename(l.path, l.path+".1")
		if f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			l.f = f
		} else {
			l.f = nil
		}
	}
	if l.f != nil {
		fmt.Fprintf(l.f, "[%s] %-5s %s\n", e.Time, e.Level, msg)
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

// Clear 清空内存与文件日志。
func (l *Logger) Clear() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ring = nil
	l.pos = 0
	if l.f != nil {
		_ = l.f.Truncate(0)
		_, _ = l.f.Seek(0, io.SeekStart)
	}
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
