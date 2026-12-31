# Changelog

本项目的所有重要变更都会记录在此文件中。

格式遵循 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)。
版本号格式为 `大版本.UI版本.小版本`（如 `1.0.2`：1 = 大版本，0 = UI 版本，2 = 小版本）。

## [1.0.2] - 2026-12-31

### Added

- **中转运行限制配置化（M-10）**：`config.json` 的 `server` 节点新增 `maxClients`、`maxPortsPerTunnel`、
  `maxVisitorUDP`、`maxVisitorTCP`、`handshakeTimeoutSec`、`visitorTimeoutSec`、`visitorIdleSec`、
  `udpPacketsPerSec`、`udpBurst`，越界值自动收敛；无界面服务端新增对应 `-max-clients`、`-max-ports-per-tunnel`、
  `-max-visitor-udp`、`-max-visitor-tcp`、`-handshake-timeout`、`-visitor-timeout`、`-visitor-idle`、`-udp-rate`、
  `-udp-burst` 命令行覆盖项（仅显式传入时生效）。
- **中转连接数与流量历史（M-10）**：服务端与客户端每 3 秒采样一次、保留最近 60 个点（约 3 分钟），
  通过 `relayServer.history` / `relayClient.history` 下发；中转面板新增连接数与吞吐速率趋势折线。
- **本地管理 API：运行限制与历史趋势**：新增 `GET/POST/DELETE /api/relay/limits`
  （读取配置值/生效值/默认值/字段规格，增量更新并严格校验范围，恢复默认）与
  `GET /api/relay/history?limit=N`（查询中转服务端/客户端历史采样）。
  运行限制抽为可复用的 `config.ServerLimits`（内嵌平铺，支持 `Values/Validate/Normalize/GetLimit/SetLimit`
  与 `config.ServerLimitSpecs` 元数据），`relay.LimitsFromConfig` / `ToConfig` 负责秒级配置与运行时限制互转，
  `Server.Limits()` 返回实际生效值；桌面端与无界面服务端共用同一转换实现。

### Fixed

- 修复中转服务端 `pushStats` 与隧道登记/注销并发读写 `sess.tunnels` 导致的进程级崩溃（现持锁快照、锁外发送）。
- 修复前后端"一对多"契约不一致：共享端支持同码最多 8 台、`peers/peerCount`、多回执按指纹去重、
  过期不踢在线设备；前端回执输入区在 P2P 共享启动后常驻、关闭隧道才隐藏。
- 修复停止状态回弹/误报错误、UDP 大包（>1292 字节）静默丢弃、中转端口范围 UDP 忽略端口偏移、
  中转客户端 TOFU 指纹未落盘、访客 TCP 无上限/无空闲回收等问题。
- 修复 mux 流控窗口语义错误（信用增量）、单流超限误关整条连接、写阻塞无超时；AEAD 发送串行化保证有序。
- 修复前端 `computeStatus` 错误态不可达、1 秒轮询全量重建列表闪烁、刷新复用旧状态、面板切换丢失表单草稿、
  日志清空无确认与导出失败无提示、后端离线无引导、模态框/抽屉无焦点陷阱、choiceGroup 无方向键、
  共享端准备阶段无进度反馈，并新增"重新生成连接码"快捷入口。
- 修复配置/校验隐患：非法 `localHost` 不再静默改回环地址；共享启动不再静默覆盖隧道预设；
  `ValidHost` 改为 DNS 标签校验；中转服务端清洗客户端上报的隧道名并拒绝非法 ID；
  日志轮转/写入失败降级内存并告警；Windows 下日志清空失败；请求体拒绝尾随 JSON。
- 安全加固：管理接口校验 Host（抗 DNS rebinding）、状态嵌套响应移除明文服务端令牌、
  日志脱敏支持 JSON/URL/引号值、中转 UDP 来源 IP 校验、单会话 UDP 入站限速与丢弃计数、
  中转发送失败与 P2P 转发异常可观测。

### Changed

- 拆分 `internal/app/api.go`、`internal/relay/server.go`、`internal/p2p/{share,session,access}.go` 为职责清晰的小文件；
  重构 `addTunnel` 不再持锁监听端口；清理未引用导出/死分支/前端未用样式与图标。
- 抽取 `internal/authtoken`、`netx.Pipe`、`netx.VisitorTable`、`config.DefaultSTUN`，消除令牌材料、
  双向转发、访客映射与默认 STUN 的重复实现。
