# Code Review Report — hq-IPlauncher（全量代码审查 ）

> **脱敏说明**：本报告用于公开上传。所有本机绝对路径、用户名、内部主机名、内网/公网 IP、令牌与证书内容均已移除或替换为占位符（`<LOOPBACK>`、`<WILDCARD>`、`<PUBLIC_PROBE_HOST>` 等）；源码位置统一使用仓库相对路径；行号以审查基线提交 `0ef307b` 为准，已修复项因重构可能产生少量行号偏移。项目名称保留（与公开仓库名一致），如需完全匿名可全局替换为 `<PROJECT>`。

- **审查对象**：`hq-IPlauncher`（Go 1.24，零第三方依赖；桌面端 + 无界面中转服务端 + 原生前端）
- **审查基线**：`main` 分支 `0ef307b`（tag `v1.0.0`），全量代码审查（非增量 diff）
- **审查时间**：2026-12-30 18:50（基线）
- **状态更新时间**：2026-12-30 21:25（当前工作树，含 P0/P1 修复）
- **审查方式**：只读静态审查全部 Go 源码与前端资源，本地执行 `go vet`、`go test`、`node --check`；未接触任何真实生产数据
- **需求基线**：`README.md`、`docs/DESIGN.md`、`docs/UI对接-一对多与回执码-2026-12-29.md`
- **状态图例**：`✅ 已修复`（当前工作树已验证）｜`⚠️ 部分修复`｜`❌ 未修复`｜`—`（仅提示/建议类）

## 结论摘要

- **审查基线**：存在 1 个可致中转服务端进程崩溃的并发缺陷、前后端"一对多/多回执"契约不一致、停止状态回弹、UDP 大包静默丢弃等功能性缺陷，**当时不建议直接发布**。
- **当前工作树**：**P0 1/1 已修复，P1 6/6 已修复**；P2 中 2 项随修复闭环、1 项部分修复，其余 14 项仍未修复；P3 6 项均未修复。核心链路（P2P 多设备/多回执/大包 UDP、中转 UDP 转发、TOFU 指纹固定、停止状态机）已达到可发布候选质量，残余项均为非阻断加固与体验优化。
- **当前验证**：`go vet ./...` 通过；`go test ./... -count=1` 全部通过；`node --check web/app.js` 通过；`go test -race` 因本地缺少 C 编译器未执行（CI 的 `-race` 步骤覆盖）。
- **上传提醒**：本次修复仍在**未提交工作树**中（11 个修改文件 + 新增 `internal/frag` 包及 7 个测试/文件），上传前请先 commit；`docs/TEST-REPORT-*.md` 含内部主机名/网络拓扑，公开前请另行脱敏或移出仓库。

## 评分（基于代码质量，不含商业判断）

