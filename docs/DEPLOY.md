# 服务端部署指南

本文面向**公网 IP 中转模式（模式 B）**的部署者。P2P 模式不需要服务器，
不需要阅读本文。

- 服务端二进制：`hq-IPlauncher-server`（Linux amd64 / arm64）
- 也可用 Windows 桌面端以无界面模式运行：`hq-IPlauncher.exe -server ...`
- 服务端不做 HTTP 服务，**不要**套 Nginx / Apache 反向代理

## 1. 前置条件

| 项目 | 要求 |
| --- | --- |
| 操作系统 | Linux（amd64 或 arm64），主流发行版均可 |
| 网络 | 具备公网 IPv4，且云厂商安全组 / 防火墙允许入方向 |
| 权限 | 能创建专用用户、写 `/opt` 与 `/etc`（或使用有写权限的目录） |
| 端口 | 控制端口、数据端口、隧道端口范围均可绑定（`100-65535`） |
| 时间 | 系统时间准确（TLS 握手依赖时间，建议启用 NTP） |

> 端口池允许 `100-65535`。若把范围设到 `1023` 以下，需要 root 或
> `CAP_NET_BIND_SERVICE`；推荐使用 `1024` 以上端口。

## 2. 端口规划

| 端口 | 协议 | 是否必须 | 用途 |
| --- | --- | --- | --- |
| `7000` | TCP | 是 | 控制通道（TLS 1.3 双向认证 + JSON 帧） |
| `7002` | TCP + UDP | 是 | 客户端数据通道（TCP 转发 + AEAD UDP 数据报） |
| `25565` | TCP + UDP | 按需 | 隧道外网端口（默认池 `25565-25565`） |
| 自定义范围 | TCP + UDP | 按需 | 若 `-port-start/-port-end` 设为范围，需整体放行 |

注意事项：

- 数据端口不能与控制端口相同，否则服务端拒绝启动。
- 隧道端口范围**不要**包含 `7000` / `7002`，避免与自身监听冲突。
- 单隧道最多 64 个外网端口；端口池越大，可同时登记的隧道越多。

## 3. 安装

以下示例使用：

- 程序目录：`/opt/hq-IPlauncher`
- 配置目录：`/etc/hq-IPlauncher`
- 运行用户：`hqip`
- 运行用户主目录：`/var/lib/hq-ipLauncher`（用于存放身份证书与日志）

### 3.1 创建用户与目录

```bash
sudo useradd --system --home /var/lib/hq-IPlauncher --shell /usr/sbin/nologin hqip
sudo mkdir -p /opt/hq-IPlauncher /etc/hq-IPlauncher /var/lib/hq-ipLauncher
sudo chown -R hqip:hqip /etc/hq-IPlauncher /var/lib/hq-ipLauncher
sudo chmod 750 /etc/hq-IPlauncher /var/lib/hq-ipLauncher
```

### 3.2 安装二进制

```bash
sudo install -m 0755 hq-IPlauncher-server_linux_amd64 /opt/hq-IPlauncher/hq-IPlauncher-server
# arm64 机器改用 hq-IPlauncher-server_linux_arm64
/opt/hq-IPlauncher/hq-IPlauncher-server -h
```

### 3.3 首次启动并记录令牌

首次启动且未指定 `-token` 时，程序会生成随机令牌并**只显示一次**：

```bash
sudo -u hqip env HOME=/var/lib/hq-ipLauncher \
  /opt/hq-IPlauncher/hq-IPlauncher-server \
  -config /etc/hq-IPlauncher/server.json \
  -control-port 7000 -data-port 7002 \
  -port-start 25565 -port-end 25565 \
  -public-ip 1.2.3.4
```

输出中会出现：

```text
============================================================
  hq-IPlauncher 公网中转服务端 1.0.002
------------------------------------------------------------
  控制端口：7000/tcp    数据端口：7002/tcp+udp
  公网地址：1.2.3.4
  隧道端口池：25565-25565
  配置文件：/etc/hq-IPlauncher/server.json
------------------------------------------------------------
  访问令牌（本次自动生成，仅显示一次，请妥善保存）：
  XXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX
============================================================
```