- 中转服务端 `ListenHost` 改为尊重配置（默认 `0.0.0.0`）；`-listen` 与服务端端口参数增加合法性校验。

## [1.0.002] - 2026-12-30

### Added

- **回执打洞（HQ2-）**：解决双方均为端口受限 NAT（NAT3）时 P2P 直连必败的问题。
  - 访问端直接打洞超时后不再立即失败，而是进入 `await_receipt` 阶段：在同一个
    打洞套接字上探测公网映射，把本机映射地址写成 `HQ2-` 回执码放进状态
    （`p2p.receipt`），并保持套接字与映射继续等待共享端打洞报文。
  - 回执码用连接码内 PSK 派生的密钥做 HMAC-SHA256，共享端校验 `id`、有效期与证书指纹；
    新增本地 API `POST /api/p2p/share/receipt`（请求体 `{"receipt":"HQ2-…"}`）。
  - 共享端接受回执后每 200ms 向访问端候选地址主动打洞；访问端收到共享端打洞报文后
    建立 RUDP + TLS 隧道，连接路径显示为 `UDP 回执打洞`。
  - 共享端打洞报文的 nonce 改为会话内固定，主动打洞与应答派生的数据报密钥保持一致。
  - 新增协议与集成测试：`TestReceipt*`（proto）、`TestReceiptPunch`（p2p，本地假 STUN）。
- **共享端一对多（同码多设备，最多 8 台）**：`Status` 新增 `peers` / `peerCount`，
  多回执按证书指纹去重，在线设备可独立断开，连接码过期不影响已连接设备；
  `link.Router` 按来源把共享 UDP 端口的数据报分流到对应隧道。前端新增多设备卡片，
  回执输入区在 P2P 共享启动后常驻（准备阶段/过期禁用并提示，关闭隧道才隐藏）。
- **UDP 大包分片重组（`internal/frag`）**：单包 ≤ 1299 字节仅加 1 字节头，大包按
  9 字节头切分（逻辑上限 64 KiB、≤ 64 片、3 秒重组 TTL）；已接入 P2P 共享/访问两端
  与中转服务端/客户端 UDP 通道，超过 1300 字节的 UDP 数据报不再被静默丢弃。
- **中转客户端 TOFU 指纹落盘**：首次观察到 64 位十六进制服务端证书指纹时写入
  `relayServerFP` 固定，已固定后不被覆盖；更换服务端地址时清空重学。
- **中转访客连接保护**：访客 TCP 并发上限 512（`visitorSem`），10 分钟空闲超时
  （`idleConn` 每次读写续期）。
- 新增回归测试：`stats_race_test.go`、`multipeer_test.go`、`udp_large_test.go`、
  `udp_forward_test.go`、`udp_route_test.go`、`api_fp_test.go`、`frag/frag_test.go`。

### Fixed

- 共享端 `acceptUDP` 在可靠层首包（`R`/`D`）先于打洞报文到达时不再直接丢弃：
  来源已通过 HMAC 认证且指纹与回执一致时直接进入可靠层握手。
- **P2P 同码并发假连接**：`settle()` 现在会关闭落败访问端的 TLS 连接，落败方
  随即转为“连接已断开”，不再出现两台访问端都显示已连接、却只有一方能通数据。
- **访问端断开后端口不释放**：`activate()` 在隧道结束后关闭 `tcpLn`/`udpLn`，
  对端断开或共享端停止后可立即用同一端口重连（不再报 bind 占用）。
- **已用连接码无提示**：访问端拨号直达候选（lan / ipv6 / upnp）得到 TCP RST 时快速失败，
  提示“连接码已失效：共享端已停止，或该连接码已被其他设备使用（对端端口已关闭）”，
  不再进入 `await_receipt` 空等；同时局域网候选的拨号超时调整为 2.5 秒，
  以覆盖 Windows 对本机网卡已关闭端口约 2 秒才返回 RST 的行为。
- **中转服务端限速误伤数据通道**：控制端口保持 40/s（突发 80）的防扫描限额；
  数据端口改用独立的 500/s（突发 1000）宽松限额，单 IP 的大并发访客转发不再被误杀。
- **中转客户端停止后状态残留**：`/stop`（`Stop`/ctx 取消）后 `relayClient.phase`
  复位为 `stopped`、`running=false`，不再残留 `connected`。
