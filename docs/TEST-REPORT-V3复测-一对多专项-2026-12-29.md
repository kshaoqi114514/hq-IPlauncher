# hq-IPlauncher 新构建复测报告（V3 · 全量快速回归 + 一对多专项）

- 被测构建：SHA-256 `8C117D7DF6FBB06B54B24FAC3096D4F82C88FD7A1E99222B36DEE696D5AF79E5`（9,209,856 字节，exe 修改时间 2026-12-29 16:42:10）
- 复测时间：2026-12-29 16:46 — 17:01（UTC+8）
- 环境：宿主机 DESKTOP-7FIC5T9（LAN 192.168.31.182/24）+ VMware 虚拟机 DESKTOP-HVQDFFQ（192.168.23.129/24，VMnet8 NAT，跨网段）；沿用独立 APPDATA 多设备测试台，环境常驻未清理
- 前序构建：V1 `B8F6DD09…`（初测，缺陷 1–5 来源）、V2 `681958AD…`（12/14 PASS）。详见 `TEST-REPORT-多设备与网络场景-完整版-2026-12-29.md`

---

## 1. 结论速览

| 测试块 | 结果 | 说明 |
| --- | --- | --- |
| 全量快速回归（15 项中的 14 个产品项） | **14/14 PASS** | 164 秒（16:46:21–16:50:23）；上一轮遗留的 R5 / R9a / R9b 全部转 PASS |
| R6 短稳测（单独重跑） | **PASS** | fastretest 里该项因**测试台** VM 命令通道超时误报 FAIL；修复测试台后单独重跑：121 采样 0 失败，VM echo p50=173ms / max=318ms |
| **一对多同码专项 E1–E4（本轮重点）** | **4/4 PASS** | 65 秒（16:56:33–16:57:38） |
| 10 分钟连接码过期（V3 实测 601s） | **PASS** | `phase=error`「连接码已过期，请重新生成」、共享端 TCP 端口已释放 |

**一句话**：V3 构建上，V1/V2 已复现过的缺陷 1–4 和 R9b 观察项**全部验证通过**；一对多同码（跨网段 VM 先连 / 同码二次使用 / 重新生成码 / 门控争抢 / 同一共享端接连分享 3 人）全部符合「先到先得、用后即焚、原连接不受影响」。

> 说明：本轮 fastretest 的 1 个 FAIL（R6）和一对多专项首轮 E1/E3 超时，经排查都是**我方测试台脚本问题**（见第 2 节），不是产品缺陷；修复测试台后均已重跑得到 PASS，未改动任何产品代码与配置。

---

## 2. 环境与测试台修复（非产品问题）

"不同网络环境"的模拟方法与初测一致（裁剪连接码里的候选列表，不改 id/psk/fp）：

- **同网段**：宿主机访问端 + 只保留 LAN 候选的码（192.168.31.182）；
- **跨网段**：虚拟机访问端 + 完整码（实测局域网直连到 192.168.31.182）；
- **跨地市（WAN-only）**：只保留 WAN 候选的码（TCP 公网 IP:端口 + STUN UDP 映射）。

本轮排查并修复的测试台问题两处：

1. **`vmctl.ps1` 序号竞态**（导致 fastretest 的 R6、专项重跑 1 的 E1/E3 报 "VM cmd timeout"）：`Send-VmCmd` 读取 `cmd.json` 里的当前 seq 作为基准时偶发被并发占用而读失败，序号归零成 1/2/3…，低于 VM worker 已记录的 `lastSeq`，worker 直接忽略后续所有命令。已改为**读文件重试 + 写文件重试 + 45s 超时**，并在 VM 侧重启 worker（新 pid 2864，`lastSeq` 以中和命令 `{"seq":2000000,"op":"noop"}` 重置）。修复后命令正常。
2. **`onetoMany_extra.ps1` E3 文件占用**：写 `gate.txt`/`cmd.json` 时与 xfer 服务端并发读冲突（"being used by another process"）。已加写重试函数 `Write-Retry`，重跑通过。

另：fastretest 的 R6 中断后，我另写了 `r6_only.ps1` 按同一参数单独重跑（16:58:46–17:01:26），结果见第 5 节。

---

## 3. 全量快速回归（V3，16:46:21–16:50:23，164 秒，14 PASS）

原始记录：`results\fastretest.txt`、`results\fastretest-summary.txt`。

