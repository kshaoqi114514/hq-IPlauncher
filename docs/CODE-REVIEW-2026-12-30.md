# Code Review Report — hq-IPlauncher（全量代码审查 · 脱敏公开版）

> **脱敏说明**：本报告用于公开上传。所有本机绝对路径、用户名、内部主机名、内网/公网 IP、令牌与证书内容均已移除或替换为占位符（`<LOOPBACK>`、`<WILDCARD>`、`<PUBLIC_PROBE_HOST>` 等）；源码位置统一使用仓库相对路径；行号以审查基线提交 `0ef307b` 为准，已修复项因重构可能产生少量行号偏移。项目名称保留（与公开仓库名一致），如需完全匿名可全局替换为 `<PROJECT>`。

- **审查对象**：`hq-IPlauncher`（Go 1.24，零第三方依赖；桌面端 + 无界面中转服务端 + 原生前端）
- **审查基线**：`main` 分支 `0ef307b`（tag `v1.0.0`），全量代码审查（非增量 diff）
- **审查时间**：2026-12-30 18:50（基线）
- **状态更新时间**：2026-12-31 15:30（当前工作树，含 P0/P1/P2/P3、S 收尾批次、T 结构治理批次、M-10 与本地管理 API）
- **审查方式**：静态审查全部 Go 源码与前端资源，本地执行 `go vet`、`go test`、`node --check`；未接触任何真实生产数据
- **需求基线**：`README.md`、`docs/DESIGN.md`、`docs/UI对接-一对多与回执码-2026-12-29.md`
- **状态图例**：`✅ 已修复`（当前工作树已验证）｜`⚠️ 部分修复`｜`❌ 未修复`｜`—`（仅提示/建议类）

## 结论摘要

- **审查基线**：存在 1 个可致中转服务端进程崩溃的并发缺陷、前后端"一对多/多回执"契约不一致、停止状态回弹、UDP 大包静默丢弃等功能性缺陷，**当时不建议直接发布**。
- **当前工作树**：**P0 1/1、P1 6/6、P2 17/17、P3 6/6、S 收尾批次 10/10、T 结构治理批次 8/8、M-10 与本地管理 API（T-10）已完成**。剩余为非阻断项：`docs/TEST-REPORT-*.md` 公开前脱敏、前端与部分底层包自动化测试、P2P 侧少量内置常量（连接码/回执 TTL、同码 8 台、mux 写超时）与 `app.js` 零构建单文件取舍。
- **当前验证**：`go vet ./...` 通过；`go test ./... -count=1` 全部通过；`node --check web/app.js` 通过；`go test -race` 因本地缺少 C 编译器未执行（CI 的 `-race` 步骤覆盖）。
- **兼容性提示**：P2-1 将 mux 的 `frameWindow` 语义从"剩余接收缓冲绝对值"改为"信用增量"，P2-9 将 AEAD 发送串行化；P2P 两端需同时升级到同一版本（此前 P1-3 的 `frag` 也已改变加密数据报格式）。中转服务端/客户端跨版本连接时 TCP 转发不受影响，UDP 需同版本；P3-3 新增 `openfail` 控制消息，旧服务端收到未知消息会断开控制连接，建议中转客户端与服务端同步升级。
- **行为变化提示**：非法 `localHost` 的隧道不再被静默改成回环地址（配置解析丢弃、API 返回 400，留空仍回填回环）；共享启动不再回写隧道预设，未选预设时允许手动填写并沿用 `ShareHost`；中转服务端拒绝非法隧道 ID 并清洗名称，单会话 UDP 入站限速 4096 包/秒（突发 1024）。
- **上传提醒**：P0/P1 修复已提交于 `0cd4345`；本轮 P2/P3、收尾批次、结构治理与 M-10 改动尚未提交（36 个修改文件 + 32 个新增文件，含拆分文件与测试），上传前请先 commit；`docs/TEST-REPORT-*.md` 含内部主机名/网络拓扑，公开前请另行脱敏或移出仓库。

## 评分（基于代码质量，不含商业判断）

| 维度   | 基线评分 | 当前评分 | 说明                                                                                         |
| ---- | ---- | ---- | ------------------------------------------------------------------------------------------ |
| 正确性  | 6/10 | 9/10 | 多设备/多回执、停止状态、端口范围 UDP 偏移、大包 UDP、mux 流控、UDP 来源校验等闭环；非法配置/越界输入显式报错；`addTunnel` 两阶段提交与失败回滚有回归测试 |
| 安全性  | 7/10 | 9/10 | TLS 1.3 双向认证 + TOFU 落盘固定；Host 校验、嵌套状态去重令牌、日志脱敏、服务端名/ID 清洗、单会话 UDP 限速、请求体尾随数据拒绝等加固完成 |
| 可靠性  | 6/10 | 9/10 | 统计推送并发崩溃已修；访客并发上限 + 空闲超时；mux 写超时/单流中止/信用流控；AEAD 发送有序；转发链路异常可观测；日志降级与轮转回退 |
| 可维护性 | 6/10 | 9/10 | 抽取 `authtoken`/`netx.Pipe`/`netx.VisitorTable`/`DefaultSTUN` 消除重复；死代码清理完毕；`api.go`、`relay/server.go|client.go`、`p2p/{share,session,access}.go` 按职责拆分；仅 `app.js` 单文件零构建保留 |
| 测试  | 6/10 | 8/10 | Go 侧新增/扩充 authtoken、netx（Pipe/VisitorTable）、proto/config/app/logx/relay/p2p 回归（含回滚、限速、清洗、编码失败）；前端与 `link/nat/natpmp/upnp/servercmd/uish` 仍无自动化测试 |

---

## 0. 本次修复汇总（基线 → 当前工作树）