- **UDP 访客映射表 256 上限后静默丢弃新访客**：访问端 `visitorUDP.readLocal` 的
  `bySrc/byID/last` 表与共享端 `serveTunnelUDP` 的 `peers` 表达到 256 条后，改为按
  最近活跃时间淘汰最久未活跃的一条并关闭旧映射（共享端同时关闭其上报套接字），
  不再丢弃新访客的 UDP 数据报；长时间运行累计超过 256 个不同源端口后 UDP 也不会失灵。
- **坏连接码后 P2P 状态残留 `connecting`**：访问端启动时同步失败（坏码 / 已过期 /
  指纹或端口不合法 / 本机端口被占用等）时，`app.startAccess` 会把 `p2p.phase`
  置为 `error` 并写入原因；共享端 `startShare` 异步启动失败同样置为 `error`。
- **篡改证书指纹的连接码快速失败**：访问端在 TCP / UDP 打洞握手时发现共享端证书指纹
  与连接码里固定的不一致，立即失败并提示“连接码证书指纹与共享端不一致：连接码可能被
  篡改，或对方已重新生成过连接码”，不再继续打洞并进入 `await_receipt` 空等。
- **中转服务端统计并发崩溃（P0）**：`pushStats` 复制客户端列表后不持 `s.mu` 遍历
  `sess.tunnels`，客户端重连撞上统计 tick 可触发 `concurrent map iteration and map write`
  导致整个中转服务端进程退出；现改为持 `s.mu` 完成快照、锁外发送，并新增
  `stats_race_test.go` 并发回归测试。
- **共享端/访问端停止状态回弹**：`ShareSession.Stop` 置 `stopped` 并清空连接码 /
  回执 / peers；`AccessSession.Close` 与手动断开统一为 `stopped`（不再显示红色错误）；
  `startShare` 准备阶段取消收敛为 `stopped`，不再落成 `error`。
- **中转端口范围 UDP 隧道端口偏移错误**：新增 `udpLocalPort` 统一换算端口偏移，
  `byTag` 记录 `{tunnel, localPort}`；`handleOpen` 校验外网端口必须落在
  `[remoteStart, remoteEnd]` 内（同时修复 P2-6 越界端口问题）。
- 本次修复清单与逐项验证详见 [docs/CODE-REVIEW-2026-12-30.md](docs/CODE-REVIEW-2026-12-30.md)。

## [1.0.0] - 2026-12-28

首个公开版本。双模式（P2P 直连 / 公网 IP 中转）通用内网穿透工具，
仅使用 Go 标准库，零第三方依赖。

### Added

- **双模式互斥运行**：P2P 直连与公网 IP 中转两种模式共用同一套配置与界面，
  任一时刻只允许运行一个模式，切换前必须先停止当前模式。
- **P2P 模式（模式 A）**
  - 共享端一键生成连接码：`HQ1-` 前缀 + Base64URL 编码的 JSON，内含候选地址、
    协议、端口、NAT 类型、一次性 32 字节 PSK、证书 SHA-256 指纹、签发与过期时间。
  - 连接码有效期 10 分钟、使用一次后立即失效（用后即焚）。
  - 访问端按策略依次尝试：IPv6 / 局域网 / UPnP 映射的 TCP 直连 → UDP 打洞
    （对称 NAT 时附带端口预测）→ 打洞成功后由自研可靠 UDP（RUDP）承载 TLS 业务。
  - 访问端在 `127.0.0.1:<本机端口>` 监听，任意本地客户端（游戏、RDP、浏览器等）直接连接。
- **TCP 与 UDP 同时支持**：单条隧道可选 `TCP`、`UDP` 或 `TCP+UDP`；
  TCP+UDP 共用同一个端口号；P2P 与中转两种模式均适用。
- **自研网络栈（全部手写，未引入第三方库）**
  - STUN 客户端：RFC 5389 Binding 请求，支持 `CHANGE-REQUEST` 属性。
  - NAT 类型判定：NAT1 全锥 / NAT2 受限锥 / NAT3 端口受限 / NAT4 对称。
  - UPnP IGD（SOAP）端口映射与 NAT-PMP（RFC 6886）映射，作为 TCP 直连与打洞的补充路径。
  - 可靠 UDP 传输：选择性 ACK、RTO 自适应、AIMD 拥塞控制、重传上限。
  - 多路复用：8 字节帧头 + 每流窗口流控，承载多条独立子流与不可靠数据报。
  - 公网 IP 中转服务端与客户端、连接码编解码、长度前缀 JSON 控制帧。