| 项 | 内容 | 结果 | 实测细节 |
| --- | --- | --- | --- |
| R1a | 基线连接（宿主机对） | ✅ PASS | connected，路径 IPv6 直连，SAS 052982 匹配，TCP 3/3、UDP 3/3 |
| R1b | 同码第二次使用 | ✅ PASS | 2.1s 内 `phase=error`，msg=连接失败，数据 0/1（用后即焚） |
| R1c | 原连接不受影响 | ✅ PASS | TCP 3/3、UDP 3/3，共享端仍 connected |
| R2 | 同码并发争抢（LAN vs WAN-only） | ✅ PASS | lane1 connected/数据正常，lane2 `await_receipt`/无数据，bothConnected=False |
| R3 | 三对并发不同码（含跨网段 VM 一对） | ✅ PASS | P1/P2/P3 全部 connected、SAS 各自匹配；P1/P2 数据 TCP/UDP 2/2；P3(VM) 2/2；无串线 |
| R4a | 对端断开后端口释放 | ✅ PASS | accessPhase=stopped「连接已断开」，port28311 LISTEN=False |
| R4b | 同设备同端口重连 | ✅ PASS | HTTP 200，connected，SAS 157629，数据 2/2 |
| R5 | >256 个 UDP 源端口（300 次新源端口） | ✅ **PASS（已修复）** | udpOK=300/300，firstFail=none，failCount=0，TCP 同时正常 |
| R7 | 并发压载 | ✅ PASS | 64×2=128/128、200 并发=200/200、UDP40=40/40、200KB×5=5/5 |
| R8a | 杀访问端进程 | ✅ PASS | 共享端 0.01s 感知，`phase=stopped`「对端已断开连接」 |
| R8b | 杀共享端进程 + 端口释放 + 重连 | ✅ PASS | 0.21s 感知 `stopped`「连接已断开」，port28312 LISTEN=False，重连 connected 数据 2/2 |
| R9a | 坏码被拒后的状态 | ✅ **PASS（已修复）** | HTTP 400；`p2p.phase=error`、`p2p.error=连接码内容损坏，请重新复制`、running=False、busy=False，无运行状态残留 |
| R9b | 篡改 fp 拦截 | ✅ **PASS（已修复）** | 0s 内 `phase=error`，错误「连接码证书指纹与共享端不一致：连接码可能被篡改，或对方已重新生成过连接码；请向对方重新索取连接码」，数据 0/1，共享端保持 waiting；不进 await_receipt |
| R9c | 共享端启动失败状态 | ✅ PASS | 非法端口 HTTP 400「本机端口必须在 1-65535 之间」后 busy=False、running=False、`p2p.phase=stopped`、msg=尚未开始，顶层 error 已清空 |
| R6 | 2.5 分钟短稳测（宿主机对 + 跨网段 VM 对） | ⚠️ 测试台故障 → 单跑 ✅ PASS | fastretest 内因 `vmctl` 序号竞态 `VM cmd timeout (seq=1000341 op=echo)` 报 exception FAIL；修复测试台后 `r6_only.ps1` 单跑：**121 采样 0 失败**，结束两对均 connected，VM echo p50=173ms max=318ms（详见第 5 节） |
| R10 | 10 分钟连接码过期 | ✅ PASS | 16:50:28 `phase=waiting` id=eQl_YeQO-DdZ tcpPort=62083；**after=601s `phase=error`，error=连接码已过期，请重新生成，message=共享已停止，tcpPortStillListening=False** |

---

## 4. 一对多同码专项（本轮重点，4/4 PASS，65 秒）

原始记录：`results\onetoMany-extra.txt`、`results\onetoMany-extra-summary.txt`（16:56:33–16:57:38，exe 同哈希 `8C117D7D…`）。

| 项 | 场景 | 结果 | 关键实测数据 |
| --- | --- | --- | --- |
| E1 | **同码 · 跨网段 VM（full code）先连**，宿主机（LAN-only 同网段）随后用同一码连接 | ✅ PASS | VM：connected，路径 **局域网直连**，sas=704443，echo TCP 2/2、UDP 2/2；宿主机同码尝试：**2.1s 内 `phase=error`**，err=「连接码已失效：共享端已停止，或该连接码已被其他设备使用（对端端口已关闭）；请让对方重新生成连接码」，msg=「连接失败」，data 0/1；**原 VM 连接仍通**：echo TCP 2/2、UDP 2/2，shareSasSame=True |
| E2 | **重新生成连接码**（同一共享端）：旧码是否立刻失效、新码是否可用 | ✅ PASS | 旧码 2.1s 内 `phase=error`（同一失效文案）；新旧 id 不同；新码 HTTP 200 → connected，sas=949241，data 1/1 |
| E3 | **跨网段门控争抢**：同一码、同一时刻，宿主机（LAN-only）vs VM（full code）同时发起 | ✅ PASS | host 胜：connected、data=True、sasMatch=True；VM 侧**未形成第二条连接**（vm=connecting、sasMatch=False、bothConnected=False）。**同步精度备注**：gate 16:56:55.822 释放，VM 侧 connect 请求 16:56:58.272 才到达（约 2.4s，为 VM worker 轮询延迟）→ 该轮更接近"先后脚"而非毫秒级同刻；毫秒级同刻争抢请看 R2（LAN vs WAN-only）及初测 1.2（同机/跨网段 gate 间隔 10–20ms，3/3 先到者胜） |
| E4 | **同一共享端依次分享给 3 位不同访客**（每次生成新码） | ✅ PASS | 3 个 id 互不相同（ZW52F0S08VLg / X0dV1i7iv9m2 / oXyXNiKUzAdG），均 connected，数据均 True |