| 维度   | 基线评分 | 当前评分 | 说明                                                                                         |
| ---- | ---- | ---- | ------------------------------------------------------------------------------------------ |
| 正确性  | 6/10 | 8/10 | 多设备/多回执、停止状态、端口范围 UDP 偏移、大包 UDP 已闭环；残余 Host 校验、mux 流控等边界问题                                 |
| 安全性  | 7/10 | 8/10 | TLS 1.3 双向认证 + TOFU 指纹已真正落盘固定；`/api/state` 缺 Host 校验、明文令牌、日志脱敏正则仍待加固                       |
| 可靠性  | 6/10 | 8/10 | 统计推送并发 map 崩溃已修复；访客 TCP 已加并发上限与空闲超时；mux 写超时/流控仍在                                           |
| 可维护性 | 6/10 | 6/10 | 新增 `frag` 包与 `link.Router` 职责清晰，但热点文件更大（`share.go` 750 行、`relay/server.go` 1322 行），重复实现未清理 |
| 测试   | 6/10 | 7/10 | 新增 7 组回归用例（含 P0 并发、多设备/多回执、大包分片、范围 UDP、TOFU）；前端、`link/logx/nat/...` 仍零测试                   |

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
| P2-1  | `internal/mux/mux.go:102-120, 337-347, 375-424`                   | 健壮性 / 流控  | `writeFrame` 持 `wmu` 直接写底层连接且无写超时，对端停滞可阻塞全部流；接收端 `push` 超 `maxStreamBuf` 触发 `dispatch` 关闭整条连接；发送窗口未计入在途字节                                    | P2P 隧道全部 TCP/UDP 流量    | P2  | ❌ 未修复                                                                                                                    |
| P2-2  | `internal/p2p/gather.go:87-126`                                   | 功能近似不可达   | NAT-PMP 回退网关只取自 UPnP 发现结果，`upnp.Discover` 失败时 `gateway==""` 直接返回，纯 NAT-PMP 网络永远走不到回退                                                         | P2P 端口映射成功率            | P2  | ❌ 未修复                                                                                                                    |
| P2-3  | `internal/p2p/share.go:212-219, 223-238, 557-575`                 | 竞态 / 资源泄漏 | 旧 `Stop`/`settle` 的 `select` 随机就绪导致停止后隧道仍存活、协程泄漏                                                                                             | 极小时间窗内的连接/停止竞态         | P2  | ✅ 已修复（随 P1-1 重构移除 `settle/activate`；`reservePeer/addPeer` 均在 `s.mu` 下检查 `stopped/expired`，`Stop` 关闭全部 peer 的 `mc/tc/lm`） |
| P2-4  | `internal/app/api.go:47-76`；`internal/app/app.go:95-104, 308-317` | 安全        | 本地管理服务不校验 `Host` 头（仅校验非 GET 的 `Origin`），`GET /api/state` 无 CSRF，理论上面向 DNS rebinding 暴露明文令牌；`State` 仍返回明文 `relayToken/accessCode/serverToken` | 本机管理界面                 | P2  | ❌ 未修复                                                                                                                    |
| P2-5  | `internal/logx/logx.go:38-43`                                     | 安全（脱敏不完整） | `Redact` 正则只匹配 `key=value`，对 JSON 形态（键与冒号间带引号）和 URL query 不生效                                                                                | 日志导出/日志文件              | P2  | ❌ 未修复                                                                                                                    |
| P2-6  | `internal/relay/client.go:563-566`                                | 安全加固      | `handleOpen` 未校验 `m.Port <= remoteEnd`，被控服务端可让客户端连接范围外本机端口                                                                                   | 中转客户端本机服务边界            | P2  | ✅ 已修复（改用 `udpLocalPort` 做范围与端口边界校验）                                                                                      |
| P2-7  | `internal/relay/server.go:769-802, 833-840`                       | 数据一致性     | `s.tunnels` 以客户端提交的 `spec.ID` 为全局键，跨会话不隔离；默认 ID 重复时相互覆盖/误删                                                                                   | 多客户端共用服务端且默认 ID 重复时    | P2  | ❌ 未修复                                                                                                                    |
| P2-8  | `internal/relay/server.go:1055-1061, 1115-1125`                   | 安全        | 服务端 UDP 入口凭 `sessionID` 处理包并无条件更新 `sess.udpAddr`，`sessionID` 泄露可被伪造源地址"劫持"回程地址（AEAD 保护下不致泄密）                                                 | 中转 UDP 数据面             | P2  | ❌ 未修复                                                                                                                    |
| P2-9  | `internal/aeadchan/aeadchan.go:185-195`                           | 并发        | `Send` 锁内自增 seq、锁外加密发送，多协程并发时后分配的 seq 可能先发出，超出 64 位防重放窗口会丢包                                                                                  | 中转 UDP 高并发             | P2  | ❌ 未修复                                                                                                                    |
| P2-10 | `internal/app/api.go:504-594`（`startShare`）与 `web/app.js:960-962` | 交互反馈      | `startShare` 异步准备却立即返回成功，前端可能先弹"连接码已生成"再显示失败                                                                                                 | 共享端启动反馈                | P2  | ⚠️ 部分修复（准备阶段取消已收敛为 `stopped`；成功 toast 时机未调整）                                                                             |
| P2-11 | `internal/app/api.go:219-238`；`internal/config/config.go:390-399` | 校验        | 隧道自定 `ID` 只校验长度 ≤32，未限制字符集与保留前缀，可写入任意字符串                                                                                                     | 配置数据与 UI 展示            | P2  | ❌ 未修复                                                                                                                    |
| P2-12 | `internal/relay/server.go:362-384`                                | 可用性       | `detectPublicIP` 回退硬编码外连公共 DNS 探测地址，受限网络不可达时返回回环地址并下发给客户端展示                                                                                  | 中转服务端未显式配置公网 IP 时      | P2  | ❌ 未修复                                                                                                                    |
| P2-13 | `cmd/hq-IPlauncher/main.go:26-38`                                 | 边界        | `-server` 模式把参数去掉 `-server` 后重放给独立 `FlagSet`，同时带桌面端参数（如 `-no-open`）会解析失败                                                                     | 单文件桌面端以 `-server` 方式运行 | P2  | ❌ 未修复                                                                                                                    |
| P2-14 | `web/app.js:598-609`                                              | 交互状态      | `computeStatus` 在 `activeMode` 为空时提前返回 idle/connecting，`errorOf` 分支不可达，顶栏"出错"态实际永不出现                                                         | 状态栏                    | P2  | ❌ 未修复                                                                                                                    |
| P2-15 | `web/app.js:1338-1405, 1542-1562, 2353-2355`                      | 前端性能 / 交互 | 1 秒轮询下中转服务端列表、中转客户端隧道列表每次 `replaceChildren` 全量重建，存在闪烁与点击丢失风险                                                                                 | 中转模式面板                 | P2  | ❌ 未修复                                                                                                                    |
| P2-16 | `web/app.js:650, 2217-2224`                                       | 交互持久化     | 中转模式"服务端/客户端"角色只存内存，刷新后按 P2P 角色回退，上次选择丢失                                                                                                     | 中转模式角色切换               | P2  | ❌ 未修复                                                                                                                    |
| P2-17 | `web/app.js:1152-1155`                                            | 校验        | 访问端连接码前端仅校验非空 + 长度 ≥6；隧道名前端上限 40 而后端截断 48                                                                                                    | 表单校验体验                 | P2  | ❌ 未修复                                                                                                                    |

### P3（建议）

| 编号   | 位置                                                                     | 问题类型 | 问题描述                                                                          | 优先级 | 状态    |
| ---- | ---------------------------------------------------------------------- | ---- | ----------------------------------------------------------------------------- | --- | ----- |
| P3-1 | `internal/p2p/access.go:374-377`                                       | 健壮性  | 用 `strings.Contains(err.Error(), "指纹")` 识别 TLS pin 失败，依赖中文文案                  | P3  | ❌ 未修复 |
| P3-2 | `internal/relay/server.go:982-1000`；`internal/p2p/session.go:105-127`  | 可观测性 | 隧道代理 `io.Copy` 错误全部丢弃；`proxyTCP` 本地服务连不上直接返回且无日志                              | P3  | ❌ 未修复 |
| P3-3 | `internal/relay/client.go:558-594`                                     | 可观测性 | `handleOpen` 本地服务拨号失败不回报服务端，服务端 pending 等 12 秒超时                              | P3  | ❌ 未修复 |
| P3-4 | `internal/app/api.go:545, 624, 720, 816`；`internal/app/app.go:257-265` | 异常处理 | 多处 `_ = a.saveConfig()` 吞掉持久化失败；`writeJSON` 忽略编码错误（本次 `setClient` 新增落盘同样忽略错误） | P3  | ❌ 未修复 |
| P3-5 | `web/index.html:200` 与 `internal/config/config.go:22`                  | 可维护性 | 版本号在静态 HTML 与 Go 常量两处硬编码                                                      | P3  | ❌ 未修复 |
| P3-6 | `internal/p2p/access.go:500-599`                                       | 可读性  | `tryUDP` 阶段一/阶段二存在几乎相同的读包-校验-握手循环                                             | P3  | ❌ 未修复 |

