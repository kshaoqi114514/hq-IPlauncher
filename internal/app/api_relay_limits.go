package app

import (
	"fmt"
	"hqip/internal/config"
	"hqip/internal/relay"
	"net/http"
	"sort"
	"strconv"
	"time"
)

// relayLimitsResponse 是 /api/relay/limits 的统一响应体：
//   - limits：配置文件中的值（停止状态下次启动生效；运行中为已保存但未生效的配置）；
//   - effective：运行中的中转服务端实际生效值，未运行时为 null；
//   - defaults/specs：默认值与字段元数据（键名、合法区间、中文名、单位），
//     供界面生成表单或脚本校验，后续新增限制项只需扩展 config.ServerLimitSpecs；
//   - running/restartRequired：是否运行中，以及配置与生效值是否不一致（需重启服务端）。
type relayLimitsResponse struct {
	Limits          config.ServerLimits  `json:"limits"`
	Effective       *config.ServerLimits `json:"effective"`
	Defaults        config.ServerLimits  `json:"defaults"`
	Specs           []config.LimitSpec   `json:"specs"`
	Running         bool                 `json:"running"`
	RestartRequired bool                 `json:"restartRequired"`
}

// relayLimitsSnapshot 读取当前限制配置与运行中服务端的生效值。
func (a *App) relayLimitsSnapshot() relayLimitsResponse {
	resp := relayLimitsResponse{
		Defaults: config.DefaultServerLimits(),
		Specs:    config.ServerLimitSpecs(),
	}
	a.mu.Lock()
	resp.Limits = a.cfg.Server.ServerLimits
	if a.rs != nil {
		eff := a.rs.Limits().ToConfig()
		resp.Effective = &eff
	}
	a.mu.Unlock()
	if resp.Effective != nil {
		resp.Running = true
		resp.RestartRequired = *resp.Effective != resp.Limits
	}
	return resp
}

// handleRelayLimits 提供中转服务端运行限制的读写接口：
//
//	GET    /api/relay/limits — 读取配置值、生效值、默认值与字段规格
//	POST   /api/relay/limits — 增量更新（请求体为任意子集的限制字段，严格校验范围）
//	DELETE /api/relay/limits — 恢复全部默认值
//
// 修改会立即持久化到配置；若中转服务端正在运行，新值在下次启动时生效，
// 响应中的 restartRequired 会提示需要重启。
func (a *App) handleRelayLimits(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, a.relayLimitsSnapshot())
	case http.MethodPost:
		var req map[string]int
		if err := decodeBody(w, r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if len(req) == 0 {
			writeErr(w, http.StatusBadRequest, "至少需要提供一项限制字段")
			return
		}
		// 先按元数据表校验键名，未知键明确报错而不是静默忽略。
		allowed := make(map[string]bool, len(config.ServerLimitKeys()))
		for _, k := range config.ServerLimitKeys() {
			allowed[k] = true
		}
		var unknown []string
		for k := range req {
			if !allowed[k] {
				unknown = append(unknown, k)
			}
		}
		if len(unknown) > 0 {
			sort.Strings(unknown)
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("未知限制项：%s", unknown[0]))
			return
		}
		a.mu.Lock()
		next := a.cfg.Server.ServerLimits
		for k, v := range req {
			next.SetLimit(k, v)
		}
		if err := next.Validate(); err != nil {
			a.mu.Unlock()
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		old := a.cfg.Server.ServerLimits
		a.cfg.Server.ServerLimits = next
		a.mu.Unlock()
		if err := a.saveConfig(); err != nil {
			a.mu.Lock()
			a.cfg.Server.ServerLimits = old
			a.mu.Unlock()
			writeErr(w, http.StatusInternalServerError, "保存配置失败")
			return
		}
		a.log.Infof("中转运行限制已更新：%v", next.Values())
		writeJSON(w, http.StatusOK, a.relayLimitsSnapshot())
	case http.MethodDelete:
		a.mu.Lock()
		old := a.cfg.Server.ServerLimits
		a.cfg.Server.ServerLimits = config.DefaultServerLimits()
		a.mu.Unlock()
		if err := a.saveConfig(); err != nil {
			a.mu.Lock()
			a.cfg.Server.ServerLimits = old
			a.mu.Unlock()
			writeErr(w, http.StatusInternalServerError, "保存配置失败")
			return
		}
		a.log.Infof("中转运行限制已恢复默认")
		writeJSON(w, http.StatusOK, a.relayLimitsSnapshot())
	default:
		writeErr(w, http.StatusMethodNotAllowed, "请求方法不允许")
	}
}

// relayHistoryResponse 是 /api/relay/history 的响应体；Server/Client 为最近若干采样点
// （每点 3 秒，最多 60 点），按时间升序排列。
type relayHistoryResponse struct {
	IntervalSeconds int                  `json:"intervalSeconds"`
	MaxPoints       int                  `json:"maxPoints"`
	Server          []relay.HistoryPoint `json:"server"`
	Client          []relay.HistoryPoint `json:"client"`
}

// handleRelayHistory 提供中转连接数与流量历史查询：
// GET /api/relay/history?limit=N（limit 可选，1..60，返回最近 N 个采样点；缺省返回全部）。
// 运行中直接读取服务端/客户端实例，否则读取最近一次状态快照。
func (a *App) handleRelayHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "请求方法不允许")
		return
	}
	limit := 0
	if s := r.URL.Query().Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > relay.HistoryMax {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("limit 必须是 1-%d 之间的整数", relay.HistoryMax))
			return
		}
		limit = n
	}
	a.mu.Lock()
	var serverHist, clientHist []relay.HistoryPoint
	if a.rs != nil {
		serverHist = a.rs.Status().History
	} else {
		serverHist = append([]relay.HistoryPoint(nil), a.serverSt.History...)
	}
	if a.rc != nil {
		clientHist = a.rc.Status().History
	} else {
		clientHist = append([]relay.HistoryPoint(nil), a.clientSt.History...)
	}
	a.mu.Unlock()
	tail := func(h []relay.HistoryPoint) []relay.HistoryPoint {
		if h == nil {
			return []relay.HistoryPoint{}
		}
		if limit > 0 && len(h) > limit {
			return h[len(h)-limit:]
		}
		return h
	}
	writeJSON(w, http.StatusOK, relayHistoryResponse{
		IntervalSeconds: int(relay.HistoryInterval / time.Second),
		MaxPoints:       relay.HistoryMax,
		Server:          tail(serverHist),
		Client:          tail(clientHist),
	})
}
