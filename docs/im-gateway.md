# IM 网关（把 Mizar 接进飞书）

> 目标：在飞书里给机器人发消息，就能驱动服务器上的 Mizar Agent 干活；
> 它在服务器上跑命令、改代码，把结果回到聊天里。
>
> 设计参照 Hermes 的 messaging gateway（`gateway/platforms/*` + 会话路由），
> 按 Mizar 的「零依赖单二进制」约束做了精简：**没有 Python、没有 Redis、没有公网回调**。

## 1. 三条命令跑起来

```bash
# 1) 扫码建应用（终端出二维码，飞书扫一扫，凭据自动写进 ~/.mizar/gateway.json）
mizar -gw-scan

# 2) 起网关（飞书后台「事件配置」要选长连接，而保存时必须有在线连接，所以先起服务）
mizar -gateway

# 3) 扫码建应用后终端会直接打印「一键授权链接」：在浏览器打开、点一次确认，
#    所需权限即时生效（自建应用没有审批节点，无需发版）
#    再到事件与回调 → 事件配置：订阅方式选「使用长连接接收事件」，
#    添加事件「接收消息 im.message.receive_v1」→ 保存
# 然后回到飞书，给机器人发一句「你好」
```

自检（不启动网关，只验凭据通不通，部署前排障用）：

```bash
mizar -gw-probe
```

## 2. 为什么是长连接，不是 webhook

| | 长连接（本项目默认，唯一实现） | Webhook |
|---|---|---|
| 公网地址 | 不需要（客户端主动出网建 WSS） | 必须有公网可访问的回调地址 |
| 验签/加解密 | 内置，无需处理 | 要实现签名校验与 AES 解密 |
| 内网/离线部署 | ✅ | ❌ |

协议细节（自己实现，不依赖飞书 SDK）：`POST {base}/callback/ws/endpoint` 拿
`wss://...?device_id=..&service_id=..`，WS 上只走 **binary** 帧，帧体是 proto2 的
`pbbp2.Frame`。`internal/gateway/feishu_frame.go` 手写了这个 protobuf 的编解码
（约 200 行，只为不为此引入 `google.golang.org/protobuf`），并用官方 Python SDK
生成的字节做了黄金样本测试（`feishu_frame_test.go`）——字节不对官方服务端不认。

三条硬约束，破坏任何一条都会出现「同一个问题被回答好几遍」：

1. 收到 data 帧必须 **3 秒内 ACK**，且 ACK 是**把入站帧原样回传**（只换 payload、追加 `biz_rt` 头）。
   超时会按 15s / 5min / 1h / 6h 重推，最多 4 次。
2. 因此**投递必须是异步的**：网关把出站消息丢进「按会话串行」的发送队列，
   入站链路里绝不做阻塞网络 IO。
3. 事件是「至少一次」投递，按 `message_id` 做幂等（进程内 LRU）；
   重推的消息会被直接丢弃。

## 3. 会话模型

| 场景 | 会话 key | 效果 |
|---|---|---|
| 私聊 | `feishu:dm:<chat_id>` | 一人一条上下文 |
| 群聊（默认） | `feishu:group:<chat_id>:<user_open_id>` | 同一个群里每人各自独立上下文，互不串 |
| 群聊（`session.group_per_user=false`） | `feishu:group:<chat_id>` | 整群共享一条上下文 |

- 会话 key → mizar 会话 id 的映射落在 `~/.mizar/gateway-sessions.json`，重启后沿用。
- 历史写进与 CLI **同一套** `~/.mizar/sessions/<路径key>/<会话id>.jsonl`：
  在飞书里聊到一半，回到服务器 `mizar -session <id>` 可以原样接着聊（`/id` 会打印这个 id）。
- 一个会话一个 worker goroutine（同会话严格串行，不同会话并发），
  全局并发上限 `max_concurrent`（默认 4）——Agent 实例按会话克隆，
  但上游 LLM 与本机资源是共享的。

## 4. 聊天里的指令

| 指令 | 作用 |
|---|---|
| `/status` | 版本、渠道、模型、本会话是否在跑、并发情况 |
| `/stop` | 中止本会话正在跑的任务（同时丢弃未消费的纠正） |
| `/new` | 清空本会话上下文（会话 id 不变，`/id` 打印的还能用） |
| `/id` | 会话 id（回 CLI 续接用）、chat id（填 home_channel 用）、你的 user id（填白名单用） |
| `/help` | 帮助 |

**没有斜杠命令时直接发消息就是干活**。任务正在跑的时候再发一条消息 = **实时纠正**
（注入正在执行的循环，当前这一步做完就生效）；纠正槽位已被占时才排队，
并回一句「已收到，正在排队」——两条路都不丢消息。

控制类指令必须绕过排队守卫（这点和 Hermes 的「两道守卫都要放行控制命令」一致）：
否则任务跑着时 `/stop` 会掉进队列，等这一轮跑完才生效，等于没用。

## 5. 配置 `~/.mizar/gateway.json`