---

## 2. 代码是否臃肿：结论与依据

**结论：整体仍为"中等偏臃肿"，属于"热点文件过大 + 重复实现 + 职责混杂"型，而非"过度设计/依赖冗余"型。** 零第三方依赖的优点保持；本次修复新增 `internal/frag`（211 行）与 `link.Router`，让 P2P/中转核心能力更完整，但 `share.go`、`relay/server.go` 进一步变大，重复实现与职责划分尚未治理。


### 量化基线（审查时 → 当前工作树）

| 统计项 | 基线（0ef307b） | 当前工作树 |
| --- | --- | --- |
| Go 生产代码 | 10,451 行 | 11,135 行（新增 `frag` 211 行；`share.go` 576→750） |
| Go 测试代码 | 2,482 行 / 9 个包 | 3,390 行 / 10 个包（新增 `frag` 测试及 7 个回归测试文件） |
| 最大生产文件 | `relay/server.go` 1,271（48 函数）、`relay/client.go` 799（24）、`app/api.go` 886（27）、`p2p/access.go` 768（20）、`p2p/share.go` 576（17） | `relay/server.go` 1,322（50）、`app/api.go` 897（27）、`relay/client.go` 840（27）、`p2p/access.go` 789（21）、`p2p/share.go` 750（24） |
| 前端 | `app.js` 2,363 行单 IIFE（75 函数）、`app.css` 2,702 行、`index.html` 251 行 | `app.js` 2,379 行、CSS/HTML 不变 |
| 前端超长函数 | `buildSharePanel` 262 行、`openTunnelModal` 256 行、`buildRelayServerPanel` 235 行、`buildAccessPanel` 168 行、`buildRelayClientPanel` 134 行 | 基本不变（`buildSharePanel` 略增） |
| 重复选择器 / 未用样式类 | 17 组重复选择器；≥10 个未用样式类 | 未清理 |

### 逐项判定

**① 重复实现（仍明显）**
- 令牌材料生成逻辑整段复制：`app/app.go:155-175, 347-372` 与 `servercmd/servercmd.go:199-252`（`randomToken/randomBytes/hmacSHA/tokenMaterial*`）几乎逐行相同——❌ 未治理。
- `randRead` 在 `p2p/types.go` 与 `relay/client.go` 各定义一次，后者仍无调用者——❌ 未治理。
- "访客来源→ID 映射 + LRU 淘汰 + 双向 UDP 转发"仍有 4 份实现：`p2p/session.go`（`serveTunnelUDP`、`visitorUDP`）、`relay/server.go`（`visitorID`）、`relay/client.go`（`udpLoop`）——❌ 未治理。
- 双向 `io.Copy + CloseWrite` 管道仍有 3 份（`p2p/session.go`、`relay/client.go`、`relay/server.go`）——❌ 未治理。
- 默认 STUN 列表通过 `config.Default()` 重复构造——❌ 未治理。
- 前端保存按钮 loading→恢复序列在 4 处手写重复；齿轮 SVG 在 `index.html` 与 `app.js` 双份——❌ 未治理。
- ✅ 已消除：共享端"单连接 `settle`/`activate`"与 `AccessSession/ShareSession` 中部分重复的隧道启动代码已收口到 `servePeer`。

**② 职责混乱（仍明显）**
- `app/api.go`（897 行）仍同时承担 HTTP 路由、CSRF/安全头、解码校验、业务编排（`startShare/startAccess/startRelayClient/startRelayServer`）与状态复位；`app.go` 叠配置持久化与状态快照——❌ 未治理。
- `relay/server.go`（1,322 行）仍一人承担 TLS 监听、令牌认证、IP 限速、会话注册、端口绑定/回滚、TCP 访客转发、UDP 中继、统计、状态——❌ 未治理。
- `p2p/share.go`（750 行）经一次多设备重构后进一步集中：多设备状态机、回执管理、TCP/UDP 握手、过期策略、转发循环全在一文件，建议下一步拆分 `share_session.go` / `share_handshake.go` / `share_receipt.go`。
- `p2p/session.go` 仍混杂 TCP/UDP 代理、访客表与两种 datagram 适配器；`p2p/access.go` 仍硬编码展示层中文失败文案——❌ 未治理。
- `web/app.js` 仍为单文件单 IIFE，无模块边界——❌ 未治理。

**③ 过度封装（局部有，但非主因）**
- `proto.EncodeSecret` 上再包吞错的 `mustEncode`；`config` 暴露十个入口且 `Load/LogPath` 仍无调用方；`setStatus/logf/logError` 多份复制——❌ 未治理。
- 正面例子：`datagramIO`、`netx.PacketEndpoint`、`mux.Stream`、新增 `frag.Transport` 都是必要抽象，不属过度设计。

