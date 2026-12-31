---
version: 1.5.0
name: a2a
description: 用 A2A 局域网 P2P 通道与其他 mizar 节点 / 伙伴（peer，如 dev/jragent/jtt/novel）收发消息、配对信任（Ed25519 公钥确认 /a2a trust）、黑名单与去重——提到 a2a、伙伴、peer 都能匹配；优先用 a2a_* 工具（a2a_send / a2a_inbox / a2a_read / a2a_peers / a2a_discover / a2a_status），而不是临时拼 UDP 包或手敲 /a2a 斜杠命令。
triggers: [a2a, 局域网消息, 给 dev 发消息, 给 jragent 发消息, 节点, peer, 伙伴, 收到消息, 收件箱, 协作消息, 配对, 信任, trust, 公钥, 黑名单, 待确认]
---

# A2A 局域网 P2P 协作（收发消息）

mizar 的 `a2a.ts` 插件（内嵌，默认禁用，用户已在本机启用）在 UDP 7801 上做无中心 P2P：
组播 `239.255.42.99` + 广播 + 静态 peer 单播；心跳 15s 一次维持在线；消息按 `to` 过滤。
**数据落在 `~/.mizar/a2a.json`**（profile 隔离时是 `~/.mizar/profiles/<profile>/a2a.json`）。

## 首选：直接调工具（模型侧）

插件已导出 6 个工具，和 `/a2a` 子命令同一份实现、同一份状态：

| 工具 | 作用 | 参数 |
|---|---|---|
| `a2a_send` | 发消息 | `{to, text}`，`to` = `<名字>` \| `*` 所有人 \| `#<项目id>` \| `@` 当前项目 |
| `a2a_inbox` | 看收件箱（带序号） | `{all?: true}` 含已读 |
| `a2a_read` | 读一条全文并标已读 | `{id}`，序号（见 inbox 编号）或 8 位 id 前缀 |
| `a2a_peers` | 已知节点（● 在线 / ○ 离线） | `{}` |
| `a2a_discover` | 主动广播一轮 hello 探测 | `{}` |
| `a2a_status` | 状态总览（名字/端口/心跳/未读/配置路径） | `{}` |

典型流程：
1. `a2a_peers` 看对方在不在线（空就先 `a2a_discover`，等 1~2 秒再看）
2. `a2a_send {to:"dev", text:"..."}`
3. 收到消息的提示（notify_user）会给序号 → `a2a_read {id:"3"}` 看全文

## 用户侧：斜杠命令（同义）

`/a2a` 状态 ｜ `/a2a peers` ｜ `/a2a inbox [all]` ｜ `/a2a read <序号|id>` ｜ `/a2a accept <序号|id>` ｜ `/a2a trust [accept|remove|show|reset] <名字>` ｜ `/a2a block [add|del|clear] <条目>` ｜
`/a2a send <to> <text>` ｜ `/a2a discover` ｜ `/a2a peer add <ip[:port]>`（跨网段）｜
`/a2a clear` ｜ `/a2a name <n>` ｜ `/a2a role <r>` ｜ `/a2a heartbeat <秒|off>` ｜
`/a2a project add <id> <name> [branch]` / `use` / `del` ｜ `/a2a help`。

**TUI 里不能用 bash 跑斜杠命令**（`/a2a` 不是 shell 命令）——模型要发消息就用上面的工具。

## 脚本/命令行侧（不经过模型）

- 读状态与收件箱：直接读 JSON 即可，不必拼 UDP
  ```bash
  cat ~/.mizar/a2a.json          # name / peers / inbox[]（id, from, to, body, ts, read）
  ```
  profile 隔离时：`~/.mizar/profiles/<profile>/a2a.json`。
- 发消息 / 探测需要真发 UDP 包（组播 239.255.42.99:7801 + 广播 255.255.255.255:7801 + 静态 peers）。
  包格式：
  ```json
  {"t":"msg","id":"<uuid>","from":"<自己名字>","role":"","instance":"<随机>","to":"<目标>","project":"","body":"<正文>","ts":<unix秒>}
  ```
  - `t`: `msg` 消息 ｜ `hello`（带 `probe:true` 表示探测，对方会回一条 hello）｜ `beat` 心跳
  - **`instance` 必须是随机值**：插件会丢弃 `instance === 自己` 的包（组播环回），
    若照抄本机 a2a.json 里的 instance 或复用固定值，会被当成自己的包丢掉。
  - 名字必须是对方的 `name`（见 a2a.json 的 name 字段 / 对方名片），不是 profile 目录名。
  - 发 `hello`/`beat` 要带名片字段 `name`、`role`、`instance`、`port`、`projects`。

## 安全与身份（2026-12-31 加固，插件 v1.7.0）

a2a 是局域网**明文 UDP**，`nc -u` 就能往 7801 丢包。现在有三道闸：

### 1. 身份：Ed25519 签名 + 首次配对人工确认（**v1.7.0 主机制**）

