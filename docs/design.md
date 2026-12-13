# LANParty 架构与协议设计文档

> 定位：面向游戏玩家的轻量级、可自托管虚拟局域网联机工具（支持《文明》《Minecraft》《幻兽帕鲁》《星露谷》等局域网游戏）。
> 核心理念：以「房主（服主）为中心的星型拓扑」替代复杂全互联 Mesh，充分利用 IPv6（4-over-6）直连，配合极轻公网 VPS 实现游戏大厅、信令撮合与加密中继兜底。

---

## 1. 整体架构（星型 Hub-and-Spoke + 双栈混合）

### 1.1 角色职责

1. **公网轻量 VPS（控制面 + 游戏大厅 + 兜底中继）**
   - **游戏大厅（内存维护）**：记录在线房间、游戏名称、房主信息、游戏端口、在线人数；依赖 WebSocket 断开事件自动清理失效房间。
   - **信令与地址反射**：分配虚拟局域网 IP（房主固定 `10.10.0.1`，玩家依次 `10.10.0.2+` 并支持释放复用），交换 WireGuard 公钥与公网候选地址，下发同时打洞指令。
   - **端到端加密中继**：仅在直连失败或建连初期转发 WireGuard 加密 UDP 载荷，服务端仅校验 `SessionToken` 并按 `TargetPeerID` 路由，无法解密游戏流量。
   - **轻量鉴权**：通过共享群密钥（`group_secret`）与可选房间密码（`room_password`）防止陌生人混入或白嫖中继。

2. **房主客户端 Agent（Hub 中心）**
   - 内嵌用户态 WireGuard（`wireguard-go` + `wintun`），通过独立 `udp4` / `udp6` Socket 同时接入 IPv6 与 IPv4 玩家。
   - **广播/组播捕获与分发**：在 `InterceptTUN` 层捕获本机发出的局域网发现广播/组播，通过加密信道单播推送给所有在线玩家。
   - **用户态三层转发**：收到目的 IP 为其他玩家（如 `10.10.0.2 -> 10.10.0.3`）的包时，直接在 `InterceptTUN` 用户态回注 `wireguard-go` 转发，无需修改 Windows 系统路由。

3. **玩家客户端 Agent（Spoke 节点）**
   - WireGuard 内仅需配置 1 个 Peer（房主），`AllowedIPs = 10.10.0.0/24`。
   - 接收房主推送的广播/组播帧并注入本地 TUN 虚拟网卡，使游戏内局域网大厅直接刷出房间。

---

## 2. P2P 建连与 4-over-6 穿透机制

### 2.1 分协议栈单 Socket 复用与精准包分类

为兼顾 NAT/状态防火墙端口一致性与 Windows 双栈兼容性，客户端维护**两个独立 Socket**：
- `udp4` Socket：复用 IPv4 的地址探测（Echo/STUN）、打洞、中继与 WireGuard 流量。
- `udp6` Socket：复用 IPv6 的公网隐私地址探测（RFC 4941）、状态防火墙同时打洞、中继与 WireGuard 流量。

包分类规则（见 `pkg/protocol/udp.go`）：
1. **自定义控制/中继帧**：首字节 `0xFE`，次字节区分 `EchoReq(0x01)`、`EchoResp(0x02)`、`PunchPing(0x03)`、`PunchPong(0x04)`、`RelayData(0x10)`。
2. **RFC 5389 STUN**：首字节高两位为 `00`、长度 >= 20 且字节 `[4:8] == 0x2112A442`（避免 STUN Binding Response `0x01 0x01` 与 WireGuard Handshake `0x01 0x00 0x00 0x00` 冲突）。
3. **WireGuard**：前 4 字节为 `[0x01..0x04, 0x00, 0x00, 0x00]`。

### 2.2 路径择优（Happy Eyeballs）与接管 Roaming

路径优先级：
1. `LAN`（同 Wi-Fi / 校园网，< 2ms）
2. `IPv6 Direct`（4-over-6，穿透光猫/路由器状态防火墙）
3. `IPv4 Direct`（4-over-4，NAT UDP 同时打洞）
4. `VPS Relay`（1.5s 内直连未通立即兜底，后台持续重试升级）

在实现 `wireguard-go` 的 `conn.Bind` 时，向 WireGuard 暴露逻辑上的虚拟 Peer Endpoint，由 `PeerPathState` 统一决策物理发包路径，避免晚到的中继包通过 WireGuard 原生 Roaming 将直连路径意外降级。

### 2.3 MTU 规范

4-over-6 外层封装开销为 `IPv6(40B) + UDP(8B) + WireGuard(32B) = 80B`（若经中继再加 18B 中继头）。为彻底规避 IPv6 路径 MTU 黑洞，虚拟网卡 MTU 统一设置为 **`1280`**。

### 2.4 双端口 NAT 检测、STUN 兜底与代理 TUN 绕过

