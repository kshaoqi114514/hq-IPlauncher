# hq-IPlauncher

<p align="center">
  双模式通用内网穿透 / 共享 / 远程接入工具<br>
  任意 TCP / UDP 服务 · 零第三方依赖 · 单文件运行
</p>

<p align="center">
  <code>Go 1.24</code>
  <code>License: GPL-3.0</code>
  <code>Zero Dependencies</code>
  <code>Windows · Linux</code>
</p>

> 当前版本 **1.0.2**（2026-12-31）。版本号格式：`大版本.UI版本.小版本`（1 = 大版本，0 = UI 版本，2 = 小版本）。项目只使用 Go 标准库：`go.mod` 仅包含 `module hqip`
> 与 `go 1.24`，没有第三方依赖。Windows 为单文件 exe，Linux 为无界面单文件服务端。
> 本文档只描述已经实现并自测过的能力，不承诺「100% 打洞成功」。

## 目录

- [1. 项目简介](#1-项目简介)
- [2. 功能特性](#2-功能特性)
- [3. 两种模式对比](#3-两种模式对比)
- [4. 界面预览](#4-界面预览)
- [5. 快速开始](#5-快速开始)
- [6. 构建](#6-构建)
- [7. 使用说明](#7-使用说明)
- [8. 服务端部署](#8-服务端部署)
- [9. 安全设计与威胁模型](#9-安全设计与威胁模型)
- [10. 设计取舍](#10-设计取舍)
- [11. P2P 成功率与失败原因](#11-p2p-成功率与失败原因)
- [12. 常见问题](#12-常见问题)
- [13. 目录结构](#13-目录结构)
- [14. 自测与验收](#14-自测与验收)
- [15. 已知限制](#15-已知限制)
- [16. 鸣谢](#16-鸣谢)
- [17. 许可证](#17-许可证)

## 1. 项目简介

hq-IPlauncher 解决一个很具体的问题：**如何让自己指定的 TCP/UDP 服务被远端安全地访问**，
而不用改业务代码、不用租用复杂的网络设备、不用让访客安装任何东西。

它支持任意 TCP/UDP 服务，例如：

- Minecraft Java（`25565/tcp`）与 Minecraft Bedrock（`19132/udp`）
- Windows 远程桌面（`3389/tcp`）、VNC（`5900/tcp`）、SSH（`22/tcp`）
- Web 服务（`80/443`）、数据库（MySQL / PostgreSQL / Redis）
- SMB、打印机、自研 TCP/UDP 协议等

提供两种互斥模式：

| 模式 | 一句话说明 | 需要服务器 |
| --- | --- | --- |
| **A. P2P 直连** | 双端安装，共享端发一次性连接码，访问端本地监听端口 | 不需要 |
| **B. 公网 IP 中转** | 自有公网服务器登记隧道，访客直接连 `公网IP:外网端口` | 需要 |

两种模式共用同一套配置、界面与加密组件；**同一时刻只能运行一种模式**，
切换前必须先停止当前模式。

技术形态：

- Go 标准库实现，零第三方依赖，可交叉编译；
- Windows 桌面端：单 exe（`-H windowsgui`），无安装包、无运行时依赖；
- Linux 服务端：无界面单文件（amd64 / arm64）；
- 界面：自研 HTML/CSS/JS，`go:embed` 内嵌，深/浅主题 + 6 种强调色。

## 2. 功能特性

- **双模式互斥**：P2P 与中转模式共享配置与日志，任一时刻仅运行一个模式，
  避免监听端口与状态互相干扰。
- **P2P 无需服务器**：共享端生成连接码，访问端粘贴即连；
  连接码为 `HQ1-` 前缀的 Base64URL JSON，包含候选地址、协议、端口、NAT 类型、
  一次性 32 字节 PSK、证书 SHA-256 指纹与有效期，**10 分钟有效、用后即焚**。
- **P2P 多路径尝试**：IPv6 / 局域网 / UPnP 映射的 TCP 直连 → UDP 打洞
  （对称 NAT 时附带端口预测）→ 打洞成功后用自研可靠 UDP（RUDP）承载 TLS 业务。
- **中转访客零安装**：访客不需要客户端、不需要配置，直接连接
  `公网IP:外网端口` 即可。
- **TCP 与 UDP 都支持**：协议三选一 `TCP` / `UDP` / `TCP+UDP`；
  同一隧道 TCP 与 UDP 共用同一端口号。
- **单端口与端口范围**：支持单个端口，也支持内网端口范围映射到外网端口范围
  （中转模式单隧道最多 64 个外网端口）。
- **多客户端、多隧道**：服务端支持多客户端接入，单侧最多 32 条隧道；
  客户端断线自动重连（1-10 秒退避）。
- **全链路加密**：P2P 打洞报文 HMAC-SHA256 认证，长连接 TLS 1.3 双向认证 +
  证书指纹固定；UDP 业务使用 X25519 + HKDF-SHA256 + AES-256-GCM；
  中转控制通道与 TCP 数据通道均为 TLS 1.3 双向认证，UDP 数据报另走 AEAD 通道。
- **人工防中间人**：双方界面显示 6 位短校验码（由 PSK 与双方证书指纹派生），
  可口头比对。
- **可审计**：界面日志抽屉可查看 / 清空 / 导出；日志文件 `app.log` 2 MiB 轮转，
  敏感字段自动脱敏。
- **主题与换色**：深色 / 浅色主题，靛蓝 / 紫 / 青 / 绿 / 橙 / 红 6 种强调色，
  配置持久化。
- **零第三方依赖**：STUN、NAT 判定、UPnP、NAT-PMP、可靠 UDP、多路复用、
  AEAD 通道、连接码、中转协议全部手写，可审计、可交叉编译。

## 3. 两种模式对比

| 维度 | A. P2P 直连 | B. 公网 IP 中转 |
| --- | --- | --- |
| 是否需要服务器 | **不需要** | **需要**（有公网 IP 的 Linux / Windows 主机） |
| 双端是否都要装程序 | 是（共享端 + 访问端） | 仅共享端（客户端）安装 |
| 访客如何访问 | 访问端在本机 `127.0.0.1:<端口>` 监听，本地客户端连接 | 直接连接 `公网IP:外网端口` |
| 典型适用 | 自己两台设备之间、朋友之间临时共享 | 对外提供服务、访客无法安装客户端 |
| 前置条件 | 至少一方有公网 IPv6，或路由器支持 UPnP/NAT-PMP，或 NAT 类型可打洞 | 服务器有公网 IP，端口可放行 |
| 端口占用 | 共享端临时监听随机端口；访问端占一个本地端口 | 服务端占 7000/tcp、7002/tcp+udp 与端口池 |
| 凭据 | 一次性连接码（10 分钟、用后即焚） | 长期访问令牌（服务端保存哈希） |
| 链路加密 | 双端之间全程密文（TLS 1.3 / AEAD） | 客户端 ↔ 服务端密文；访客 ↔ 服务端取决于访客协议 |
| 失败风险 | 端口受限 / 对称 NAT 且无 IPv6、UPnP 时无法直连 | 服务器带宽、端口池与防火墙配置成为瓶颈 |
| 自动切换 | **不会**自动切换模式 | **不会**自动切换模式 |

## 4. 界面预览

界面为自研 HTML/CSS/JS，深色与浅色两套主题，强调色可切换。仓库当前**不包含**
截图文件，建议在发布时补充以下图片：

| 建议文件名 | 内容说明 |
| --- | --- |
| `docs/screenshot-dark.png` | 深色主题主界面（P2P 共享端，显示连接码与状态） |
| `docs/screenshot-light.png` | 浅色主题主界面 |
| `docs/screenshot-p2p.png` | P2P 已连接状态：路径、对端地址、6 位校验码 |
| `docs/screenshot-relay.png` | 中转客户端：服务端地址、隧道列表、外网端口与流量统计 |

> 截图占位说明：以上路径仅为命名约定，仓库中没有真实图片；
> 如需展示，请自行截取界面后放入 `docs/` 并在此处引用。

## 5. 快速开始

### 5.1 模式 A：P2P 直连（无需服务器）

**共享端（提供服务的一方）**

1. 启动 `hq-IPlauncher.exe`，浏览器会自动打开本地管理界面。
2. 模式选择「P2P 直连」，角色选择「共享端」。
3. 填写本机服务端口（例如 Minecraft Java 的 `25565`），协议选 `TCP`、`UDP`
   或 `TCP+UDP`。
4. 点击「生成连接码」，等待 NAT 探测完成，复制形如 `HQ1-...` 的连接码。

**访问端（要访问服务的一方）**

1. 启动 `hq-IPlauncher.exe`，模式选择「P2P 直连」，角色选择「访问端」。
2. 粘贴连接码，填写本机监听端口（例如 `25565`）。
3. 点击「连接」。程序会依次尝试 TCP 直连与 UDP 打洞。
4. 若双方都是端口受限 NAT（NAT3）：直接打洞超时后访问端进入「等待回执」状态，
   界面给出形如 `HQ2-...` 的回执码。把回执码发回共享端，由共享端粘贴到回执输入框
   提交；共享端先向访问端出站打洞后，双方即可建立隧道（连接路径显示为「UDP 回执打洞」）。
5. 连接成功后，把游戏 / 客户端指向 `127.0.0.1:25565` 即可。

**核对校验码**：双方界面都会显示同一组 6 位数字。建议通过语音或另一条可信渠道
比对，确认一致后再传输敏感数据。

注意事项：

- 连接码 10 分钟内有效，且只能使用一次；共享端重新生成后旧码立即作废。
- 共享端必须保持程序运行；关闭程序即断开。
- 访问端只监听 `127.0.0.1`，不会把端口暴露给局域网其他设备。

### 5.2 模式 B：公网 IP 中转（需要服务器）

**服务端（有公网 IP 的主机）**

```bash
./hq-IPlauncher-server -control-port 7000 -data-port 7002 \
  -port-start 25565 -port-end 25565 -public-ip 1.2.3.4
```

首次启动会自动生成访问令牌并**只显示一次**，请立即保存。
详细部署（systemd / 宝塔 / 防火墙）见 [docs/DEPLOY.md](docs/DEPLOY.md)。

**客户端（内网提供服务的一方）**

1. 模式选择「公网 IP 中转」，填写服务端地址、控制端口（默认 `7000`）、访问令牌。
2. 在隧道列表中添加隧道：本机端口、协议、外网端口（或端口范围）。
3. 点击「连接」。首次连接会记录服务端证书指纹（TOFU），之后严格固定。
4. 界面会显示分配到的外网端口与流量统计。

**访客**

不需要安装任何程序，直接连接 `公网IP:外网端口`。

## 6. 构建

要求：Go 1.24 或更高版本；无需 CGO（交叉编译时 `CGO_ENABLED=0`）。
项目没有第三方依赖，`go.sum` 为空文件，不需要 `go mod download`。

### 6.1 Windows 桌面端（单文件 GUI）

PowerShell：

```powershell
$env:CGO_ENABLED="0"; $env:GOOS="windows"; $env:GOARCH="amd64"; go build -trimpath -ldflags "-s -w -H windowsgui" -o dist/hq-IPlauncher.exe ./cmd/hq-IPlauncher
```

`-H windowsgui` 让程序以 GUI 子系统启动，不弹出控制台窗口。

### 6.2 Linux 服务端

amd64：

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o dist/hq-IPlauncher-server_linux_amd64 ./cmd/hq-IPlauncher-server
```

arm64：

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o dist/hq-IPlauncher-server_linux_arm64 ./cmd/hq-IPlauncher-server
```

### 6.3 本机调试

```bash
go run ./cmd/hq-IPlauncher -no-open
```

然后访问终端打印的 `http://127.0.0.1:<随机端口>` 地址。
`-no-open` 表示不自动打开浏览器，适合开发调试。

### 6.4 辅助脚本

仓库提供两种等价的构建封装：

```bash
make windows   # Windows 桌面端
make linux     # Linux amd64 + arm64 服务端
make test
make vet
make race
make fuzz
```

```powershell
.\scripts\build.ps1   # 构建全部产物并生成 dist/sha256sums.txt
```

`dist/` 已被 `.gitignore` 忽略，不会误提交二进制。

## 7. 使用说明

### 7.1 P2P 共享端

- 填写本机服务端口与协议；程序会枚举局域网 IPv4、全局 IPv6，
  通过 STUN 探测公网映射与 NAT 类型，并尝试 UPnP / NAT-PMP 端口映射。
- 生成的连接码包含候选地址列表（`lan` / `ipv6` / `wan` / `upnp`）与 NAT 类型。
- 界面会显示 NAT 类型、候选数量与连接码剩余有效期；连接建立后显示对端地址与连接路径。
- 只有第一条通过认证的连接会被接受；建立后监听立即关闭，连接码作废。
- 若探测不到任何可用候选地址，程序会直接报错，不会生成无效连接码。

### 7.2 P2P 访问端

- 连接码解析失败、过期、格式损坏时会给出明确原因。
- 尝试顺序：
  1. TCP 候选：`ipv6` → `lan` → `upnp` → `wan` → `pred`，每个候选 1.5 秒超时；
  2. UDP 打洞：向所有 `udp` 候选每 300 毫秒发包，总超时 8 秒；
     若连接码声明对端为 NAT4，会额外预测 ±1..8 的端口；
  3. 回执打洞：直接打洞超时且双方都不是对称 NAT 时，在打洞套接字上做 STUN 得到
     本机公网映射，生成 `HQ2-` 回执码并进入等待回执状态，保持原套接字继续等待；
     共享端粘贴回执码后先出站打洞，访问端收到共享端打洞报文即建立隧道。
- 成功后在本机监听 `127.0.0.1:<你填写的端口>`。
  TCP 业务按连接映射为子流；UDP 业务优先走 AEAD 数据报通道，
  若当前链路是 TCP 路径，则回退到 TLS 内的数据报帧。
- 界面显示当前路径（IPv6 / 局域网 / UPnP / TCP 打洞 / UDP 打洞 / UDP 回执打洞）、
  对端地址与 6 位校验码。

### 7.3 中转服务端

服务端既可以单独运行，也可以用桌面端以无界面模式运行：

```bash
# Linux 独立服务端
./hq-IPlauncher-server -control-port 7000 -data-port 7002 -public-ip 1.2.3.4

# Windows 桌面端切换为服务端模式
hq-IPlauncher.exe -server -control-port 7000 -data-port 7002 -public-ip 1.2.3.4
```

常用参数：

| 参数 | 说明 |
| --- | --- |
| `-control-port` | 控制端口，默认 `7000` |
| `-data-port` | 数据端口（TCP + UDP），默认 `7002`，不能与控制端口相同 |
| `-port-start` / `-port-end` | 隧道外网端口池，默认 `25565-25565`，允许 `100-65535` |
| `-public-ip` | 公网 IP，留空自动用 STUN 探测 |
| `-token` | 访问令牌，留空则复用已保存哈希或自动生成 |
| `-config` | 配置文件路径，默认配置目录下的 `server.json` |
| `-listen` | 监听地址，默认 `0.0.0.0` |
| `-stun` | STUN 列表，逗号分隔 |

### 7.4 中转客户端

- 需要填写服务端地址、控制端口、访问令牌，并至少启用一条隧道。
- 隧道字段：名称、协议（`TCP` / `UDP` / `TCP+UDP`）、端口模式（单端口 / 范围）、
  本机端口（或范围）、本机地址（默认 `127.0.0.1`）、外网端口（或范围）。
- 外网端口数量必须与内网端口数量一致，否则保存时报错。
- 首次连接采用 TOFU：记录服务端证书指纹到 `relayServerFP`，之后严格比对；
  更换服务端地址时该指纹会自动清空。
- 断线后按 1 秒起步、翻倍、上限 10 秒退避重连；连接稳定超过 30 秒后退避重置为 1 秒。
- 重连会重新登记隧道，分配到的外网端口**可能变化**，以界面显示为准。

### 7.5 隧道与协议

- 协议三选一：`TCP`、`UDP`、`TCP+UDP`。
- `TCP+UDP` 表示同一端口上同时转发 TCP 与 UDP，例如 Minecraft Bedrock 常用
  `19132/udp`，而某些游戏需要 TCP 与 UDP 同时可用。
- 常用预设：`3389`（RDP）、`22`（SSH）、`5900`（VNC）、`80` / `443`（Web）、
  `25565`（Minecraft Java）。
- 首次启动会预置一条「示例隧道」：协议 `TCP+UDP`、端口 `25565`，可直接修改或删除。
- 单侧最多 32 条隧道；中转模式单隧道最多 64 个外网端口。

### 7.6 端口占位符说明

界面输入框里的灰色提示文字（placeholder）只是**输入提示**，不是默认值：

| 输入框 | 占位符 | 说明 |
| --- | --- | --- |
| 单端口 | `25565` | 提示常用端口，留空或填非法值会校验失败 |
| 端口范围起始 | `1` | 提示可填的最小端口 |
| 端口范围结束 | `100` | 提示范围写法，实际可填 `1-65535` |

服务端端口池另有约束：必须在 `100-65535` 之间，且不能与控制端口 / 数据端口冲突。

### 7.7 配置与文件位置

| 平台 | 配置目录 |
| --- | --- |
| Windows | `%APPDATA%\hq-IPlauncher\` |
| Linux | `~/.config/hq-IPlauncher/` |

目录内文件：

| 文件 | 说明 | 权限 |
| --- | --- | --- |
| `config.json` | 桌面端主配置（模式、主题、隧道、STUN、中转设置等） | `0600` |
| `server.json` | 服务端配置（监听、端口池、令牌哈希与盐） | `0600` |
| `app.log` | 运行日志，2 MiB 轮转 | `0600` |
| `relay-server.crt` / `.key` | 服务端持久身份证书 | `0600` |
| `relay-client.crt` / `.key` | 中转客户端持久身份证书 | `0600` |
| `runtime.lock` | 单实例锁，记录当前界面地址 | `0600` |

Windows 上文件权限依赖用户目录 ACL 隔离；Linux 上目录为 `0700`、文件为 `0600`。
配置采用「临时文件 + rename」原子写入，损坏的配置会被备份为 `config.json.bad`
并回退到默认配置。

### 7.8 日志

- 顶部「日志」按钮可打开右侧日志抽屉，查看最近日志、清空、导出为文本。
- 日志同时写入 `app.log`，单文件超过 2 MiB 轮转。
- 日志会对 `token`、`psk`、`password`、`secret`、`authorization` 等字段脱敏。
- 服务端每 30 秒输出在线客户端与隧道统计。

### 7.9 本地管理 API

桌面端启动后在 `127.0.0.1` 的随机端口提供本地管理接口（仅回环可达，Host 校验 + CSP）。
所有 `/api/` 响应均为 JSON；非 `GET` 请求必须带请求头 `X-HQ-Token`（值取自
`GET /api/state` 的 `csrf` 字段），跨源 `Origin` 会被拒绝。完整状态见 `GET /api/state`。

中转运行限制与历史趋势接口（供界面、脚本与后续设置项复用）：

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/relay/limits` | 返回 `limits`（配置值）、`effective`（运行中服务端实际生效值，未运行为 `null`）、`defaults`（默认值）、`specs`（9 项限制的 `key/label/unit/default/min/max` 元数据）、`running`、`restartRequired` |
| `POST /api/relay/limits` | 增量更新：请求体为任意子集的限制字段（如 `{"maxClients":32,"visitorIdleSec":120}`），键名未知或超出 `[min,max]` 返回 400；立即持久化到 `config.json`。运行中修改会在下次启动生效，响应的 `restartRequired` 为 `true` |
| `DELETE /api/relay/limits` | 恢复全部默认值并持久化 |
| `GET /api/relay/history?limit=N` | 返回中转服务端/客户端历史采样：`intervalSeconds`（3）、`maxPoints`（60）、`server`、`client`（`time/conns/clients/bytesIn/bytesOut`，升序）；`limit` 可选，取最近 N 点（1–60） |

示例：

```bash
# 取得 CSRF 令牌与当前限制
curl -s http://127.0.0.1:<端口>/api/state | jq -r '.csrf'
curl -s http://127.0.0.1:<端口>/api/relay/limits | jq

# 调整两项限制（需要带 X-HQ-Token）
curl -s -X POST http://127.0.0.1:<端口>/api/relay/limits \
  -H "X-HQ-Token: <csrf>" -H "Content-Type: application/json" \
  -d '{"maxClients":32,"visitorIdleSec":1800}'

# 恢复默认
curl -s -X DELETE http://127.0.0.1:<端口>/api/relay/limits -H "X-HQ-Token: <csrf>"

# 查询最近 10 个历史采样点
curl -s 'http://127.0.0.1:<端口>/api/relay/history?limit=10'
```

新增限制项时只需在 `internal/config/limits.go` 的 `ServerLimits` 与 `serverLimitSpecs`
中同时增加字段，接口的读写、校验、默认值与元数据会自动生效。

## 8. 服务端部署

完整步骤（含 systemd 单元、宝塔「通用项目」、Supervisor、nohup、ufw / firewalld /
iptables / 云安全组、故障排查）见 **[docs/DEPLOY.md](docs/DEPLOY.md)**。
这里给出最小可用示例。

### 8.1 systemd（推荐）

```ini
[Unit]
Description=hq-IPlauncher Relay Server
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=hqip
Group=hqip
Environment=HOME=/var/lib/hq-ipLauncher
WorkingDirectory=/opt/hq-IPlauncher
ExecStart=/opt/hq-IPlauncher/hq-IPlauncher-server -config /etc/hq-IPlauncher/server.json -control-port 7000 -data-port 7002 -port-start 25565 -port-end 25565
Restart=on-failure
RestartSec=3
LimitNOFILE=1048576

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now hq-IPlauncher
sudo journalctl -u hq-IPlauncher -f
```

### 8.2 宝塔面板

「网站」→「其他项目」→「通用项目」→「添加通用项目」，项目目录指向程序所在目录，
启动命令填写：

```bash
/www/wwwroot/hq-IPlauncher/hq-IPlauncher-server -config /www/wwwroot/hq-IPlauncher/server.json -control-port 7000 -data-port 7002 -port-start 25565 -port-end 25565
```

也可用「Supervisor 管理器」或「计划任务 → Shell 脚本」拉起。
**不要**为该项目配置域名、反向代理或 SSL，本服务不是 HTTP 服务。

### 8.3 nohup（临时验证）

```bash
nohup ./hq-IPlauncher-server -config ./server.json \
  -control-port 7000 -data-port 7002 \
  -port-start 25565 -port-end 25565 >> server.out 2>&1 &
```

### 8.4 防火墙放行

| 端口 | 协议 | 用途 |
| --- | --- | --- |
| `7000` | TCP | 控制通道 |
| `7002` | TCP + UDP | 客户端数据通道 |
| `25565` | TCP | 隧道外网端口（默认） |
| `25565` | UDP | 隧道外网端口（默认，UDP 业务需要） |

若端口池配置为范围（例如 `25600-25610`），TCP 与 UDP 都要整体放行。
同时检查云厂商安全组与宝塔「安全」页面，三处都放行才会生效。

### 8.5 不要套反向代理

控制通道是 TLS 1.3 上的自定义长度前缀 JSON 协议，数据通道是自定义 TCP/UDP，
不是 HTTP / WebSocket。Nginx、Apache、CDN 的反向代理无法转发，
请让客户端直连控制端口。

## 9. 安全设计与威胁模型

### 9.1 P2P 身份与密钥

- 每次共享/访问会话生成一张自签 ECDSA P-256 证书，只存在于进程内存，不落盘。
- 连接码携带 32 字节一次性 PSK 与共享端证书 SHA-256 指纹。
- 打洞报文 149 字节，末尾是 `HMAC-SHA256(HKDF(PSK), 前 117 字节)`，
  未通过认证的报文在 TLS 之前就被丢弃。
- TLS 1.3 双向认证（`MinVersion == MaxVersion == TLS 1.3`，ALPN `hq-iplauncher/1`），
  双方都用 SHA-256 指纹固定替代 CA 链校验。
- 访问端会交叉校验：连接码指纹 == 打洞报文声明指纹 == TLS 实际证书指纹。
- 6 位短校验码由 PSK 与双方证书指纹 HMAC 派生，双方指纹排序后参与计算，
  保证两端一致，供人工比对。

### 9.2 中转信任

- 控制通道（默认 `7000/tcp`）与 TCP 数据通道（默认 `7002/tcp`）均为 TLS 1.3 双向认证。
- 服务端令牌只保存 `HMAC-SHA256(随机盐, token)` 与盐值，校验使用常量时间比较；
  令牌不写入日志。
- 自动生成的令牌只在服务端启动时向本机界面 / 标准输出显示一次。
- 客户端首次连接记录服务端证书指纹（TOFU，写入 `relayServerFP`），之后严格固定；
  更换服务端地址会清空该指纹。
- UDP 数据通道在 TLS 之外再做一层：X25519 ECDH + HKDF-SHA256 派生方向密钥，
  AES-256-GCM 加密，8 字节序列号 + 64 位滑动窗口防重放。

### 9.3 加密边界（必读）

**P2P 模式**：双端之间全程密文。业务流量在共享端解密后转发给本机服务，
在访问端从本地客户端接收后加密，链路本身不暴露明文。

**中转模式**：

```text
[访客] ──取决于访客协议── [公网服务端] ══TLS 1.3══ [客户端] ──取决于业务── [内网服务]
        └── 本工具不加密这一段 ──┘
```

- 客户端 ↔ 服务端：全程密文。
- **访客 ↔ 公网服务端：取决于访客使用的应用协议。**
  - 自带加密：HTTPS、SSH、RDP、正版 Minecraft 等，链路安全由协议自身保证；
  - 不加密：明文 HTTP、明文游戏协议、明文数据库协议等，这一段就是明文。
  - 服务端只做 TCP/UDP 字节流转发，不解析、不加密访客流量。

需要全程保密时，请使用 **P2P 模式**，或为业务本身启用 TLS（例如给 Web 配 HTTPS、
给数据库配 TLS）。不要误以为「用了内网穿透就一定端到端加密」。

### 9.4 本地界面加固

- 管理 API 只监听 `127.0.0.1` 的随机端口，不对局域网开放。
- 所有写操作要求 `X-HQ-Token` CSRF 令牌，并校验 `Origin`。
- 响应头包含严格 CSP（`default-src 'self'`、`frame-ancestors 'none'` 等）、
  `X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`、`no-store`。
- 请求体上限 64 KiB，JSON 解码拒绝未知字段。
- 单实例运行：`runtime.lock` 记录界面地址，重复启动会复用已运行实例。

### 9.5 威胁模型

| 威胁 | 是否防护 | 说明 |
| --- | --- | --- |
| 外部扫描者连接 P2P 打洞端口 | 是 | 无 PSK 无法通过 HMAC，TLS 前即断开 |
| 网络中间人冒充对端 | 是 | 指纹固定 + TLS 1.3；短校验码可进一步人工确认 |
| 未授权客户端使用中转 | 是 | 令牌 + TLS 双向认证 |
| 令牌从配置或日志泄露 | 缓解 | 只存哈希；日志脱敏；令牌仅显示一次 |
| 本机其他用户调用管理 API | 是 | 仅回环 + CSRF + Origin 校验 |
| 访客流量在公网段被窃听 | **否（取决于协议）** | 见「加密边界」 |
| 主机已被入侵 / 物理接触 | 否 | 超出本工具能力范围 |
| 用户把连接码发给无关的人 | 否 | 连接码即一次性凭据，需自行保管 |
| DDoS / 运营商封锁 | 否 | 不在防护范围 |

安全问题报告流程见 [SECURITY.md](SECURITY.md)。

## 10. 设计取舍

1. **零第三方依赖，网络栈全部手写**
   没有使用 frp、natter、libp2p、Tailscale、EasyTier、KCP、yamux 等库。
   STUN（RFC 5389 + `CHANGE-REQUEST`）、NAT 类型判定、UPnP IGD SOAP、
   NAT-PMP（RFC 6886）、可靠 UDP、多路复用、AEAD 通道、连接码与中转协议均为自研。
   代价是需要自己维护协议与测试；收益是可审计、无供应链风险、交叉编译简单。

2. **不使用 `unsafe`、不执行外部命令，因此不嵌入 Go 侧 WebView2**
   Windows 上嵌入 WebView2 需要 COM vtable 操作（`unsafe`）或第三方绑定库，
   与上述硬约束冲突。实际方案是：
   - 先启动本地 `127.0.0.1` 管理服务；
   - 通过 `syscall` 调用 Win32 `ShellExecuteW`，交给系统默认浏览器
     （Edge，WebView2 内核）承载界面。

   结果仍然是**单 exe、无安装包、无运行时依赖**，只是窗口由浏览器提供。
   关闭浏览器标签不会退出程序；点击界面底部状态栏的「退出」按钮可安全停止全部隧道并结束进程。

3. **指纹固定替代 CA 体系**
   P2P 双方没有共同信任根，把共享端证书指纹放进连接码是最小可行方案；
   中转模式用 TOFU 首次记录、之后严格固定，避免依赖公共 CA 或自建 CA。
   代价是服务端重建证书后需要客户端重新记录一次指纹。

4. **单向连接码 + 可选回执码**
   连接码只能把共享端的候选地址交给访问端，**无法让双方交换各自的公网端点**。
   双方都是 NAT3 且没有公网 IPv6 / UPnP / NAT-PMP 时，访问端直接打洞超时后会给出
   `HQ2-` 回执码，由用户发回共享端粘贴，共享端先出站打洞后即可打通（见
   `docs/DESIGN.md` 4.5 节）。对称 NAT（NAT4）与 UDP 被封锁仍无法直连，
   程序会如实提示并建议改用中转模式。

5. **TCP 优先、UDP 兜底**
   TCP 直连（IPv6 / 局域网 / UPnP）成功率高且不需要自研可靠层；
   只有 TCP 全部失败才进入 UDP 打洞，成功后再用 RUDP 承载 TLS，保证可靠性。

6. **失败不自动切换模式**
   两种模式的信任模型与部署前提不同，自动切换会在用户不知情的情况下
   把流量引向第三方服务器。程序只给出明确失败原因与建议。

7. **不做账号系统、不做自动 HTTPS**
   服务端只有一个共享访问令牌，没有多租户与用户管理；本工具不提供 HTTP 服务，
   也不申请证书。需要 HTTPS 请在业务侧配置。

## 11. P2P 成功率与失败原因

P2P 能否直连取决于双方 NAT 行为，不能承诺 100% 成功。验收统计口径如下：

> 在至少一方具备公网 IPv6，或路由器支持 UPnP/NAT-PMP 的 NAT1-3 环境中，
> 连续执行 30 次「生成连接码 → 粘贴连接 → 建立隧道」，记录成功次数，
> 目标成功率 ≥ 70%（多轮重试计入）。双方均为对称 NAT（NAT4）或 UDP 出站被
> 网络封锁时，程序会如实提示无法直连，这类情形不计入成功率分母。
>
> 仓库内可复现的自动化测试覆盖两条本机路径：`go test ./internal/p2p -v`
> 分别验证 TCP 直连与 UDP 打洞后承载 TCP 业务。跨 NAT 的现场数据需要在
> 你自己的网络环境中按上述方法采集，本文不代填未实际执行的结果。

需要明确的是：

- 单向连接码无法交换双方公网端点。纯 NAT3 双端、且没有 UPnP / IPv6 时，直接打洞
  无法完成，需要走「回执打洞」：访问端在等待回执状态下给出 `HQ2-` 回执码，
  由共享端粘贴后反向打洞。对称 NAT（NAT4）仍无法直连。
- 连接码里已经带有候选地址、NAT 类型与端口预测策略；程序会按顺序尝试，
  不会宣称「一定成功」。
- 失败时会给出明确原因，**绝不自动切换到中转模式**。

常见失败提示：

| 提示 | 含义与建议 |
| --- | --- |
| 对端为对称 NAT（NAT4），无法直连 | 共享端网络为对称 NAT，建议共享端改用公网 IP 中转模式 |
| 本机为对称 NAT（NAT4），打洞成功率极低 | 访问端网络受限，建议改用中转模式 |
| 打洞失败（本机 … / 对端 …）… | 多为 Windows 防火墙拦截入站、未开 UPnP、运营商 CGNAT 或 UDP 被封，见 Q13 |
| 回执打洞超时（本机 … / 对端 …）… | 访问端已给出回执码但共享端直到连接码失效都没有按回执打洞：请确认共享端已粘贴回执码，或改用中转模式 |
| 连接码已过期，请重新生成 | 超过 10 分钟有效期 |
| 连接码已使用 | 共享端只接受一次成功连接，之后监听关闭，需要重新生成连接码 |
| 连接码格式不正确 / 内容损坏 | 复制不完整，重新复制 |
| 连接码时间异常，请校准系统时间 | 双端时钟偏差超过 90 秒 |
| 对端证书指纹不匹配，连接被拒绝 | 连接码可能被替换，警惕中间人 |

## 12. 常见问题

**Q1：P2P 模式需要服务器吗？**
不需要。双端安装程序，通过连接码直连。中转模式才需要一台有公网 IP 的服务器。

**Q2：数据安全吗？会不会是明文？**
客户端 ↔ 服务端、P2P 双端之间全程密文（TLS 1.3 双向认证 + 指纹固定，
UDP 业务另有 AES-256-GCM）。但中转模式下「访客 ↔ 公网服务端」这一段
取决于访客使用的协议：HTTPS / SSH / RDP / 正版 Minecraft 自带加密，
明文 HTTP、明文游戏协议不会因此变成密文。需要全程保密请用 P2P 或给业务启用 TLS。

**Q3：为什么杀毒软件会报警？**
exe 没有代码签名，且行为包含监听端口、建立 P2P 连接、发起 UPnP / NAT-PMP 端口映射，
启发式引擎可能误报。可以核对 Release 页面的 `sha256sums.txt`，
或自行从源码构建。不要从非官方渠道下载二进制。

**Q4：可以用于商业项目吗？**
可以。项目使用 GNU GPL v3.0 许可证，允许商用、修改、再分发；但分发修改后的衍生作品时必须以同一许可证开源，并保留版权与许可声明。

**Q5：提示端口被占用怎么办？**
换一个本机端口，或停止占用该端口的程序。
Windows 可用 `netstat -ano | findstr :25565`，Linux 可用
`ss -lntup | grep 25565` 定位。

**Q6：IPv6 直连失败，但双方都有 IPv6？**
常见原因是系统或路由器防火墙默认拦截入方向 IPv6。需要在 Windows 防火墙 /
路由器防火墙放行对应端口，或临时关闭 IPv6 防火墙测试。也可能是运营商只分配了
IPv6 地址但未开放入方向。

**Q7：手机热点 / 运营商大内网能用吗？**
可以尝试，但这类网络常为对称 NAT（NAT4）或封锁 UDP，P2P 成功率低。
程序会如实提示失败原因，此时建议使用中转模式。

**Q8：怎么更换主题或强调色？**
界面右上角有主题切换按钮与 6 个强调色圆点（靛蓝 / 紫 / 青 / 绿 / 橙 / 红），
选择后立即生效并写入 `config.json`。

**Q9：怎么查看日志？**
点击顶部「日志」按钮打开日志抽屉，可查看、清空、导出；也可直接查看
`%APPDATA%\hq-IPlauncher\app.log`（Windows）或
`~/.config/hq-IPlauncher/app.log`（Linux）。

**Q10：为什么关闭浏览器后程序还在运行？**
桌面端是本地服务 + 系统浏览器界面，关闭标签页不等于退出程序。
点击界面底部状态栏的「退出」按钮即可安全退出；也可在任务管理器中结束
`hq-IPlauncher.exe`，或执行 `taskkill /IM hq-IPlauncher.exe`。

**Q11：中转模式重连后外网端口变了？**
重连会重新登记隧道并按端口池分配，端口可能变化。以界面显示为准；
如需固定，请把端口池设得足够小并只运行单条隧道。

**Q12：可以同时开 P2P 和中转吗？**
不可以。两种模式互斥，切换前必须先停止当前模式。

**Q13：跨省 / 跨网络 P2P 一直打洞失败怎么办？**
按顺序排查：

1. **Windows 防火墙**：首次运行会弹出入站提示；若曾点「取消」，请到
   「Windows 安全中心 → 防火墙和网络保护 → 允许应用通过防火墙」中勾选
   `hq-IPlauncher.exe` 的「专用」和「公用」。未放行时，IPv6 直连、UPnP 映射与
   UDP 打洞都会被本机防火墙静默丢弃。
2. **公网 IPv6**：双方在 `test-ipv6.com` 都能拿到 10/10 时优先走 IPv6 直连；
   共享端没有公网 IPv6 时候选里不会出现 IPv6 地址。
3. **UPnP / NAT-PMP**：在共享端路由器开启 UPnP，界面「UPnP 映射」应显示「已建立」。
   显示「未建立」说明路由器未响应或功能被关闭。
4. **运营商 CGNAT**：登录路由器查看 WAN 口 IP，若与 `ip.sb` 等网站显示的公网 IP
   不一致，说明处于运营商大内网，外网无法主动连入，请改用中转模式。
5. **UDP 封锁**：部分单位 / 校园 / 酒店网络只放行 TCP，UDP 打洞必然超时。
6. **双方都是 NAT3**：访问端直接打洞超时后会进入「等待回执」并给出 `HQ2-` 回执码；
   把回执码发回共享端，由共享端粘贴提交，即可由共享端先行出站完成双向打洞。
   若回执打洞也超时，说明 UDP 很可能被整段封锁或存在对称 NAT，请改用中转模式。

失败时界面会同时显示本机与对端 NAT 类型，可直接据此判断问题在哪一侧。

## 13. 目录结构

```text
hq-IPlauncher/
├── cmd/
│   ├── hq-IPlauncher/            # Windows 桌面端入口（-server 可转服务端模式）
│   └── hq-IPlauncher-server/     # 无界面中转服务端入口
├── internal/
│   ├── p2p/                      # 连接码、候选收集、打洞、TLS 隧道、本地映射
│   ├── relay/                    # 中转服务端 / 客户端、控制协议、端口池
│   ├── stun/                     # STUN 客户端（RFC 5389 + CHANGE-REQUEST）
│   ├── nat/                      # NAT1-4 类型判定
│   ├── natpmp/                   # NAT-PMP（RFC 6886）
│   ├── upnp/                     # UPnP IGD SOAP 端口映射
│   ├── rudp/                     # 可靠 UDP（选择性 ACK、RTO、AIMD）
│   ├── mux/                      # 多路复用与每流窗口流控
│   ├── link/                     # 单 UDP 套接字按首字节分发
│   ├── aeadchan/                 # X25519 + HKDF + AES-256-GCM 数据报通道
│   ├── tlsutil/                  # 自签身份、TLS 1.3、指纹固定、SAS
│   ├── proto/                    # JSON 帧、连接码、输入校验
│   ├── config/                   # 配置目录、默认值、原子保存
│   ├── logx/                     # 日志、轮转、脱敏
│   ├── app/                      # 模式编排、本地管理 API
│   ├── servercmd/                # 服务端命令行与令牌处理
│   ├── uish/                     # 桌面外壳（ShellExecuteW / 其他平台提示）
│   └── netx/                     # 数据报端点抽象
├── web/                          # go:embed 内嵌前端（index.html / app.css / app.js）
├── docs/
│   ├── DESIGN.md                 # 架构与协议设计
│   └── DEPLOY.md                 # 服务端部署细节
├── scripts/build.ps1             # Windows 一键构建
├── .github/workflows/            # CI 与 Release
├── Makefile
├── go.mod
├── go.sum                        # 空文件（零第三方依赖）
├── README.md
├── SECURITY.md
├── CHANGELOG.md
└── LICENSE
```

更详细的协议字段、状态机与密钥派生路径见 [docs/DESIGN.md](docs/DESIGN.md)。

## 14. 自测与验收

### 14.1 本地检查

```bash
go vet ./...
go test ./...
```

竞态检测需要 CGO 与 gcc（CI 在 ubuntu 上执行）：

```bash
CGO_ENABLED=1 go test -race ./...
```

Fuzz（每个目标 30 秒）：

```bash
go test ./internal/proto -run=^$ -fuzz=FuzzDecodeCode -fuzztime=30s
go test ./internal/proto -run=^$ -fuzz=FuzzReadJSON -fuzztime=30s
go test ./internal/config -run=^$ -fuzz=FuzzParseConfig -fuzztime=30s
```

### 14.2 交叉编译检查

```bash
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H windowsgui" -o dist/hq-IPlauncher.exe ./cmd/hq-IPlauncher
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o dist/hq-IPlauncher-server_linux_amd64 ./cmd/hq-IPlauncher-server
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o dist/hq-IPlauncher-server_linux_arm64 ./cmd/hq-IPlauncher-server
```

### 14.3 功能验收清单

- [ ] 首次启动生成 `config.json` 与「示例隧道」（`TCP+UDP`、`25565`）
- [ ] 深/浅主题与 6 种强调色切换后重启仍保留
- [ ] P2P 共享端能生成 `HQ1-` 连接码，界面显示 NAT 类型与候选数量
- [ ] 连接码 10 分钟后过期，重复使用被拒绝
- [ ] 局域网内 P2P 直连成功，双方 6 位校验码一致
- [ ] TCP 业务与 UDP 业务分别验证可通
- [ ] 中转服务端启动显示控制/数据端口、公网 IP、端口池与一次性令牌
- [ ] 中转客户端首次连接记录指纹，断开后自动重连
- [ ] 访客无需安装即可连接 `公网IP:外网端口`
- [ ] 令牌错误时客户端被拒绝；令牌不出现在日志中
- [ ] 日志可查看、清空、导出，敏感字段已脱敏
- [ ] 单实例：重复启动会复用已运行界面

### 14.4 成功率口径

P2P 成功率按第 11 节口径统计，不把对称 NAT / UDP 被封的场景计入分母，
也不宣称 100%。验收时请记录网络环境（NAT 类型、是否有 IPv6、是否 UPnP），
否则数字没有可比性。

## 15. 已知限制

- 桌面端当前只发布 Windows 构建；Linux 只提供无界面服务端。
  Linux 上运行 `cmd/hq-IPlauncher` 需要手动打开终端打印的地址。
- 中转服务端只有一个共享访问令牌，没有账号系统、多租户与细粒度权限。
- 中转模式不加密「访客 ↔ 服务端」这一段，明文业务仍是明文。
- 端口受限（NAT3）且无公网 IPv6 / UPnP / NAT-PMP 时，直接 P2P 打洞会被 NAT 丢弃，
  需要「回执打洞」（访问端给出 `HQ2-` 回执码、共享端粘贴后反向打洞）；
  对称 NAT（NAT4）与 UDP 被封锁时仍无法直连。
- 端口池允许 `100-65535`，但绑定 `1023` 以下端口需要额外权限。
- 界面由系统浏览器承载，关闭标签页不会退出程序（请使用界面底部的「退出」按钮）。
- 没有自动更新、自动 HTTPS、开机自启（可用系统计划任务实现）。
- 默认运行限制：
  - **可在 `config.json` 的 `server` 节点、桌面端 `POST /api/relay/limits` 或服务端命令行覆盖**：
    `maxClients`（16）、`maxPortsPerTunnel`（64）、`maxVisitorUDP`（512）、`maxVisitorTCP`（512）、
    `handshakeTimeoutSec`（10）、`visitorTimeoutSec`（12）、`visitorIdleSec`（600）、
    `udpPacketsPerSec`（4096）、`udpBurst`（1024）。越界值会自动收敛到安全范围。
  - 无界面服务端也可用命令行覆盖：`-max-clients`、`-max-ports-per-tunnel`、`-max-visitor-udp`、
    `-max-visitor-tcp`、`-handshake-timeout`、`-visitor-timeout`、`-visitor-idle`、`-udp-rate`、`-udp-burst`。
  - 中转服务端/客户端面板展示**近 3 分钟连接数与吞吐趋势**（每 3 秒采样一次，保留 60 点，
    对应 `relayServer.history` / `relayClient.history`）。
  - P2P 侧仍为内置默认：单连接码最多 8 台设备；回执按证书指纹去重且每台设备仅接受一次；
    UDP 逻辑单包上限 64 KiB（超过按分片重组，重组 TTL 3 秒）；mux 单帧写超时 10 秒。

## 16. 鸣谢

本项目各环节的主要参与方如下（按工作阶段列示）：

| 阶段 | 参与方 |
| --- | --- |
| 架构设计 | TRAE |
| 代码编写 | 豆包 |
| 代码审查与修改 | WorkBuddy |
| 测试 | ks好奇、Trusler |
| 最终审核与发布 | ks好奇、Trusler |
| 辅助软件 | VMware |

感谢以上个人与工具为本项目付出的时间与工作。

本项目的维护与版本发布由 ks好奇 负责，对外发布的版本及说明以本仓库正式发布的内容为准。
本鸣谢仅作致谢之用，不构成对 [LICENSE](LICENSE)（GNU GPL v3.0）所授予权利的补充或限制。

安全问题请按 [SECURITY.md](SECURITY.md) 私下报告，不要公开提交 Issue。

## 17. 许可证

本项目使用 [GNU General Public License v3.0](LICENSE)（GPL-3.0）。

```text
Copyright (c) 2026 hq-IPlauncher contributors
```

你可以自由使用、修改、分发本项目（包括商业用途），但分发修改后的衍生作品时
必须以相同的 GPL-3.0 许可证开源，并保留版权声明与许可声明。
本项目按「现状」提供，不附带任何明示或暗示的担保。