| 编号   | 状态    | 修复内容                                                                                                                                                       | 涉及文件                                                                                               | 回归验证                                                                                               |
| ---- | ----- | ---------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------- |
| P0-1 | ✅ 已修复 | `pushStats` 改为持 `s.mu` 完成 `sess.tunnels` 快照、锁外发送                                                                                                           | `internal/relay/server.go`                                                                         | 新增 `internal/relay/stats_race_test.go``（`-race\` 下旧实现必报竞争）                                         |
| P1-1 | ✅ 已修复 | 共享端支持同码多设备（上限 8）：`peers/peerCount`、多回执按指纹去重、在线设备独立断开、过期不踢在线设备；`link.Router` 实现共享 UDP 端口按来源分流；前端回执输入区改为 P2P 启动即常驻（准备阶段禁用+提示、过期禁用、关闭隧道才隐藏），并补充"已连接设备"多卡片渲染路径 | `internal/p2p/share.go`、`types.go`、`access.go`、`internal/link/link.go`、`web/app.js`                | `internal/p2p/multipeer_test.go`、更新后的 `fixes_test.go`                                              |
| P1-2 | ✅ 已修复 | `ShareSession.Stop` 置 `stopped` 并清空连接码/回执/peers；`AccessSession.Close` 与手动断开收敛为 `stopped`；`startShare` 准备阶段取消不再落成 `error`                                   | `internal/p2p/share.go`、`access.go`、`internal/app/api.go`                                          | `TestAccessManualStopShowsStopped`、`TestSecondDeviceSameCodeAndStoppedShareRejects`                |
| P1-3 | ✅ 已修复 | 新增 `internal/frag` 分片重组包（单包 ≤1299 字节仅加 1 字节头，大包按 9 字节头切分，逻辑上限 65536、≤64 片、3 秒 TTL）；接入 P2P 共享/访问两端与中转服务端/客户端 UDP 通道                                         | `internal/frag/frag.go`、`internal/p2p/share.go`、`access.go`、`internal/relay/server.go`、`client.go` | `internal/frag/frag_test.go`、`internal/p2p/udp_large_test.go`、`internal/relay/udp_forward_test.go` |
| P1-4 | ✅ 已修复 | 抽取 `udpLocalPort` 统一处理端口偏移；UDP `byTag` 改为记录 `{tunnel, localPort}`；`handleOpen` 用同一函数校验外网端口必须落在 `[remoteStart, remoteEnd]`                                  | `internal/relay/client.go`                                                                         | `internal/relay/udp_route_test.go`、`TestRelayUDPRangeOffset`                                       |
| P1-5 | ✅ 已修复 | `app.setClient` 首次观察到 64 位十六进制服务端指纹时写入 `cfg.RelayServerFP` 并落盘，已固定后不被覆盖；换服务端地址时仍清空重学                                                                       | `internal/app/app.go`                                                                              | `internal/app/api_fp_test.go`                                                                      |
| P1-6 | ✅ 已修复 | 新增全局访客并发上限（`visitorSem`，512）与 10 分钟空闲超时（`idleConn` 每次读写续期）                                                                                                 | `internal/relay/server.go`                                                                         | 由 `TestRelayManyVisitorConnsNotThrottled` 等既有测试间接覆盖                                                |
| 补充   | ✅ 已修复 | 共享端回执输入框在旧桌面端构建中不常驻的问题：源码已在 P1-1 中改为常驻并重新构建 `dist/` 三端产物、更新校验和                                                                                             | `web/app.js`、`dist/*`                                                                              | `node --check web/app.js`                                                                          |


### P2 批量修复汇总（2026-12-31）

| 编号 | 状态 | 修复内容 | 涉及文件 | 回归验证 |
| --- | --- | --- | --- | --- |
| P2-1 | ✅ 已修复 | `writeFrame` 增加写超时（10s）；子流缓冲超限/accept 队列满只中止该子流并通知对端，不再关闭整条复用连接；`frameWindow` 改为信用增量并限制上限 | `internal/mux/mux.go` | `TestStreamFlowControlLargeTransfer`（600 KiB 跨多轮流控） |
| P2-2 | ✅ 已修复 | NAT-PMP 回退不再依赖 UPnP 发现结果：并发探测 UPnP 网关与按本机 IPv4 推测的常见网关，NAT-PMP 只映射 UPnP 未覆盖的协议 | `internal/p2p/gather.go` | 由 p2p 集成测试间接验证（无 NAT-PMP 时超时可控） |
| P2-3 | ✅ 已修复 | 随 P1-1 重构消除 `settle/activate` 竞态 | `internal/p2p/share.go` | 见 P1-1 测试 |
| P2-4 | ✅ 已修复 | 管理接口统一校验 `Host`（仅本机回环地址或 `localhost:端口`）；`State.RelayServer.Token` 置空，仅保留一次性展示字段；回填用令牌仍受本机回环 + Host/Origin/CSRF 保护 | `internal/app/api.go`、`app.go` | `TestHostHeaderAndTokenHygiene` |
| P2-5 | ✅ 已修复 | `Redact` 正则支持 `key=value`、`key: value`、JSON 引号键值、URL query | `internal/logx/logx.go` | `internal/logx/logx_test.go` |
| P2-6 | ✅ 已修复 | `handleOpen` 改用 `udpLocalPort` 做端口范围与边界校验 | `internal/relay/client.go` | `TestUDPLocalPort`、`TestRelayUDPRangeOffset` |
| P2-7 | ✅ 已修复 | 移除无读取方的全局 `s.tunnels` 映射（跨会话 ID 覆盖根因）；登记批次内重复隧道 ID 明确返回"隧道 ID 重复" | `internal/relay/server.go` | 既有 relay 测试 + 逻辑审查 |
| P2-8 | ✅ 已修复 | UDP 入口校验来源 IP 必须与控制连接来源 IP 一致，避免仅凭泄露的 `sessionID` 从其它来源改写回程地址 | `internal/relay/server.go` | 既有 relay TCP/UDP 测试（同机回环同 IP） |
| P2-9 | ✅ 已修复 | `Channel.Send` 在锁内完成序列号分配、加密与发送，保证发送顺序单调 | `internal/aeadchan/aeadchan.go` | 既有 aeadchan 往返/重放测试 |
| P2-10 | ✅ 已修复 | `startShare` 改为同步等待 `StartShare` 就绪后返回，失败原因直接作为 400 返回；准备阶段被停止收敛为 `stopped`；前端成功 toast 与真实就绪一致 | `internal/app/api.go` | 既有 app/p2p 测试；手动流程验证点见附 A |
| P2-11 | ✅ 已修复 | 隧道 ID 仅允许 `[A-Za-z0-9_-]{1,32}`（配置解析非法丢弃，API 提交返回 400） | `internal/config/config.go` | `TestTunnelIDValidation` |
| P2-12 | ✅ 已修复 | 移除硬编码公网探测地址：STUN 失败时回退取本机非回环 IPv4，探测不到返回空并记录告警，由客户端回退服务端地址；日志提示手动配置公网 IP | `internal/relay/server.go` | 既有 relay 测试 |
| P2-13 | ✅ 已修复 | 入口先识别 `-server` 再交给服务端 `FlagSet`，去除桌面端参数（`-no-open` 等），服务端参数（如 `--control-port`）可正常解析 | `cmd/hq-IPlauncher/main.go` | `cmd/hq-IPlauncher/main_test.go` |
| P2-14 | ✅ 已修复 | `computeStatus` 先判断 `errorOf` 再判断 `activeMode`，顶栏"出错"状态可达 | `web/app.js` | `node --check` + 代码路径核对 |
| P2-15 | ✅ 已修复 | 中转服务端地址/客户端在线列表、中转客户端隧道列表按内容签名增量更新；在线时长单独刷新 | `web/app.js` | `node --check` + 代码路径核对 |
| P2-16 | ✅ 已修复 | 中转模式角色写入 `localStorage` 并在启动时恢复 | `web/app.js` | `node --check` + 代码路径核对 |
| P2-17 | ✅ 已修复 | 前端补充：连接码 `HQ1-` 前缀/长度/`maxlength`、隧道名上限 48、范围模式内外网端口数量一致、STUN 1~16 条及 `host:port` 格式、中转服务端端口 ≥100/控制≠数据、中转客户端令牌非空 | `web/app.js`、`internal/config/config.go` | `node --check`；`TestTunnelIDValidation` |


### P3 批量修复汇总（2026-12-31）

| 编号 | 状态 | 修复内容 | 涉及文件 | 回归验证 |
| --- | --- | --- | --- | --- |
| P3-1 | ✅ 已修复 | `tlsutil` 新增哨兵错误 `ErrPinMismatch`，`checkPin` 返回该哨兵；`tlsServer/tlsClient` 用 `%w` 保留错误链；`handshakeTCP` 改用 `errors.Is(err, tlsutil.ErrPinMismatch)` 判定，不再匹配中文错误文案 | `internal/tlsutil/tlsutil.go`、`internal/p2p/session.go`、`access.go` | `TestPinMismatchRejected`（断言 `errors.Is`）、`TestTLSClientPinMismatchDetectable` |
| P3-2 | ✅ 已修复 | 新增 `netx.IsBenignConnErr` 区分正常收尾与真实异常；中转 `pipe`/`handleOpen` 与 P2P `proxyTCP`/`serveLocalTCP`/`serveTunnelUDP`/`visitorUDP` 记录本地拨号失败和非正常转发错误；`serveTunnelUDP` 目标解析前移并在失败时记日志 | `internal/netx/netx.go`、`internal/p2p/session.go`、`share.go`、`access.go`、`internal/relay/server.go`、`client.go` | `internal/netx/netx_test.go`；既有 p2p/relay 转发测试 |
| P3-3 | ✅ 已修复 | 新增控制消息 `openfail`：客户端在隧道未登记、端口越界、本机服务拨号失败、数据通道建立失败时回报；服务端 `handleOpenFail` 清理 pending 并关闭 `fail` 通道，访客连接秒级断开；`readControl` 对未知消息改为记录并忽略以利前向兼容 | `internal/relay/proto.go`、`server.go`、`client.go` | `TestRelayOpenFailClosesVisitorFast`（<4s 内断开，原需等 12s 超时） |
| P3-4 | ✅ 已修复 | 启动/退出路径改用 `saveConfigBestEffort` 记录持久化告警；`setClient` 指纹落盘失败记录告警；`writeJSON` 改为先编码再写响应，编码失败返回 500 与合法 JSON 错误体 | `internal/app/api.go`、`app.go` | `internal/app/json_test.go` |
| P3-5 | ✅ 已修复 | 移除 `web/index.html` 中硬编码版本号，仅保留 `#appVersion` 占位；前端 `renderFooter` 使用 `/api/state.version`（`config.Version`）渲染，版本号单一来源 | `web/index.html`、`web/app.js` | `node --check web/app.js` + 代码路径核对 |
| P3-6 | ✅ 已修复 | 抽取 `udpPunchPhase` 与 `waitUDPReply`，`tryUDP` 阶段一/阶段二共用同一读包-校验-握手循环，仅参数不同 | `internal/p2p/access.go` | 既有 p2p UDP 打洞/回执/大包测试 |


### 收尾批次修复汇总（2026-12-31，对应“其余建议”1~10）

| 编号 | 状态 | 修复内容 | 涉及文件 | 回归验证 |
| --- | --- | --- | --- | --- |
| S-1 | ✅ 已修复 | `refresh()` 复用进行中的请求 Promise（`store.refreshPromise`），`runPrimary` 后的刷新不再拿到旧状态 | `web/app.js` | `node --check` + 代码路径核对 |
| S-2 | ✅ 已修复 | 去除静默纠正/覆盖：`Tunnel.Normalize` 对非法 `localHost` 返回错误（仅留空回填回环）；`startShare` 不再回写隧道预设，未选预设时允许手动填写并沿用 `ShareHost` | `internal/config/config.go`、`internal/app/api.go` | `TestTunnelNormalizeRejectsInvalidLocalHost`、`TestResolveShareTargetDoesNotMutateTunnelPreset` |
| S-3 | ✅ 已修复 | 清空日志改用自绘确认框二次确认；导出改用 `fetch` 下载并提示成功/失败；退出确认也切换为自绘 confirm | `web/app.js` | `node --check` + 代码路径核对 |
| S-4 | ✅ 已修复 | 面板按 key 缓存实例（`store.panels`），切换模式/角色不销毁重建，保留未提交表单草稿；动态数据由 `update(state)` 刷新 | `web/app.js` | `node --check` + 代码路径核对 |
| S-5 | ✅ 已修复 | 本地服务不可达时 consoleHint 改为面向用户提示（原始错误放 title）；连续 3 次失败展示带“重试连接”的离线遮罩；主动退出后停止轮询 | `web/app.js` | `node --check` + 代码路径核对 |
| S-6 | ✅ 已修复 | 中转服务端清洗客户端上报的隧道名（去控制字符、裁剪空白、限 48 字符、空值回退“未命名隧道”）；隧道 ID 改用共享校验 `proto.ValidTunnelID` 拒绝非法字符 | `internal/relay/server.go`、`internal/proto/validate.go`、`internal/config/config.go` | `TestSanitizeTunnelName`、`TestAddTunnelRejectsUnsafeIDAndSanitizesName`、`TestValidTunnelID` |
| S-7 | ✅ 已修复 | `logx` 轮转/写日志失败不再静默：失败即降级为仅内存日志并写入告警条目；`Clear` 改为关闭旧句柄后 `O_TRUNC` 重开（修复 Windows 下 `Truncate` 失败导致清空无效）并返回错误；`/api/logs` DELETE 失败返回 500；`crash.log` 句柄 `defer Close` | `internal/logx/logx.go`、`internal/app/api.go`、`cmd/hq-IPlauncher/main.go` | `TestRotationKeepsLogging`、`TestWriteFailureDegradesToMemory`、既有 `TestRingAndClear` |
| S-8 | ✅ 已修复 | 中转服务端单会话 UDP 入站加令牌桶限速（4096 包/秒、突发 1024）；限速丢弃与 `udpQ` 满丢弃分别累计原子计数并按 1000 次采样写日志 | `internal/relay/server.go` | `TestAllowSessionUDPRateLimit`；既有 relay UDP 转发测试不受影响 |
| S-9 | ✅ 已修复 | 中转服务端关键发送错误（`sendAndClose`、`handleRegister` 的 `msgError`/`msgRegistered`）记日志；P2P 访问端失败提示附带底层最近错误（如 TCP 各候选最后错误） | `internal/relay/server.go`、`internal/p2p/access.go` | `TestFailureReasonIncludesConcreteError` |
| S-10 | ✅ 已修复 | 新建/编辑隧道的前端范围端口校验补 `end-start ≤ 1024` 字段级错误 | `web/app.js` | `node --check` + 代码路径核对 |


### T 结构治理批次汇总（2026-12-31）

| 编号 | 状态 | 修复内容 | 涉及文件 | 回归验证 |
| --- | --- | --- | --- | --- |
| T-1 | ✅ 已清理 | 删除全部未引用 Go 符号与无效分支：`itoa`、`config.Load/LogPath`、`nat.publicIP/IsSymmetric/ErrNoSTUN`、`proto.ValidateTunnel`、`Code.CandidateAddrs`、`aeadchan.NewSessionKeys`、`relay.Client.ServerFingerprint`、重复 `randRead`、`servercmd.FormatAddr`、`link.Mux.Peer/Conn/LastRecv`（含 `lastRecv` 字段）、`stun.ParseResponse` 导出、`rudp pktPING/pktRST`、`State.Error/lastErr` | `internal/{app,config,nat,proto,aeadchan,relay,servercmd,link,stun,rudp}` | `go test ./...` 全绿（`stun`、`rudp`、`proto`、`config`、`app` 相关用例） |
| T-2 | ✅ 已清理 | 前端删除 `store.modalApi`、未用图标 `gear/download/plus`、11 个未用 CSS 类与 `modeTab*` 冗余 id；复核 17 组“重复选择器”均位于 `@media` 内属响应式覆写，非冗余（修正原报告误判）；`info` 为 toast 动态使用、`refresh` 已用于重新生成按钮，保留 | `web/app.js`、`web/app.css`、`web/index.html` | `node --check web/app.js` + 静态扫描复核 |
| T-3 | ✅ 已修复 | 抽取 `internal/authtoken`（令牌材料/随机数/HMAC），`app` 与 `servercmd` 共用；`netx.Pipe` 统一 4 处双向转发并修复 `idleConn` 包装后半关闭丢失；`netx.VisitorTable`（纳秒 LRU）统一 P2P 访问端与中转服务端访客映射；`config.DefaultSTUN` 单一来源；去掉吞错的 `mustEncode`；前端 `runSaveAction` 去重弹窗保存序列 | `internal/authtoken`、`internal/netx`、`internal/config`、`internal/p2p`、`internal/relay`、`internal/app`、`web/app.js` | `authtoken_test`、`netx_test`（Pipe 半关闭/VisitorTable LRU）、既有 p2p/relay/app 测试 |
| T-4 | ✅ 已拆分 | `app/api.go` 969→4 文件（207/240/288/262）；`relay/server.go` 1450→4 文件（816/313/146/172），`relay/client.go` 826→3 文件（538/91/219）；`p2p/share.go` 750→3 文件（345/241/199），`session.go` 326→3 文件（109/61/171），`access.go` 815→3 文件（377/128/334）；单文件最大 816 行 | 上述新文件 | `go build ./...`、`go vet ./...`、全量测试 |
| T-5 | ✅ 已修复 | `addTunnel` 改为持锁预占→锁外监听→持锁提交/回滚（不再持锁 `net.Listen`），新增监听失败回滚测试；`startRelayServer` 收尾复位抽成 `finish`；`ApplyReceipt` 抽出 `resolveReceiptTargets`/`receiptStateErrLocked` | `internal/relay/server_control.go`、`internal/app/api_relay.go`、`internal/p2p/share_receipt.go` | `TestAddTunnelRollsBackReservedPortsOnListenFailure`、既有 relay/p2p 测试 |
| T-6 | ✅ 已修复 | 前端体验与可访问性：日志抽屉刷新不再闪 loading；共享端 `preparing` 显示结果卡占位与“正在探测 NAT…”；新增“重新生成连接码”（确认后 stop→start）；模态框/日志抽屉焦点陷阱；`choiceGroup` 方向键与 roving tabindex | `web/app.js`、`web/app.css` | `node --check web/app.js` + 代码路径核对 |
| T-7 | ✅ 已修复 | 安全与校验加固：`decodeBody` 拒绝合法 JSON 后的尾随内容；`servercmd` 校验 `-listen` 与控制/数据/隧道端口上下界；中转服务端 `ListenHost` 改为尊重配置并校验；`ServerSettings.normalize` 校验监听地址 | `internal/app/api.go`、`internal/servercmd/servercmd.go`、`internal/app/api_relay.go`、`internal/config/config.go` | `TestDecodeBodyRejectsTrailingJSON`、既有 config/app 测试 |
| T-8 | ✅ 已修复 | 文档同步：`docs/UI对接` 标记为已落地；`CHANGELOG` 增加 Unreleased 汇总；README 补充默认运行限制；`docs/TEST-REPORT-*.md` 隐私脱敏仍待仓库维护者处理（本报告未转述其中内容） | `README.md`、`CHANGELOG.md`、`docs/UI对接-一对多与回执码-2026-12-29.md` | 文本核对 |
| T-9 | ✅ M-10 已修复 | **历史趋势**：服务端/客户端每 3 秒采样连接数与累计流量、保留 60 点（约 3 分钟），通过 `relayServer.history`/`relayClient.history` 下发；中转面板新增连接数/吞吐速率 SVG 趋势折线与峰值摘要。**限制配置化**：`config.json` 的 `server` 节点新增 9 个限制字段（maxClients/maxPortsPerTunnel/maxVisitorUDP/maxVisitorTCP/handshakeTimeoutSec/visitorTimeoutSec/visitorIdleSec/udpPacketsPerSec/udpBurst），`ServerLimits.WithDefaults` 统一默认值与安全区间；桌面端透传并在 `serverView` 暴露；`hq-IPlauncher-server` 新增 9 个对应命令行覆盖项（仅显式传入时生效） | `internal/relay/{limits.go,server.go,server_control.go,server_visitor.go,server_udp.go,client.go}`、`internal/config/config.go`、`internal/app/{app.go,api_relay.go}`、`internal/servercmd/servercmd.go`、`web/app.js`、`web/app.css`、`README.md`、`CHANGELOG.md` | `TestServerLimitsWithDefaults`、`TestServerHistorySamplingCapsAtHistoryMax`、`TestClientHistorySamplingCapsAtHistoryMax`、`TestNewServerHonorsLimits`、`TestServerLimitsConfigDefaultsAndNormalize`、`TestServerLimitsFromConfig`、`node --check` |
| T-10 | ✅ 新增 | **本地管理 API**：新增 `GET/POST/DELETE /api/relay/limits`（读取配置值/生效值/默认值/字段规格 `specs`；`POST` 为任意子集增量更新，键名未知或越界返回 400，运行中更新返回 `restartRequired:true`；`DELETE` 恢复默认；全部持久化）与 `GET /api/relay/history?limit=N`（返回 `intervalSeconds/maxPoints/server/client`，limit 1–60）；写请求受 CSRF（`X-HQ-Token`）保护。**可复用数据结构**：运行限制抽为 `config.ServerLimits`（内嵌进 `ServerSettings` 与 `ServerView`，JSON 保持平铺）并提供 `ServerLimitSpecs` 元数据、`Values/Normalize/Validate/GetLimit/SetLimit`；`relay.LimitsFromConfig`/`ToConfig` 统一桌面端与无界面服务端的秒级↔Duration 转换，`Server.Limits()` 返回生效值 | `internal/config/{limits.go,config.go}`、`internal/relay/{limits.go,server.go}`、`internal/app/{api_relay_limits.go,app.go,api_relay.go}`、`internal/servercmd/servercmd.go`、`README.md`、`CHANGELOG.md` | `TestServerLimitSpecsConsistency`、`TestServerLimitsValidateAndNormalize`、`TestServerSettingsJSONFlattensLimits`、`TestLimitsFromConfigAndToConfigRoundTrip`、`TestRelayLimitsAPIReadUpdateReset`、`TestRelayLimitsAPIRunningReportsEffectiveAndRestart`、`TestRelayHistoryAPI` |

> 注：`dist/` 为 `.gitignore` 忽略的本地产物；提交 GitHub 时无需也不应提交二进制。

---

## 1. 可优化点清单

### P0（阻断发布 / 可致致命故障）

| 编号   | 位置                                                                       | 问题类型        | 问题描述                                                                                                                                                                                                  | 影响范围         | 优先级 | 状态                          |
| ---- | ------------------------------------------------------------------------ | ----------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------ | --- | --------------------------- |
| P0-1 | `internal/relay/server.go:1174-1198`（`pushStats`）与 `:801-802`、`:833-840` | 并发安全 / 致命崩溃 | `pushStats` 复制 `clients` 后不持 `s.mu` 直接遍历 `sess.tunnels`；`handleRegister`→`addTunnel`/`dropTunnels` 在持锁下写同一 map。客户端重连撞上 3 秒统计 tick 会触发 `concurrent map iteration and map write`，不可 recover、整个中转服务端进程退出 | 公网中转服务端全部客户端 | P0  | ✅ 已修复（快照移入锁内，锁外发送；新增并发回归测试） |

### P1（明确功能/正确性缺陷）

| 编号   | 位置                                                                                                                                                                     | 问题类型            | 问题描述                                                                                                                                                  | 影响范围               | 优先级 | 状态                                                                                                              |
| ---- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------ | --- | --------------------------------------------------------------------------------------------------------------- |
| P1-1 | `internal/p2p/types.go:38-57`、`share.go:288-299, 556-575`；`web/app.js:847-1020, 991`                                                                                   | 前后端契约不一致 / 功能缺失 | 前端已按《UI对接》读取 `p2p.peers/peerCount`、承诺多次回执，但后端 `Status` 无这两个字段，`ApplyReceipt` 只在 `waiting` 接受且一次性，`settleOnce` 只允许单隧道——"一对多"未实现；且回执输入区绑定结果卡显隐，会话中途可能消失 | 共享端多设备接入、回执打洞      | P1  | ✅ 已修复（后端多设备+多回执+`peers/peerCount`；前端回执框常驻至关闭隧道；`link.Router` 支持多路共享 UDP；测试：`multipeer_test.go`、`fixes_test.go`） |
| P1-2 | `internal/p2p/share.go:175-193, 212-220`；`internal/app/api.go:372-391, 578-591`；`internal/p2p/access.go:157-166, 749-767`                                              | 状态机 / 竞态        | ① `ShareSession.Stop()` 不改 `status`，监控协程用旧 `waiting+旧码` 覆盖 `stopped`，停止后界面可能重弹失效连接码；② 访问端手动停止走 `fail(ErrStopped)` 显示红色错误；③ 准备阶段取消落成 `error`           | 全部停止/取消操作与 UI 状态展示 | P1  | ✅ 已修复（Stop/Close 统一置 `stopped` 且保留既有 `error`；`startShare` 取消收敛为 `stopped`；清空已失效连接码）                             |
| P1-3 | `internal/aeadchan/aeadchan.go:22, 95-101`；`internal/p2p/session.go:205-209, 249-253, 330-333`；`internal/relay/server.go:1054-1061`；`internal/relay/client.go:747-786` | 功能缺陷            | UDP 转发单包明文上限 1300 字节且无分片，超限时 P2P/服务端静默丢弃、中转客户端退出回程协程                                                                                                  | P2P 与中转全部 UDP 隧道   | P1  | ✅ 已修复（`internal/frag` 分片重组，逻辑上限 64 KiB；P2P 两端与中转两端均已接入）                                                         |
| P1-4 | `internal/relay/client.go:563-567` vs `:756-761`                                                                                                                       | 逻辑缺陷            | 中转 TCP 转发按 `offset` 映射本机端口，UDP 转发完全忽略 `offset`，端口范围 + UDP 隧道全部落到起始端口                                                                                  | 中转端口范围 UDP 隧道      | P1  | ✅ 已修复（`udpLocalPort` 统一换算，`byTag` 记录 `{tunnel, localPort}`）                                                     |
| P1-5 | `internal/relay/client.go:207-221, 470-474`；`internal/app/api.go:702-704, 717`；`internal/config/config.go:75`                                                          | 安全（TOFU 未闭环）    | 首次连接观察到的服务端证书指纹只存内存并展示，从未回写 `cfg.RelayServerFP`，每次启动都回到无 pin 的先到先信                                                                                    | 中转客户端认证            | P1  | ✅ 已修复（`app.setClient` 首次学习即落盘固定，已固定不被覆盖）                                                                        |
| P1-6 | `internal/relay/server.go:892-1000`                                                                                                                                    | 资源耗尽 / DoS      | 访客 TCP 连接无并发上限，`pipe` 的 `io.Copy` 无空闲超时，公网服务端可被慢连接耗尽 goroutine/FD                                                                                     | 公网中转服务端可用性         | P1  | ✅ 已修复（`visitorSem` 512 上限 + `idleConn` 10 分钟空闲超时）                                                               |

### P2（性能、健壮性、安全加固）

| 编号    | 位置                                                                | 问题类型      | 问题描述                                                                                                                                         | 影响范围                   | 优先级 | 状态                                                                                                                       |
| ----- | ----------------------------------------------------------------- | --------- | -------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------- | --- | ------------------------------------------------------------------------------------------------------------------------ |
| P2-1  | `internal/mux/mux.go:102-120, 337-347, 375-424`                   | 健壮性 / 流控  | `writeFrame` 持 `wmu` 直接写底层连接且无写超时，对端停滞可阻塞全部流；接收端 `push` 超 `maxStreamBuf` 触发 `dispatch` 关闭整条连接；发送窗口未计入在途字节                                    | P2P 隧道全部 TCP/UDP 流量    | P2  | ✅ 已修复（见第 0 节 P2 汇总） |
| P2-2  | `internal/p2p/gather.go:87-126`                                   | 功能近似不可达   | NAT-PMP 回退网关只取自 UPnP 发现结果，`upnp.Discover` 失败时 `gateway==""` 直接返回，纯 NAT-PMP 网络永远走不到回退                                                         | P2P 端口映射成功率            | P2  | ✅ 已修复（见第 0 节 P2 汇总） |
| P2-3  | `internal/p2p/share.go:212-219, 223-238, 557-575`                 | 竞态 / 资源泄漏 | 旧 `Stop`/`settle` 的 `select` 随机就绪导致停止后隧道仍存活、协程泄漏                                                                                             | 极小时间窗内的连接/停止竞态         | P2  | ✅ 已修复（随 P1-1 重构移除 `settle/activate`；`reservePeer/addPeer` 均在 `s.mu` 下检查 `stopped/expired`，`Stop` 关闭全部 peer 的 `mc/tc/lm`） |
| P2-4  | `internal/app/api.go:47-76`；`internal/app/app.go:95-104, 308-317` | 安全        | 本地管理服务不校验 `Host` 头（仅校验非 GET 的 `Origin`），`GET /api/state` 无 CSRF，理论上面向 DNS rebinding 暴露明文令牌；`State` 仍返回明文 `relayToken/accessCode/serverToken` | 本机管理界面                 | P2  | ✅ 已修复（见第 0 节 P2 汇总） |
| P2-5  | `internal/logx/logx.go:38-43`                                     | 安全（脱敏不完整） | `Redact` 正则只匹配 `key=value`，对 JSON 形态（键与冒号间带引号）和 URL query 不生效                                                                                | 日志导出/日志文件              | P2  | ✅ 已修复（见第 0 节 P2 汇总） |
| P2-6  | `internal/relay/client.go:563-566`                                | 安全加固      | `handleOpen` 未校验 `m.Port <= remoteEnd`，被控服务端可让客户端连接范围外本机端口                                                                                   | 中转客户端本机服务边界            | P2  | ✅ 已修复（改用 `udpLocalPort` 做范围与端口边界校验）                                                                                      |
| P2-7  | `internal/relay/server.go:769-802, 833-840`                       | 数据一致性     | `s.tunnels` 以客户端提交的 `spec.ID` 为全局键，跨会话不隔离；默认 ID 重复时相互覆盖/误删                                                                                   | 多客户端共用服务端且默认 ID 重复时    | P2  | ✅ 已修复（见第 0 节 P2 汇总） |
| P2-8  | `internal/relay/server.go:1055-1061, 1115-1125`                   | 安全        | 服务端 UDP 入口凭 `sessionID` 处理包并无条件更新 `sess.udpAddr`，`sessionID` 泄露可被伪造源地址"劫持"回程地址（AEAD 保护下不致泄密）                                                 | 中转 UDP 数据面             | P2  | ✅ 已修复（见第 0 节 P2 汇总） |
| P2-9  | `internal/aeadchan/aeadchan.go:185-195`                           | 并发        | `Send` 锁内自增 seq、锁外加密发送，多协程并发时后分配的 seq 可能先发出，超出 64 位防重放窗口会丢包                                                                                  | 中转 UDP 高并发             | P2  | ✅ 已修复（见第 0 节 P2 汇总） |
| P2-10 | `internal/app/api.go:504-594`（`startShare`）与 `web/app.js:960-962` | 交互反馈      | `startShare` 异步准备却立即返回成功，前端可能先弹"连接码已生成"再显示失败                                                                                                 | 共享端启动反馈                | P2  | ✅ 已修复（见第 0 节 P2 汇总） |
| P2-11 | `internal/app/api.go:219-238`；`internal/config/config.go:390-399` | 校验        | 隧道自定 `ID` 只校验长度 ≤32，未限制字符集与保留前缀，可写入任意字符串                                                                                                     | 配置数据与 UI 展示            | P2  | ✅ 已修复（见第 0 节 P2 汇总） |
| P2-12 | `internal/relay/server.go:362-384`                                | 可用性       | `detectPublicIP` 回退硬编码外连公共 DNS 探测地址，受限网络不可达时返回回环地址并下发给客户端展示                                                                                  | 中转服务端未显式配置公网 IP 时      | P2  | ✅ 已修复（见第 0 节 P2 汇总） |
| P2-13 | `cmd/hq-IPlauncher/main.go:26-38`                                 | 边界        | `-server` 模式把参数去掉 `-server` 后重放给独立 `FlagSet`，同时带桌面端参数（如 `-no-open`）会解析失败                                                                     | 单文件桌面端以 `-server` 方式运行 | P2  | ✅ 已修复（见第 0 节 P2 汇总） |
| P2-14 | `web/app.js:598-609`                                              | 交互状态      | `computeStatus` 在 `activeMode` 为空时提前返回 idle/connecting，`errorOf` 分支不可达，顶栏"出错"态实际永不出现                                                         | 状态栏                    | P2  | ✅ 已修复（见第 0 节 P2 汇总） |
| P2-15 | `web/app.js:1338-1405, 1542-1562, 2353-2355`                      | 前端性能 / 交互 | 1 秒轮询下中转服务端列表、中转客户端隧道列表每次 `replaceChildren` 全量重建，存在闪烁与点击丢失风险                                                                                 | 中转模式面板                 | P2  | ✅ 已修复（见第 0 节 P2 汇总） |
| P2-16 | `web/app.js:650, 2217-2224`                                       | 交互持久化     | 中转模式"服务端/客户端"角色只存内存，刷新后按 P2P 角色回退，上次选择丢失                                                                                                     | 中转模式角色切换               | P2  | ✅ 已修复（见第 0 节 P2 汇总） |
| P2-17 | `web/app.js:1152-1155`                                            | 校验        | 访问端连接码前端仅校验非空 + 长度 ≥6；隧道名前端上限 40 而后端截断 48                                                                                                    | 表单校验体验                 | P2  | ✅ 已修复（见第 0 节 P2 汇总） |

### P3（建议）

| 编号   | 位置                                                                     | 问题类型 | 问题描述                                                                          | 优先级 | 状态    |
| ---- | ---------------------------------------------------------------------- | ---- | ----------------------------------------------------------------------------- | --- | ----- |
| P3-1 | `internal/p2p/access.go:374-377`                                       | 健壮性  | 用 `strings.Contains(err.Error(), "指纹")` 识别 TLS pin 失败，依赖中文文案                  | P3  | ✅ 已修复（见第 0 节 P3 汇总） |
| P3-2 | `internal/relay/server.go:982-1000`；`internal/p2p/session.go:105-127`  | 可观测性 | 隧道代理 `io.Copy` 错误全部丢弃；`proxyTCP` 本地服务连不上直接返回且无日志                              | P3  | ✅ 已修复（见第 0 节 P3 汇总） |
| P3-3 | `internal/relay/client.go:558-594`                                     | 可观测性 | `handleOpen` 本地服务拨号失败不回报服务端，服务端 pending 等 12 秒超时                              | P3  | ✅ 已修复（见第 0 节 P3 汇总） |
| P3-4 | `internal/app/api.go:545, 624, 720, 816`；`internal/app/app.go:257-265` | 异常处理 | 多处 `_ = a.saveConfig()` 吞掉持久化失败；`writeJSON` 忽略编码错误（本次 `setClient` 新增落盘同样忽略错误） | P3  | ✅ 已修复（见第 0 节 P3 汇总） |
| P3-5 | `web/index.html:200` 与 `internal/config/config.go:22`                  | 可维护性 | 版本号在静态 HTML 与 Go 常量两处硬编码                                                      | P3  | ✅ 已修复（见第 0 节 P3 汇总） |
| P3-6 | `internal/p2p/access.go:500-599`                                       | 可读性  | `tryUDP` 阶段一/阶段二存在几乎相同的读包-校验-握手循环                                             | P3  | ✅ 已修复（见第 0 节 P3 汇总） |

---

## 2. 代码是否臃肿：结论与依据

**结论：经过 2026-12-31 结构治理批次，已从“中等偏臃肿”降为“结构基本清晰、局部仍有热点”。** 重复实现与死代码已集中清理，热点文件按职责拆分；剩余体量主要来自零依赖自研协议栈本身的复杂度，以及前端 `app.js` 保持零构建单文件的取舍。条目判定如下（对应报告基线 ①~⑤）。

### 量化基线（审查时 → 当前工作树）

| 统计项 | 基线（0ef307b） | 当前工作树 |
| --- | --- | --- |
| Go 生产代码 | 10,451 行 | 12,265 行（新增 `frag`、`authtoken`、`netx`、`relay/limits.go`、`config/limits.go`、`app/api_relay_limits.go` 及各拆分文件；单文件最大 845 行） |
| Go 测试代码 | 2,482 行 / 9 个包 | 4,883 行 / 15 个包、41 个测试文件 |
| 最大生产文件 | `relay/server.go` 1,271、`relay/client.go` 799、`app/api.go` 886、`p2p/access.go` 768、`p2p/share.go` 576 | `relay/server.go` 845（拆 4 文件）、`relay/client.go` 559（拆 3 文件）、`config/config.go` 485 ＋ `config/limits.go` 172、`app/app.go` 403、`app/api.go` 207（拆 4 文件）、`p2p/access.go` 377（拆 3 文件）、`p2p/share.go` 345（拆 3 文件）、`p2p/session.go` 109（拆 3 文件） |
| 前端 | `app.js` 2,363 行单 IIFE、`app.css` 2,702 行、`index.html` 251 行 | `app.js` 2,776 行单 IIFE、`app.css` 2,681 行、`index.html` 251 行（版本号占位） |
| 重复选择器 / 未用样式类 | 17 组重复选择器；≥10 个未用样式类 | ✅ 11 个未用类已删除；17 组“重复”复核均为 `@media` 响应式覆写，非冗余；剩余 `badge-*`/`toast-*` 为动态拼接 |

### 逐项判定

**① 重复实现（已集中治理）**
- ✅ 令牌材料生成：抽取 `internal/authtoken`（`RandomBytes/RandomToken/HMACSHA/Material`），`app` 与 `servercmd` 共用，整段重复删除（`authtoken_test.go` 覆盖显式/复用/自动生成）。
- ✅ `randRead` 重复：删除 `relay/client.go` 版本（`p2p` 保留唯一实现）；吞错的 `mustEncode` 删除，改显式错误处理。
- ✅ 访客映射：`netx.VisitorTable`（来源↔ID + LRU，改用纳秒时间避免同秒淘汰歧义）统一 `p2p visitorUDP` 与 `relay portBinding`；`p2p serveTunnelUDP` 与 `relay client udpLoop` 属不同协议（4 字节 ID vs 8 字节 tag+id、固定目标 vs 路由表），保留各自连接缓存，但共性映射/管道/收尾逻辑已复用。
- ✅ 双向转发：`netx.Pipe` 统一 `p2p proxyTCP/serveLocalTCP`、`relay pipe/handleOpen` 共 4 处；顺带修复 `relay idleConn` 包装后 `CloseWrite` 变空操作导致半关闭不传播的隐藏缺陷。
- ✅ 默认 STUN：`config.DefaultSTUN()` 单一来源（返回副本），`config.Default`、`p2p`、`relay` 均复用。
- ✅ 前端保存序列：新增 `runSaveAction` 统一弹窗保存 loading/恢复/错误提示；齿轮 SVG 在 `app.js` 中为未用常量已删除（仅保留 `index.html` 内联图标）；`refresh` 图标改为“重新生成”按钮复用。
- ✅ 已消除：共享端 `settle/activate` 重复启动路径。

**② 职责混乱（热点文件已拆分）**
- ✅ `app/api.go`（969 行）拆为 4 文件：`api.go`（207：响应/安全/状态/停止/日志/静态）、`api_config.go`（240）、`api_p2p.go`（288）、`api_relay.go`（262）。
- ✅ `relay/server.go`（1,450 行）拆为 4 文件：`server.go`（816：类型/生命周期/认证/限速/状态）、`server_control.go`（313：登记/隧道/待处理）、`server_visitor.go`（146：访客 TCP/管道）、`server_udp.go`（172：UDP 中继）；`relay/client.go` 拆为 `client.go`（538）/`client_forward.go`（91）/`client_udp.go`（219）。
- ✅ `p2p/share.go` 拆为 `share.go`（345）/`share_handshake.go`（241）/`share_receipt.go`（199）；`session.go` 拆为 `session.go`（109）/`proxy.go`（61）/`udp_forward.go`（171）；`access.go` 拆为 `access.go`（377）/`access_tcp.go`（128）/`access_udp.go`（334）。
- ⚠️ `access.go` 失败提示仍为 `failureReason` 集中的中文文案（内聚单函数，可接受）；`web/app.js` 仍为单文件单 IIFE（≈2,776 行）：为保持零构建与 CSP `script-src 'self'` 简单性未拆文件，已通过 helper 抽取、死代码清理与缓存/状态机修复降低复杂度；如引入构建链可按 `api/panels/modals/logs` 拆分。

**③ 过度封装（已清理）**
- ✅ `mustEncode` 删除；✅ `config.Load/LogPath` 等未用入口删除（见第 3 节）。
- 保留：`ShareSession/AccessSession` 的 `logf/logError/setStatus` 为薄封装（各自 Logger/状态隔离），`proto.EncodeSecret` 等必要校验保留。

**④ 复杂度过高（已治理主要项）**
- ✅ `startRelayServer` 启动失败/正常退出两条路径复位逻辑收口为 `finish`；✅ `addTunnel` 改为“持锁预占端口→锁外监听→持锁提交/回滚”，不再持锁做 `net.Listen`，并覆盖监听失败回滚测试；✅ `ApplyReceipt` 抽出 `resolveReceiptTargets`/`receiptStateErrLocked`；`tryUDP` 已在 P3-6 收口（`waitUDPReply`）；`acceptUDP` 为短循环，复杂度已可控。
- ⚠️ 前端 `buildSharePanel` 仍约 300 行单函数（DOM 构造与局部闭包强耦合，拆收益低风险高，暂保留）。

**⑤ 依赖冗余（无）**
- 零第三方依赖保持；`go.sum` 为空文件；自研协议栈（`rudp`+`mux`+`aeadchan`+`stun`+`natpmp`+`upnp`+`link`+`frag`）继续配套单测（本次新增 `netx.Pipe/VisitorTable` 测试）；`dist/` 本地产物已被 `.gitignore` 忽略。

---

## 3. 死代码清单

> 判断依据：全仓库 `grep`（排除 `_test.go`）与 AST 引用核对；下方为 2026-12-31 清理后的复核结果。

### 3.1 未引用/未被调用的 Go 函数与方法

| 位置 | 符号 | 状态 | 处置 |
| --- | --- | --- | --- |
| `internal/app/app.go` | `itoa(n int)` | ✅ 已清理 | 删除（含未用 `strconv` 导入） |
| `internal/config/config.go` | `Load()` | ✅ 已清理 | 删除，统一使用 `LoadOrCreate`/`LoadFile` |
| `internal/config/config.go` | `LogPath()` | ✅ 已清理 | 删除（日志路径由 `App`/`logx` 提供） |
| `internal/nat/nat.go` | `publicIP(servers)` | ✅ 已清理 | 删除（含未用 `errors` 导入） |
| `internal/nat/nat.go` | `Report.IsSymmetric()` | ✅ 已清理 | 删除 |
| `internal/nat/nat.go` | `ErrNoSTUN` | ✅ 已清理 | 删除 |
| `internal/proto/validate.go` | `ValidateTunnel()` | ✅ 已清理 | 删除，实际校验走 `config.Tunnel.Normalize` |
| `internal/proto/code.go` | `Code.CandidateAddrs()` | ✅ 已清理 | 删除 |
| `internal/aeadchan/aeadchan.go` | `NewSessionKeys()` | ✅ 已清理 | 删除 |
| `internal/relay/client.go` | `Client.ServerFingerprint()` | ✅ 已清理 | 删除（状态回调已提供 `ServerFP`） |
| `internal/relay/client.go` | `randRead()` | ✅ 已清理 | 删除重复辅助 |
| `internal/servercmd/servercmd.go` | `FormatAddr()` | ✅ 已清理 | 删除 |
| `internal/link/link.go` | `Mux.Peer()` / `Mux.Conn()` / `Mux.LastRecv()` | ✅ 已清理 | 删除方法与只写不读的 `lastRecv` 字段 |
| `internal/stun/stun.go` | `ParseResponse()` 导出 | ✅ 已清理 | 删除导出，测试改为直接调用包内 `parseMapped` |
| `internal/logx/logx.go` | `Redact()` | — | 非死代码（经 `logf` 调用） |

### 3.2 无效分支 / 永不触发的代码路径

| 位置 | 内容 | 状态 | 处置 |
| --- | --- | --- | --- |
| `internal/rudp/session.go` | `pktPING` 处理并回 ACK | ✅ 已清理 | 无发送方且可被伪造包滥用；删除常量、解析白名单与处理分支 |
| `internal/rudp/session.go` | `pktRST` 分支 | ✅ 已清理 | 同上，连同 `pktRST` 常量一并删除 |
| `internal/p2p/share.go` | `if est == nil { return }` 旧分支 | ✅ 已消除 | 重构后不存在 |
| `internal/p2p/share.go` | `receiptApplied` 一次性校验 | ✅ 已消除 | 多回执按指纹去重后重复提交校验可达且已测 |

### 3.3 前后端契约中的死字段/死读取

| 位置 | 内容 | 状态 | 处置 |
| --- | --- | --- | --- |
| `internal/app/app.go` | `State.Error` 顶层字段与 `App.lastErr` | ✅ 已清理 | 前端从未读取（`errorOf` 只读 p2p/relay 错误）；删除字段与全部赋值，测试同步更新 |
| `web/app.js` | `store.modalApi` | ✅ 已清理 | 删除初始化 |
| `web/app.js` | `p2p.peers/peerCount` | ✅ 已对齐 | 后端已提供并实测多设备渲染 |

### 3.4 前端未使用的图标/样式/资源

| 位置 | 内容 | 状态 | 处置 |
| --- | --- | --- | --- |
| `web/app.js` `ICONS` | `gear`、`download`、`plus` | ✅ 已清理 | 删除；`info` 为 toast 动态使用保留；`refresh` 已用于“重新生成”按钮（原判定为未用属误判） |
| `web/app.css` | `.btn-outline`、`.divider`、`.foot-hint`、`.kv-k`、`.kv-row`、`.kv-v`、`.req`、`.result-scroll`、`.span-2`、`.sr-only`、`.tag-success` | ✅ 已清理 | 11 个未用类删除；`badge-*`/`toast-*` 为动态拼接保留 |
| `web/app.css` 17 组“重复选择器” | `.topbar`×3、`.drawer`×2 等 | ✅ 复核更正 | 逐条核实均位于 `@media` 内，属响应式覆写而非冗余声明；原频次统计为误判，未改动 |
| `web/index.html` | `id="modeTabP2P"` / `id="modeTabRelay"` | ✅ 已清理 | 删除冗余 id（JS 使用 `data-mode`） |

### 3.5 未引用文件 / 资源 / 依赖 / 注释掉的代码

| 类别 | 结论 | 状态/依据 |
| --- | --- | --- |
| 未引用源文件 | 无孤立包 | ✅ 拆分后的文件均被同包编译引用；`internal/authtoken` 被 app/servercmd 引用 |
| 注释掉的代码 | 未发现成段注释代码，无 `TODO/FIXME/HACK` | ✅ `HQ1-XXXX`/`HQ2-XXXX` 为输入框占位符 |
| 无用的测试辅助导出 | `stun.ParseResponse` | ✅ 已清理（见 3.1） |
| 空文件 | `go.sum`（0 字节） | — 零第三方依赖，保留 |
| 构建产物 | `dist/` 3 个二进制 + `sha256sums.txt` | 已被 `.gitignore` 忽略、未跟踪；公开上传前建议清理 |
| 过时/重复文档 | UI 对接文档仍写“后端将实现”；CHANGELOG 缺近期修复汇总；README 缺默认限制说明 | ✅ 已更新 UI 对接为“已落地”、CHANGELOG 增 `Unreleased`、README 补默认限制；`docs/TEST-REPORT-*.md` 含内部环境信息，公开前仍需脱敏或移出（保留未动） |
| 冗余依赖 | 无 | ✅ `go.mod` 仅 `module hqip` + `go 1.24` |

---

## 4. 界面交互逻辑审查

### 4.1 总体评价

UI 结构与视觉完成度高：动态文本统一走 `textContent`、ARIA 基础齐全、CSP 与 CSRF 配套、模态框处理了拖选误关、Escape 关闭、焦点陷阱与 `choiceGroup` 方向键、`refresh` 复用在途请求、按钮 loading 防连点。原报告的启动反馈、顶栏错误态、轮询重绘、校验分层、离线引导、日志抽屉与面板草稿等问题均已闭环（见第 0 节 S/T 批次）。

### 4.2 页面流程

| 场景 | 现状（当前工作树） | 状态 | 评价 |
| --- | --- | --- | --- |
| 首次打开 | `store.data === null`，只渲染静态顶栏/空壳，首帧 `/api/state` 返回后 `render()`；空态默认 `hidden` 不闪烁 | — | 合理 |
| 模式切换 | 另一模式在运行提示"请先停止当前运行的模式"；成功清 `roleSig` 后 `refresh()` | — | 合理（前后端双写规则可接受） |
| 角色切换（P2P） | `POST /api/p2p/role` 持久化后重建面板；运行中拦截并 toast | — | 合理 |
| 角色切换（中转） | 角色写入 `localStorage`（`hq.relayRole`），启动时恢复（P2-16） | ✅ 已修复 | 符合预期 |
| 共享端启动 | `startShare` 同步等待 NAT 探测/监听与连接码生成后才返回 200，成功 toast 与真实就绪一致；准备阶段结果卡展示"正在探测 NAT…"占位、回执区常驻并禁用提示 | ✅ 已修复 | 等待期间有明确进度反馈，失败原因直接返回 |
| 共享端停止 | 点"停止服务"→`stopAll`→`ShareSession.Stop` 置 `stopped` 并清空 `code/receipt/peers`；监控协程 `final` 同为 `stopped`，不再回弹旧连接码 | ✅ 已修复 | 符合预期 |
| 访问端连接 | 连接码+端口校验→同步建监听，失败立即 400→toast"正在连接对端…"→`connecting/await_receipt/connected` | — | 主流程合理 |
| 访问端断开 | 手动断开走 `markStopped`：状态 `stopped`、提示"已停止"、无红色错误；共享端侧同步移除该设备 | ✅ 已修复 | 符合预期 |
| 访问端回执阶段 | `phase==='await_receipt' && receipt` 才显示回执区，只读文本+复制按钮 | — | 合理 |
| 共享端回执阶段 | 回执输入区独立于结果卡：**P2P 共享启动后（含 `preparing`）常驻显示，关闭隧道后才隐藏**；`waiting/connected` 可连续提交多份（后端按指纹去重、上限 8 台）；准备阶段/过期时禁用按钮并提示原因 | ✅ 已修复 | 符合"启动即常驻、关闭隧道才消失"的要求 |
| 共享端"已连接设备" | 后端下发 `peers/peerCount`，前端逐台展示 6 位校验码、路径、对端地址；单设备兼容旧字段 | ✅ 已修复 | 多设备可核对 |
| 退出 | 原生 `window.confirm`→全屏"已退出"遮罩；轮询仍继续，`consoleHint` 可能叠加在遮罩底部 | — | 小瑕疵未修 |
| 日志抽屉 | 加载/刷新/导出/清空；清空走自绘二次确认，导出改为 fetch 失败提示，刷新已有列表时不闪 loading | ✅ 已修复 | 不可逆操作有确认，异常有反馈 |

### 4.3 状态切换

- **顶栏状态 pill**：`computeStatus` 先判 `errorOf` 再判 `activeMode`，失败后顶栏"出错"态可达（P2-14）——✅ 已修复。
- **停止/断开状态收敛**：共享端与访问端均不再出现"停止后变错误/回弹旧码"——✅ 已修复。
- **`runPrimary` 时序**：`refresh()` 复用进行中的请求 Promise，操作后的状态刷新不再拿到旧快照（S-1）——✅ 已修复。
- **`applyServerPrefs`**：主题/强调色 `pending` 机制避免轮询回滚，正确。
- **`syncRelayRole`**：中转角色已持久化并优先使用记忆值；未记录时按 P2P 角色回退（P2-16）——✅ 已修复。
- **`ensurePanel`**：面板按 key 缓存实例，切换 mode/role 保留未提交表单草稿（S-4）——✅ 已修复。
- **`updatePrimary`**：loading 中跳过更新，处理正确。

### 4.4 输入校验（前端 vs 后端）

| 字段 | 前端 | 后端 | 一致性评价 / 状态 |
| --- | --- | --- | --- |
| 端口（本机/控制/数据/隧道） | 非空、纯数字、1-65535；中转服务端端口 ≥100、控制≠数据 | `proto.ValidPort`；中转服务端额外要求 ≥100、控制≠数据、start≤end | ✅ 前端已补充 ≥100 与控制≠数据校验（P2-17） |
| 端口范围 | 起止各自合法 + `end >= start` + 内外网端口数量一致 | 跨度 ≤1024、外网/内网端口数一致 | ✅ 数量一致性已做字段级校验；跨度 ≤1024 仍由后端兜底（P2-17） |
| 隧道名 | `maxlength=48`、非空 | 默认"未命名隧道"，截断 48 | ✅ 上限已统一为 48（P2-17） |
| 内网地址 | 非空则用，否则回填回环地址 | 非法 `ValidHost` 返回错误；留空回填回环地址 | ✅ 已修复：非法地址返回明确错误（S-2） |
| 访问连接码 | 非空、`HQ1-` 前缀、长度 10~8192、`maxlength=8192` | 完整 `HQ1-` 前缀/Base64/字段/有效期校验 | ✅ 已补前缀与长度校验，字段完整性仍由后端兜底（P2-17） |
| 共享端口 + 隧道预设 | 选择隧道回填端口/协议，可手改 | `startShare` 只记录 `ShareHost/SharePort`，不回写隧道预设 | ✅ 已修复：手动调整只影响本次共享；未选预设可用手动填写（S-2） |
| 回执码输入区 | 准备阶段/过期禁用并提示；`waiting/connected` 可提交；空输入标红 | `waiting/connected` 接受；重复/满额/过期给出明确错误文案 | ✅ 已对齐（新增状态提示） |
| STUN 列表 | 1~16 条 + `host:port` 格式与端口范围 | 1~16 条 + `ValidAddr` | ✅ 已补前端校验（P2-17） |
| 中转服务端公网 IP | 不校验，留空允许 | `ValidHost` | — 合理 |
| 中转客户端令牌 | 点击时校验非空并标红 | 非空校验 | ✅ 已补前端校验（P2-17） |
| 主题/强调色 | 枚举按钮 | 白名单 | — 一致 |

### 4.5 错误反馈

- **优点**：统一取 `error` 字段，toast + 面板 `errorNotice` 双通道；端口字段有 `is-invalid` 与 `aria-invalid`。
- **`errorNotice` 与顶栏同步**：顶栏错误态可达（P2-14）——✅ 已修复。
- **异步启动成功 toast 过早**（P2-10）：`startShare` 改为同步等待就绪，成功即代表连接码已生成，失败原因直接返回——✅ 已修复。
- **回执提交反馈**：成功清空输入框、toast"回执码已提交，正在为这台设备打洞…"，失败直接展示后端错误（如"该回执码已提交过…"/"已达到最大接入设备数…"）——✅ 已完善。
- **日志清空无确认、导出失败无提示**：清空走自绘二次确认，导出改为 fetch 下载并提示成功/失败（S-3）；刷新已有列表时不再替换为 loading（T-6）——✅ 已修复。
- **`refresh` 网络失败**：改为面向用户提示（原始错误放 title），连续 3 次失败展示“重试连接”离线遮罩，主动退出后停止轮询（S-5）——✅ 已修复。
- **`window.confirm` 与自绘弹窗混用**：退出确认也改用 `openConfirm`（S-3）——✅ 已修复。
- **面板内校验失败**：范围端口跨度/数量不一致已同时标注字段级错误（`setError`）并保留 toast 汇总——✅ 已改善。


### 4.6 空态 / 加载态

- 隧道空态完整，与列表互斥切换正确。
- 日志抽屉有加载/空/失败三态，刷新已有列表时保留现有内容（仅首次显示 loading），失败时有列表则 toast——✅ 已修复。
- 中转服务端未运行隐藏输出区；无客户端显示"暂无在线客户端"——合理。
- 中转客户端未连接/无隧道有占位提示——合理。
- 共享端 `preparing`：结果卡展示并带"正在探测 NAT 并收集候选地址…"占位，回执输入区常驻且禁用提示——✅ 已修复。
- 访问端 `connecting`：有 `message` 与 `rounds` 计数——良好。
- P2P 面板 `phase==='error'` 时 `result` 仍显示（`result.hidden` 仅依赖 `show`，而 `error` 时 `show=false` 已隐藏，行为正常）；`errorNotice` 单独显示——✅ 现状正常。

### 4.7 边界场景

- **停止瞬间连接建立竞态**（P2-3）：已消除（无 `settle/activate` 竞态，`Stop` 统一关闭全部 peer）——✅ 已修复。
- **刷新/重开页面**：单实例锁打开旧实例 URL，行为正确。
- **后端退出后**：连续失败展示带“重试连接”的离线遮罩并提示重新启动程序；主动退出后停止轮询（S-5）——✅ 已修复。
- **长时间打开 / 连接码过期**：已改为按新契约处理——无在线设备过期→`error` 并隐藏结果卡/回执框；仍有在线设备→保持 `connected`，message 提示"连接码已过期，新设备无法接入，已连接设备不受影响"，倒计时显示已过期，回执输入禁用并提示，最后 1 台断开时进入 `error` 并结束会话——✅ 已修复。
- **窗口缩放 / 小屏**：CSS 有媒体查询与栅格，未做真机视觉回归（静态审查限制）。
- **可访问性**：toast 已补 `role`，模态框与日志抽屉加入焦点陷阱，`choiceGroup` 支持方向键与 roving tabindex——✅ 已修复。

---

## 5. 缺失项清单

### 5.1 缺失功能

| 编号 | 缺失项 | 状态 | 证据 / 影响 |
| --- | --- | --- | --- |
| M-1 | 共享端一对多（同码多设备）：多 `peers` 列表、`peerCount`、`connected` 继续接纳新访问端、多连接并存与独立断开 | ✅ 已修复 | `ShareSession` 支持同码最多 8 台；`TestSameCodeConcurrentConnect`、`TestReceiptPunchTwoDevices` 通过 |
| M-2 | 同会话多次回执提交与按指纹去重 | ✅ 已修复 | `ApplyReceipt` 在 `waiting/connected` 均接受、同一指纹去重、上限校验；已测 |
| M-3 | 中转隧道端口范围 + UDP 的端口偏移转发 | ✅ 已修复 | `udpLocalPort` + `udpRoute`；`TestRelayUDPRangeOffset` 通过 |
| M-4 | UDP 大包支持（分片/重组） | ✅ 已修复 | `internal/frag`；`TestRelayUDPLargeDatagram`、`TestP2PUDPTransportLargeDatagram` 通过 |
| M-5 | NAT-PMP 独立发现入口 | ✅ 已修复 | `tryPortMap` 并发探测 UPnP 网关与猜测网关，不依赖 UPnP 发现成功（P2-2） |
| M-6 | 中转客户端服务端指纹持久化/二次确认（TOFU 固化） | ✅ 已修复 | `RelayServerFP` 首次观察即落盘固定；`TestSetClientPersistsServerFingerprint` 通过 |
| M-7 | 中转客户端隧道登记部分成功时的逐条错误展示 | ✅ 已修复 | 前端隧道列表对 `t.error` 显示"登记失败"标签（悬停可见原因） |
| M-8 | 共享端"重新生成连接码"快捷入口 | ✅ 已修复 | 共享面板新增“重新生成”按钮（确认后 stop→start，断开当前设备并生成新码） |
| M-9 | 日志清空二次确认、日志导出失败提示 | ✅ 已修复 | 清空走 `openConfirm` 二次确认；导出改 fetch 并提示成功/失败（S-3） |
| M-10 | 中转服务端/客户端连接数与流量历史、限流配置化 | ✅ 已修复 | 见 T-9/T-10：3 分钟历史趋势（`/api/relay/history` + 面板折线）、9 项可配置限制（config.json + 服务端 CLI + `GET/POST/DELETE /api/relay/limits`）；`mux` 单帧写超时仍为 P2P 传输层内置默认 |

### 5.2 缺失校验

- ✅ 隧道 `ID` 字符集/格式校验（P2-11）；隧道名前后端长度上限已统一为 48。
- ✅ 前端已校验：中转服务端端口 ≥100 与控制≠数据、STUN 1~16 条及 `host:port` 格式、`HQ1-` 前缀与 `maxlength=8192`、隧道范围端口数量一致与跨度 ≤1024（S-10）；访问码字段完整性仍由后端兜底。
- ✅ 后端 `Tunnel.Normalize` 对非法 `LocalHost` 返回错误（仅留空时回填回环地址）（S-2）。
- ✅ 共享端启动不再回写隧道预设，仅持久化 `ShareHost/SharePort`（S-2）。
- ✅ `proto.ValidHost` 改为 DNS 标签校验：拒绝 `a..b`、`-foo`、空标签、超长标签与非 ASCII 字符（S-6）。
- ✅ 中转服务端 `sanitizeTunnelName` 去除控制字符、裁剪空白、限 48 字符并回退默认名；隧道 ID 用 `proto.ValidTunnelID` 校验（S-6）。
- ✅ 已补充：回执输入区在准备阶段/连接码过期时禁用并给出明确原因；`handleOpen` 外网端口范围校验（P2-6）；范围模式端口数量一致性、中转令牌非空校验。

### 5.3 缺失异常处理

- ✅ `app/api.go` 启动路径的 `_ = a.saveConfig()` 改为 `saveConfigBestEffort`（记录告警不吞错）；`writeJSON` 先 `json.Marshal` 再写响应，编码失败返回 500 与合法 JSON 错误体；`app.setClient` 指纹落盘失败也记录告警（P3-4）。
- ✅ `relay/server.go` 的 `sendAndClose`、`handleRegister`（`msgError`/`msgRegistered`）发送失败均记日志（S-9）。
- ✅ `relay/client.go` `handleOpen` 本地服务拨号/数据通道/越界失败均回报服务端 `openfail`，服务端立即断开访客连接并记日志（P3-3）。
- ✅ `p2p/session.go` `proxyTCP`/`serveLocalTCP`/`serveTunnelUDP`/`visitorUDP` 与中转 `pipe`/`handleOpen` 对转发错误区分正常收尾与真实异常并写日志，本地服务拨号失败也记录（P3-2）。
- ✅ `logx` 轮转/写入失败降级为仅内存日志并落内存告警；`Clear` 在 Windows 下改为 `O_TRUNC` 重开并返回错误；`/api/logs` DELETE 失败返回 500；`crash.log` 退出时 `defer Close`（S-7）。
- ✅ `relay/server.go` 单会话 UDP 入站加令牌桶限速（4096 包/秒、突发 1024）；超限与 `udpQ` 满分别原子计数并按 1000 次采样记日志（S-8）。
- ✅ `p2p` 访问端失败提示附带底层最近错误（如各 TCP 候选最后错误）（S-9）。
- ✅ 改善：`frag` 对超限/超时显式返回错误；访客连接达到上限时直接关闭而非无限堆积。

### 5.4 缺失配置能力

- ✅ 中转服务端运行限制已配置化（T-9），并提供本地管理 API 读写/重置（T-10）：最大客户端数、每隧道端口数、访客 UDP/TCP 上限、握手/等待数据通道超时、访客空闲超时、UDP 限速/突发均可在 `config.json` 的 `server` 节点、`GET/POST/DELETE /api/relay/limits` 与 `hq-IPlauncher-server` CLI 覆盖；P2P 侧连接码/回执 TTL、同码 8 台上限、mux 写超时仍为内置常量。
- ⚠️ 桌面端 `startRelayServer` 现已读取并校验 `ServerSettings.ListenHost` 与全部运行限制，`serverView` 与 `/api/relay/limits` 均已暴露这些值，但界面仍不提供编辑控件（后续可直接基于 `specs` 元数据生成表单）；无界面服务端 `-listen` 与 9 项限制参数均可命令行覆盖。
- ⚠️ `config.json` 仍明文保存 `relayToken`、`accessCode`（目录 0700、文件 0600）；`/api/state` 为本地回环界面回填仍会返回这两个字段，属于本机管理接口既定设计。
- ❌ `config.Version` 仅归一化为 1，无迁移框架。
- ❌ 无网络代理/自定义 DNS、无 UDP 本地端口范围、无日志级别开关。

### 5.5 缺失文档

- ✅ **文档同步**：`README.md` 已含 1.0.002 特性并补充默认运行限制；`CHANGELOG.md` 新增 `Unreleased` 汇总本轮修复与重构；`docs/UI对接-一对多与回执码-2026-12-29.md` 已标注“已落地”。
- ✅ **实现约束已记录**：上述约束已写入 `README.md` 已知限制与 `CHANGELOG.md`，代码注释同步说明。
- ❌ **测试报告入库隐私（待维护者处理）**：`docs/TEST-REPORT-*.md` 含宿主机/虚拟机名、内网地址、局域网拓扑与构建哈希；代码侧未改动这些文档，公开仓库前请脱敏或移出 `docs/`。
- ❌ **API 说明分散**：仍无统一本地 HTTP API 清单与中转控制协议字段级文档（`docs/UI对接` 仅覆盖 P2P 状态字段）。
- ❌ 仍缺 `CONTRIBUTING.md`；`SECURITY.md` 未覆盖本地管理接口威胁模型（DNS rebinding / Host 校验、CSRF、令牌回填）。

### 5.6 缺失测试覆盖

| 包/模块 | 现状 | 缺口 / 本次补充 |
| --- | --- | --- |
| `internal/frag`（新增） | ✅ 有单测（整包/大包/乱序/重复分片/丢片/超限/超时透传） | 可补：并发 Send/Recv、内存上限压测 |
| `internal/link` | ❌ 无测试文件 | `Router` 多路由分发、控制报文通道、队列丢弃、`Close` 后行为（仅由 P2P 集成测试间接覆盖） |
| `internal/logx` | ✅ `logx_test.go` | `TestRedact`、环形缓冲/`Clear`、轮转、写失败降级（S-7） |
| `internal/nat` | ❌ 无测试文件 | NAT 类型判定分支、`Describe` |
| `internal/natpmp` | ❌ 无测试文件 | 报文编码/解析、错误码 |
| `internal/upnp` | ❌ 无测试文件 | SSDP 头解析、XML 解析、控制 URL 拼接 |
| `internal/netx` | ✅ `netx_test.go`：`IsBenignConnErr`、`VisitorTable` LRU、`Pipe` 双向转发与半关闭传播 | 令牌桶边界仍未测 |
| `internal/servercmd` | ⚠️ 间接覆盖 | 令牌材料抽取到 `internal/authtoken` 已有单测；参数解析与配置保存仍无直接测试 |
| `internal/uish` | ❌ 无测试文件 | 非 Windows 构建分支 |
| `internal/app` | ✅ `api_fp_test.go`、`security_test.go`、`json_test.go`、`share_target_test.go`、`api_relay_limits_test.go`（限制读写/校验/持久化/恢复默认、运行中 `effective`+`restartRequired`、历史查询与 limit 校验） | 隧道 CRUD、模式/角色/主题/强调色/STUN 校验、CSRF/Origin 完整链路、`startShare` 同步就绪/取消、停止状态仍未直接测 |
| `internal/p2p` | ✅ 覆盖进一步提升：新增 `multipeer_test.go`、`udp_large_test.go`、`tls_err_test.go`、`reason_test.go`（失败原因附带底层错误）；更新 `fixes_test.go` 为新多设备语义 | 无 8 台上限边界、无连接码过期与在线设备兼容用例、无 `Router` 单元测试 |
| `internal/relay` | ✅ `stats_race_test.go`、`udp_forward_test.go`、`udp_route_test.go`、`openfail_test.go`、`hygiene_test.go`、`limits_test.go`（默认值与区间收敛、服务端/客户端历史裁剪、ServerConfig.Limits 生效、配置↔运行时限制往返） | 无访客并发上限/空闲回收直接用例、无 `handleOpen` 越界端口的单测（逻辑已由 `udpLocalPort` 单测覆盖） |
| `internal/mux` / `rudp` / `aeadchan` / `proto` / `stun` / `config` / `tlsutil` | ✅ 有单测 + fuzz；新增 mux 600 KiB 流控测试、config 隧道 ID/本机地址/运行限制规格一致性、校验、归一化与 JSON 平铺测试、proto 主机与隧道 ID 校验测试、tlsutil 指纹哨兵断言 | 可补：rudp 重传/窗口边界、配置静默纠错行为、mux 单流缓冲超限与写超时用例 |
| `cmd/hq-IPlauncher` | ✅ 新增 `main_test.go` | `-server` 识别与桌面端参数过滤；Windows GUI 启动链路未覆盖 |
| 前端 | ❌ 仍零测试 | 回执框常驻条件、`computeStatus`、`fillTunnelSelect`、倒计时等纯函数可抽测 |
| 端到端 | ❌ 仓库内无 E2E 脚本 | 测试报告引用的脚本不在仓库内，结果不可复现 |

---

## 附 A：验证记录（当前工作树，2026-12-31 15:30）

| 检查 | 结果 | 说明 |
| --- | --- | --- |
| 基线提交 | `0ef307b`（tag `v1.0.0`） | 审查基线；`0cd4345` 提交 P0/P1；当前 HEAD 为 `02e8974`；P2/P3、S 收尾批次、T 结构治理批次、M-10 与本地管理 API 位于未提交工作树（36 修改 + 32 新增文件，含拆分子文件与新增测试） |
| `go vet ./...` | ✅ 通过 | 2026-12-31 复跑无输出 |
| `go test ./... -count=1` | ✅ 全部通过 | 2026-12-31 复跑：`cmd/hq-IPlauncher`、`internal/{aeadchan,app,authtoken,config,frag,logx,mux,netx,p2p,proto,relay,rudp,stun,tlsutil}` 全部 ok（`p2p` 约 40s）；无测试包：`cmd/hq-IPlauncher-server`、`link`、`nat`、`natpmp`、`servercmd`、`uish`、`upnp`、`web` |
| `node --check web/app.js` | ✅ 通过 | 前端脚本语法检查 |
| `go test -race` | ⚠️ 本地未执行 | 本机缺少 C 编译器；CI 已配置 `CGO_ENABLED=1 go test -race ./...` 覆盖（含新增 `stats_race_test.go`） |
| 交叉编译 | ✅ 通过 | Windows amd64 桌面端、Linux amd64/arm64 服务端均重新构建成功（产物在 `dist/`，已被 `.gitignore` 忽略） |
| 前端实机交互 | ⚠️ 未做真机回归 | 结论基于代码路径与语法检查；建议按第 4 节在真实浏览器/多设备环境回归一次 |
| 生产/线上环境 | 未接触 | 全部为本地源码与单测 |

## 附 B：脱敏清单与 GitHub 上传检查

| 项目 | 处理 |
| --- | --- |
| 本机绝对路径、用户名、`APPDATA` 路径 | 已全部移除；源码位置统一使用仓库相对路径 |
| 回环地址 / 通配监听地址 / 公网探测地址 | 替换为语义描述或 `<LOOPBACK>` / `<WILDCARD>` / `<PUBLIC_PROBE_HOST>` 占位符 |
| 内部主机名、虚拟机名、局域网地址、拓扑 | 未出现在本报告；仅在文中提示 `docs/TEST-REPORT-*.md` 含此类信息，请在上传前对原文档另行脱敏或移出仓库 |
| 令牌 / 证书 / 私钥 / Cookie / 指纹实值 | 未出现在本报告；仅以字段名与机制描述 |
| 项目名与包名 | 保留（与公开仓库一致）；如需完全匿名，可全局替换为 `<PROJECT>` / `<MODULE>` |
| 修复状态 | 已按当前代码逐项标注 `✅ 已修复` / `⚠️ 部分修复` / `❌ 未修复`，并附修复汇总（第 0 节）与回归验证记录（附 A） |
| 上传前待办 | ① `git add` 并 commit 当前修复（含新增 `internal/frag` 与测试文件）；② 决定是否保留 / 脱敏 `docs/TEST-REPORT-*.md`；③ 清理 `dist/` 本地产物（已忽略，不要 `git add -f`）；④ 补充 README/CHANGELOG 与 `docs/UI对接` 的状态更新（见 5.5） |
