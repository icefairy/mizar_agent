# IM 网关（把 Mizar 接进飞书）

> 目标：在飞书里给机器人发消息，就能驱动服务器上的 Mizar Agent 干活；
> 它在服务器上跑命令、改代码，把结果回到聊天里。
>
> 设计参照 Hermes 的 messaging gateway（`gateway/platforms/*` + 会话路由），
> 按 Mizar 的「零依赖单二进制」约束做了精简：**没有 Python、没有 Redis、没有公网回调**。

## 1. 两条命令跑起来

```bash
mizar -gw-scan     # 终端出二维码，飞书扫一扫 → 应用已创建、凭据落盘、你的 id 进白名单
mizar -gateway     # 起网关，然后在飞书里给机器人发一句「你好」
```

**扫完码基本不用再去开发者后台**。`-gw-scan` 走的是 `archetype=PersonalAgent`
设备码流程（和飞书官方 CLI 同一条路），飞书后端在建应用时就代配好了：

- bot 能力、`im:message:send_as_bot` / `im:message:readonly` 等 IM 权限
- 事件订阅 `im.message.receive_v1`（收消息）+ 几条 reaction 事件
- 回调订阅 `card.action.trigger`、事件订阅方式 = **长连接**
- 无需发版，创建后即可用

`-gw-scan` 结束时还会自动跑一遍自检（凭据 / 机器人身份 / 长连接），如实告诉你
「现在能不能直接用了」；能用了就只提示 `mizar -gateway`。

自检随时可单跑（不改任何东西，纯问一遍）：

```bash
mizar -gw-probe    # 三项逐条打勾：凭据/tenant_token、机器人身份、长连接（事件订阅）
```

**只有两种情况需要你去后台**（自检会明确指出是哪一种）：

| 自检现象 | 原因 | 怎么办 |
|---|---|---|
| 凭据 ❌ | app_id/app_secret 或域名不对 | 核对凭据；国际版要 `"domain": "lark"` |
| 长连接 ❌ 且提示 514/403 | 事件订阅方式**不是**长连接（手动建的老应用才会这样） | 见下：一次改好，以后不再动 |
| 长连接 ❌ 且提示超限 | 同应用在线连接 > 50 | 停掉别处多余的连接 |

手动建的老应用要补的（一次性，之后一劳永逸）：

1. 权限：点这个链接一次确认即批量开通、**即时生效无需发版**
   `https://open.feishu.cn/app/{appId}/auth?q=scope1,scope2,...&op_from=openapi&token_type=tenant`
   （`mizar -gw-probe` 失败时会直接把完整链接打出来）
2. 事件订阅：`open.feishu.cn/app` → 选中应用 → 事件与回调 → 事件配置 →
   订阅方式选「使用长连接接收事件」+ 添加事件 `im.message.receive_v1` → 保存。
   ⚠️ 保存那一刻本机必须已有在线长连接，所以**先 `mizar -gateway`，再回来保存**。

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

IM 专属指令（有会话语义 / 要绕开排队守卫）：

| 指令 | 作用 |
|---|---|
| `/status` | 版本、渠道、模型、本会话是否在跑、并发情况 |
| `/stop` | 中止本会话正在跑的任务（同时丢弃未消费的纠正） |
| `/new` | 清空本会话上下文（会话 id 不变，`/id` 打印的还能用） |
| `/queue <消息>` | 排队：不打断当前任务，本轮跑完再处理 |
| `/compact` | 手动压缩本会话上下文（可带摘要指引） |
| `/reply` | 看/切换回复模式：`/reply stream`（边生成边编辑同一条消息，实时看到进展，默认）/ `/reply whole`（跑完整段一次发）。切换立即生效并写回 `gateway.json` 的 `session.reply_mode` |
| `/toolnotice` | 看/切换工具调用摘要：`on`（默认，每次工具调用发一行 `🔧 bash · 参数摘录`；失败 `✗ … → 错误摘要`）/ `off`（不发）。写回 `gateway.json` 的 `session.tool_notice` |
| `/send <路径>` | 把服务器上的一个文件/图片发到这个聊天（图片内联展示，其它显示为文件卡片，上限 30MB） |
| `/id` | 会话 id（回 CLI 续接用）、chat id（填 home_channel 用）、你的 user id（填白名单用） |
| `/help` | 帮助（含与 CLI 同名的命令清单） |