**④ 复杂度过高（少数函数）**
- `tryUDP` 双循环重复、`acceptUDP`、`applyReceipt`（本次扩展为多回执校验）、`startRelayServer` 双分支重复复位——❌ 未治理/略有上升。
- `addTunnel` 持全局 `s.mu` 做 `net.Listen` 并手工 rollback——❌ 未治理。
- 前端 `buildSharePanel` 仍 260+ 行单函数——❌ 未治理。

**⑤ 依赖冗余（无）**
- 零第三方依赖保持；`go.sum` 仍为 0 字节空文件。
- 自研传输栈（`rudp`+`mux`+`aeadchan`+`stun`+`natpmp`+`upnp`+`link`+本次新增 `frag`）约 2,300 行，维护面继续增加，需配套单测与文档。
- `dist/` 约 21 MB 构建产物留在工作目录（已被 `.gitignore` 忽略），公开上传前建议清理。

**拆分建议（按收益排序）**：① 拆 `p2p/share.go`（状态机/握手/回执/转发）与 `relay/server.go`；② 抽公共"访客 UDP 映射/双向管道/令牌材料"组件消除 2~4 份重复；③ 拆 `app/api.go` 编排层；④ 前端 `app.js` 按 `api/store/panels/modals/logs` 拆分；⑤ 清理未用导出与重复 CSS。

---

## 3. 死代码清单

> 判断依据：全仓库 `grep`（排除 `_test.go` 与包内自引用）后仅剩定义、无调用方；或字段在前后端契约中不存在。行号为当前工作树实测值。

### 3.1 未引用/未被调用的 Go 函数与方法

| 位置 | 符号 | 状态 | 判断依据 |
| --- | --- | --- | --- |
| `internal/app/app.go:443` | `itoa(n int)` | ❌ 未清理 | 仅定义，全仓库无调用 |
| `internal/config/config.go:178` | `Load()` | ❌ 未清理 | 调用方均使用 `LoadOrCreate` / `LoadFile` |
| `internal/config/config.go:127` | `LogPath()` | ❌ 未清理 | 仅定义，无调用 |
| `internal/nat/nat.go:68` | `publicIP(servers)` | ❌ 未清理 | 未导出且同包无调用；`nat.Detect` 未使用它 |
| `internal/nat/nat.go:245` | `Report.IsSymmetric()` | ❌ 未清理 | 仅定义，调用方直接比较 `Kind == NAT4` |
| `internal/nat/nat.go:266` | `ErrNoSTUN` | ❌ 未清理 | 导出变量无引用 |
| `internal/proto/validate.go:63` | `ValidateTunnel()` | ❌ 未清理 | 仅定义；实际走 `config.Tunnel.Normalize` |
| `internal/proto/code.go:192` | `Code.CandidateAddrs()` | ❌ 未清理 | 仅定义；`p2p` 用 `orderCandidates` 自行过滤 |
| `internal/aeadchan/aeadchan.go:218` | `NewSessionKeys()` | ❌ 未清理 | 仅定义；P2P 用 `sessionKeys`、中继用内联 `DeriveKey` |
| `internal/relay/client.go:194` | `Client.ServerFingerprint()` | ❌ 未清理 | 仅定义；P1-5 已改为通过状态回调落盘，该方法仍无调用方 |
| `internal/relay/client.go:505` | `randRead()` | ❌ 未清理 | 仅定义；`client.go` 内直接用 `rand.Read` |
| `internal/servercmd/servercmd.go:255` | `FormatAddr()` | ❌ 未清理 | 仅定义，无调用 |
| `internal/link/link.go:73` | `Mux.Peer()` | ❌ 未清理 | 全仓库无 `.Peer()` 调用 |
| `internal/link/link.go:83` | `Mux.Conn()` | ❌ 未清理 | 无调用 |
| `internal/link/link.go:237` | `Mux.LastRecv()` | ❌ 未清理 | 无调用（`lastRecv` 只写不读） |
| `internal/stun/stun.go:252` | `ParseResponse()` | ❌ 未清理 | 仅测试引用（导出注释已标注给测试使用） |
| `internal/logx/logx.go:41` | `Redact()` | — | 仅经 `logf` 调用，非死代码（核对项） |

### 3.2 无效分支 / 永不触发的代码路径

| 位置 | 内容 | 状态 | 判断依据 |
| --- | --- | --- | --- |
| `internal/p2p/share.go` 旧 214-216 | `if est == nil { return }` | ✅ 已消除 | 重构后不再存在 `result`/`established` 通道 |
| `internal/rudp/session.go:272-277` | 处理 `pktPING` 并回 ACK | ❌ 仍存在 | 全仓库无发送 `pktPING` 的代码，仅解析与处理分支 |
| `internal/rudp/session.go:270` | `pktFIN, pktRST` 分支中的 `pktRST` | ❌ 仍存在 | 无发送 `pktRST` 的代码 |
| `internal/p2p/share.go` 旧 288-299 | `receiptApplied` 二次校验对正常用户不可达 | ✅ 已消除 | 多回执按指纹去重后重复提交校验可达且已测 |

### 3.3 前后端契约中的死字段/死读取

| 位置 | 内容 | 状态 | 判断依据 |
| --- | --- | --- | --- |
| `web/app.js` 共享端"已连接设备"区（`p2p.peers/peerCount`） | 读取多设备字段 | ✅ 已修复 | 后端 `Status` 已新增 `peers`/`peerCount` 并实测；多设备卡片可正常渲染 |
| `internal/app/app.go` `State.Error` | 顶层 `error` 字段 | ❌ 仍存在 | 前端只读 `p2p.error/rs.error/rc.error`，未使用 `state.error` |
| `web/app.js:59` | `store.modalApi` | ❌ 仍存在 | 初始化为 `null`，全文件无赋值/读取 |