按 `Ctrl+C` 停止。令牌哈希与盐已写入 `server.json`，下次启动不再显示明文。
**请立即把令牌保存到密码管理器**；丢失后的处理见第 9 节。

### 3.4 参数说明

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `-listen` | `0.0.0.0` | 监听地址 |
| `-control-port` | `7000` | 控制端口（100-65535） |
| `-data-port` | `7002` | 数据端口（100-65535，不能与控制端口相同） |
| `-public-ip` | 空 | 公网 IP；留空时通过 STUN 自动探测 |
| `-token` | 空 | 访问令牌；留空则复用已保存哈希或自动生成 |
| `-port-start` | `25565` | 隧道外网端口范围起始 |
| `-port-end` | `25565` | 隧道外网端口范围结束 |
| `-config` | 配置目录/`server.json` | 配置文件路径 |
| `-stun` | 内置列表 | STUN 服务器，逗号分隔（不带端口时补 `:3478`） |

> 身份证书 `relay-server.crt` / `relay-server.key` 写在**运行用户主目录**下的
> `~/.config/hq-IPlauncher/`，由 `HOME` 决定，而不是 `-config` 所在目录。
> 迁移或重装时务必保留该目录，否则证书变化会导致所有客户端指纹固定失败。

## 4. systemd 部署（推荐）

创建 `/etc/systemd/system/hq-IPlauncher.service`：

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
ExecStart=/opt/hq-IPlauncher/hq-IPlauncher-server \
  -config /etc/hq-IPlauncher/server.json \
  -listen 0.0.0.0 \
  -control-port 7000 \
  -data-port 7002 \
  -port-start 25565 \
  -port-end 25565
Restart=on-failure
RestartSec=3
LimitNOFILE=1048576
KillSignal=SIGTERM
TimeoutStopSec=10
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=/etc/hq-IPlauncher /var/lib/hq-ipLauncher

[Install]
WantedBy=multi-user.target
```

启用并启动：

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now hq-IPlauncher
sudo systemctl status hq-IPlauncher
sudo journalctl -u hq-IPlauncher -f
```

说明：

- `Type=simple` 与程序行为一致：前台运行，收到 `SIGTERM` 后优雅退出。
- `Restart=on-failure` 覆盖崩溃与异常退出；正常停止不会反复拉起。
- `LimitNOFILE` 提高文件描述符上限，避免大量访客连接时 `too many open files`。
- `User=hqip` 为专用低权限用户；若改用 `nobody`，需确保其 `HOME` 可写，
  否则无法创建配置目录与证书。
- `ProtectSystem=strict` 将根文件系统设为只读，因此必须显式列出
  `ReadWritePaths`，否则无法写配置与证书。
- 若把 `-port-start` 设为 `100-1023`，需要额外授予绑定低端口能力，
  推荐直接使用 1024 以上端口。

常用操作：

```bash
sudo systemctl restart hq-IPlauncher
sudo systemctl stop hq-IPlauncher
sudo systemctl disable --now hq-IPlauncher
```

## 5. 宝塔面板部署

### 5.1 方式一：通用项目

1. 上传 `hq-IPlauncher-server_linux_amd64` 到 `/www/wwwroot/hq-IPlauncher/`，
   重命名为 `hq-IPlauncher-server` 并赋予执行权限：

   ```bash
   chmod +x /www/wwwroot/hq-IPlauncher/hq-IPlauncher-server
   ```

2. 面板进入「网站」→「其他项目」→「通用项目」→「添加通用项目」。
3. 项目名称填 `hq-IPlauncher`，项目目录选择 `/www/wwwroot/hq-IPlauncher`。
4. 启动命令填：

   ```bash
   /www/wwwroot/hq-IPlauncher/hq-IPlauncher-server -config /www/wwwroot/hq-IPlauncher/server.json -control-port 7000 -data-port 7002 -port-start 25565 -port-end 25565
   ```

5. 运行用户建议选择 `www` 或专用用户；若选 `www`，需保证其主目录可写，
   或显式设置 `HOME`（见下方注意）。
6. 保存并启动。首次启动后在项目日志中查找「访问令牌」并妥善保存。

注意：