**一对多同码行为汇总（跨 V1/V2/V3 三次构建的实测口径）**

- 同码只能成功一次：首个到达者建立连接（无论它来自同网段 LAN、跨跨网段 VM 局域网直连还是 WAN-only）。
- 后续同码尝试：V3 上 **2.1s 内 `phase=error`** 并带明确中文原因（V1 是干等 ~10s 进 await_receipt，V2 改到 2.6s，V3 稳定 2.1s）；不会踢掉/影响已建立的首连，也不会出现双端同时 connected。
- 共享端重新生成码后：旧码 2.1s 内 error；新码立即可用（新 id、新 SAS），原首连（若存在）不受影响。
- 同一共享端可反复接待多位不同访客（每人一个新码），访客 id 两两不同、数据不串线（E4 + R3 已覆盖）。
- 跨网段 VM 访问端到宿主机共享端始终走 **局域网直连**（sas 与共享端一致），一对多下无路径降级。

---

## 5. 稳定性（V3）

- **R6 短稳测（单跑，16:58:46–17:01:26）**：两条隧道并行——宿主机对（IPv6 直连）+ 跨网段 VM 对（局域网直连）。60s 流量 → 30s 完全空闲 → 60s 流量：**121 采样 0 失败**，结束两对均 `connected`；VM 侧 echo 往返（含测试通道开销）p50=173ms、max=318ms。**空闲 30s 未导致断链，无采样失败**。
- **R7 并发压载**：64×2=128/128、200 并发=200/200、UDP 40/40、200KB 大包×5=5/5 全通过。
- **R8 异常中断**：杀访问端 → 共享端 0.01s 感知 stopped；杀共享端 → 0.21s 感知 stopped、本地监听端口立即释放、同设备重连成功。
- **R10 连接码 10 分钟过期**：601s 实测 `phase=error`「连接码已过期，请重新生成」、`tcpPortStillListening=False`（共享端端口释放）。
- **R5 长稳相关修复验证**：300 个不同源端口的 UDP 数据报 300/300 全部转发成功（V1 在这里第 257 次开始静默丢包）。代码组另附了对应单测（`fixes2_test.go` 300 源端口 / 270 访客回包、`api_state_test.go` 坏码状态），其 go test/go vet 结果未由本测试复核，本报告只认实测。

---

## 6. 缺陷修复跟踪（V1 → V2 → V3）

| # | 级别 | 问题 | V2（16:23 构建） | V3（本轮，16:42 构建） | 证据 |
| --- | --- | --- | --- | --- | --- |
| 1 | 高 | 访问端 UDP 访客映射表 256 上限不清理，第 257 个新源端口起新访客 UDP 被静默丢弃（TCP 正常） | ❌ 仍失败（258/270，firstFail=257） | ✅ **已修复** | R5：udpOK=300/300，firstFail=none，failCount=0 |
| 2 | 高 | 对端先断开后访问端监听端口不释放，同设备重连 400 | ✅ 已修复 | ✅ 保持通过 | R4a/R4b/R8b：LISTEN=False，重连 connected 数据 2/2 |
| 3 | 中 | 已用/已失效的连接码再次连接要干等 ~10s 进 await_receipt | ✅ 已修复（2.6s error） | ✅ 保持通过，文案更明确 | R1b/E1/E2：2.1s `phase=error` + 「…请让对方重新生成连接码」 |
| 4 | 低 | 坏码被拒后 `p2p.phase` 残留 connecting | ❌ 仍失败 | ✅ **已修复** | R9a：`p2p.phase=error`，p2p.error 有原因，running/busy=False |
| 5 | 观察 | 篡改 fp 的码 ~10s 进 await_receipt，无明确"指纹不匹配"提示 | ✅ 未连接、共享端 waiting | ✅ **已修复为快速失败** | R9b：0s 内 `phase=error`，提示含「连接码证书指纹与共享端不一致…」；共享端保持 waiting |
| 6 | 低（新增） | 共享端启动失败（非法端口）后状态是否残留 | 未测 | ✅ PASS | R9c：HTTP 400 后 busy=False/running=False/`p2p.phase=stopped`/msg=尚未开始 |