### 3.4 前端未使用的图标/样式/资源

| 位置 | 内容 | 状态 | 判断依据 |
| --- | --- | --- | --- |
| `web/app.js` `ICONS` 中 `gear`、`download`、`info`、`plus`、`refresh` | 图标常量 | ❌ 仍存在 | 调用点仅出现 `alert/check/close/copy/edit/eye/link/play/trash/stop`（含动态 `eyeOff/stop`） |
| `web/app.css`：`.btn-outline`、`.divider`、`.foot-hint`、`.kv-k`、`.kv-row`、`.kv-v`、`.req`、`.result-scroll`、`.span-2`、`.sr-only`、`.tag-success` | 样式类 | ❌ 仍存在 | 对 `app.js` + `index.html` 静态检索无匹配（`badge-*`、`toast-*` 动态拼接，不计） |
| `web/app.css` 17 组重复选择器（`.topbar`×3、`.drawer`×2、`.sas-digits`×2 等） | 冗余声明 | ❌ 仍存在 | 选择器频次统计（含 `@media` 内重复），后声明覆盖前者 |
| `web/index.html:34,44` `id="modeTabP2P"` / `id="modeTabRelay"` | DOM id | ❌ 仍存在 | JS 通过 `data-mode` 定位，未使用这两个 id |

### 3.5 未引用文件 / 资源 / 依赖 / 注释掉的代码

| 类别 | 结论 | 状态/依据 |
| --- | --- | --- |
| 未引用源文件 | 无孤立包 | ✅ 原有文件均被引用；新增 `internal/frag` 被 `p2p`、`relay` 引用，新测试文件均属各自包 |
| 注释掉的代码 | 未发现成段注释代码，无 `TODO/FIXME/HACK` | 仅 `web/app.js` 的 `HQ1-XXXX`/`HQ2-XXXX` 为输入框占位符（误命中） |
| 无用的测试辅助导出 | `stun.ParseResponse` | ❌ 仅测试引用 |
| 空文件 | `go.sum`（0 字节） | 零第三方依赖，可留可删 |
| 构建产物 | `dist/` 3 个二进制 + `sha256sums.txt`（约 21 MB） | 已被 `.gitignore` 忽略、未跟踪；公开上传前建议清理 |
| 过时/重复文档 | 两份多设备测试报告内容高度重叠；`docs/UI对接-一对多与回执码-2026-12-29.md` 仍写"后端将按此实现" | ⚠️ 部分处理：后端已按文档落地，文档措辞仍待更新；测试报告建议合并/脱敏 |
| 冗余依赖 | 无 | `go.mod` 仅 `module hqip` + `go 1.24` |

---

## 4. 界面交互逻辑审查

### 4.1 总体评价

UI 结构与视觉完成度高：动态文本统一走 `textContent`、ARIA 基础齐全、CSP 与 CSRF 配套、模态框处理了拖选误关、Escape 关闭、`refresh` 防重入、按钮 loading 防连点。修复后"共享端回执输入框常驻 + 多设备展示 + 停止状态收敛"已闭环；剩余问题集中在启动成功反馈时机（P2-10）、顶栏错误态不可达（P2-14）、轮询全量重绘（P2-15）与校验分层不一致（P2-17）。

### 4.2 页面流程

| 场景 | 现状（当前工作树） | 状态 | 评价 |
| --- | --- | --- | --- |
| 首次打开 | `store.data === null`，只渲染静态顶栏/空壳，首帧 `/api/state` 返回后 `render()`；空态默认 `hidden` 不闪烁 | — | 合理 |
| 模式切换 | 另一模式在运行提示"请先停止当前运行的模式"；成功清 `roleSig` 后 `refresh()` | — | 合理（前后端双写规则可接受） |
| 角色切换（P2P） | `POST /api/p2p/role` 持久化后重建面板；运行中拦截并 toast | — | 合理 |
| 角色切换（中转） | 仅改内存 `ui.relayRole`，刷新即丢（P2-16） | ❌ 未修复 | 缺陷 |
| 共享端启动 | 点"生成连接码"→HTTP 200 即 toast"连接码已生成"，但 NAT 探测 2~4 秒后 `p2p.code` 才出现（P2-10）；准备阶段回执输入区已常驻、按钮禁用并提示"正在准备连接码…" | ⚠️ 部分修复 | 成功 toast 仍早于实际就绪；准备阶段已有可见反馈 |
| 共享端停止 | 点"停止服务"→`stopAll`→`ShareSession.Stop` 置 `stopped` 并清空 `code/receipt/peers`；监控协程 `final` 同为 `stopped`，不再回弹旧连接码 | ✅ 已修复 | 符合预期 |
| 访问端连接 | 连接码+端口校验→同步建监听，失败立即 400→toast"正在连接对端…"→`connecting/await_receipt/connected` | — | 主流程合理 |
| 访问端断开 | 手动断开走 `markStopped`：状态 `stopped`、提示"已停止"、无红色错误；共享端侧同步移除该设备 | ✅ 已修复 | 符合预期 |
| 访问端回执阶段 | `phase==='await_receipt' && receipt` 才显示回执区，只读文本+复制按钮 | — | 合理 |
| 共享端回执阶段 | 回执输入区独立于结果卡：**P2P 共享启动后（含 `preparing`）常驻显示，关闭隧道后才隐藏**；`waiting/connected` 可连续提交多份（后端按指纹去重、上限 8 台）；准备阶段/过期时禁用按钮并提示原因 | ✅ 已修复 | 符合"启动即常驻、关闭隧道才消失"的要求 |
| 共享端"已连接设备" | 后端下发 `peers/peerCount`，前端逐台展示 6 位校验码、路径、对端地址；单设备兼容旧字段 | ✅ 已修复 | 多设备可核对 |
| 退出 | 原生 `window.confirm`→全屏"已退出"遮罩；轮询仍继续，`consoleHint` 可能叠加在遮罩底部 | — | 小瑕疵未修 |
| 日志抽屉 | 加载/刷新/导出/清空；清空无二次确认 | ❌ 未修复 | 不可逆操作缺确认 |