- 通用项目默认以所选用户运行，`HOME` 可能不可写。可在启动命令前加
  `HOME=/www/wwwroot/hq-IPlauncher`（该用户需有写权限），
  确保证书目录 `$HOME/.config/hq-IPlauncher` 可创建。
- 通用项目通常按 Web 项目处理，**不要**为它配置域名、反向代理或 SSL，
  本服务不是 HTTP 服务，套反代会直接导致协议不可用。

### 5.2 方式二：Supervisor 管理器

1. 在「软件商店」安装「Supervisor 管理器」。
2. 添加守护进程：
   - 名称：`hq-IPlauncher`
   - 运行目录：`/www/wwwroot/hq-IPlauncher`
   - 启动命令：`/www/wwwroot/hq-IPlauncher/hq-IPlauncher-server -config /www/wwwroot/hq-IPlauncher/server.json -control-port 7000 -data-port 7002 -port-start 25565 -port-end 25565`
   - 运行用户：`www`（或专用用户）
   - 进程数量：`1`
3. 启动后查看日志，记录首次生成的令牌。

### 5.3 方式三：计划任务（Shell 脚本）

1. 「计划任务」→「添加任务」→ 任务类型「Shell 脚本」。
2. 执行周期选择「N 分钟」并设为 `1`，脚本内容先判断进程是否存活：

   ```bash
   pgrep -f hq-IPlauncher-server >/dev/null && exit 0
   cd /www/wwwroot/hq-IPlauncher
   HOME=/www/wwwroot/hq-IPlauncher nohup ./hq-IPlauncher-server \
     -config ./server.json -control-port 7000 -data-port 7002 \
     -port-start 25565 -port-end 25565 >> ./server.out 2>&1 &
   ```

3. 该方式只是「定时拉起」，不具备 systemd 的优雅停止与日志管理，仅作兜底。

### 5.4 放行端口

宝塔「安全」页面放行：

- `7000/tcp`
- `7002/tcp` 与 `7002/udp`
- `25565/tcp` 与 `25565/udp`（或你配置的隧道端口范围，TCP 与 UDP 都要放行）

同时别忘了云厂商安全组（见第 6 节）。

## 6. 防火墙与安全组

### 6.1 ufw（Ubuntu / Debian）

```bash
sudo ufw allow 7000/tcp
sudo ufw allow 7002/tcp
sudo ufw allow 7002/udp
sudo ufw allow 25565/tcp
sudo ufw allow 25565/udp
sudo ufw status verbose
```

若使用端口范围：

```bash
sudo ufw allow 25600:25610/tcp
sudo ufw allow 25600:25610/udp
```

### 6.2 firewalld（CentOS / RHEL / Rocky）

```bash
sudo firewall-cmd --permanent --add-port=7000/tcp
sudo firewall-cmd --permanent --add-port=7002/tcp
sudo firewall-cmd --permanent --add-port=7002/udp
sudo firewall-cmd --permanent --add-port=25565/tcp
sudo firewall-cmd --permanent --add-port=25565/udp
sudo firewall-cmd --reload
sudo firewall-cmd --list-all
```

范围端口：

```bash
sudo firewall-cmd --permanent --add-port=25600-25610/tcp
sudo firewall-cmd --permanent --add-port=25600-25610/udp
```

### 6.3 iptables

```bash
sudo iptables -A INPUT -p tcp --dport 7000 -j ACCEPT
sudo iptables -A INPUT -p tcp --dport 7002 -j ACCEPT
sudo iptables -A INPUT -p udp --dport 7002 -j ACCEPT
sudo iptables -A INPUT -p tcp --dport 25565 -j ACCEPT
sudo iptables -A INPUT -p udp --dport 25565 -j ACCEPT
```

持久化（Debian 系）：

```bash
sudo apt install iptables-persistent
sudo netfilter-persistent save
```

### 6.4 云安全组

阿里云、腾讯云、华为云、AWS、Oracle Cloud 等还需在控制台放行**入方向**：

| 协议 | 端口 | 来源 |
| --- | --- | --- |
| TCP | 7000 | `0.0.0.0/0` |
| TCP | 7002 | `0.0.0.0/0` |
| UDP | 7002 | `0.0.0.0/0` |
| TCP | 25565（或端口范围） | `0.0.0.0/0` |
| UDP | 25565（或端口范围） | `0.0.0.0/0` |

