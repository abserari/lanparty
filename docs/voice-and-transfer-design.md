# LANParty 详细架构与协议设计：房间游戏/文件互传 & KOOK 级开黑语音

> **适用仓库**：[abserari/lanparty](file:///home/antigravity/abserari/lanparty)
> **设计目标**：在不破坏现有「房主星型拓扑 + 用户态 WireGuard + 代理 TUN 绕过 + 极简部署」核心优势的前提下，为 LANParty 完整引入两大核心能力：
> 1. **房间内大文件 / 游戏互传**：同时支持 **点对点定向发送** 与 **房间共享架（全房按需拉取 / Mod 增量同步）**，采用 **星型常驻 + 按需直连（On-demand Shortcut）** 解决非房主互传打满房主宽带的问题。
> 2. **KOOK 级开黑语音**：支持 **不进游戏也能聊（大厅语音频道）** 与 **房主掉线不断麦（Host SFU ↔ VPS SFU 自动容灾）**，并在 UI 中 **显式、如实展示当前语音走「房主网络」还是「VPS 中转」**，保持端到端加密与游戏防卡顿优先调度。

---

## 一、全局架构与房间生命周期演进

### 1.1 核心改动理念：控制面、语音面、游戏隧道面解耦

目前 [lobby.go](file:///home/antigravity/abserari/lanparty/internal/server/lobby.go) 中，房间生命周期与「游戏房主在线 + 虚拟网卡 TUN 启动」强绑定（房主永久掉线则房间销毁）。为了满足**「不进游戏也能聊」**和**「房主掉线不断麦」**，需要将房间能力拆分为三层可独立启停的平面：

```mermaid
flowchart TB
    subgraph L1["1. 控制面 & 大厅信令 (始终轻量在线，无需管理员权限)"]
        WS["WSS 长连接 (signaling.go)\n大厅房间列表 / 成员名册 / 语音状态 / 共享架元数据 / 传输邀约"]
    end

    subgraph L2["2. 语音面 (随时可开麦，不依赖 TUN 虚拟网卡)"]
        V_HOST["Host SFU 模式\n走房主虚拟网 10.10.0.1:48100 (零VPS流量)"]
        V_VPS["VPS SFU 模式\n走公网 UDP :3478 (帧类型 0x20, 端到端加密)\n支持: 未进游戏大厅聊 / 房主掉线不断麦 / 房主弱网兜底"]
        V_SW["自动容灾与路径显式指示器\n实时标注: 房主直连 / 房主中继 / VPS 语音中转"]
        V_SW --> V_HOST
        V_SW --> V_VPS
    end

    subgraph L3["3. 数据面 (进游戏房时启动 TUN + WireGuard)"]
        STAR["常驻星型隧道\nGuest <-> Host (10.10.0.0/24)"]
        SHORT["按需临时直连 Shortcut\nGuest A <-> Guest B (/32, 仅直连成功挂载)"]
        GAME["局域网游戏\n广播捕获 + 房主 L3 转发"]
        FILE["文件/游戏传输服务\n点对点发送 + 房间共享架 (TCP over WG)"]
        GAME --> STAR
        FILE --> SHORT
        FILE --> STAR
    end

    WS -. "状态同步 / 打洞协商 / 密钥分发" .-> L2
    WS -. "Peer同步 / Shortcut / TransferOffer" .-> L3
```

### 1.2 房间生命周期新规（解耦房主掉线影响）

| 场景 | 现状行为（[lobby.go](file:///home/antigravity/abserari/lanparty/internal/server/lobby.go)） | 新设计行为 |
| --- | --- | --- |
| **刚连上信令服务器（未进游戏房）** | 仅可看房间列表、做网络体检，无法语音 | 支持创建/加入 **「大厅语音频道」**（如默认大厅语音频道或自定义语音房），**不创建 TUN、不需要管理员权限**，走 `VPS SFU` 端到端加密开麦 |
| **进游戏房但暂不开虚拟网卡** | 进房即强制建 TUN | 支持保持原有「一键进房建 TUN」默认行为，同时语音模块独立运行；若权限不足无法建 TUN，仍允许留房语音 |
| **游戏房主短暂闪断（<= 25s 宽限期）** | 保留房间，等待 `resume_token` 恢复 | 超过 `1.5s` 未收到房主 SFU 心跳时，**语音自动切至 `VPS SFU` 不断麦**，UI 切换为 `🟠 VPS 语音中转（房主网络中断兜底）`；房主恢复后平稳切回 `Host SFU` |
| **游戏房主永久掉线（> 25s）** | 立即广播 `room_closed` 踢出所有人 | 若房内仍有语音在线成员且房间开启「房主离线保活语音」，**不销毁语音会话**：标记 `host_online = false`（游戏隧道暂停/提示等待新房主），语音继续由 `VPS SFU` 承载，直到最后一人退出或房主重连/其他成员「接管为新房主」 |

### 1.3 三级 QoS 流量隔离（传游戏不卡语音、不卡游戏）

在用户态发送链路上（`InterceptTUN` 与 `MagicBind` 发送队列）建立三级优先级调度：
- **P0（最高优先，严禁阻塞）**：语音 UDP 帧（`Host SFU` 端口 `48100` 或外层 `FrameVoiceData 0x20`）、WireGuard 握手与 `PunchPing/Pong` 探测包。
- **P1（高优先）**：局域网游戏流量与广播/组播发现包。
- **P2（后台弹性）**：文件/游戏传输 TCP 流（叠加应用层令牌桶 + 延迟敏感降速，检测到 P0/P1 RTT 上升超过阈值时主动让出带宽）。

---

## 二、功能一：房间内大文件 / 游戏互传详细设计

### 2.1 双模式交互：点对点定向发送 + 房间共享架

两种模式在交互上互补，**底层 100% 复用同一套分块清单、按需直连与流式拉取引擎**：

#### 模式 A：点对点定向发送（Direct Push / Offer）
适合临时给某位朋友发存档、单个补丁、或指定传一款游戏。

```mermaid
sequenceDiagram
    participant A as "发送方 A (10.10.0.2)"
    participant S as "VPS 信令服务器"
    participant B as "接收方 B (10.10.0.3)"

    A->>A: "扫描文件/目录 -> 生成 TransferManifest (BLAKE3 分块)"
    A->>S: "transfer_offer (transfer_id, target=B, 名称/大小/文件数/摘要)"
    S->>B: "转发 transfer_offer"
    B->>B: "弹出确认卡片 (展示来源/大小/预估路径)，用户选择保存目录"
    B->>S: "transfer_accept (transfer_id, save_ready=true)"
    S->>A: "转发 transfer_accept"
    A->>S: "transfer_ready (transfer_id, virtual_ip, port, transfer_token)"
    S->>B: "转发 transfer_ready"

    Note over A,B: "若双方均为 Guest 且大小 >= 20 MiB -> 触发按需直连 Shortcut"
    B->>A: "通过 10.10.0.2:<port> 拉取 /manifest -> 比对本地增量 -> 并发拉取分块/小文件流"
    B->>S: "transfer_done (transfer_id, ok/canceled)"
```

#### 模式 B：房间共享架（Room Shelf / Pull）
适合房主或整合包作者把「Minecraft 整合包 / 联机游戏本体 / 必备补丁」挂到房间公共架子上，全房 3~8 人随时自行下载或增量更新，**文件零上传到 VPS，全部留在分享者本机**。

```mermaid
sequenceDiagram
    participant Owner as "分享者 (房主或任意成员)"
    participant S as "VPS 信令服务器 (仅存轻量元数据)"
    participant Guest as "下载者 (房间任意成员)"

    Owner->>Owner: "选择目录/文件上架 -> 后台计算 BLAKE3 清单并缓存"
    Owner->>S: "shelf_publish (share_id, 名称, 分类, 大小, 文件数, 备注, 需确认标志)"
    S-->>Owner: "广播 shelf_sync (全房共享架最新列表)"
    S-->>Guest: "广播 shelf_sync (全房共享架最新列表)"

    Guest->>Guest: "在「房间共享架」点击「下载」或「同步到已有目录」"
    Guest->>S: "shelf_pull_request (share_id, target=Owner)"
    S->>Owner: "转发 shelf_pull_request"

    alt "分享者未开启「需手动确认」且未超并发上限"
        Owner->>S: "shelf_pull_grant (pull_id, virtual_ip, port, transfer_token)"
    else "开启了「需确认」"
        Owner->>Owner: "弹窗一键允许 / 拒绝"
        Owner->>S: "shelf_pull_grant / shelf_pull_deny"
    end

    S->>Guest: "转发 shelf_pull_grant"
    Note over Owner,Guest: "若双方均为 Guest 且大小 >= 20 MiB -> 触发按需直连 Shortcut"
    Guest->>Owner: "直连拉取 /manifest -> 本地比对跳过已有分块 -> 流式/并发拉取"
```

> [!NOTE]
> **共享架权限与并发保护**
> - 默认房间所有成员均可上架自己的文件，房主可勾选「仅房主可上架」避免杂乱；
> - 分享者下架、断开连接或离开房间时，服务端自动清理其名下 `ShelfItem` 并广播 `shelf_sync`（若处于 25s 闪断宽限期则标记为「暂时离线」，重连后可自动断点续传）；
> - 分享者默认限制同时最多 **3 个并发下载会话**（超出进入排队），并支持设置「共享上传总限速」，防止多人同时拉取把游戏/磁盘卡死。

---

### 2.2 星型常驻 + 按需直连（On-demand Shortcut）状态机

复用了 [bind.go](file:///home/antigravity/abserari/lanparty/internal/agent/netstack/bind.go) 与 [punch_symmetric.go](file:///home/antigravity/abserari/lanparty/internal/agent/netstack/punch_symmetric.go) 的全套穿透能力，且严格防止流量误入 VPS 中继：

```mermaid
stateDiagram-v2
    [*] --> StarOnly: "默认状态 (仅连房主 /24)"
    StarOnly --> Probing: "非房主互传 >= 20MiB\n发送 shortcut_request"
    Probing --> DirectActive: "2.5s 内收到直连 PunchPong\n挂载 /32 临时 WG Peer"
    Probing --> StarFallback: "超时或双端不可直连\n清理临时探测，不挂 /32"
    DirectActive --> StarFallback: "运行中直连 Stale/超时\n立即卸载 /32，切回房主转发"
    DirectActive --> StarOnly: "传输结束且空闲 > 60s\n自动卸载 /32 释放资源"
    StarFallback --> StarOnly: "传输结束"
```

**关键工程护栏**：
1. **先探通、后挂 `/32`**：在 `Probing` 阶段，仅在 `MagicBind` 中注册临时候选地址并禁用该 Peer 的 Relay 回退（`allowRelay = false`）。只有确认 `PathLAN`、`PathIPv6Direct` 或 `PathIPv4Direct` 真正通了，才调用 `WireGuardEngine.AddOrUpdatePeer` 注入 `AllowedIPs = ["<peer_vip>/32"]`。
2. **绝不产生「Guest ↔ VPS Relay ↔ Guest」大流量**：因为 `allowRelay = false`，如果直连中途因 NAT 端口老化中断，`MagicBind` 立即触发回调卸载 `/32` Peer，TCP 连接在 WireGuard 层透明切回房主 `/24` 路由（仅短暂抖动，不中断正在进行的传输，且客户端自动收紧限速）。
3. **无冲突复写**：`WireGuardEngine` 通过 UAPI 增量增删单个 `/32` Peer，完全不影响主 Peer（Host `/24`）的握手与游戏连接。

---

### 2.3 清单格式、混合传输协议与增量同步

传输服务端绑定在本地虚拟网卡地址 `http://<local_virtual_ip>:<ephemeral_port>`（仅监听虚拟网卡 IP，不监听 `0.0.0.0`，天然享有 WireGuard 端到端加密）。

#### 1. `TransferManifest` JSON 结构
```json
{
  "version": 1,
  "transfer_id": "tr_9f2a8c10",
  "name": "Minecraft-Modpack-1.20.1",
  "kind": "directory",
  "chunk_size": 4194304,
  "total_bytes": 6842105856,
  "file_count": 1428,
  "root_hash": "blake3:4a9c...e21b",
  "entries": [
    {
      "path": "mods/create-1.20.1.jar",
      "size": 18452310,
      "mtime_unix": 1733900000,
      "mode": "0644",
      "compressible": false,
      "chunks": [
        { "index": 0, "offset": 0, "size": 4194304, "blake3": "a1b2..." },
        { "index": 1, "offset": 4194304, "size": 4194304, "blake3": "c3d4..." }
      ]
    },
    {
      "path": "config/server.toml",
      "size": 2410,
      "mtime_unix": 1733900010,
      "mode": "0644",
      "compressible": true,
      "blake3": "9f8e..."
    }
  ]
}
```

#### 2. 服务端内部接口（均需 Header `X-LP-Transfer-Token: <token>`）
| 接口 | 用途 | 性能优化 |
| --- | --- | --- |
| `GET /v1/manifest` | 获取完整目录与分块清单（支持 `zstd` 压缩响应） | 缓存已扫描的共享架清单，避免重复扫盘 |
| `GET /v1/chunk?file=<idx>&chunk=<k>` | 拉取大文件（`>= 4 MiB`）单个分块 | 支持 `4~8` 并发连接拉取；支持 `Accept-Encoding: zstd`（仅对 `compressible: true` 启用） |
| `POST /v1/bundle` | 批量流式拉取小文件（`< 4 MiB`），请求体为需要拉取的文件索引数组 | 返回自定义连续流 `LPB1`：`[Magic 4B][FileIdx 4B][Flags 1B][PayloadLen 4B][Payload...]`，单条 TCP 流水线吞吐数千个小文件，消除逐文件 RTT |

#### 3. 断点续传与 Mod 增量同步算法
1. 接收方选定目标目录 `destDir` 后，检查是否已存在同名文件或 `.lp-state` 未完成记录：
   - **已有完整文件**：若 `size` 与清单一致，计算本地 BLAKE3（大文件逐块计算）：一致的分块直接标记为 `done` 跳过；仅拉取缺失或哈希变化的分块（实现 **Mod 更新秒级增量同步**）。
   - **上次中断文件**：读取 `.lp-state` 位图，校验已落盘的 `.lp-part` 对应分块哈希后继续拉取剩余分块。
2. 所有分块校验通过后，fsync 并原子重命名 `.lp-part` → 正式文件，清理 `.lp-state`。
3. **路径安全严格校验**：规范化为 POSIX 相对路径，拒绝空路径、前导 `/`、包含 `..` 段、Windows 盘符（`:`）、保留设备名（`CON`/`NUL`/`PRN` 等）以及任何符号链接越界写入。

#### 4. 路径感知限速与延迟保护表
| 当前传输路径 | 默认速度策略 | UI 路径徽标 | 备注 |
| --- | --- | --- | --- |
| `LAN 直连` | 不限速（并发 6） | `🟢 LAN 直连` | 局域网千兆满速 |
| `IPv6 / IPv4 直连`（含 Shortcut） | 不限速（并发 4）；若开启「游戏保护」则默认 `8 MB/s` + 延迟敏感降速 | `🟢 P2P 直连` / `🟢 临时直连` | 不经过房主与 VPS |
| `房主 L3 转发` | 默认 `4 MB/s`（并发 2），用户可调 | `🟡 经房主转发` | 提示「对方无法直连，正由房主转发，已限速防卡顿」 |
| `VPS 隧道中继` | 默认 `1 MB/s`（并发 1），需用户二次确认 | `🟠 经 VPS 中继` | 服务端可通过 `-relay-allow-bulk` 限制中继流量 |

---

## 三、功能二：KOOK 级高质量开黑语音详细设计

### 3.1 两大场景全覆盖：「不进游戏也能聊」与「房主掉线不断麦」

#### 场景 A：不进游戏也能聊（大厅语音频道）
- 用户连接信令服务器后，界面除「游戏房间列表」外，直接展示 **「大厅语音频道」**（例如服务端默认提供 1~3 个常驻语音频道，或允许任意已鉴权用户一键创建临时语音房，无需填写游戏名/端口）。
- **零权限门槛**：加入大厅语音频道 **不创建 Wintun/TUN 网卡、不触发 UAC 提权**，仅使用本地普通 UDP Socket（经 `DualStackMux` 复用代理绕过能力）连向 VPS 的轻量加密语音 SFU。
- 当大家聊完决定开某款游戏时，由任意一人点击「在当前房间开启游戏联机（我当房主）」，无缝升级为完整游戏房；已连麦成员 **语音零中断**，待游戏隧道直连建立后平滑升级为 `Host SFU`（节省 VPS 流量）。

#### 场景 B：房间内语音 + 房主掉线不断麦
- 房间内默认优先使用 **房主网络（`Host SFU`）**，但在以下任一情况下自动无感切换至 **VPS 语音中转（`VPS SFU`）**：
  1. **房主闪断 / 掉线**：连续 `1.5s` 未收到房主 SFU 音频包或 `VoiceHeartbeat`（每 `500ms` 一次）；
  2. **本机到房主本身就在走 VPS Relay**：检测到 `MagicBind` 对房主的当前路径为 `PathRelay`（如果继续发给 Host SFU 会变成 `我 → VPS → 房主 → VPS → 队友` 双重中继！自动切 `VPS SFU` 直接变单跳 `我 → VPS → 队友`，延迟减半！）；
  3. **房主弱网/高丢包**：对房主语音 RTT > `220ms` 或丢包率 > `10%` 持续 `5s`，且到 VPS RTT 更优；
  4. **用户或房主手动切换**：支持房主一键设置「本房强制使用 VPS 语音中转」（例如房主上行宽带极差时），或个人切换「自动优选 / 优先 VPS 中转」。

### 3.2 双模 SFU 自动切换状态机与「显式提示规范」

> [!IMPORTANT]
> **核心体验原则：绝不静默切换，必须让用户一眼看清当前语音走的是「房主网络」还是「VPS 中转」以及为什么。**

```mermaid
stateDiagram-v2
    [*] --> Disconnected: "未加入语音"
    Disconnected --> VPSSFU: "大厅语音 / 未建TUN /\n强制VPS / 对房主走Relay"
    Disconnected --> HostSFU: "在游戏房且与房主直连健康"

    HostSFU --> VPSSFU: "房主心跳超时 > 1.5s /\n房主离线 / 隧道回落Relay /\n房主RTT>220ms或丢包>10%持续5s"
    VPSSFU --> HostSFU: "房主在线且直连稳定 >= 10s (防抖滞后)\n且房间未锁定强制VPS"

    HostSFU --> Disconnected: "用户退出语音"
    VPSSFU --> Disconnected: "用户退出语音"
```

#### 混合房间转发规则（关键细节！）
如果一个 4 人房里，房主在线且 A、B 与房主直连，但 C 因为对称 NAT 与房主走 VPS Relay，该怎么避免 A/B 和 C 听不到彼此？
- **统一房间语音模式（Room-Level Active SFU）优先，避免裂脑**：
  - 每个房间在任一时刻有一个明确的 `ActiveVoiceHub`（`host` 或 `vps`），由服务端信令根据房主在线状态与成员直连比例统一协调，并通过 `voice_route_update` 广播全房：
    - **正常状态（房主在线且健康）**：`ActiveVoiceHub = host`。绝大多数直连成员走 `Host SFU`（零 VPS 流量）；个别走 `PathRelay` 的成员仍经其既有隧道连房主（单房 1~2 人语音仅 8 KB/s，可接受），但 UI 明确向该成员标黄提示；
    - **容灾/弱网状态（房主离线、房主上行告警、或半数以上成员无法直连房主、或房主手动开启）**：服务端秒切 `ActiveVoiceHub = vps`，全房统一切至 `VPS SFU`，语音切换间隙 `< 100ms`（不断麦、不重初始化声卡），全房 UI 立即同步提示！
  - **为什么统一房间级 SFU 而不是让一部分人发 Host、另一部分人发 VPS？**
    - 避免「桥接环路、双份重复包、时序错乱与复杂度爆炸」，代码简单十倍且行为 100% 可预测！

#### 四态 UI 显式提示规范（用户一眼看懂）

| 语音传输状态 | 语音条常驻徽标（颜色 + 文案） | Hover 详情 / 事件流通知文案 | 计费/带宽提示 |
| --- | --- | --- | --- |
| **房主网络 · LAN 直连** | `🟢 房主网络 (LAN)` | `语音由房主节点直连转发 · 延迟 3ms · 丢包 0%` | 不消耗 VPS 流量 |
| **房主网络 · P2P 直连** | `🟢 房主网络 (P2P)` | `语音由房主节点 P2P 转发 (IPv6/IPv4 直连) · 延迟 24ms · 丢包 0%` | 不消耗 VPS 流量 |
| **房主网络 · 经隧道中继** | `🟡 房主网络 (经中继)` | `语音走房主节点，但你与房主的隧道当前经 VPS 中继 · 延迟 68ms` | 走个人隧道中继 |
| **VPS 语音中转** | `🟠 VPS 中转` | `当前使用 VPS 语音中转（原因：房主已离线 / 大厅语音频道 / 房主网络波动 / 已手动指定）· 延迟 35ms · 丢包 0%` | 端到端加密，消耗极少量 VPS 流量 |

切换发生时，除徽标实时变化外，同步在 GUI 右下角弹出一条 **3 秒非打扰轻量 Toast**（例如：`房主已离线，语音已无缝切换至 VPS 中转` / `房主已恢复直连，语音已切回房主网络`），并记入事件流日志。

---

### 3.3 语音 UDP 协议与端到端加密（VPS 零知情）

#### 1. 复用现有 UDP 端口（[pkg/protocol/udp.go](file:///home/antigravity/abserari/lanparty/pkg/protocol/udp.go)）
不要求用户额外在防火墙开放新端口，直接在现有 `0xFE` 魔数下新增两个子类型：
- `FrameVoiceData byte = 0x20`：加密语音数据包（用于 `VPS SFU` 转发，也可统一用于 `Host SFU` 内网 UDP `48100`）
- `FrameVoicePing byte = 0x21` / `FrameVoicePong byte = 0x22`：语音路径专属心跳与 RTT/丢包测量（每 `500ms` 一次，用于 `1.5s` 极速故障检测）

#### 2. `VoiceFrame` 二进制帧格式（总头长 36 字节）
```text
 0       1       2               10              18              26      28      32      34      36
 +-------+-------+---------------+---------------+---------------+-------+-------+-------+-------+
 | 0xFE  | 0x20  | SessionToken  |  ChannelID    | SenderPeerID  | Epoch |  Seq  |  TS   | Flags |
 | Magic | Type  |   (uint64)    |   (uint64)    |   (uint64)    | (u16) | (u16) | (u32) | (u16) |
 +-------+-------+---------------+---------------+---------------+-------+-------+-------+-------+
 |                   ChaCha20-Poly1305 Ciphertext (Opus Payload) + 16B Poly1305 Tag              |
 +-----------------------------------------------------------------------------------------------+
```
- `Flags` 位定义：`bit0 = Speaking`（正在说话，供前端快速亮绿圈）、`bit1 = DTX/ComfortNoise`、`bit2 = Stereo`、`bit3 = HasFEC`。
- **VPS SFU 转发逻辑（[internal/server/relay.go](file:///home/antigravity/abserari/lanparty/internal/server/relay.go)）**：
  1. 用 `SessionToken` 鉴权并校验该会话属于 `ChannelID`；
  2. 强制覆写 `SenderPeerID` 为该 `SessionToken` 绑定的真实 `PeerID`（防伪造发言人）；
  3. 跳过大流量限制的普通中继桶，使用独立的宽松语音限流桶（例如单用户 `100 pkt/s`、`32 KB/s`，完全不影响语音且防恶意泛洪）；
  4. 将原帧（不解密载荷）复制转发给 `ChannelID` 中所有其他在线语音成员的当前公网 UDP 地址。

#### 3. 端到端语音密钥分发（VPS 不可解密）
- 每个客户端启动时即生成 Curve25519 密钥对（即使未进游戏房、未建 WireGuard 也可生成，已有 `tunnel.GenerateKeyPair()`）。
- 语音频道首位进入者（或房主）作为初始 **Key Coordinator**，随机生成 32 字节 `RoomVoiceKey`（`Epoch = 1`）。
- 新成员加入语音频道时，Coordinator 使用 `X25519(LocalPriv, NewMemberPub)` 派生共享密钥，通过 `ChaCha20-Poly1305` 密封加密 `RoomVoiceKey`，经信令 `voice_key_distribute` 发送给新成员；VPS 只能看到密文。
- 当有成员被踢出或离开房间时，可选递增 `Epoch = Epoch + 1` 生成新密钥并向剩余成员重新密封分发（前向/后向安全）；Coordinator 掉线时，按房间内最小在线 `PeerID` 自动接管密钥分发职责。
- 加密 Nonce 构造（12 字节，绝不复用）：`SenderPeerID(低 6B) || Epoch(2B) || Seq(2B) || WrapCounter(2B)`，AAD 绑定 `ChannelID || SenderPeerID || Epoch || Seq || Timestamp || Flags`。

---

### 3.4 原生音频处理管线（对标 KOOK 音质）

```mermaid
flowchart LR
    subgraph In["采集与前处理 (48kHz / Mono / 20ms = 960 samples)"]
        CAP["miniaudio 采集\nWASAPI / CoreAudio / PipeWire"]
        AEC["AEC3 回声消除\n消除扬声器/耳机漏音"]
        AI["RNNoise AI 降噪\n过滤青轴键盘 / 风扇 / 电流声"]
        AGC["AGC 自动增益\n拉平大小声差异"]
        GATE["发言控制\nVAD 阈值 + 300ms 尾音保持 /\n全局 PTT / 静音"]
        OPUS_E["Opus 编码\n48~64kbps, VOIP, In-band FEC, DTX"]
        CAP --> AEC --> AI --> AGC --> GATE --> OPUS_E
    end

    TX["UDP 发送 (P0 优先队列)\nHost SFU 或 VPS SFU"]

    subgraph Out["多路独立解码与混音 (每路 Peer 独立)"]
        JB["自适应 Jitter Buffer\n目标 40ms, 动态伸缩 20~120ms"]
        OPUS_D["Opus 解码\n带内 FEC 纠错 + PLC 丢包隐藏"]
        VOL["每人独立增益\n0%~200% + 本地静音 + RMS 电平"]
        MIX["浮点混音 + 软限幅 (Soft Clipping)"]
        PLAY["miniaudio 播放"]
        JB --> OPUS_D --> VOL --> MIX --> PLAY
    end

    OPUS_E --> TX --> JB
    MIX -. "播放参考帧" .-> AEC
```

#### 关键工程细节
- **为什么加 `300ms` 尾音保持（VAD Hangover）？** 避免说完一句话最后一个字被截断（「吃尾音」），这是 KOOK 听感自然的关键细节。
- **独立音量与防爆音**：混音前用 `float32` 累加并施加 `tanh` 软限幅（Soft Limiter），即使把某队友拉到 `200%` 且多人同时大喊，也不会出现数字削波刺耳破音。
- **设备热插拔与本地试麦**：
  - 定时/事件监测默认输入输出设备变化（如插上蓝牙耳机或 USB 麦），自动无感重绑设备并在 UI 提示；
  - 「本地试麦」按钮将 `AEC -> AI降噪 -> AGC -> Gate -> Opus编解码` 后的真实效果直接环回本地播放，方便玩家 3 秒调好降噪和自由麦灵敏度。
- **构建兼容性（CGO 隔离）**：
  - `internal/agent/voice/` 通过 `//go:build voice` 提供完整 CGO 实现（`miniaudio` + `libopus` + `rnnoise` 静态链接），并在非 `voice` 构建（例如 Linux 交叉编译 Windows 测试）提供无依赖 stub，保证 [ci.yml](file:///home/antigravity/abserari/lanparty/.github/workflows/ci.yml) 所有跨平台测试 100% 通过；正式发布在 [release.yml](file:///home/antigravity/abserari/lanparty/.github/workflows/release.yml) 三端原生 runner 开启 `-tags production,voice` 编译。

---

## 四、信令协议与 Go 数据结构详细定义

以下定义严格对齐 [pkg/protocol/signaling.go](file:///home/antigravity/abserari/lanparty/pkg/protocol/signaling.go) 的命名与 JSON 风格，旧客户端忽略未知 `MessageType`，保证平滑升级。

### 4.1 新增 `MessageType` 常量

```go
const (
    // 1. 按需直连 Shortcut
    MsgShortcutRequest  MessageType = "shortcut_request"
    MsgShortcutSync     MessageType = "shortcut_sync"
    MsgShortcutTeardown MessageType = "shortcut_teardown"

    // 2. 点对点文件传输
    MsgTransferOffer  MessageType = "transfer_offer"
    MsgTransferAccept MessageType = "transfer_accept"
    MsgTransferReject MessageType = "transfer_reject"
    MsgTransferReady  MessageType = "transfer_ready"
    MsgTransferCancel MessageType = "transfer_cancel"

    // 3. 房间共享架
    MsgShelfPublish     MessageType = "shelf_publish"
    MsgShelfUnpublish   MessageType = "shelf_unpublish"
    MsgShelfSync        MessageType = "shelf_sync"
    MsgShelfPullRequest MessageType = "shelf_pull_request"
    MsgShelfPullGrant   MessageType = "shelf_pull_grant"
    MsgShelfPullDeny    MessageType = "shelf_pull_deny"

    // 4. 语音频道与双模 SFU 容灾
    MsgVoiceJoin           MessageType = "voice_join"
    MsgVoiceLeave          MessageType = "voice_leave"
    MsgVoiceStateUpdate    MessageType = "voice_state_update"
    MsgVoiceRoster         MessageType = "voice_roster"
    MsgVoiceRouteUpdate    MessageType = "voice_route_update"
    MsgVoiceKeyDistribute  MessageType = "voice_key_distribute"
    MsgVoiceSetPolicy      MessageType = "voice_set_policy" // 房主强制 VPS / 自动
)
```

### 4.2 核心 Payload 结构定义

```go
// --- 按需直连 ---
type ShortcutRequest struct {
    TargetPeerID uint64 `json:"target_peer_id"`
    Reason       string `json:"reason,omitempty"` // "file_transfer"
}

type ShortcutSyncEvent struct {
    RoomCode string   `json:"room_code"`
    Peer     PeerInfo `json:"peer"` // 复用现有 PeerInfo (PubKey / VirtualIP / Candidates)
}

type ShortcutTeardown struct {
    TargetPeerID uint64 `json:"target_peer_id"`
}

// --- 文件传输（点对点） ---
type TransferOffer struct {
    TransferID string `json:"transfer_id"`
    FromPeerID uint64 `json:"from_peer_id,omitempty"` // 服务端填写真实发送者
    TargetID   uint64 `json:"target_peer_id"`
    Name       string `json:"name"`
    Kind       string `json:"kind"` // "file" | "directory"
    TotalBytes int64  `json:"total_bytes"`
    FileCount  int    `json:"file_count"`
    RootHash   string `json:"root_hash,omitempty"`
}

type TransferAccept struct {
    TransferID string `json:"transfer_id"`
    TargetID   uint64 `json:"target_peer_id"`
}

type TransferReady struct {
    TransferID    string `json:"transfer_id"`
    TargetID      uint64 `json:"target_peer_id"`
    VirtualIP     string `json:"virtual_ip"`
    Port          uint16 `json:"port"`
    TransferToken string `json:"transfer_token"`
}

// --- 房间共享架 ---
type ShelfItem struct {
    ShareID      string `json:"share_id"`
    OwnerPeerID  uint64 `json:"owner_peer_id"`
    OwnerName    string `json:"owner_name"`
    OwnerIP      string `json:"owner_virtual_ip"`
    Name         string `json:"name"`
    Kind         string `json:"kind"`               // "file" | "directory"
    Category     string `json:"category,omitempty"` // "game" | "modpack" | "save" | "other"
    Note         string `json:"note,omitempty"`
    TotalBytes   int64  `json:"total_bytes"`
    FileCount    int    `json:"file_count"`
    RootHash     string `json:"root_hash"`
    RequireAck   bool   `json:"require_ack,omitempty"`
    OwnerOnline  bool   `json:"owner_online"`
    PublishedAt  int64  `json:"published_at_ms"`
}

type ShelfSyncEvent struct {
    RoomCode   string      `json:"room_code"`
    HostOnly   bool        `json:"host_only,omitempty"`
    Items      []ShelfItem `json:"items"`
}

type ShelfPullRequest struct {
    PullID      string `json:"pull_id"`
    ShareID     string `json:"share_id"`
    OwnerPeerID uint64 `json:"owner_peer_id"`
    FromPeerID  uint64 `json:"from_peer_id,omitempty"` // 服务端填充
}

type ShelfPullGrant struct {
    PullID        string `json:"pull_id"`
    ShareID       string `json:"share_id"`
    TargetPeerID  uint64 `json:"target_peer_id"`
    VirtualIP     string `json:"virtual_ip"`
    Port          uint16 `json:"port"`
    TransferToken string `json:"transfer_token"`
}

// --- 语音与双模 SFU ---
type VoiceHubMode string

const (
    VoiceHubHost VoiceHubMode = "host" // 房主 SFU
    VoiceHubVPS  VoiceHubMode = "vps"  // VPS 语音中转 SFU
)

type VoiceJoinRequest struct {
    ChannelID  string `json:"channel_id"`           // 游戏房用 room_code，大厅语音用 "lobby:<id>"
    GroupSecret string `json:"group_secret,omitempty"`
    PlayerName string `json:"player_name,omitempty"`
    VoicePubKey string `json:"voice_pubkey"`        // Curve25519 公钥（进游戏房时可复用 WGPubKey）
    Muted      bool   `json:"muted,omitempty"`
    Deafened   bool   `json:"deafened,omitempty"`
}

type VoiceMember struct {
    PeerID      uint64 `json:"peer_id"`
    PlayerName  string `json:"player_name"`
    VoicePubKey string `json:"voice_pubkey"`
    Muted       bool   `json:"muted"`
    Deafened    bool   `json:"deafened"`
    IsHost      bool   `json:"is_host,omitempty"`
}

type VoiceRouteUpdate struct {
    ChannelID    string       `json:"channel_id"`
    ActiveHub    VoiceHubMode `json:"active_hub"`         // "host" | "vps"
    Reason       string       `json:"reason"`             // "lobby_channel" | "host_direct" | "host_offline" | "host_degraded" | "forced_vps"
    HostVoiceIP  string       `json:"host_voice_ip,omitempty"`
    HostVoicePort uint16      `json:"host_voice_port,omitempty"`
    VPSRelayAddr string       `json:"vps_relay_addr,omitempty"`
    VPSChannelID uint64       `json:"vps_channel_id"`     // uint64 短 ID 供 UDP 36B 帧头路由
    KeyCoordinator uint64     `json:"key_coordinator_peer_id"`
}

type VoiceKeyDistribute struct {
    ChannelID     string `json:"channel_id"`
    TargetPeerID  uint64 `json:"target_peer_id"`
    FromPeerID    uint64 `json:"from_peer_id,omitempty"`
    Epoch         uint16 `json:"epoch"`
    NonceBase64   string `json:"nonce_b64"`
    SealedKeyB64  string `json:"sealed_key_b64"` // X25519 + ChaCha20-Poly1305 密文
}
```

### 4.3 服务端新增结构（[internal/server/](file:///home/antigravity/abserari/lanparty/internal/server)）
- `Room` 结构新增字段：
  - `Shelf map[string]*protocol.ShelfItem`（房间共享架内存索引，单房上限如 `32` 条）
  - `ShelfHostOnly bool`
  - `HostOfflineKeepAlive bool`（房主永久掉线时，只要还有语音在线成员就不销毁房间）
  - `Voice *VoiceChannelState`（语音频道成员表、`ActiveHub`、切换原因、VPS 数字 `ChannelID`）
- `Lobby` 新增独立 `voiceChannels map[string]*VoiceChannelState`：承载「不进游戏的大厅语音频道」，与游戏房共用同一套 `VoiceChannelState` 和 `RelayServer` 语音转发逻辑。
- `RelayServer` 新增 `voiceChannels map[uint64]map[uint64]*RelaySession`：在 UDP 收包主循环中识别 `FrameVoiceData (0x20)`，零分配查表复制转发给同频道成员。

---

## 五、GUI 交互原型与 Wails 绑定设计

### 5.1 桌面端界面信息架构（延续现有单窗无 npm 风格）

```text
+--------------------------------------------------------------------------------------+
| [LANParty]  信令: party.example.com (已连接)   [网络体检] [设置]                       |
+-------------------------+------------------------------------------------------------+
|  大厅 / 房间导航        |  主工作区 (选项卡切换)                                       |
|                         |  [ 成员与连接 ]  [ 文件共享架 (3) ]  [ 传输队列 (1) ]       |
|  == 大厅语音频道 ==     |  --------------------------------------------------------  |
|  🔊 开黑吹水间 (3人)    |  房主: 小明 (10.10.0.1)  [🟢 IPv6 直连 18ms]               |
|    ● 小明 🎙️            |    🔊 语音中 [====●===] 110%   [发送文件] [测速]            |
|    ● 小红 🔇            |  玩家: 小红 (10.10.0.2)  [🟢 临时直连 22ms]               |
|  [+ 新建语音房]         |    🔊 语音中 [===●====] 100%   [发送文件] [本地静音]        |
|                         |                                                            |
|  == 游戏房间 ==         |  [房间共享架]                       [+ 上架文件/文件夹]     |
|  🎮 Minecraft-整合包    |  📦 MC 1.20.1 整合包 (6.8 GB · 1428文件)  分享者: 小明      |
|     (4/8人 · 有密码)    |     备注: v2.3 新增机械动力      [下载] [增量同步到本地]    |
|                         |  💾 联机存档-第14天.zip (42 MB)          分享者: 小红      |
|                         |                                  [下载]                    |
+-------------------------+------------------------------------------------------------+
| 🔊 语音已连接: MC-整合包 | [🟠 VPS 中转 · 房主已离线] 34ms | 🎙️闭麦 | 🎧闭耳 | ⚙️语音设置 |
+--------------------------------------------------------------------------------------+
```

> [!TIP]
> **底部语音状态条常驻设计（类似 KOOK / Discord）**
> 无论用户切到「大厅列表」「成员连接」「文件共享架」还是「传输队列」，底部的语音状态条始终可见，**实时高亮显示当前语音路径徽标（`🟢 房主网络 (P2P)` / `🟡 房主网络 (经中继)` / `🟠 VPS 中转`）+ 延迟 + 一键闭麦/闭耳**，并允许点击徽标直接展开详情弹窗或手动切换「自动优选 / 强制 VPS 中转」。

### 5.2 Wails 后端绑定方法与事件（[cmd/gui/app.go](file:///home/antigravity/abserari/lanparty/cmd/gui/app.go)）

#### Go 暴露方法（前端可调用）
- **语音控制**：
  - `JoinVoiceChannel(req VoiceJoinConfig) error` / `LeaveVoiceChannel() error`
  - `SetVoiceMuted(muted bool) error` / `SetVoiceDeafened(deafened bool) error`
  - `SetVoiceInputMode(mode string, vadThreshold float32, pttHotkey string) error`
  - `SetVoiceProcessing(aec, aiDenoise, agc bool, bitrateKbps int) error`
  - `SetVoiceDevice(inputID, outputID string) error` / `ListAudioDevices() AudioDeviceList`
  - `SetPeerVolume(peerID string, gain float32, localMute bool) error`
  - `SetVoiceLoopbackTest(enabled bool) error`（本地试麦）
  - `SetVoiceRoutePreference(pref string) error`（`"auto"` / `"force_vps"`）
- **文件传输 & 共享架**：
  - `PickFileOrDir(dir bool) (string, error)`（调用 Wails 原生系统文件/目录选择框）
  - `SendFileToPeer(peerID, localPath string) (string, error)`
  - `RespondTransferOffer(transferID string, accept bool, saveDir string) error`
  - `PublishToShelf(localPath, category, note string, requireAck bool) (string, error)`
  - `UnpublishFromShelf(shareID string) error`
  - `DownloadFromShelf(shareID, saveDir string, incrementalSync bool) (string, error)`
  - `PauseOrCancelTransfer(transferID string, cancel bool) error`
  - `SetTransferRateLimit(maxMBps float64, gameProtect bool) error`

#### 后端推送事件（`wailsruntime.EventsEmit`）
- `voice:route`：语音模式变化（`hub`, `badge_label`, `badge_tier`, `reason`, `rtt_ms`, `loss_pct`, `toast_message`）
- `voice:levels`：低频（10~15Hz）推送各成员说话绿圈状态与本机麦克风电平
- `voice:roster`：语音频道成员变更与闭麦状态
- `shelf:sync`：房间共享架最新条目列表
- `transfer:offer`：收到点对点发送邀约弹窗数据
- `transfer:progress`：所有活跃收发任务的实时速率、进度百分比、当前路径徽标（直连/临时直连/房主转发/中继）、已跳过增量分块数

---

## 六、边界场景、容错策略与验证计划

### 6.1 重点边界场景处理
| 边界场景 | 预期处理行为 |
| --- | --- |
| **房主突然断电/蓝屏（无优雅退出）** | 1.5s 内成员语音心跳超时 → 服务端确认房主失联 → 立即广播 `voice_route_update(active_hub="vps", reason="host_offline")` → 全房不断麦自动切 VPS 中转并弹 Toast；25s 后游戏隧道标黄暂停但语音频道继续保留 |
| **房主恢复上线后防频繁抖动（Flapping）** | 房主恢复直连后，必须满足「稳定在线 >= 10s 且 RTT/丢包达标」才从 `VPS SFU` 切回 `Host SFU`，避免弱网下反复切回造成音频微卡顿 |
| **下载 10 GB 游戏时中途切网/掉线** | `.lp-part` 与 `.lp-state` 落盘保留，重连后自动从断点继续拉取，无需从头下 |
| **接收方磁盘剩余空间不足** | 收到 `TransferManifest` 后立刻检测目标分区剩余空间（预留 `total_bytes - matched_bytes + 64 MiB`），不足时拒绝开始并清晰提示所需空间 |
| **分享者正在被 3 人下载时修改本地游戏文件** | 拉取每个分块读取后校验 BLAKE3，若与清单不符返回 `409 Conflict (FileChanged)`，提示接收方刷新清单重新增量同步 |
| **大厅语音（无 TUN）遇到 Clash 代理** | 大厅语音的 `DualStackMux` 复用现有 [dns_bypass.go](file:///home/antigravity/abserari/lanparty/internal/agent/netstack/dns_bypass.go) 与物理网卡绑定逻辑，确保语音 UDP 不被代理节点绕远路拉高延迟 |

### 6.2 测试与验收计划
1. **协议与服务端单测（`go test -race ./...`）**：
   - `pkg/protocol`：`VoiceFrame` 编解码与 `ClassifyPacket` 分流不与 WireGuard/STUN/Relay 冲突；所有新增信令 JSON 编解码单测。
   - `internal/server`：大厅语音频道创建/加入/退出、房主离线不断麦、共享架 CRUD 与断线清理、VPS 语音 SFU 鉴权/防伪造 `SenderPeerID`/独立限流压测。
2. **文件传输与按需直连 E2E 测试（基于 `MemoryTUN`）**：
   - 模拟 3 节点房间（Host + Guest A + Guest B）：验证 Guest A ↔ Guest B 传大文件时触发 Shortcut `/32` 挂载、直连成功绕过 Host、空闲后卸载；
   - 模拟双端不可直连（屏蔽直连包）：验证**不挂载 `/32`**、不发往 VPS Relay、透明走 Host L3 转发；
   - 验证目录传输（含 500 个小文件 + 2 个大文件）、中断后断点续传、修改 1 个文件后增量同步、以及 `../evil` 路径穿越拦截。
3. **语音引擎与切换容灾测试**：
   - 使用模拟虚拟音频源（正弦波/PCM 测试文件）验证 `Opus 编码 -> ChaCha20-Poly1305 加密 -> SFU 转发 -> 解密 -> Jitter Buffer -> 混音` 端到端链路；
   - 模拟 Host SFU 进程杀掉，断言所有客户端在 `< 2s` 内自动切至 `VPS SFU`、事件回调正确上报 `active_hub=vps` 与 `reason=host_offline`，且音频流持续恢复。

### 6.3 推荐迭代实施顺序
1. **Milestone 1（控制面 + 语音双模 SFU 骨架 + 显式路径提示）**：完成大厅语音频道、房主离线不断麦、`Host SFU ↔ VPS SFU` 自动容灾与端到端加密、底部语音状态条与四态路径徽标。
2. **Milestone 2（原生音频管线 + KOOK 体验打磨）**：接入 `miniaudio` + `Opus` + `RNNoise`/AEC + 每人独立调音 + 本地试麦 + 全局 PTT 快捷键。
3. **Milestone 3（文件传输双模式：点对点 + 房间共享架）**：完成 `TransferManifest`、BLAKE3 分块、小文件 `LPB1` 流式打包、断点续传、Mod 增量同步与房间共享架 UI。
4. **Milestone 4（按需直连 Shortcut + P0/P1/P2 QoS 联动）**：完成 Guest ↔ Guest 临时 `/32` 直连、直连防回落 VPS 护栏、以及传输时语音 P0 绝对优先调度。

---

## 七、实现状态与安全加固注记

当前仓库已完成 Milestone 1–4 的端到端落地实现，以下为对照实际代码的协议细化与安全加固要点：

1. **房主离线语音保活与鉴权（`SurvivalToken` & `VoiceChannelSummary.HasPassword`）**：
   - 服务端在响应房间内 `voice_join`（`VoiceJoinedResponse`）时签发高熵 `survival_token`（有效期 24h）；当带密码的游戏房被房主永久关闭时，语音频道保留 `30s` 生存宽限期并切至 `VPS SFU`（`reason = "host_offline"`），原房成员携带 `survival_token` 通过独立 WebSocket 即可无缝续麦，未持有令牌的外部用户会被服务端拒绝（`invalid_password`）；
   - 大厅频道列表 `VoiceChannelSummary` 新增 `has_password` 标记，前端据此区分公开与加密房间频道。
2. **文件传输发送方收敛（`MsgTransferDone`）**：
   - 协议新增 `transfer_done`（`protocol.MsgTransferDone`），接收方在完成或失败时上报 `transferred_bytes` / `skipped_bytes` / `ok` / `error`，服务端校验成员身份后回传发送方，发送方 `transfer.Manager` 据此将发送任务状态准确收敛为 `completed`/`failed` 并立即吊销一次性 `TransferToken`；
   - 传输文件校验与打包采用纯 Go 标准库 **SHA-256 + `LPB1`（可选 gzip 压缩）**，零 CGO 外部依赖；服务端在转发 `transfer_ready` 与 `shelf_pull_grant` 时强制覆写发送方真实 `VirtualIP`，客户端严格限制仅允许 `10.10.0.0/24`（单测回环模式除外）以防御 SSRF。
3. **语音端到端加密细节（26B AAD & 会话防伪）**：
   - `pkg/roomcrypto` 中语音帧 Nonce 为 `SenderPeerID(低6B) || Epoch(2B) || Timestamp(高2B) || Seq(2B)`，完整绑定 **26 字节 AAD**（`ChannelID(8B) || SenderPeerID(8B) || Epoch(2B) || Seq(2B) || Timestamp(4B) || Flags(2B)`）；`KeyCoordinator` 每次成员离开自动轮换 `Epoch`（旧 Epoch 仅保留 `5s` 在途包宽限期），且发往 `Host SFU` 的帧强制清零 `SessionToken` 防止中继凭证泄露给房主。
4. **零 CGO 音频采集与跨平台 PTT 落地**：
   - 桌面 GUI 采用 **本地 WebSocket + WebView `AudioWorklet` PCM 桥接**（`cmd/gui/voice_bridge.go`）对接 Go 侧 `VoiceEngine`，结合纯 Go 采集 DSP（AEC / 谱减降噪 / AGC / VAD 尾音保持）、自适应 `JitterBuffer`、`tanh` 软限幅混音器与宽带 `ADPCM24k` / `PCM16` / `Opus` 透传编码，保持三端单二进制无 CGO 极简构建；
   - Windows 平台通过 `user32.dll` 的 `GetAsyncKeyState`（仅开启 PTT 时每 `15ms` 轮询）实现游戏全屏下的全局按键说话，macOS/Linux 提供窗口聚焦 PTT 回退。
5. **`InterceptTUN` P0 语音优先队列**：
   - `internal/agent/tunnel/intercept_tun.go` 已实现双队列（`toWGHigh` / `toWG`）严格优先级调度，`Agent` 启动 Host SFU 或收到 `voice_joined` / `voice_route_update` 时自动调用 `SetVoicePriorityPort` 将房主语音 UDP 端口与隧道测速 ICMP 置为 P0 优先出队。