**其余与 CLI 同名的命令直接可用**：网关把命令原样转交 `agent.Commands`
（`template.Commands`）执行，输出回发到聊天。所以 `/model`、`/think`、
`/permission`、`/skills`、`/tasks`、`/templates`、`/memory`、`/search`、`/learn`、
`/trust`、`/hooks`、`/plugins`、`/mcp`、`/config`、`/plan`、`/goals`、`/todos`、
`/subagents`… 以及插件注册的 `command_*`（`/mem`、`/market`、`/anysearch`）
在飞书里同样能敲。

真正被**拦下**的只有这几条（做了会破坏网关不变量，或纯终端概念），会回一句替代说明：

| 拦截 | 原因 |
|---|---|
| `/quit` `/exit` | 网关没有交互会话可退（要停任务用 `/stop`） |
| `/session` `/sessions` `/fork` | 网关的会话由 chat 决定，聊天里不能切/分叉 |
| `/handoff` `/export` | 产物落在服务器上，去服务器看 |
| `/color` `/mouse` `/shell` `/zig` | 终端/本机概念，IM 里无意义 |

未注册的 `/xxx` 仍按普通消息交给 Agent——`/data/codes/xxx 看一下` 这类路径输入
不会被当成命令吞掉（与 CLI 的 `parseCommandLine` 同一套判定）。

**没有斜杠命令时直接发消息就是干活**。任务正在跑的时候再发一条消息 = **实时纠正**
（注入正在执行的循环，当前这一步做完就生效）；纠正槽位已被占时才排队，
并回一句「已收到，正在排队」——两条路都不丢消息。

控制类指令必须绕过排队守卫（这点和 Hermes 的「两道守卫都要放行控制命令」一致）：
否则任务跑着时 `/stop` 会掉进队列，等这一轮跑完才生效，等于没用。

> 信任边界是 `access.allowed_users`：能发指令的人本就等于能驱动 Agent，
> 所以对白名单用户开放同一套命令而不另立更严的门槛。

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
| `session.reply_mode` | 回复模式：`stream`（默认，流式编辑同一条消息）/ `whole`（整段一次发）。也可在聊天里用 `/reply` 切换（会写回这个字段） |
| `session.tool_notice` | 是否把每次工具调用摘要（一行 `🔧 工具 · 参数摘录`，失败 `✗ … → 错误摘要`）发到聊天（默认 true）。聊天里 `/toolnotice on\|off` 切换 |
| `feishu.domain` | `feishu`（国内）/ `lark`（国际版） |
| `feishu.home_channel` | 主动推送目标（通知/定时任务）；不配就只回被动问答 |
| `feishu.base_url` | 专有云/私有化部署时覆盖开放平台域名 |

**环境变量优先于配置文件**（凭据可以只留在环境变量里）：
`FEISHU_APP_ID` / `FEISHU_APP_SECRET` / `FEISHU_DOMAIN` / `FEISHU_HOME_CHANNEL` /
`FEISHU_ALLOWED_USERS`（逗号分隔）/ `FEISHU_ALLOW_ALL_USERS`。

## 6. 飞书应用要求

扫码创建（`-gw-scan`）的应用已自动满足下列全部要求，**无需手动配置**。
下面这份清单只用于「手动建的老应用」或排查时对照：

- **企业自建应用**（应用商店应用不支持长连接）
- 事件订阅方式：**使用长连接接收事件**；订阅 **接收消息 im.message.receive_v1**
- 权限：`im:message`、`im:message:send_as_bot`、`im:message.group_at_msg`、`im:chat:readonly`
  （一键授权链接可批量开通，即时生效）