- **加密与身份**
  - P2P 打洞报文使用 PSK 派生的 HMAC-SHA256 认证；TLS 1.3 双向认证，
    自签 ECDSA P-256 证书 + SHA-256 指纹固定（pinning）。
  - 双方界面显示 6 位短校验码（由 PSK 与双方证书指纹经 HMAC 派生），供人工比对防中间人。
  - UDP 业务走 X25519 ECDH + HKDF-SHA256 + AES-256-GCM 加密数据报通道，
    带序列号与 64 位滑动窗口防重放。
- **公网 IP 中转模式（模式 B）**
  - 服务端默认控制端口 `7000/tcp`（TLS 1.3 双向认证 + 长度前缀 JSON 帧），
    数据端口 `7002/tcp+udp`，隧道外网端口默认 `25565`，端口池允许 `100-65535`。
  - 客户端登记本机端口，支持 TCP / UDP / TCP+UDP、单端口与端口范围
    （单隧道最多 64 个外网端口）、多客户端、多隧道。
  - 断线自动重连，退避 1 秒起步、上限 10 秒；连接稳定超过 30 秒后退避归零。
  - 访客零安装，直接连接 `公网IP:外网端口`。
  - 客户端首次连接采用 TOFU 记录并固定服务端证书指纹（`relayServerFP`），此后严格固定。
- **桌面界面**
  - 自研 HTML/CSS/JS 界面（`go:embed` 内嵌），深色 / 浅色主题与 6 种强调色
    （靛蓝 / 紫 / 青 / 绿 / 橙 / 红），配置持久化。
  - 本地管理 API 仅监听 `127.0.0.1` 随机端口，带 CSRF 令牌、CSP 与安全响应头。
  - 日志抽屉支持查看、清空与导出；日志同时写入 `app.log`。
  - 单实例运行：通过 `runtime.lock` 复用已运行实例的界面地址。
- **服务端部署形态**
  - Linux 无界面单文件服务端（amd64 / arm64），支持 `systemd`、宝塔「通用项目」、`nohup`。
  - Windows 桌面端可执行 `hq-IPlauncher.exe -server ...`，以无界面服务端模式运行。
  - 服务端访问令牌仅以 `HMAC-SHA256(随机盐)` 哈希形式保存在 `server.json`，
    自动生成的令牌只在启动时向本机界面 / 标准输出显示一次。
- **工程化**
  - `go vet ./...`、`go test ./...`、`go test -race ./...` 全部通过。
  - 三个 fuzz 目标：`FuzzDecodeCode`、`FuzzReadJSON`、`FuzzParseConfig`。
  - GitHub Actions：CI（vet / test / race / fuzz smoke / 交叉编译检查）与
    Release（打 `v*` 标签自动产出 Windows 与 Linux 二进制 + `sha256sums.txt`）。

### Fixed

- 首版发布，无历史缺陷修复记录。开发期修正了候选地址去重、控制帧长度校验、
  端口范围校验与配置原子写入等问题。
- 修复弹窗内拖选文字到遮罩外释放时，弹窗被误判为「点击外部」而关闭的问题：
  现在只有按下与释放都发生在遮罩上时才关闭弹窗。
- 修复 NAT 类型误判：`CHANGE-REQUEST` 测试现在校验响应来源地址是否真的改变，
  不再把「忽略该属性、从原地址回包」的 STUN 服务器误判为 NAT1。
- 修复 STUN 属性缺少 4 字节填充时的越界 panic，并为 STUN、RUDP、打洞报文
  增加模糊测试。
- 为网络读写循环增加 panic 恢复，GUI 构建把 panic 堆栈写入 `crash.log`，
  避免畸形报文导致进程直接退出（界面显示 `Failed to fetch`）。
- 共享端界面新增 UPnP 映射状态与 NAT3/4 跨网直连风险提示；
  打洞失败原因现在会同时显示本机与对端 NAT 类型。

### Security

- 配置、证书、私钥以 `0600` 写入用户配置目录（目录 `0700`）；
  Windows 上依赖用户目录 ACL 隔离。
- 日志对 `token` / `psk` / `password` / `secret` / `authorization` 等字段做脱敏处理。
- 控制通道单帧上限 64 KiB，在分配内存前校验长度，畸形输入只返回错误。
- 连接码、配置文件解析均做严格字段校验，解析函数不 panic。
- 服务端限制单机在线客户端数量、单隧道端口数量与并发子流数量，避免资源耗尽。