Oracle Cloud 等默认使用 iptables 而非 ufw，需要同时修改安全列表与实例内规则。

### 6.5 关于 Nginx

本服务使用自定义 TCP/UDP 协议（TLS 直接跑在 TCP 上，帧为长度前缀 JSON），
**不是 HTTP/WebSocket**。因此：

- 不要配置 Nginx 反向代理、域名或证书；
- 不要开启「强制 HTTPS」；
- 若 80/443 已被 Web 服务占用，不影响本服务，因为端口完全不同。

## 7. nohup 方式（临时/测试）

```bash
cd /opt/hq-IPlauncher
nohup ./hq-IPlauncher-server \
  -config /etc/hq-IPlauncher/server.json \
  -control-port 7000 -data-port 7002 \
  -port-start 25565 -port-end 25565 \
  >> /var/log/hq-IPlauncher.out 2>&1 &
echo $! | sudo tee /run/hq-IPlauncher.pid
```

停止：

```bash
sudo kill "$(cat /run/hq-IPlauncher.pid)"
```

适用于验证连通性；生产环境建议使用 systemd。

## 8. Windows 无界面服务端

在 Windows 上以服务端模式运行桌面端 exe：

```powershell
.\hq-IPlauncher.exe -server -control-port 7000 -data-port 7002 `
  -port-start 25565 -port-end 25565 -public-ip 1.2.3.4
```

- 配置与证书位于 `%APPDATA%\hq-IPlauncher\`
- 令牌显示在控制台窗口，仅一次
- 关闭控制台即停止服务；长期运行建议注册为计划任务或 Windows 服务

## 9. 日志、升级与备份

### 9.1 日志

- 程序日志：`$HOME/.config/hq-IPlauncher/app.log`（运行用户主目录下），
  单文件超过 2 MiB 轮转；同时输出到标准输出。
- systemd：`journalctl -u hq-IPlauncher -f`
- 宝塔：项目日志或 `server.out`
- 服务端每 30 秒输出一次在线客户端与隧道统计。

### 9.2 升级

```bash
sudo systemctl stop hq-IPlauncher
sudo install -m 0755 hq-IPlauncher-server_linux_amd64 /opt/hq-IPlauncher/hq-IPlauncher-server
sudo systemctl start hq-IPlauncher
sudo systemctl status hq-IPlauncher
```

- 升级**不要**删除 `server.json` 与 `$HOME/.config/hq-IPlauncher/relay-server.*`，
  否则令牌与证书会变化。
- 客户端固定的服务端指纹若因证书重建而变化，需要在客户端清除 `relayServerFP`
  后重新连接一次（见第 10 节）。

### 9.3 备份

需要备份的文件：

- `/etc/hq-IPlauncher/server.json`（含令牌哈希与盐）
- `$HOME/.config/hq-IPlauncher/relay-server.crt` 与 `relay-server.key`（权限 0600）

丢失 `server.json` 会导致令牌失效；丢失证书会导致所有客户端指纹固定失败。

## 10. 常见故障排查

### 10.1 端口被占用

现象：启动失败，提示「控制端口监听失败」「数据端口监听失败」。

```bash
sudo ss -lntup | grep -E ':(7000|7002|25565)\b'
```

处理：停止占用进程，或改用其他端口（控制端口、数据端口、端口池都要同步修改）。

### 10.2 令牌丢失

现象：客户端提示「认证失败」。

任选一种方式重置：

```bash
# 方式一：用新令牌启动一次，程序会把新的哈希与盐写回 server.json
sudo systemctl stop hq-IPlauncher
sudo -u hqip env HOME=/var/lib/hq-ipLauncher \
  /opt/hq-IPlauncher/hq-IPlauncher-server -config /etc/hq-IPlauncher/server.json \
  -token '你的新令牌'