```json
{
  "enabled": true,
  "workdir": "/data/codes/myproject",
  "max_concurrent": 4,
  "access": {
    "allow_all": false,
    "allowed_users": ["ou_xxxxxxxxxxxxxxxx"],
    "group_require_mention": true
  },
  "session": {
    "group_per_user": true,
    "ack_after_seconds": 25
  },
  "feishu": {
    "enabled": true,
    "app_id": "cli_xxxxxxxx",
    "app_secret": "xxxx",
    "domain": "feishu",
    "home_channel": "oc_xxxxxxxxxxxxxxxx",
    "base_url": ""
  }
}
```

| 字段 | 说明 |
|---|---|
| `workdir` | 网关里 Agent 的工作目录（read/write/bash 都在这里面）。默认沿用启动目录 |
| `max_concurrent` | 全局并发轮数上限（默认 4）。超了会排队等并发闸 |
| `access.allow_all` | 放行企业内所有人。**与出厂的 `permission_mode=auto` 组合是高危**，启动时会打印警告 |
| `access.allowed_users` | 白名单（飞书 open_id）。空且未开 allow_all 时机器人只回一句「未授权」 |
| `access.group_require_mention` | 群聊必须 @ 机器人才响应（默认 true） |
| `session.group_per_user` | 群聊按人隔离上下文（默认 true） |
| `session.ack_after_seconds` | 跑超过 N 秒先发一句「还在处理」（默认 25，0=关闭） |
| `feishu.domain` | `feishu`（国内）/ `lark`（国际版） |
| `feishu.home_channel` | 主动推送目标（通知/定时任务）；不配就只回被动问答 |
| `feishu.base_url` | 专有云/私有化部署时覆盖开放平台域名 |

**环境变量优先于配置文件**（凭据可以只留在环境变量里）：
`FEISHU_APP_ID` / `FEISHU_APP_SECRET` / `FEISHU_DOMAIN` / `FEISHU_HOME_CHANNEL` /
`FEISHU_ALLOWED_USERS`（逗号分隔）/ `FEISHU_ALLOW_ALL_USERS`。

## 6. 飞书应用要求

- **企业自建应用**（应用商店应用不支持长连接）
- 事件订阅方式：**使用长连接接收事件**；订阅 **接收消息 im.message.receive_v1**
- 权限：点 `-gw-scan` 打印的**一键授权链接**（`/app/{appId}/auth?q=scope1,scope2,...`）
  一次确认即全部开通、**即时生效**——自建应用场景下应用开发者和管理员是同一人，
  没有审批节点，**不需要发版**。链接打不开就手动到权限管理勾选：
  `im:message`、`im:message:send_as_bot`、`im:message.group_at_msg`、`im:chat:readonly`
- **别和别的机器人框架共用同一个 app_id**：同一应用最多 50 个连接，
  且消息只投给其中**随机一个**连接。和 Hermes 的飞书用同一个应用 = 两边抢消息。

### 提问与权限确认

模型用 `ask_user_question` 提问时，问题会渲染成文字选项发到**当前在跑的那个会话**，
回序号（`2`）或自由文本都行。多会话并发时判不出归属就**不问**，退回降级文案让模型
把选项写进正文（用户回序号即成新任务）——宁可少问，也不把 A 群的问题发到 B 群里。

权限门禁（`permission_mode=default` 等）的确认走同一条通路，因此群里回
「允许一次 / 本会话允许 / 拒绝」即可。注意 `parseAnswer` 产出的 answers 必须用
`value` 字段：`ask_user_question` 与权限门禁都按 `value` 取值，写成别的字段名会被
判成「没答」而 fail-safe 拒绝。

## 7. 已知边界（M1 刻意不做）

| 不做 | 影响 / 以后怎么补 |
|---|---|
| 图片/文件收发 | 收到会回一句「我收到了但读不了」；补 `im/v1/images`、`im/v1/files` 上传下载即可 |
| 打字机流式（占位消息 + PATCH 编辑） | 现在是一问一答；要流式需实现 `PATCH /im/v1/messages/:id` + 节流 |
| 卡片/按钮交互 | 提问退化成文字选项，回序号即可（体验稍差但不阻塞） |
| 表情回应状态（处理中/失败标记） | 靠 `ack_after_seconds` 的文字提示替代 |
| webhook 模式 | 只实现了长连接；专有云若禁用长连接则需另写 webhook 入口 |
| 除飞书外的其它 IM | `Adapter` 接口只有 `Serve/Send/Stop`（可选 `Reply`）三个方法，加一个平台只需一个新文件 |

## 8. 代码结构

```
internal/gateway/
  config.go          配置与生效值（env > 文件）
  message.go         Inbound 模型、Adapter 接口、长文本分块
  gateway.go         核心：幂等 → 准入 → gating → 命令 → 会话路由 → worker → 异步投递
  command.go         /status /stop /new /id /help；ask_user_question 的 IM 通路
  feishu.go          飞书长连接：握手/心跳/ACK/分片重组、token 缓存、im 收发
  feishu_frame.go    pbbp2.Frame 手写 protobuf 编解码（含黄金样本测试）
  feishu_scan.go     扫码建应用（设备码流程，与官方 SDK 同一 HTTP 协议）
  feishu_qr.go       终端二维码渲染
```

接线只动了 `cmd/mizar/main.go` 一处（`-gateway` / `-gw-scan` / `-gw-probe` 三个开关），
复用已经组装好的 Agent 实例，因此插件、技能、MCP、记忆注入在网关里全部照旧生效。