- **别和别的机器人框架共用同一个 app_id**：同一应用最多 50 个连接，
  且消息只投给其中**随机一个**连接。和 Hermes 的飞书用同一个应用 = 两边抢消息。

## 7. 已知边界（M1 刻意不做）

| 不做 | 影响 / 以后怎么补 |
|---|---|
| 卡片/按钮交互 | 提问退化成文字选项，回序号即可（体验稍差但不阻塞）；回复本身就是卡片（见下） |
| webhook 模式 | 只实现了长连接；专有云若禁用长连接则需另写 webhook 入口 |
| 除飞书外的其它 IM | `Adapter` 接口只有 `Serve/Send/Stop`（可选 `Reply`）三个方法，加一个平台只需一个新文件 |

已经做了的（踩坑结论也记在这里）：

- **收文件/图片**（`feishu_media.go`）：`file`/`image`/`audio`/`media` 消息 →
  `GET /im/v1/messages/:id/resources/:file_key?type=file|image` 下载到
  `~/.mizar/gateway-files/<message_id 前 24 位>_<文件名>`（上限 30MB），
  把绝对路径拼进给 Agent 的正文（`[用户发来文件：/path（名字，大小）。可用 read 工具读取这个路径]`）。
  下载在 goroutine 里做——事件要 3 秒内 ACK，不能阻塞入站链路。
- **发文件/图片**：`FeishuAdapter.SendFile` 先上传（图片 `POST /im/v1/images`、
  其它 `POST /im/v1/files`，`file_type=stream`），再发 `msg_type=image|file` 的消息。
  入口两个：内置工具 `im_send_file {path, chat_id?}`（Agent 主动发，默认
  `home_channel`，与 `im_send` 配对）与网关命令 `/send <路径>`（发到当前聊天）。
  权限 `im:resource` 扫码建的应用已带。
- **Markdown 渲染**：出站消息默认用**飞书卡片**（`msg_type=interactive`，卡片 JSON 2.0
  结构的 `markdown` 组件，支持标题/表格/代码块）承载；围栏代码块各自成一个组件。
  卡片被拒时自动降级 `post`（`md` 元素）→ 纯文本重发。
  卡片带 `config.update_multi=true`，流式刷新用 `PATCH /im/v1/messages/:id`
  （「更新已发送的消息卡片」，需要 `im:message:update` 权限）原地更新；
  非卡片消息退回 `PUT`（text/post）。
- **段落级流式**（`stream.go`）：LLM 增量 → `StreamTextExtractor` 剥掉控制 JSON →
  每 0.8 秒或 400 字**原地编辑同一条消息**（卡片走 `PATCH /im/v1/messages/:id`）。
  首条消息攒够 24 字才发（避免 1-2 个 token 就弹气泡）；中间态带 `▍` 游标、
  未闭合围栏自动补 ```；单个气泡的编辑预算 14 次（飞书硬上限约 20），
  用尽后**定稿当前气泡再开新气泡续段**（长回复始终有进展，不会卡住等终稿）；
  步骤切换（工具调用后）自动分段开新气泡。
  回复模式可用 `/reply` 在「流式编辑」与「整段一次发（`whole`）」之间动态切换。
- **「正在处理」表情**：飞书机器人没有 typing indicator，给用户那条消息挂
  `emoji_type=Typing` 的表情，跑完删掉、失败换 `CrossMark`
  （`POST/DELETE /im/v1/messages/:id/reactions`）。缺 `im:message.reactions`
  权限时只记日志，不影响对话。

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
  feishu_markdown.go 出站 markdown → 卡片 JSON（2.0）/ post 载荷（围栏分块）
  feishu_media.go    收文件/图片（下载落盘）+ 发文件/图片（上传 + 发消息）
  stream.go          段落级流式刷新（原地编辑 + 编辑预算）+ 处理中表情
```

接线只动了 `cmd/mizar/main.go` 一处（`-gateway` / `-gw-scan` / `-gw-probe` 三个开关），
复用已经组装好的 Agent 实例，因此插件、技能、MCP、记忆注入在网关里全部照旧生效。