### 4.3 状态切换

- **顶栏状态 pill**：`computeStatus` 的 `error` 分支仍不可达（P2-14）——❌ 未修复。
- **停止/断开状态收敛**：共享端与访问端均不再出现"停止后变错误/回弹旧码"——✅ 已修复。
- **`runPrimary` 时序**：`refresh()` 命中 `store.refreshing` 时直接返回旧数据，按钮状态可能延迟一轮（≤1s）——❌ 未修（可优化为返回在途 Promise）。
- **`applyServerPrefs`**：主题/强调色 `pending` 机制避免轮询回滚，正确。
- **`syncRelayRole`**：中转角色在未手动触碰前按 P2P 角色映射（P2-16）——❌ 未修复。
- **`ensurePanel`**：切换 mode/role 丢弃未保存表单内容——❌ 未修复。
- **`updatePrimary`**：loading 中跳过更新，处理正确。

### 4.4 输入校验（前端 vs 后端）

| 字段 | 前端 | 后端 | 一致性评价 / 状态 |
| --- | --- | --- | --- |
| 端口（本机/控制/数据/隧道） | 非空、纯数字、1-65535 | `proto.ValidPort`；中转服务端额外要求 ≥100、控制≠数据、start≤end | ❌ 前端未校验 ≥100，依赖后端 toast |
| 端口范围 | 起止各自合法 + `end >= start` | 跨度 ≤1024、外网/内网端口数一致 | ❌ 数量一致性只弹 toast，未落字段级错误 |
| 隧道名 | `maxlength=40`、非空 | 默认"未命名隧道"，截断 48 | ❌ 上限不一致（40 vs 48） |
| 内网地址 | 非空则用，否则回填回环地址 | 非法 `ValidHost` **静默改为**回环地址 | ❌ 静默纠正风险 |
| 访问连接码 | 仅非空 + 长度 ≥6 | 完整 `HQ1-` 前缀/Base64/字段/有效期校验 | ❌ 前端校验过弱（P2-17） |
| 共享端口 + 隧道预设 | 选择隧道回填端口/协议，可手改 | `startShare` 回写隧道并强制 `single` | ❌ 副作用未提示 |
| 回执码输入区 | 准备阶段/过期禁用并提示；`waiting/connected` 可提交；空输入标红 | `waiting/connected` 接受；重复/满额/过期给出明确错误文案 | ✅ 已对齐（新增状态提示） |
| STUN 列表 | 无行数/格式校验 | 1~16 条 + `ValidAddr` | ❌ 前端应提示上限 16 |
| 中转服务端公网 IP | 不校验，留空允许 | `ValidHost` | — 合理 |
| 中转客户端令牌 | 不校验空 | 非空校验 | ❌ 反馈略绕 |
| 主题/强调色 | 枚举按钮 | 白名单 | — 一致 |

### 4.5 错误反馈

- **优点**：统一取 `error` 字段，toast + 面板 `errorNotice` 双通道；端口字段有 `is-invalid` 与 `aria-invalid`。
- **`errorNotice` 与顶栏不同步**（P2-14）——❌ 未修复。
- **异步启动成功 toast 过早**（P2-10）——⚠️ 部分修复（取消不再误报错误，成功时机未改）。
- **回执提交反馈**：成功清空输入框、toast"回执码已提交，正在为这台设备打洞…"，失败直接展示后端错误（如"该回执码已提交过…"/"已达到最大接入设备数…"）——✅ 已完善。
- **日志清空无确认、导出失败无提示**——❌ 未修复。
- **`refresh` 网络失败**：显示开发者向 `GET /api/state · <err>`，可能与"已退出"遮罩/日志抽屉重叠——❌ 未修复。
- **`window.confirm` 与自绘弹窗混用**——❌ 未修复。
- **面板内校验失败仅 toast**（端口范围/端口数不一致）——❌ 未修复。


### 4.6 空态 / 加载态

- 隧道空态完整，与列表互斥切换正确。
- 日志抽屉有加载/空/失败三态，但刷新时先清空替换为 loading 造成闪烁——❌ 未修复。
- 中转服务端未运行隐藏输出区；无客户端显示"暂无在线客户端"——合理。
- 中转客户端未连接/无隧道有占位提示——合理。
- 共享端 `preparing`：结果卡仍隐藏（无"正在探测 NAT/收集候选地址"文案），但回执输入区已常驻并显示"正在准备连接码…生成后即可粘贴访问端回执码。"——⚠️ 部分改善（P2-10 相关）。
- 访问端 `connecting`：有 `message` 与 `rounds` 计数——良好。
- P2P 面板 `phase==='error'` 时 `result` 仍显示（`result.hidden` 仅依赖 `show`，而 `error` 时 `show=false` 已隐藏，行为正常）；`errorNotice` 单独显示——✅ 现状正常。

### 4.7 边界场景