# 看到启动横幅、确认端口正常后按 Ctrl+C
sudo systemctl start hq-IPlauncher
```

```bash
# 方式二：把配置移到备份（会回退到默认端口与端口池），重启后自动生成新令牌
sudo systemctl stop hq-IPlauncher
sudo mv /etc/hq-IPlauncher/server.json /etc/hq-IPlauncher/server.json.bak
sudo systemctl start hq-IPlauncher
sudo journalctl -u hq-IPlauncher -n 30
```

注意：

- 方式二会丢失自定义的端口池设置，需要重新在 `ExecStart` 中指定，
  或再次修改 `server.json`。
- 方式一中的 `-token` 会短暂出现在进程列表中，重置完成后不要让服务长期带该参数运行。
- 令牌重置不会改变 `relay-server.crt/.key`，客户端已固定的服务端指纹仍然有效。
- 若手动编辑 `server.json` 删除 `tokenHash` / `tokenSalt`，请注意同时处理 JSON 逗号，
  否则文件会解析失败；不确定时优先使用上面两种方式。

### 10.3 公网 IP 探测失败

现象：启动信息显示「公网地址：127.0.0.1」或明显错误。

原因：STUN 查询失败（UDP 3478 出方向被限制、DNS 异常），且回退探测也失败。

处理：

```bash
# 显式指定公网 IP
/opt/hq-IPlauncher/hq-IPlauncher-server -public-ip 1.2.3.4 ... 

# 或换一组 STUN
/opt/hq-IPlauncher/hq-IPlauncher-server -stun stun.cloudflare.com:3478,stun.l.google.com:19302 ...
```

公网 IP 错误会导致客户端拿到错误地址，访客无法连接。

### 10.4 UDP 不通

现象：TCP 隧道可用，UDP 业务（如 Minecraft Bedrock）无响应。

检查：

```bash
sudo ss -lnup | grep -E ':(7002|25565)\b'
sudo tcpdump -ni any udp port 7002 -c 20
```

- 确认 `7002/udp` 与隧道端口 `udp` 已放行（ufw / firewalld / 云安全组三处）。
- 确认客户端隧道协议为 `UDP` 或 `TCP+UDP`。
- 部分云厂商对 UDP 有额外限制或清洗策略，可尝试更换端口。

### 10.5 客户端提示「TLS 握手失败，请确认服务端地址与指纹」

可能原因：

- 客户端固定了旧指纹，而服务端证书已重建（例如重装、删除配置目录）；
- 连接到了错误的地址或端口（把 7002 当成控制端口）；
- 服务端时间偏差过大。

处理：确认服务端证书未被意外替换；如确属重建，在客户端配置中清除
`relayServerFP`（或更换服务端地址后程序会自动清空），重新连接以重新记录指纹。

### 10.6 权限问题

现象：提示「创建配置目录失败」「保存服务端配置失败」「加载服务端证书失败」。

处理：

```bash
sudo chown -R hqip:hqip /etc/hq-IPlauncher /var/lib/hq-ipLauncher
sudo chmod 750 /etc/hq-IPlauncher /var/lib/hq-ipLauncher
```

并确认 systemd 中的 `HOME` 指向可写目录，`ReadWritePaths` 覆盖所有需要写入的路径。

### 10.7 客户端频繁重连

- 检查控制端口 7000 是否稳定可达（中间设备可能断开长连接）。
- 控制通道读超时为 90 秒，客户端会发送 `ping` 保活；若链路上有严格的空闲断开策略，
  需要放宽。
- 查看服务端日志中的「客户端已连接」「认证失败」记录定位原因。

### 10.8 端口池耗尽

现象：客户端登记隧道时提示端口不足或分配失败。

处理：扩大 `-port-start` / `-port-end` 范围并放行对应端口；或减少同时启用的隧道。

## 11. 运行检查清单

- [ ] `systemctl status hq-IPlauncher` 为 `active (running)`
- [ ] 启动日志显示正确的公网 IP、控制端口、数据端口、端口池
- [ ] 令牌已保存到安全位置
- [ ] `7000/tcp`、`7002/tcp`、`7002/udp`、隧道端口 TCP+UDP 均已放行
- [ ] 客户端能连接并登记隧道，界面显示分配到的外网端口
- [ ] 访客可用 `公网IP:外网端口` 访问，TCP 与 UDP 分别验证
- [ ] 已配置日志查看方式与升级备份流程
