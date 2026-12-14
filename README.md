# LANParty

[![CI](https://github.com/ljyloi/lanparty/actions/workflows/ci.yml/badge.svg)](https://github.com/ljyloi/lanparty/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/ljyloi/lanparty)](https://github.com/ljyloi/lanparty/releases/latest)
[![Pages](https://img.shields.io/badge/docs-GitHub%20Pages-0284c7)](https://ljyloi.github.io/lanparty/)

面向游戏玩家的轻量级、可自托管虚拟局域网 P2P 联机工具（基于用户态 WireGuard），把散落各地的朋友连进同一张 `10.10.0.0/24` 局域网，支持《文明 6》《Minecraft》《幻兽帕鲁》《星露谷物语》《泰拉瑞亚》《饥荒联机版》等局域网派对游戏。

**[项目主页](https://ljyloi.github.io/lanparty/)** · **[桌面界面预览](https://ljyloi.github.io/lanparty/gui-preview.html)** · **[在线使用手册](https://ljyloi.github.io/lanparty/guide.html)** · **[穿透原理 Lab](https://ljyloi.github.io/lanparty/how-it-works.html)** · **[下载最新版本](https://github.com/ljyloi/lanparty/releases/latest)**

---

## 核心特性

- **房主星型拓扑（Hub-and-Spoke）**：建连复杂度从 O(N²) 降为 O(N)，房主固定 `10.10.0.1`，玩家只需配置 1 个 Peer；房主用户态自动完成玩家间三层转发。
- **4-over-6 优先 + 三端代理 TUN 绕过 + UPnP & 对称 NAT 穿透**：内网统一 IPv4 `10.10.0.0/24`，外层 Happy Eyeballs 自动择优：`LAN 直连 > IPv6 直连 > 公网 IPv4 / UPnP & NAT-PMP / 对称打洞（端口预测 / 生日悖论 / 双端反对角预打洞） > VPS 加密中继`。Windows / macOS / Linux 均支持 Clash / Mihomo / sing-box 代理 TUN 与 Fake-IP DNS 自动绕过，严格优选物理网卡非废弃公网 IPv6，并支持并行 RFC 5389 STUN 兜底 NAT 分类。
- **局域网游戏原生适配**：自动捕获并加密单播透传广播/组播发现包（如文明 6 `255.255.255.255`、Minecraft `224.0.2.60`），内置 6 款游戏一键预设；Windows 启动自动配置虚拟网卡与防火墙放行规则，全程零黑窗弹窗。
- **一体化联机大厅与一键口令**：启动连接信令自动完成双栈网络体检与大厅加载（进房才建立虚拟网卡连接），支持随时断开/切换信令节点；房主复制 `LP1-...` 房间口令，朋友粘贴即可免填服务器与密码一键入房；内置可折叠拓扑图、事件流与隧道内加密测速。
- **开黑语音频道（大厅免提权开麦 + 房主掉线不断麦 + 设备热切换）**：未进游戏即可在大厅语音频道免 TUN / 免提权直接开麦；房内默认走房主网络（Host SFU，零 VPS 流量），房主离线或弱网时 `< 1.5s` 自动容灾切至 VPS 语音中转不断麦；全程 `roomcrypto` 端到端加密，内置降噪/回声消除/AGC、每人独立调音（0%~200%）、全局 PTT、本地试麦、麦克风/耳机热切换、一键试听耳机与热插拔自动恢复。
- **房间游戏/文件互传（点对点 + 拖拽共享架 + 按需直连）**：同时支持 1v1 点对点发送与房间共享架（支持系统文件/文件夹原生拖拽上架，文件零上传至 VPS）；内置 `LPB1` 小文件流式打包、大文件分块断点续传与 Mod 增量同步；非房主大文件互传自动协商按需临时 `/32` 直连（严格禁止回落 VPS 中继），叠加「游戏保护」路径感知限速与 `InterceptTUN` P0 语音绝对优先调度，传游戏不卡麦不卡顿。
- **三端原生系统托盘 & 端到端加密零残留**：Windows / macOS / Linux 零依赖原生系统托盘（支持关闭收进托盘后台挂机、托盘快捷闭麦/复制口令与活动会话防误关确认）及全局快捷键；WireGuard 端到端加密（中继无法解密流量），退出自动清理网卡与临时路由。

---

## 快速开始

### 1. 玩家使用（下载客户端）

从 [GitHub Releases](https://github.com/ljyloi/lanparty/releases/latest) 下载对应系统的便携版 GUI（约 4 MB）：

- **Windows (amd64)**：下载 **`LANParty-Setup-windows-amd64.exe`** 双击安装（已内置官方签名 `wintun.dll` 与 UAC 提权清单，自动创建桌面/开始菜单快捷方式，可在「设置 → 应用」干净卸载）；也提供同样内置 `wintun.dll` 的免安装绿色版 `lanparty-gui-windows-amd64.zip`。
- **macOS (Apple Silicon / Intel)**：解压 `LANParty.app`（无需额外驱动），终端执行：
  ```bash
  xattr -dr com.apple.quarantine ./LANParty.app
  sudo ./LANParty.app/Contents/MacOS/lanparty-gui
  ```
- **Linux (amd64)**：授予 `CAP_NET_ADMIN` 后普通用户启动：
  ```bash
  sudo setcap cap_net_admin=ep ./lanparty-gui && ./lanparty-gui
  ```

> 详细建房流程、6 款热门游戏进房方法、遥测指标解读与排障 FAQ 请见 **[在线使用手册](https://ljyloi.github.io/lanparty/guide.html)**（或 [docs/user-guide.md](docs/user-guide.md)）。

### 2. 自托管 VPS 服务端（一键部署）

准备一台带公网 IP 的轻量 VPS（推荐双栈 IPv4 + IPv6），开放 **`80/tcp`、`443/tcp`、`3478/udp`、`3479/udp`**，将域名解析到该 VPS（若用 Cloudflare 请关闭橙色云朵代理、选「仅 DNS / DNS Only」）后运行：

```bash
git clone https://github.com/ljyloi/lanparty.git && cd lanparty
LANPARTY_DOMAIN=party.example.com LANPARTY_SECRET=your_secret docker compose up -d --build
```

> 暂没有域名也可直接用纯 IP + Caddy 短期 IP 证书快速起步，裸机 Linux 部署、`/api/stats` 监控接口、限流参数及 CLI 完整参数速查见 [使用手册 · VPS 部署](docs/user-guide.md#8-自托管-vps-部署指南)。

### 3. 从源码构建与测试

```bash
# 全量竞态测试（含端到端 WireGuard 互通与隧道内测速）
go test -race ./...

# 构建服务端、CLI 与便携 GUI（前端资产已内嵌，无需 npm）
go build -o bin/lanparty-server ./cmd/server
go build -o bin/lanparty-agent ./cmd/agent
go build -tags production -o bin/lanparty-gui ./cmd/gui   # Linux 需加 webkit2_41 tag
```

Linux 单机多命名空间游戏流量烟雾测试：`sudo python3 internal/agent/linux_game_smoke.py bin/lanparty-server bin/lanparty-agent`。

---

## 文档导航

| 文档 | 说明 |
| --- | --- |
| [项目主页](https://ljyloi.github.io/lanparty/) | 交互式星型拓扑展示、四端快速上手与游戏速查 |
| [桌面界面预览](https://ljyloi.github.io/lanparty/gui-preview.html) | 在线体验真实桌面端 GUI（成员表、可折叠拓扑、双模语音与设备切换、共享架与主题切换） |
| [使用手册（网页版）](https://ljyloi.github.io/lanparty/guide.html) / [Markdown](docs/user-guide.md) | 安装配置、游戏联机实操、开黑语音、文件互传、系统托盘与快捷键、VPS 部署与排障 FAQ |
| [穿透原理 Lab](https://ljyloi.github.io/lanparty/how-it-works.html) | 交互式演示：4-over-6 封装、单端口字节分流、双端对称反对角与生日悖论模拟器 |
| [NAT 穿透技术白皮书](docs/nat-traversal.md) | 双端口 NAT 分类算法、对称型穿透数学推导与学术论文参考 |
| [架构与协议设计](docs/design.md) | 整体架构、信令与 UDP 帧格式、TUN 拦截、语音/文件互传与 P0 QoS 概览 |
| [语音与文件互传详细设计](docs/voice-and-transfer-design.md) | 双模 SFU 开黑语音容灾、端到端加密、点对点/共享架互传与按需 `/32` 直连协议 |

---

## 目录结构

```text
lanparty/
├── cmd/
│   ├── server/          # 公网服务端（大厅 + WSS 信令 + 双端口探测 + 加密 UDP/语音中继）
│   ├── agent/           # 跨平台 CLI 客户端（-invite / -list / -net-check / -version）
│   └── gui/             # Wails 便携 GUI（内嵌前端资源，复用 Agent / AudioWorklet 语音桥）
├── pkg/
│   ├── protocol/        # 信令协议、UDP 包分流、Relay/Punch/Voice 帧编解码与 LP1 邀请口令
│   └── roomcrypto/      # X25519 + ChaCha20-Poly1305 端到端语音加密与安全路径校验
├── internal/
│   ├── server/          # 内存大厅、NAT 策略协商、房间共享架、双模语音频道与中继/语音限流
│   ├── version/         # 构建版本与提交号注入
│   └── agent/
│       ├── netstack/    # 双栈复用、代理 TUN 绕过、对称打洞与路径择优
│       ├── tunnel/      # 用户态 WireGuard、广播拦截、Host L3 转发与 P0 语音 QoS
│       ├── voice/       # 双模 SFU 语音引擎、Host SFU、采集 DSP、混音器与全局 PTT
│       ├── transfer/    # 点对点与房间共享架传输引擎、LPB1 小文件流与增量同步
│       └── shortcut/    # 非房主按需 /32 临时直连状态机（严格禁止回落 VPS 中继）
├── deploy/              # Caddyfile、systemd 单元、macOS .app 打包脚本
└── docs/                # GitHub Pages 站点、架构文档与 voice-and-transfer-design.md
```
