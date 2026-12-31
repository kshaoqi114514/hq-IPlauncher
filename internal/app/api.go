package app

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"hqip/internal/p2p"
	"io"
	"io/fs"
	"net"
	"net/http"
	"strings"
	"time"
)

// writeJSON 先编码到内存再写响应：响应体序列化失败时返回 500，
// 而不是把 200 状态码连同半截/空 JSON 发给前端（旧实现忽略 Encode 错误）。
func writeJSON(w http.ResponseWriter, code int, v any) {
	buf, err := json.Marshal(v)
	if err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("{\"error\":\"响应编码失败\"}\n"))
		return
	}
	buf = append(buf, '\n')
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write(buf)
}

func writeOK(w http.ResponseWriter) { writeJSON(w, http.StatusOK, map[string]any{"ok": true}) }

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg})
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) error {
	if r.Method != http.MethodPost {
		return errors.New("请求方法不允许")
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errors.New("请求内容不合法")
	}
	// 拒绝合法 JSON 后追加的多余内容（如 "{} {}"），避免后端只解析第一段而忽略尾随数据。
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("请求内容不合法")
	}
	return nil
}

// hostAllowed 校验请求 Host 必须是本机管理地址（回环 IP:端口 或 localhost:端口），
// 抵御 DNS rebinding 把外部域名解析到回环地址后读取 /api/state。
func (a *App) hostAllowed(host string) bool {
	if host == a.addr {
		return true
	}
	_, port, err := net.SplitHostPort(a.addr)
	if err != nil {
		return false
	}
	h, p, err := net.SplitHostPort(host)
	if err != nil || p != port {
		return false
	}
	return h == "localhost"
}

// secure 添加安全响应头，并强制管理接口只接受本机来源。
func (a *App) secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.hostAllowed(r.Host) {
			http.Error(w, "请求 Host 不合法", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy",
			"default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self' data:; "+
				"connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			if r.Method != http.MethodGet && !a.checkCSRF(w, r) {
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) checkCSRF(w http.ResponseWriter, r *http.Request) bool {
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-HQ-Token")), []byte(a.csrf)) != 1 {
		writeErr(w, http.StatusForbidden, "请求校验失败，请刷新页面后重试")
		return false
	}
	if o := r.Header.Get("Origin"); o != "" && o != "http://"+a.addr {
		writeErr(w, http.StatusForbidden, "请求来源不合法")
		return false
	}
	return true
}

func (a *App) handleState(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "请求方法不允许")
		return
	}
	writeJSON(w, http.StatusOK, a.State())
}

func (a *App) handleStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "请求方法不允许")
		return
	}
	a.stopAll()
	a.mu.Lock()
	a.p2p = p2p.Status{Phase: p2p.PhaseStopped, NATLabel: a.p2p.NATLabel, Message: "已停止", Peers: []p2p.PeerInfo{}}
	// 中转客户端随 stopAll 停止：立即把状态置为已停止，避免 /stop 刚返回时
	// 状态里还残留 connected / connecting（随后 client.Run 退出也会再次写入 stopped）。
	if a.clientSt.Phase != "idle" && a.clientSt.Phase != "stopped" {
		a.clientSt.Running = false
		a.clientSt.Phase = "stopped"
		a.clientSt.Message = "已停止"
		a.clientSt.Error = ""
	}
	a.mu.Unlock()
	writeOK(w)
}

func (a *App) handleLogs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{
			"entries": a.log.Entries(),
			"path":    a.log.Path(),
		})
	case http.MethodDelete:
		if err := a.log.Clear(); err != nil {
			writeErr(w, http.StatusInternalServerError, "清空日志失败")
			return
		}
		writeOK(w)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "请求方法不允许")
	}
}

func (a *App) handleLogExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "请求方法不允许")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="hq-iplauncher-log.txt"`)
	_, _ = a.log.WriteTo(w)
}

func (a *App) handleQuit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "请求方法不允许")
		return
	}
	writeOK(w)
	go func() {
		time.Sleep(200 * time.Millisecond)
		a.RequestQuit()
	}()
}

func (a *App) handleStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "请求方法不允许")
		return
	}
	name := ""
	switch r.URL.Path {
	case "/", "/index.html":
		name = "index.html"
	case "/app.css":
		name = "app.css"
	case "/app.js":
		name = "app.js"
	default:
		http.NotFound(w, r)
		return
	}
	data, err := fs.ReadFile(a.assets, name)
	if err != nil {
		http.Error(w, "资源缺失", http.StatusInternalServerError)
		return
	}
	switch name {
	case "index.html":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	case "app.css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	case "app.js":
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	}
	_, _ = w.Write(data)
}
