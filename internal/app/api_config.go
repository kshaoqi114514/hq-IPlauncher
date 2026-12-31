package app

import (
	"hqip/internal/config"
	"hqip/internal/proto"
	"net/http"
	"strings"
)

func (a *App) handleMode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mode string `json:"mode"`
	}
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Mode != "p2p" && req.Mode != "relay" {
		writeErr(w, http.StatusBadRequest, "模式不合法")
		return
	}
	a.mu.Lock()
	if a.active != "" {
		a.mu.Unlock()
		writeErr(w, http.StatusBadRequest, "请先停止当前运行的模式")
		return
	}
	if a.cfg.Mode != req.Mode {
		// P2P 状态只有一份：切换模式时清掉上一次会话残留的失败信息与打洞快照。
		a.resetP2PLocked()
	}
	a.cfg.Mode = req.Mode
	a.mu.Unlock()
	if err := a.saveConfig(); err != nil {
		writeErr(w, http.StatusInternalServerError, "保存配置失败")
		return
	}
	writeOK(w)
}

func (a *App) handleTheme(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Theme string `json:"theme"`
	}
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Theme != "dark" && req.Theme != "light" {
		writeErr(w, http.StatusBadRequest, "主题不合法")
		return
	}
	a.mu.Lock()
	a.cfg.Theme = req.Theme
	a.mu.Unlock()
	if err := a.saveConfig(); err != nil {
		writeErr(w, http.StatusInternalServerError, "保存配置失败")
		return
	}
	writeOK(w)
}

func (a *App) handleAccent(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Accent string `json:"accent"`
	}
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	switch req.Accent {
	case "indigo", "violet", "cyan", "green", "orange", "red":
	default:
		writeErr(w, http.StatusBadRequest, "强调色不合法")
		return
	}
	a.mu.Lock()
	a.cfg.Accent = req.Accent
	a.mu.Unlock()
	if err := a.saveConfig(); err != nil {
		writeErr(w, http.StatusInternalServerError, "保存配置失败")
		return
	}
	writeOK(w)
}

func (a *App) handleRole(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Role string `json:"role"`
	}
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Role != "share" && req.Role != "access" {
		writeErr(w, http.StatusBadRequest, "角色不合法")
		return
	}
	a.mu.Lock()
	if a.active != "" {
		a.mu.Unlock()
		writeErr(w, http.StatusBadRequest, "请先停止当前运行的模式")
		return
	}
	if a.cfg.P2PRole != req.Role {
		// 共享端与访问端共用同一份 P2P 状态快照：切换角色时清空上一角色遗留的
		// 失败信息（error / 打洞轮次 / NAT 类型等），避免在另一角色面板上误显示。
		a.resetP2PLocked()
	}
	a.cfg.P2PRole = req.Role
	a.mu.Unlock()
	if err := a.saveConfig(); err != nil {
		writeErr(w, http.StatusInternalServerError, "保存配置失败")
		return
	}
	writeOK(w)
}

func (a *App) handleTunnels(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		a.mu.Lock()
		list := append([]config.Tunnel(nil), a.cfg.Tunnels...)
		a.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"tunnels": list})
	case http.MethodPost:
		var t config.Tunnel
		if err := decodeBody(w, r, &t); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		a.mu.Lock()
		if a.active != "" {
			a.mu.Unlock()
			writeErr(w, http.StatusBadRequest, "请先停止当前运行的模式")
			return
		}
		if err := t.Normalize(); err != nil {
			a.mu.Unlock()
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if t.ID == "" {
			id, err := proto.NewID()
			if err != nil {
				a.mu.Unlock()
				writeErr(w, http.StatusInternalServerError, "生成隧道 ID 失败")
				return
			}
			t.ID = id
		}
		idx := a.cfg.FindTunnel(t.ID)
		if idx >= 0 {
			a.cfg.Tunnels[idx] = t
		} else {
			if len(a.cfg.Tunnels) >= proto.MaxTunnels {
				a.mu.Unlock()
				writeErr(w, http.StatusBadRequest, "隧道数量已达上限（32 条）")
				return
			}
			a.cfg.Tunnels = append(a.cfg.Tunnels, t)
		}
		a.mu.Unlock()
		if err := a.saveConfig(); err != nil {
			writeErr(w, http.StatusInternalServerError, "保存配置失败")
			return
		}
		a.log.Infof("已保存隧道：%s（%s）", t.Name, t.ID)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "tunnel": t})
	case http.MethodDelete:
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		if id == "" {
			writeErr(w, http.StatusBadRequest, "缺少隧道 ID")
			return
		}
		a.mu.Lock()
		if a.active != "" {
			a.mu.Unlock()
			writeErr(w, http.StatusBadRequest, "请先停止当前运行的模式")
			return
		}
		idx := a.cfg.FindTunnel(id)
		if idx < 0 {
			a.mu.Unlock()
			writeErr(w, http.StatusNotFound, "隧道不存在")
			return
		}
		name := a.cfg.Tunnels[idx].Name
		a.cfg.Tunnels = append(a.cfg.Tunnels[:idx], a.cfg.Tunnels[idx+1:]...)
		a.mu.Unlock()
		if err := a.saveConfig(); err != nil {
			writeErr(w, http.StatusInternalServerError, "保存配置失败")
			return
		}
		a.log.Infof("已删除隧道：%s", name)
		writeOK(w)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "请求方法不允许")
	}
}

func (a *App) handleSTUN(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "请求方法不允许")
		return
	}
	var req struct {
		Servers []string `json:"servers"`
	}
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(req.Servers) == 0 || len(req.Servers) > 16 {
		writeErr(w, http.StatusBadRequest, "STUN 服务器数量必须在 1-16 之间")
		return
	}
	clean := make([]string, 0, len(req.Servers))
	for _, s := range req.Servers {
		s = strings.TrimSpace(s)
		if err := proto.ValidAddr(s); err != nil {
			writeErr(w, http.StatusBadRequest, "STUN 服务器地址不合法："+s)
			return
		}
		clean = append(clean, s)
	}
	a.mu.Lock()
	if a.active != "" {
		a.mu.Unlock()
		writeErr(w, http.StatusBadRequest, "请先停止当前运行的模式")
		return
	}
	a.cfg.STUN = clean
	a.mu.Unlock()
	if err := a.saveConfig(); err != nil {
		writeErr(w, http.StatusInternalServerError, "保存配置失败")
		return
	}
	writeOK(w)
}