- **停止瞬间连接建立竞态**（P2-3）：已消除（无 `settle/activate` 竞态，`Stop` 统一关闭全部 peer）——✅ 已修复。
- **刷新/重开页面**：单实例锁打开旧实例 URL，行为正确。
- **后端退出后**：轮询持续失败显示 consoleHint，无"请重新启动程序"引导，遮罩后仍轮询——❌ 未修复。
- **长时间打开 / 连接码过期**：已改为按新契约处理——无在线设备过期→`error` 并隐藏结果卡/回执框；仍有在线设备→保持 `connected`，message 提示"连接码已过期，新设备无法接入，已连接设备不受影响"，倒计时显示已过期，回执输入禁用并提示，最后 1 台断开时进入 `error` 并结束会话——✅ 已修复。
- **窗口缩放 / 小屏**：CSS 有媒体查询与栅格，未做真机视觉回归（静态审查限制）。
- **可访问性**：模态框/日志抽屉无焦点陷阱、`choiceGroup` 不支持方向键、错误 toast 未用 `role="alert"`——❌ 未修复。

---

## 5. 缺失项清单

### 5.1 缺失功能

| 编号 | 缺失项 | 状态 | 证据 / 影响 |
| --- | --- | --- | --- |
| M-1 | 共享端一对多（同码多设备）：多 `peers` 列表、`peerCount`、`connected` 继续接纳新访问端、多连接并存与独立断开 | ✅ 已修复 | `ShareSession` 支持同码最多 8 台；`TestSameCodeConcurrentConnect`、`TestReceiptPunchTwoDevices` 通过 |
| M-2 | 同会话多次回执提交与按指纹去重 | ✅ 已修复 | `ApplyReceipt` 在 `waiting/connected` 均接受、同一指纹去重、上限校验；已测 |
| M-3 | 中转隧道端口范围 + UDP 的端口偏移转发 | ✅ 已修复 | `udpLocalPort` + `udpRoute`；`TestRelayUDPRangeOffset` 通过 |
| M-4 | UDP 大包支持（分片/重组） | ✅ 已修复 | `internal/frag`；`TestRelayUDPLargeDatagram`、`TestP2PUDPTransportLargeDatagram` 通过 |
| M-5 | NAT-PMP 独立发现入口 | ❌ 未修复 | 仍仅在 UPnP 已发现但映射失败时可能触发（P2-2） |
| M-6 | 中转客户端服务端指纹持久化/二次确认（TOFU 固化） | ✅ 已修复 | `RelayServerFP` 首次观察即落盘固定；`TestSetClientPersistsServerFingerprint` 通过 |
| M-7 | 中转客户端隧道登记部分成功时的逐条错误展示 | ❌ 未修复 | 后端 `views[].error` 已下发但前端隧道列表未展示 `t.error` |
| M-8 | 共享端"重新生成连接码"快捷入口 | ❌ 未修复 | 仍需先停止再启动 |
| M-9 | 日志清空二次确认、日志导出失败提示 | ❌ 未修复 | 见 4.5 |
| M-10 | 中转服务端/客户端连接数与流量历史、限流配置化 | ❌ 未修复 | 仅最近 3 秒快照；本次新增的 `maxVisitorTCP=512`、`visitorIdleTimeout=10min` 亦为硬编码常量 |

### 5.2 缺失校验

- ❌ 隧道 `ID` 字符集/格式校验（P2-11）；隧道名前后端长度上限统一（40 vs 48）。
- ❌ 前端未校验：中转服务端端口 ≥100、端口范围跨度 ≤1024、STUN 条数 ≤16、`HQ1-` 前缀与字符集、访问码长度上限 8192、连接码输入 `maxlength`。
- ❌ 后端 `Tunnel.Normalize` 对非法 `LocalHost` 静默改写为回环地址而非报错。
- ❌ 共享端修改端口会静默覆盖隧道预设，缺少确认。
- ❌ `proto.ValidHost` 对非 IP 字符串仅做字符黑名单，`a..b`、`-foo` 亦通过。
- ❌ 中转 `TunnelSpec.Name` 未做长度/控制字符清洗。
- ✅ 已补充：回执输入区在准备阶段/连接码过期时禁用并给出明确原因；`handleOpen` 外网端口范围校验（P2-6）。

### 5.3 缺失异常处理

- ❌ `app/api.go` 4 处 `_ = a.saveConfig()` 与 `writeJSON` 忽略编码错误（P3-4）；本次 `app.setClient` 落盘指纹处同样为忽略错误。
- ❌ `relay/server.go` 多处 `sendAndClose`/`sess.send` 错误被丢弃；`handleRegister` 发送 `msgError` 失败后客户端只看到"未收到隧道分配结果"。
- ❌ `relay/client.go` `handleOpen` 本地服务连接失败无回执（P3-3）。
- ❌ `p2p/session.go` `proxyTCP`/`serveLocalTCP`/`serveTunnelUDP` 对 `io.Copy`、`Write` 错误全部忽略且无日志（P3-2）。
- ❌ `logx` 写入/轮转与桌面端 `crash.log` 句柄未检查/关闭（仅进程退出回收）。
- ❌ `relay/server.go` `udpLoop` 对命中 `sessionID` 的包无速率限制，`udpQ` 满时静默丢弃无指标。
- ❌ `p2p` `tryTCP` 各候选失败只记日志，界面只看到笼统原因。
- ✅ 改善：`frag` 对超限/超时显式返回错误；访客连接达到上限时直接关闭而非无限堆积。

### 5.4 缺失配置能力