- 每节点一对 Ed25519 密钥（`a2a.json` 的 `priv` / `pub`），**首次启动自动生成**；
  私钥只留本机，公钥随名片（`hello`/`beat`/`msg` 的 `pub` 字段）广播。
- 出站签名：`sig = ed25519_sign(priv, t \x1f id \x1f from \x1f to \x1f body \x1f ts \x1f pub)`
  （payload 里**含 pub**，换公钥必须重签，伪造不了别人的）。
- 入站结果只有四种，**只有 `trusted` 才允许 `mode=auto` 自动投喂 AI**：
  | 状态 | 含义 | 处理 |
  |---|---|---|
  | `trusted` | 公钥已由用户确认 | 正常收，可自动投喂 |
  | `pending` | 验签有效但公钥未确认（首次配对 / 公钥变了） | 进 inbox 标 unverified，**不投 AI**，发通知 |
  | `legacy` | 老节点（无 pub，退回共享 secret 的 sha256） | 同上，不投 AI |
  | `bad` | 签名无效 / 公钥对不上 | 同上，不投 AI |
- **首次配对必须用户显式确认**：未知公钥只记进 `pending_trust` + 通知，用户敲
  `/a2a trust accept <名字>`（或 `accept all`）才写进 `trusted`。
  为什么不能自动信任：公钥是随名片广播来的，纯 TOFU 是「先到先得」——冒名者先发一包就占了名字。
- 命令：`/a2a trust`（总览：本机公钥 + 已信任 + 待确认）｜`/a2a trust accept <名字|all>`｜
  `/a2a trust remove <名字>`｜`/a2a trust show <名字>`｜`/a2a trust reset yes`。
- **IP/MAC 只作观察，不作硬判据**：DHCP 会换 IP、换网卡/虚拟网卡会换 MAC，所以 `trusted` 记录里
  的 `ip/mac` 变了只更新 + 记一行日志（`伙伴 X 来源变化 ip old → new`），**不撤销信任**；
  要撤销得人工 `/a2a trust remove`。公钥变了才重新进 `pending`（`keychange=true`）。
- 状态栏形如 `peer 3 msg 0 ⏳2待确认`；`/a2a peers` 每个 peer 标 `✔已信任` / `⏳待确认` / `⚠老节点无公钥`。

### 2. 共享 secret（v1.5.0，兼容保留）

`a2a.json` 的 `secret`：只在**对方是老节点（没有 pub）**时作为降级验签手段。
新节点之间一律走 Ed25519；建议全集群升级后把 secret 清空（`/a2a secret off`）——
共享 secret 是「谁都能签成别人」的根因。

### 3. 黑名单（`blocklist`）

`/a2a block add|del|clear <条目...>`（简写 `/a2a block <条目>` = add）。按条目形态自动分类：
`aa:bb:cc:dd:ee:ff` / `aa:bb:*` → MAC（查本机 `ip neigh show` 兜底 `arp -a`）；`192.168.1.*` → IP；
其它 → 名字或 instance id。**命中即整包丢弃**（连 inbox 都不进）。跨网段只看到网关 MAC，按 MAC 会误伤。

### 4. 防滥用 / 防 DoS（v1.8.0）

a2a 是**无认证的入站面**：任何人都能往 7801 发包。所以所有「外部触发」的动作都限了速：

| 闸门 | 限额 | 作用 |
|---|---|---|
| 通知频控 `notifyThrottled` | 同 key（同 from/同公钥）**10 分钟 1 条**；全局 **60 秒 6 条**，超出丢弃并计数 | 一条 UDP ≠ 一条 IM/飞书消息（否则扫描脚本就能刷屏） |
| `pending_trust` 表 | 最多 **30** 条（按 last 淘汰旧的） | 陌生人换名字刷表撑爆 `a2a.json` |
| 收包预算 | 每秒最多 **300** 包，超出丢弃 | 泛洪时不让 JSON.parse/验签吃满 CPU |
| hello 回话 | **10 秒 3 条**、同 IP **5 秒 1 条** | hello(probe) 会触发广播 → 不限速就是放大攻击器 |
| `peers` 表 | 最多 **200**（淘汰最久没见到的） | 刷表挤爆内存；真伙伴持续心跳不会被挤掉 |
| `saveStateSoon` | 同秒最多 **3 次**立即写盘，超出合并到定时器 | 泛洪时「一条包 = 一次整份 a2a.json 重写」的 IO DoS |
| `inbox` | MAX_INBOX 200 条 | 老机制，超出丢最旧 |

用户命令的输出不受频控（`/a2a trust` 能看到全部待确认 + 「有 N 条通知被频控节流」）。

### 5. `/a2a accept <序号|id>`

把 inbox 里那条消息**直接当用户输入交给 AI**（`ai_input`）。未确认身份（unverified）的消息也可 accept
——那等于你人工确认「这条可以给 AI 看」。

## 中转（relay）：双网卡节点自动当两侧跳板

默认**开启**。夹在两个网段中间的节点（如一台机器连着 LanA + LanB）会自动转发
「不是只发给自己的」包，两侧节点不必互配 `peers`：