---

## 7. 确定与需要进一步验证的

**确定（有实测原始记录）**
- 本报告所有 PASS/FAIL 均来自宿主机 + VMware 虚拟机上的真实运行数据，原始记录在 `C:\Users\zhaep\AppData\Local\Temp\hqip-net-test\results\`（`fastretest.txt`、`fastretest-summary.txt`、`onetoMany-extra.txt`、`onetoMany-extra-summary.txt`、`r6-standalone.txt`、`ft-expiry.txt`）。
- V3 构建上：R5（UDP 300/300）、R9a（坏码 error 态）、R9b（篡改 fp 0s 快速失败 + 指纹文案）、R9c 全部由 FAIL/观察 转 PASS；缺陷 1–4 全部验证通过。
- 一对多同码专项 E1–E4 **4/4 PASS**（跨网段先连后同码被拒 2.1s 且原连不受影响 / 重新生成码旧死新通 / 门控争抢单连接 / 同一共享端依次 3 访客 3 新码）。
- 稳定性：R6 单跑 121 采样 0 失败（含 30s 空闲、跨网段 VM 隧道）；R7 128/128、200/200、UDP 40/40、200KB×5；R8 0.01s / 0.21s 感知并释放端口；R10 601s 过期 + 端口释放。
- fastretest 内的唯一 FAIL（R6）与专项首轮 E1/E3 是测试台脚本问题（`vmctl.ps1` 序号竞态、`gate.txt` 写占用），已修复并重跑；未改产品代码。
- 测试环境按用户要求**保持常驻未清理**（xfer 28500、mock 28101–28103、VM worker 2864 等仍在运行；代码组的用户实例 2764 全程未被触碰）。

**需要进一步验证 / 局限**
- 真实跨城市 / 跨运营商链路（延迟、丢包、CGNAT、跨运营商 IPv6）仍未测——本次是单机 + VMware 跨子网 + 候选裁剪模拟。
- 跨 VM 的 HQ2 回执打洞仍因 VM Windows 防火墙拦入站 UDP 未能验证（同机 WAN-only 模拟的 HQ2 打洞是 V1 通过的 0.5s）。
- E3 的门控"同刻"受 VM worker 轮询延迟影响（本轮实测先后脚间隔约 2.4s），**严格毫秒级同刻**的争抢证据来自 R2（同机 LAN vs WAN-only）和 V1 初测 1.2（同机/跨网段 gate 10–20ms 间隔 3/3）；跨网段真正同刻（<50ms）未在新构建上复现。
- V3 上只做了 2.5 分钟双隧道短稳测 + 瞬时压载；**16 分钟级别长时保活/长稳观察是 V1 上做的**，V3 未重做（如需可后台跑 `soak.ps1`）。
- 全程通过本地 HTTP API 驱动验证，未逐项核对浏览器 UI 的文案呈现（新的失效/指纹提示文案的 UI 展示需 UI 组确认）。
- 中转（relay）模式不在本项范围，由另一智能体覆盖。

---

## 附：本轮测试台与原始记录

- 测试台根目录：`C:\Users\zhaep\AppData\Local\Temp\hqip-net-test`（常驻未清理）
- V3 原始记录：`results\fastretest.txt`、`fastretest-summary.txt`、`onetoMany-extra.txt`、`onetoMany-extra-summary.txt`、`r6-standalone.txt`、`ft-expiry.txt`
- 脚本：`fastretest.ps1`（15 项主回归）、`onetoMany_extra.ps1`（E1–E4 一对多专项，已加写重试）、`r6_only.ps1`（R6 单跑）、`ft_expiry.ps1`、`netlib.ps1`、`vmctl.ps1`（已修序号竞态重试）、`soak.ps1`、`expiry.ps1`、初测 `test1a~3c.ps1`
- 历史构建记录（V1/V2）沿用既有的 `TEST-REPORT-多设备网络场景-2026-12-29.md` 与 `TEST-REPORT-多设备与网络场景-完整版-2026-12-29.md`