- ❌ 服务端参数（最大客户端数、每隧道最大端口数、访客并发上限、访客空闲超时、UDP 直连窗口、回执/连接码 TTL、限速阈值）全部为硬编码常量，无配置文件/CLI 覆盖。
- ❌ 桌面端 `ServerSettings.ListenHost` 存在于配置与 `ServerView` 但 UI 不展示；中转服务端 `-listen` 仅命令行可改。
- ⚠️ `config.json` 仍明文保存 `relayToken`、`accessCode`（目录 0700、文件 0600）；`RelayServerFP` 已启用不再闲置。
- ❌ `config.Version` 仅归一化为 1，无迁移框架。
- ❌ 无网络代理/自定义 DNS、无 UDP 本地端口范围、无日志级别开关。

### 5.5 缺失文档

- ❌ **文档与实现脱节**：`README.md`、`CHANGELOG.md` 未同步"一对多/多回执/回执框常驻（同码最多 8 台）"、UDP 分片、访客空闲超时等新行为；`docs/UI对接-一对多与回执码-2026-12-29.md` 仍停留在"后端将按下表实现"，实际已落地。
- ❌ **未记录的实现约束**：单连接码最多 8 台；回执按证书指纹去重且每设备仅接受一次；UDP 逻辑单包上限 65536 字节（≤64 分片，3 秒重组 TTL）；中转访客 TCP 并发上限 512、空闲超时 10 分钟；NAT-PMP 实际触发条件（P2-2）。
- ❌ **测试报告入库隐私**：`docs/TEST-REPORT-*.md` 含宿主机/虚拟机名、内网地址、局域网拓扑与构建哈希，属内部测试记录，公开仓库发布前应脱敏或移出 `docs/`（本报告未转述其中任何敏感值）。
- ❌ **API 说明分散**：管理接口仅在 `docs/DESIGN.md` 零散提及，无统一本地 HTTP API 清单（路径/方法/请求体/错误码/CSRF）；中转控制协议 `message` 多态字段无字段级文档。
- ❌ 缺 `CONTRIBUTING.md`、代码风格/提交规范；`SECURITY.md` 未覆盖本地管理接口威胁模型（DNS rebinding / Host 校验）。

### 5.6 缺失测试覆盖

| 包/模块 | 现状 | 缺口 / 本次补充 |
| --- | --- | --- |
| `internal/frag`（新增） | ✅ 有单测（整包/大包/乱序/重复分片/丢片/超限/超时透传） | 可补：并发 Send/Recv、内存上限压测 |
| `internal/link` | ❌ 无测试文件 | `Router` 多路由分发、控制报文通道、队列丢弃、`Close` 后行为（本次新增 `Router` 仅由 P2P 集成测试间接覆盖） |
| `internal/logx` | ❌ 无测试文件 | 环形缓冲回绕、`Clear`、轮转、`Redact` 对 JSON 形态失效 |
| `internal/nat` | ❌ 无测试文件 | NAT 类型判定分支、`Describe` |
| `internal/natpmp` | ❌ 无测试文件 | 报文编码/解析、错误码 |
| `internal/upnp` | ❌ 无测试文件 | SSDP 头解析、XML 解析、控制 URL 拼接 |
| `internal/netx` | ❌ 无测试文件 | 令牌桶边界 |
| `internal/servercmd` | ❌ 无测试文件 | 参数解析、token 复用/生成、配置保存 |
| `internal/uish` | ❌ 无测试文件 | 非 Windows 构建分支 |
| `internal/app` | ⚠️ 仍偏少：新增 `api_fp_test.go`（TOFU 落盘），共 2 个测试 | 隧道 CRUD、模式/角色/主题/强调色/STUN 校验、CSRF/Origin、`/api/state` 字段完整性、准备阶段取消、停止状态 |
| `internal/p2p` | ✅ 覆盖进一步提升：新增 `multipeer_test.go`（并发同码、两设备回执打洞、手动停止状态、断开回退 waiting）、`udp_large_test.go`（4000 字节 UDP 往返）；更新 `fixes_test.go` 为新多设备语义 | 无 8 台上限边界、无连接码过期与在线设备兼容用例、无 `Router` 单元测试 |
| `internal/relay` | ✅ 新增 `stats_race_test.go`（P0 并发回归）、`udp_forward_test.go`（大包 UDP、范围 UDP 偏移）、`udp_route_test.go`（端口换算） | 无访客并发上限/空闲回收直接用例、无 `handleOpen` 越界端口的单测（逻辑已由 `udpLocalPort` 单测覆盖） |
| `internal/mux` / `rudp` / `aeadchan` / `proto` / `stun` / `config` / `tlsutil` | ✅ 有单测 + fuzz | 可补：mux 流控窗口与超窗断链、rudp 重传/窗口边界、配置静默纠错行为 |
| 前端 | ❌ 仍零测试 | 回执框常驻条件、`computeStatus`、`fillTunnelSelect`、倒计时等纯函数可抽测 |
| 端到端 | ❌ 仓库内无 E2E 脚本 | 测试报告引用的脚本不在仓库内，结果不可复现 |

---

## 附 A：验证记录（当前工作树，2026-12-30 21:25）

| 检查 | 结果 | 说明 |
| --- | --- | --- |
| 基线提交 | `0ef307b`（tag `v1.0.0`） | 审查基线；修复尚未 commit，工作树含 11 个修改文件 + 新增 `internal/frag/` 与 7 个新测试/文件 |
| `go vet ./...` | ✅ 通过 | 无输出 |
| `go test ./... -count=1` | ✅ 全部通过 | 当前输出：`aeadchan/app/config/frag/mux/proto/relay/rudp/stun/tlsutil` 通过，`p2p` 约 31.6s 通过；无测试包：`cmd/*`、`link`、`logx`、`nat`、`natpmp`、`netx`、`servercmd`、`uish`、`upnp`、`web` |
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