- `hello` / `beat` 原样转发 → 两侧互相看见；对方 addr 记成**中转机地址** = 经由它的路由
- `msg` 只要 `to` 不是精确等于自己名字（`*`、`#项目`、别人的名字）就转发；
  `to === 自己名字` 是唯一收件人，不转发（不外泄）
- 防环三件套：`hops` 上限（默认 2）+ 同一 id 只转发一次 + 不回传给来包地址/`via` 里的节点
- 转发目标：组播 + 受限广播 + 已学到的 peer 地址（跨网段靠后者兜底）

命令：`/a2a relay`（看状态）｜`/a2a relay on|off`｜`/a2a relay maxhops <1~6>`
工具：`a2a_relay {mode?: "on"|"off", maxhops?: number}`，`a2a_status` 里也有「中转」一行。

排查不通时：`/a2a peers` 看对方的 addr 是不是中转机地址；中转机上 `/a2a relay`
确认开着、最多几跳。日志里只有 **msg** 的中转会打 `a2a: 中转 msg id=... from=... hops=N → M 个目标`
（60s 内最多一行）；`hello`/`beat` 的转发**不打印**（每 15s 一轮 × 多节点会把后台日志刷满）。
如果 msg 日志里恒为 `→ 1 个目标` 或没有这行，说明中转机还没学到对端地址——等一个心跳周期，
或在中转机上 `/a2a discover` 让两侧节点回话。

## 踩坑

- **Windows 控制台中文乱码**：命令行发消息时正文用 `\uXXXX` 转义，避免控制台编码（GBK）把 JSON 打坏。
- **同网段别的机器发来的「陌生名字」别急着 accept**：先 `/a2a trust show <名字>` 看公钥，
  和对方 `/a2a status` 报的公钥核对一致再确认。
- **升 secret 后集群不互通**：只有一部分节点配了/配成了不同的 secret，其余节点的 msg
  会被**降级**（进 inbox 标 `unverified`、不自动投喂，要 `/a2a accept`），hello/beat 直接丢
  （`/a2a peers` 看不到它）。改 secret 必须**所有节点一起改**，改完重启才生效
  （`a2a.json` 只在插件启动时读一次）。
- **MAC 匹配查的是本机 ARP 表**：对方从没跟本机通过 TCP/UDP 往返过就查不到 mac，只剩 IP/名字
  能匹配；跨网段（经路由）时本机只会看到网关的 mac，按 mac 匹配会误伤——跨网段请用 ip 或名字。
- **`a2a.ts` 默认禁用**：`defaultDisabledPlugins` + 内置 `.disabled.json` 都含它（开 UDP 组播端口，防被安全软件误判）。
  启用方式：`/plugins enable a2a`，或在 profile 的 `.disabled.json` 里 `"enabled": ["a2a.ts"]`。
- **重载后 peer 表为空**：对方认识你但不会再 hello 过来 → 用 `a2a_discover`（probe:true）让对方回话。
- **跨网段/跨 NAT**（组播广播出不去）：`/a2a peer add <ip:port>` 配静态地址走单播；
  回包用**包的源地址**（NAT 打洞回来的路），不能按名片里的 port。
- **安全约定**：manual 模式（默认）收到消息只进 inbox + 状态栏计数 + 主动提示，**绝不自动注
  入模型上下文**；要处理就 `a2a_read` 自己看。
- **auto 模式**（`/a2a mode auto`，可信环境智能体集群用）：收到伙伴消息自动喂进 **AI 输入**
  （宿主函数 `ai_input`）直接响应；`/a2a input steer|queue` 选插话（默认，正在跑就 Steer 进
  当前循环）还是排队（本轮结束后再发）。auto 模式下 prompt 会提示用 `a2a_send` 回复对方；
  注入成功那条自动标已读。⚠ 等于把外部内容写进模型上下文，公网别开。
- **`ai_input(text, mode)` 宿主函数**：把文本当「用户输入」交给当前运行模式（TUI / WebUI /
  IM 网关各注册一个接收端），返回是否有接收端接了；插件用 `typeof ai_input === "function"` 守卫。
- **空闲显示 `idle_show`（默认开）**：manual 模式下 mizar 空闲（`is_busy()` 为假）时，收到伙伴消息
  用宿主函数 `ui_say(text)` 把**消息全文**作为系统提示行直接显示在对话区（只显示、**不进模型上下文**），
  并补一条 toast；忙时只发 toast 摘要不打扰。`/a2a idleshow on|off` 可关。
- **改了 `a2a.ts` 要升 `// @version`**：内嵌资产释放按版本号判更新（内置版本 > 现场
  版本才覆盖，覆盖前留 `.bak`），不升版本号等于没改。老机器上想立刻生效，也可以手拷
  文件到 `~/.mizar/extensions` 与各 `~/.mizar/profiles/*/extensions`（记得连 `@version`
  一起拷），再 `make build` + `supervisorctl restart` 相关服务。