- **物理网卡绕过代理 TUN 与 Fake-IP DNS**：Windows 客户端通过 `GetAdaptersAddresses` 识别真实物理出站网卡，严格挑选 `IpDadStatePreferred`（`PreferredLifetime > 0`）的非废弃公网 IPv6。当检测到代理 TUN（如 Clash / Mihomo `Meta`，占有 `198.18.0.0/15` 或 ULA 默认路由）时，通过 `IP_UNICAST_IF` / `IPV6_UNICAST_IF` 将直连套接字与直连 DNS 查询固定到物理网卡（若中继 VPS 仅能经代理可达，IPv4 自动回退默认路由，同时保持 IPv6 物理直连绕过）。
- **双端口 Echo2 + RFC 5389 STUN 兜底 NAT 分类**：服务端默认在主端口 `+1`（如 `3479/udp`，可通过 `-udp-echo2` 调整或关闭）提供第二 Echo 端口，客户端使用同一 `udp4` Socket 依次探测（当 `Echo2` 未开放或超时时自动在同一 `udp4` Socket 回退公网 RFC 5389 STUN 探测），分类为 `NATPublic`、`NATCone`、`NATSymmetricSeq`（附带步长 $\Delta$）或 `NATSymmetricRand`，由服务端在 `punch_start` 中下发协商策略：

- **Cone ↔ Symmetric-Seq**：`port_predict` 预测步长窗口扫描。
- **Cone ↔ Symmetric-Rand**：Tailscale Birthday Paradox（`birthday_opener` 开多临时 Socket × `birthday_scanner` 分波次随机探测），命中后将获胜 Socket 提升为该 Peer 专用通道 `directConn`。
- **Symmetric-Seq ↔ Symmetric-Seq**：基于 Wei et al. (2008) / Tobe et al. (2010) 的反对角多洞扫描（`anti_diag_up` / `anti_diag_down`，奇偶互补两轮 $W_1=49, W_2=48$）+ 低 TTL（`IP_TTL=4`）本地预打洞，在双端独立背景抖动下仍可精确交汇。

> 完整数学推导与时序图见 [docs/nat-traversal.md](nat-traversal.md)；可交互动画演示见 [docs/how-it-works.html](how-it-works.html)。

---

## 3. 局域网游戏专属适配

| 痛点 | 根因 | 本方案解法 |
| --- | --- | --- |
| 游戏搜不到房间 | WireGuard 是 L3 隧道，不路由 `255.255.255.255` 与组播 `224.0.2.60` | `InterceptTUN` 捕获房主本机源 IP 的广播/组播帧，经加密隧道单播推给玩家并注入本地 TUN（必要时改写源 IP 为 `10.10.0.1` 并重算 IPv4/UDP 校验和） |
| Windows 游戏绑错网卡 | 游戏默认向主网卡发广播，且 `255.255.255.255` 可能沿默认路由走出物理网卡 | 启动时将虚拟网卡 Interface Metric 设为 `1`（不设默认网关），并添加 `255.255.255.255/32`、`224.0.2.60/32` 指向虚拟网卡的路由 |
| Windows 防火墙拦截入站与黑窗闪烁 | 新建 Wintun 网卡默认归类为 Public；GUI 调用 `netsh`/`powershell` 易弹出控制台黑窗 | 启动时通过 `HideWindow: true` + `CREATE_NO_WINDOW` 静默执行网卡配置并将虚拟网卡切换为 Private 专用网络，退出时静默销毁网卡零残留 |
| 玩家间同步互访 | 《文明》等存在 `10.10.0.2 <-> 10.10.0.3` 通信 | 房主 `InterceptTUN` 内置用户态 L3 转发，不依赖系统路由表 |
| 反作弊误报风险 | 驱动级抓包（WinDivert/Npcap）易触发 EAC/BattlEye | 严禁引入驱动级抓包，仅使用官方签名 `wintun.dll` |

---

## 4. 可靠性与运维保障

- **信令闪断保护**：WebSocket 意外断开时隧道数据面不中断，服务端默认提供 `25s` 宽限期（`-reconnect-grace`），客户端携带 `resume_token` 指数退避自动重连并无缝恢复原虚拟 IP；主动离开则立即释放。
- **双栈中继择优与动态端点刷新**：启动及重连时并发测量 IPv4/IPv6 Echo RTT 自动优选最健康中继；直连回落至中继后自动触发 `endpoints_update` 重新打洞自愈。
- **中继防滥用与可观测性**：单会话令牌桶限流（`-relay-max-pps` / `-relay-max-bytes-per-sec`），并提供鉴权指标接口 `GET /api/stats`。

---

## 5. 开黑语音、房间文件互传与 P0 语音 QoS

> 完整协议状态机与安全细节见 [docs/voice-and-transfer-design.md](voice-and-transfer-design.md)。

### 5.1 双模 SFU 开黑语音（`Host SFU ↔ VPS SFU` + 端到端加密）

- **控制面与语音面解耦**：在 `pkg/protocol/udp.go` 现有 `0xFE` 魔数下复用主 UDP 端口新增 `FrameVoiceData(0x20)` 与 `FrameVoicePing/Pong(0x21/0x22)`，不增加额外防火墙端口。大厅语音频道（`lobby:*`）无需创建 TUN 或管理员权限即可直接通过独立 `DualStackMux` 连麦。
- **双模自动容灾与防抖恢复**：
  - 房内正常优先使用房主虚拟局域网 **`Host SFU`**（默认 `10.10.0.1:48100`，零 VPS 流量，Host SFU 严格校验虚拟 IP 并清零 `SessionToken` 字节位）；
  - 当房主心跳超时（`> 1.5s`）、房主弱网（RTT `> 220ms` 或丢包 `> 10%` 持续 `5s`）、房主离线或强制开启中转时，自动无感切换至 **`VPS SFU`**（独立宽松令牌桶 `-voice-max-pps` / `-voice-max-bytes-per-sec`，强制覆写 `SenderPeerID` 防伪造）；房主恢复直连需满足 `10s` 稳定滞后窗口才切回，防止反复抖动；
  - 房主永久关房时，服务端为原房成员签发 `SurvivalToken` 并保留语音保活宽限期，即使加密房间也可通过独立 WebSocket 不断麦续聊。
- **零信任端到端加密（`pkg/roomcrypto`）**：由频道 `KeyCoordinator`（房主在线时为房主，离线时按最小在线 `PeerID` 自动接管）生成 32 字节 `Epoch` 密钥，经 `X25519 + HKDF-SHA256 + ChaCha20-Poly1305` 密封分发；语音帧以 `26B AAD`（绑定 `ChannelID || SenderPeerID || Epoch || Seq || Timestamp || Flags`）认证加密，成员离开自动轮换 `Epoch`，VPS 与 Host SFU 均无法解密音频。
- **四态显式路径徽标**：前端常驻语音条实时呈现 `🟢 房主网络 (LAN)`、`🟢 房主网络 (P2P)`、`🟡 房主网络 (经中继)`、`🟠 VPS 中转` 及切换原因 Toast，杜绝静默切流。

### 5.2 双模式文件互传与按需 `/32` 临时直连（`On-demand Shortcut`）

- **统一传输引擎（`internal/agent/transfer`）**：传输 HTTP 服务仅绑定本地虚拟网卡 IP（天然继承 WireGuard 端到端加密），服务端在转发 `transfer_ready` / `shelf_pull_grant` 时强制覆写发送方真实 `VirtualIP`，接收方二次校验 `10.10.0.0/24` 子网，彻底阻断 SSRF。
- **双模式交互**：
  - **点对点定向发送（Direct Push）**：`transfer_offer -> transfer_accept -> transfer_ready -> 拉取 -> transfer_done`（收到 `transfer_done` 后发送方状态准确收敛为完成并立即吊销一次性授权令牌）；
  - **房间共享架（Room Shared Shelf）**：分享者仅向服务端同步轻量目录元数据（支持「仅房主上架」与「拉取需确认」），文件零上传至 VPS；
  - **混合高效传输与增量同步**：小文件（`< ChunkSize`）走 `POST /v1/bundle` 的 `LPB1` 连续流（可选 gzip 压缩）消除逐文件 RTT；大文件走并发 `/v1/chunk` 配合 `.lp-part`/`.lp-state` 原子断点续传；按 SHA-256 清单跳过本地未变分块，实现 Mod 包秒级增量同步。
- **按需临时直连（`internal/agent/shortcut`）与零中继护栏**：非房主间传输 `>= 20 MiB` 时通过 `shortcut_request` 触发双方同时打洞；**先在 `MagicBind` 启用 `SetPeerNoRelay(peerID, true)` 并探通直连，确认直连后才向 WireGuard 增量挂载 `/32` Peer**；若打洞失败或中途直连失效，立即卸载 `/32` 透明回退房主转发并收紧限速，绝不让大文件误入 VPS 中继，传输空闲 `60s` 后自动卸载回收。

### 5.3 `InterceptTUN` P0 语音绝对优先 QoS

`InterceptTUN`（`internal/agent/tunnel/intercept_tun.go`）在送往 `wireguard-go` 前设立 `toWGHigh`（P0 优先队列）与 `toWG`（常规队列），通过 `SetVoicePriorityPort` 动态识别 Host SFU 语音 UDP 端口与内置隧道测速 ICMP 探测包，确保高优先级队列严格先于大文件 TCP 批量流量出队，结合传输层「游戏保护」路径感知限速（LAN 不限速 / P2P 默认 `8 MB/s` / 房主转发 `4 MB/s` / VPS 中继硬顶 `1 MB/s`），保障满速传包时语音与游戏低抖动不卡顿。


