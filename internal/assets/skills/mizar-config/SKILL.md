---
version: 1.1.0
name: mizar-config
description: Use when 要查看/修改 Mizar 自身的配置（~/.mizar/ 下的 config.json、gateway.json、mcp.json、a2a.json、hooks、任务书、提示词），或用户提到「配置 mizar」「接飞书网关」「改设置项」「a2a 配对/信任」「从别的工具迁移配置过来」时——Mizar 自身配置字段表、命令行开关、斜杠命令、环境变量与配方。
---

# Mizar 自身配置（不看源码也能配）

**你没有源码可读时，这份表就是 Mizar 的配置真相**。改配置前先读这里，不要猜字段名。

三条铁律：

1. **字段名照抄，别自创**。写错名字的字段会被**静默忽略**（JSON 解析宽容），你会以为改生效了。
2. **改完要重启**（`config.json` / `gateway.json` 只在启动时读）。例外：`/config` 斜杠命令改的设置项立即生效并持久化。
3. **别覆盖用户已有的其它字段**。用 read 读全文 → 只改目标字段 → 写回；改前 `cp x.json x.json.bak`。

不确定某个字段现在什么值时，直接读文件，别凭记忆：

```bash
cat ~/.mizar/config.json     # LLM 与运行设置
cat ~/.mizar/gateway.json    # IM 网关（飞书）
cat ~/.mizar/mcp.json        # MCP server
```

---

## 1. 配置文件地图（全部在 `~/.mizar/`，`MIZAR_HOME` 可覆盖根目录）

| 路径 | 内容 |
|---|---|
| `config.json` | LLM 端点/模型、上下文窗口、思考档位、注入模式、权限、hooks、Web UI（见 §2） |
| `gateway.json` | IM 网关（飞书长连接）配置（见 §4） |
| `mcp.json` | MCP server 列表（见 §5） |
| `AGENTS.md` | **全局**系统提示（跨项目常驻，写你自己的行为准则） |
| `SOUL.md` | 人格/语气补充段 |
| `skills/<name>/SKILL.md` | 技能（`internal/assets/skills/` 是内置的，随二进制释放；用户改过的不会被覆盖） |
| `extensions/*.ts` | 插件（导出 `tool_*` / `command_*`，写入即热重载；也可 `hook_on(event, cb)` 注册受控策略 hook，见 §9） |
| `policies/*.ts` | TS 策略层（旧 4 决策点，兼容；`/policy` 管理，见 §9） |
| `policies/state.json` | 策略持久化 KV（按策略名隔离，空值删键） |
| `logs/policy-telemetry.jsonl` | 策略遥测（缓存命中率/压缩失败与摘要复述重合度，见 §9） |
| `memory/MEMORY.md` | 全局结构化记忆（项目级的在 `sessions/<项目目录>/MEMORY.md`） |
| `sessions/<项目目录>/*.jsonl` | 会话历史（一行一条消息；`titles.json` 存标题） |
| `prompts/*.md` | Prompt 模板（`/template` 调用） |
| `taskbooks/*.md` | 任务书（系统级定时任务，见 §7） |
| `taskruns/<name>/*.json` | 任务书每次运行的记录 |
| `logs/` | 诊断日志（`diag_log` 开时写这里） |
| `mcp_oauth/<server>.json` | MCP 的 OAuth token（0600，含 refresh_token）**别手改** |
| `gateway-sessions.json` | 网关会话索引（IM 会话 id ↔ 本机会话 id） |
| `webui.json` | WebUI 的会话与设置（-serve 模式） |
| `project_trust.json` | 受信任项目白名单（项目级 prompts/AGENTS.md 只在受信任时加载） |
| `a2a.json` | A2A 局域网协作的状态（名字/端口/密钥/信任/黑名单/inbox）；**profile 隔离时在 `profiles/<名>/a2a.json`**（见 §10） |

---

## 2. `config.json` 字段表

JSON 结构（`Config`），**只有这些键名有效**：

### LLM 连接

| 字段 | 类型 | 说明 |
|---|---|---|
| `base_url` | string | OpenAI 兼容端点，如 `http://127.0.0.1:3002/v1` |
| `api_key` | string | Bearer token（可空） |
| `model` | string | 模型名（如 `deepseek-flash`） |
| `context_window` | int | 全局上下文窗口 token（压缩触发线）；**模型专属值优先**，见 `model_context_windows` |
| `model_context_windows` | object | 按模型的上下文窗口，如 `{"gpt-4o":128000}`。未列出的模型回退 `context_window` → 默认 128000。**优先级：模型专属 → providers[].context_window → context_window → 默认** |
| `max_output` | int | 模型单次输出上限（0=未知；用于摘要预算） |
| `api_mode` | string | `chat`（默认）｜`responses`（OpenAI Responses API） |
| `thinking_level` | string | `auto`｜`off`｜`low`｜`medium`｜`high`｜`xhigh`｜`max` |
| `thinking_style` | string | `effort`（默认，只发 `reasoning_effort`）｜`both`｜`thinking`｜`none` |
| `user_agent` | string | 自定义 UA（空=Go 默认） |
| `providers` | array | 供应商收藏夹，每项 `{name, base_url, api_key, model, context_window}` |
| `active_provider` | string | 当前生效的 provider 名 |

### 运行行为

| 字段 | 类型 | 说明 |
|---|---|---|
| `max_steps` | int | 单轮最大循环步数（0=默认 60） |
| `retry_max_retries` | int | LLM 失败重试次数（默认 2；**0 = 不重试**） |
| `retry_base_delay_ms` | int | 重试初始退避毫秒（默认 1000） |
| `permission_mode` | string | `auto`（默认全放行）｜`default`（写类+危险 bash 需确认）｜`acceptEdits`｜`plan` |
| `security_redact` | bool | 敏感信息脱敏（默认 true；**不建议关**） |
| `diag_log` | bool | 诊断日志（默认开；排障用） |
| `cache_miss_notice` | bool | 缓存命中率下跌提示（默认 false） |
| `shell` | string | 命令执行器（`bash`/`sh`/`powershell`/`pwsh`/`cmd` 或可执行文件路径） |
| `mouse` | bool | TUI 鼠标上报 |
| `image_read` | bool | 图片作为视觉附件发送（默认 false，需多模态网关） |
| `user_color` / `ai_color` | string | TUI 配色（默认 white / green） |
| `run_mode` | string | 启动模式：`gui`（Windows 原生窗口外壳，WebView2 承载 Web UI，不弹浏览器）｜`serve`（Web UI）｜`gateway`（IM 网关）｜`interactive`（终端 TUI）。**未设置时 Windows 默认 `gui`（原生窗口）、其它平台默认 `interactive`**；命令行 `-serve`/`-gateway`/`-mode` 优先。见 §3 |

### 注入与记忆

| 字段 | 类型 | 说明 |
|---|---|---|
| `skill_inject_mode` | string | `index`（默认，只列相关技能 + `skill_search`）｜`full`（全量正文） |
| `tool_inject_mode` | string | `index`（默认，核心工具 + `tool_search` 按需）｜`full`（全量 schema） |
| `memory_enabled` | bool | 自动注入 MEMORY.md（默认 true） |
| `skill_evolution` | bool | 技能自动沉淀（默认 true） |
| `skill_stats_enabled` | bool | 技能使用统计+周报（默认 true） |
| `skill_stats_top_n` | int | 周报建议禁用数（默认 10） |

### Web UI（`-serve` 模式）

```json
"web": {"enabled": true, "username": "admin", "password": "xxx", "frontend_dir": ""}
```
`password` 为空时首次启动**随机生成并写回配置**，同时打印在启动横幅与日志（`登录密码: xxxxxxxx`）。

Windows 默认以 `gui` 模式启动（无 `-mode` 也会进 Web UI），用**原生窗口**（Edge WebView2）承载页面；`-mode serve` 则改为**自动打开默认浏览器**。两者都用一次性 ticket 进站（30 秒内有效、用后即焚），校验通过即建会话并跳到干净的 `/web/`——密码不进 URL/浏览器历史。ticket 失效时手动访问 `/web/` 用账号密码登录即可。

### hooks（工具事件钩子）

```json
"hooks": {
  "pre_tool_use":  [{"command": "python3 ~/.mizar/hooks/guard.py", "timeout_ms": 5000}],
  "post_tool_use": [{"command": "..."}]
}
```
`pre_tool_use` 可裁决：`exit 2` 或 stdout 输出 `{"decision":"deny","reason":"..."}` /
`{"decision":"rewrite","tool":"bash","args":"..."}` / `{"decision":"allow"}`。超时默认 10s、上限 60s。

### 用 `/config` 而不是手改（改这些最安全）

交互里 `/config` 列出全部 22 个设置项并即时生效 + 持久化：

```
/config                          列出全部
/config context_window 1000000   改一项
/config thinking_level high
/config permission_mode default
```

可改的 key：`thinking_level` `thinking_style` `api_mode` `context_window` `model_context_windows`
`max_output` `max_steps` `retry_max_retries` `retry_base_delay_ms` `skill_evolution` `skill_stats_enabled`
`skill_stats_top_n` `skill_inject_mode` `security_redact` `image_read` `tool_inject_mode`
`memory_enabled` `user_agent` `cache_miss_notice` `diag_log` `permission_mode`
`user_color` `ai_color`

按模型设置上下文窗口（推荐，切模型自动跟着走）：

```
/config model_context_windows gpt-4o=128000,qwen3-235b-a22b=262144
/config model_context_windows gpt-4o=default   删除该项（回退全局）
/config model_context_windows all              清空全部
```

---

## 2.5 上下文文件加载（AGENTS.md / SOUL.md / 项目信任）

> 源码真相：`internal/context/context.go`、`internal/agent/system_admission.go`、`cmd/mizar/main.go` 的 `context.LoadContextFilesAllowing` 调用处。agent 看不见源码时以本节为准。

### 文件与查找规则

| 文件 | 位置 | 查找方式 |
|---|---|---|
| `SOUL.md` | 固定 `~/.mizar/SOUL.md` | 只读这一处，不向上查找；身份声明，stable 层跨会话稳定 |
| 全局 `AGENTS.md` | 固定 `~/.mizar/AGENTS.md` | 只读这一处；所有项目共享，**始终放行** |
| 局部 `AGENTS.md` | 从 `-workdir`（默认当前目录）**向上递归**查找 | 最近者优先（类似 git 向上找 `.git`），命中第一个即停 |
| `.cursorrules` / `USER.md` | 同样从 `-workdir` 向上递归查找 | 与局部 AGENTS.md 同目录规则，各自独立查找 |

- 找不到即跳过，不报错；文件内容 `TrimSpace` 后为空也跳过。
- **没有 `--agents-file` 开关**（源码注释曾提到，但未实现；别照注释写）。

### 注入顺序（system 提示里的排列）

```
基础提示(stable)
→ SOUL.md（身份声明）
→ 用户自定义指令(a.System)
→ 上下文文件：全局 AGENTS.md → 局部 AGENTS.md → .cursorrules → USER.md
→ 当前工作目录（仅相对路径基准，非访问边界）
→ 命令行环境提示
→ 回复格式
```

- 每个文件渲染成 `\n=== 标签 (绝对路径) ===\n<内容>\n`，标签：全局 AGENTS.md / 局部为「全局」「项目配置」「用户档案」。
- 全局 AGENTS.md 固定排在最前；局部 AGENTS.md 若与全局同一文件则去重跳过。
- 同名文件只取向上查找命中的**第一个**（最近的那个），不会把父目录和子目录的同名文件都注入。

### 项目信任门控（P-5）

- `~/.mizar/project_trust.json` 记录项目目录的 trusted/denied。
- **未信任项目**：局部 `AGENTS.md` / `.cursorrules` / `USER.md` 全部跳过，只注入全局 `~/.mizar/AGENTS.md`；用 `/trust` 管理信任。
- 判定在 `main.go` 设 `a.ContextAllow`，由 `LoadContextFilesAllowing` 逐个局部文件放行。

### 变更生效（前缀缓存友好）

- system 提示是 `messages[0]`，**会话内首次组装后冻结**。
- `/reload` 改了 AGENTS.md / SOUL.md 后，**不重写 messages[0]**，只把变化的段作为「系统提示更新」追加到 volatile（本轮 user 消息后），旧段作废旧段声明忽略——避免作废整段 provider 前缀缓存。

---

## 3. 命令行开关与斜杠命令

### 常用命令行开关（`mizar -h` 可查全）

| 开关 | 作用 |
|---|---|
| `-base-url` `-api-key` `-model` | 临时覆盖 LLM 端点/凭据/模型（不写配置） |
| `-ctx-window` | 上下文窗口（显式传入时**优先于**模型专属值与全局配置） |
| `-workdir` | 工作目录（AGENTS.md 查找起点、工具默认路径） |
| `-session <id>` / `-c` | 续接指定会话 / 续接最后一次 |
| `-history N` | 恢复的最大历史消息数（默认 50） |
| `-task "..."` | 非交互单次执行 |
| `-tui=false` | 用经典 readline 而不是 Bubble Tea TUI |
| `-serve -addr :3005 -token xx` | 起 HTTP/WS/WebUI 服务 |
| `-mode gui\|serve\|gateway\|cli` | 显式指定运行模式；未传时读 `config.run_mode`，仍空则 Windows 默认 `gui`、其它平台进 TUI。`gui` = 起 Web UI 后用原生窗口打开（Windows: WebView2，关窗即退出；WebView2 不可用或非 Windows 自动回退浏览器）。别名：`desktop`/`window`/`app`、`server`/`web`/`webui`、`gw`、`interactive`/`tui`/`terminal`（`cli` 为首选写法） |
| `-no-compact` | 禁用会话压缩 |
| `-no-mcp` | 不初始化 MCP（不注入 `mcp_call`） |
| `-no-assets` | 不释放内置插件/技能 |
| `-mcp "list|add|auth|verify|..."` | 非交互执行 `/mcp` 子命令后退出 |
| `-gateway` / `-gw-scan` / `-gw-probe` / `-gw-config` | IM 网关（见 §4） |
| `-taskbook <name|文件>` / `-taskbook-add` / `-tasks` | 任务书（见 §7） |
| `-export` `-export-out` | 会话导出为 HTML |
| `-api-mode chat|responses` | 切换 LLM 协议 |

### 斜杠命令（交互里）

`/help` `/config` `/model` `/provider` `/session` `/sessions` `/new` `/fork` `/reset`
`/cd` `/compact` `/think` `/plan` `/grill` `/goal` `/todos` `/queue` `/stop` `/abort`
`/skills` `/skill_search` `/template` `/tasks` `/mcp` `/plugins` `/reload` `/reload_plugins`
`/enable_plugin` `/disable_plugin` `/permission` `/hooks` `/trust` `/search` `/export`
`/handoff` `/subagents` `/chat` `/apikey` `/save` `/color` `/mouse` `/quit` `/policy`

---

## 4. `gateway.json` —— IM 网关（飞书长连接）

```json
{
  "enabled": true,
  "workdir": "/data/codes/myproject",
  "max_concurrent": 4,
  "access": {"allow_all": false, "allowed_users": ["ou_xxx"], "group_require_mention": true},
  "session": {"group_per_user": true, "ack_after_seconds": 25},
  "feishu": {
    "enabled": true,
    "app_id": "cli_xxx",
    "app_secret": "xxx",
    "domain": "feishu",
    "home_channel": "oc_xxx",
    "base_url": ""
  }
}
```

| 字段 | 说明 |
|---|---|
| `enabled` | 总开关（默认 false，显式 opt-in） |
| `workdir` | 网关里 Agent 的工作目录（`/cd <path>` 切换后会写回此字段，重启保持） |
| `max_concurrent` | 并发轮数上限（默认 4） |
| `access.allow_all` | 放行所有人（⚠ 与 `permission_mode=auto` 组合高危，启动会警告） |
| `access.allowed_users` | 白名单（飞书 open_id）；空且未开 allow_all 时只回一句「未授权」 |
| `access.group_require_mention` | 群聊必须 @ 机器人（默认 true） |
| `session.group_per_user` | 群聊按「群+人」隔离上下文（默认 true） |
| `session.ack_after_seconds` | 跑超过 N 秒先回一句进度（默认 25，0=关） |
| `feishu.domain` | `feishu`（国内）｜`lark`（国际版） |
| `feishu.home_channel` | 主动推送目标 chat_id（可空） |
| `feishu.base_url` | 专有云/私有化覆盖开放平台域名 |

**环境变量优先于文件**（变量名沿用 Hermes 的 `FEISHU_*`）：
`FEISHU_APP_ID` `FEISHU_APP_SECRET` `FEISHU_DOMAIN` `FEISHU_HOME_CHANNEL`
`FEISHU_ALLOWED_USERS`（逗号分隔） `FEISHU_ALLOW_ALL_USERS`

### 起网关的正确顺序

```bash
mizar -gw-scan     # 扫码建应用（PersonalAgent 模板会自动配好权限/事件订阅/长连接）→ 凭据落盘 + 自检
mizar -gw-probe    # 随时自检：凭据 / 机器人身份 / 长连接 三项打勾
mizar -gateway     # 起网关
```

### 网关专属斜杠命令（聊天里发）

| 命令 | 作用 |
|---|---|
| `/status` `/id` `/help` | 状态 / 会话与 chat id / 帮助 |
| `/stop` `/new` | 停止当前任务 / 清空本会话上下文 |
| `/queue <消息>` | 排队，本轮结束再处理（直接发消息=实时纠正 steer） |
| `/cd <路径>` | 切换工作目录（`/cd` 查看当前）；同步 TUI/WebUI 状态栏、bash 与项目技能沉淀，并写回 `gateway.json` |
| `/compact` | 手动压缩本会话上下文 |
| **`/restart`** | **重启网关，让原地更新过的二进制生效**（`/restart force` 强制中断任务）。第一次执行时自动探测启动方式（`SUPERVISOR_*`→`supervisorctl restart`；`INVOCATION_ID`/cgroup `.service`→`systemctl restart`；裸进程→`syscall.Exec` 原地换映像），并把结论写成技能 `~/.mizar/skills/gateway-restart/SKILL.md` |

⚠ 换二进制时**不要直接 cp 覆盖运行中的文件**（Linux 报 "Text file busy"）：正确姿势是
`mv xuanji-server xuanji-server.running.$(date +%s)` 后再放新的，然后 `/restart`。

### ⚠ 别和别的框架共用同一个 app_id

飞书同一应用最多 50 条长连接，消息**只投给随机一个**连接。和 Hermes / 别的机器人共用
`app_id` = 两边抢消息、各丢一半。**要新扫一个应用**（`mizar -gw-scan`），只把对方的
白名单名单/域名抄过来。

### 从别的 agent 配置迁移（例：Hermes 的 `.env`）

Hermes 把飞书凭据放在 `~/.hermes/.env`（各 profile 在 `~/.hermes/profiles/<name>/.env`），
键名是 `FEISHU_APP_ID` / `FEISHU_APP_SECRET` / `FEISHU_DOMAIN` / `FEISHU_ALLOWED_USERS` /
`FEISHU_ALLOW_ALL_USERS` / `FEISHU_GROUP_POLICY` / `FEISHU_CONNECTION_MODE`。

```bash
# 1) 先看对方有什么（别打印 secret 全文）
grep -oE '^FEISHU_[A-Z_]+' ~/.hermes/.env | sort -u

# 2) 只想抄「谁能用」这类可共享字段：直接写进 gateway.json 的 access.allowed_users
# 3) 想抄凭据：能抄，但要知道代价 —— 见上面「别共用 app_id」。
#    推荐做法：mizar -gw-scan 扫一个自己的应用，只把 allowed_users / domain 抄过来。
```

对应的 mizar 字段映射：

| Hermes `.env` | mizar `gateway.json` |
|---|---|
| `FEISHU_APP_ID` | `feishu.app_id` |
| `FEISHU_APP_SECRET` | `feishu.app_secret` |
| `FEISHU_DOMAIN` | `feishu.domain` |
| `FEISHU_ALLOWED_USERS` | `access.allowed_users`（数组，逗号拆分） |
| `FEISHU_ALLOW_ALL_USERS` | `access.allow_all`（bool） |
| `FEISHU_HOME_CHANNEL` | `feishu.home_channel` |
| `FEISHU_GROUP_POLICY` | 无直接对应（`open` ≈ `access.group_require_mention=false`） |
| `FEISHU_CONNECTION_MODE` | 无对应字段（mizar 只实现长连接） |

也可以**不写文件**，直接用环境变量（`gateway.json` 留空即可，`-gateway` 启动时读环境变量）。

---

## 5. `mcp.json` —— MCP server

```json
{"mcp_servers": [
  {"name": "hmem", "url": "http://192.168.1.10:8091/mcp", "auth": "oauth", "timeout": 30},
  {"name": "sqlite", "command": "npx", "args": ["-y", "@modelcontextprotocol/sqlite"],
   "env": {"KEY": "xxx"}}
]}
```

字段：`name` `url`（http）｜`command`+`args`（stdio）｜`headers` `env` `timeout`（秒，默认 30）
`auth`（`oauth`）｜`oauth.client_id` 等。

**别手写**：用 `mizar -mcp "add <name> <url|command>"`，OAuth 用 `mizar -mcp "auth <name>"`，
然后 `mizar -mcp "verify <name>"`。见技能 `mcp-connect`。

---

## 6. 其它常见改动配方

```bash
# 换模型/端点（不动其它字段）
jq '.base_url="http://192.168.1.10:3001/v1" | .model="deepseek-flash"' ~/.mizar/config.json > /tmp/c.json \
  && cp ~/.mizar/config.json ~/.mizar/config.json.bak && mv /tmp/c.json ~/.mizar/config.json

# 关掉技能自动沉淀 / 改权限门禁
jq '.skill_evolution=false' ~/.mizar/config.json > /tmp/c.json && mv /tmp/c.json ~/.mizar/config.json
jq '.permission_mode="default"' ~/.mizar/config.json > /tmp/c.json && mv /tmp/c.json ~/.mizar/config.json
```

改完**重启 mizar**（TUI 里 `/reload` 只重载插件与配置的一部分；`/config` 改的立即生效）。

---

## 7. 任务书（定时任务）

`~/.mizar/taskbooks/<name>.md`，frontmatter + 正文：

```markdown
---
name: daily-report
schedule: daily 09:00     # 也支持 "every 30m" / cron 写法
workdir: ~/work/repo
model: deepseek-flash
enabled: true
---
检查昨天的 CI 结果，汇总失败用例写到 reports/daily.md。
```

```bash
mizar -taskbook-add daily-report   # 注册进系统调度器（crontab / schtasks）
mizar -tasks                       # 看列表与最近运行
mizar -taskbook-show daily-report  # 看某次运行的输出
```

---

## 8. 排障：配置改了没生效

| 现象 | 原因 |
|---|---|
| 字段被忽略 | 字段名写错（JSON 解析宽容）→ 对照 §2 表；启动日志会打印 `Warnings` |
| 改了没用 | 没重启（除 `/config` 外都要重启） |
| 内置技能/插件改了不生效 | 释放按版本号判更新：内置文件头 `// @version`（SKILL.md 用 frontmatter `version:`）必须比现场新才会覆盖；`--no-assets` 时压根不释放 |
| MCP 不通 | `mizar -mcp "list"` 看 auth 状态 → `mizar -mcp "verify <name>"` |
| 网关不通 | `mizar -gw-probe` 三项逐条看（凭据/机器人/长连接） |
| 上下文不压缩 | `context_window` 是否配得过大；`-no-compact` 是否开了 |

---

## 9. TS 策略层与统一 hook 总线（用户现场自演化，`ts` 分支）

> **Go 守不变量与执行，TS 出策略与建议。** 修改 `.ts` 即热生效、**无需发版、无需重启**。
> 完整设计见仓库 `docs/ts-branch-capabilities.md` 与 `docs/adr-ts-policy-kernel.md`。

### 9.1 推荐方式：`hook_on` 统一 hook 总线（dsh 分层）

在 `~/.mizar/extensions/*.ts` 里注册 `hook_on(event, cb)`；`cb(ctxJSON)` 返回受控动作 JSON（单对象或数组），Go 侧 schema 校验后生效。`ctxJSON` 含 `step` / `tool` / `args` / `est_tokens` 等元信息，并注入实时只读 `metrics`（`samples` / `avg_hit_rate` / `min_hit_rate` / `compact_fails` / `avg_echo_ratio`）。

```ts
export function tool_hookbus_ping(): string { return "ok"; } // 至少一个导出，插件加载器才收录该文件

hook_on("LLMRequest", (ctxJSON: string): string => {
  const ctx = JSON.parse(ctxJSON);
  if ((ctx.metrics?.samples || 0) >= 20 && (ctx.metrics?.avg_hit_rate || 0) >= 0.92) {
    return JSON.stringify([{ op: "volatile.append", text: "STABLE_CACHE_HINT" }]);
  }
  return "{}";
});
```

**受控动作白名单**（未知动作硬拒绝，单事件 ≤16 动作、文本 ≤2000 字符）：

| `op` | 能力 | 不变量 |
|---|---|---|
| `volatile.append` / `delegation.hint` | 追加 volatile 文本 | 只失效本轮 turn，不动 system/历史前缀 |
| `volatile.limit` | 限制 volatile 长度 | ≤100000 |
| `tool.decision` | `allow` / `deny` 工具 | 走 tool_call 配对结果逻辑 |
| `tool.rewrite` | 改写 `tool` / `args` | 改写后仍过权限门禁 |
| `compaction.keep` | 压缩保留 token 收紧 | 只收紧不放大，单次生效并复原 |
| `delegation.limit` | 子代理步数/超时收紧 | 只收紧不放大，单次消费 |
| `state.set` | 持久化 KV（空值删键） | key≤256 / value≤4096 |
| `metrics.query` | 只读遥测查询 | 无副作用 |

事件名：`LLMRequest` / `CompactionBefore` / `ToolCall` / `ToolResult` / `StepEnd` / `RunEnd` 等（大小写/连字符/下划线归一）。

### 9.2 兼容方式：`~/.mizar/policies/*.ts` 四决策点

| 挂载点 | 导出函数 | 返回决策 JSON |
|---|---|---|
| LLMRequest | `policy_llm_request` | `volatile_extra` / `max_volatile_chars` |
| CompactionBefore | `policy_compaction_before` | `keep_recent_tokens`（只收紧） |
| ToolCallDecision | `policy_tool_decision` | `decision` / `reason` / `tool` / `args` |
| PreDelegation | `policy_pre_delegation` | `delegation_hint` / `max_subagent_steps` / `timeout_subagent_secs` |

只读宿主子集：`count_tokens` / `time_unix` / `log` / `metrics_query` / `policy_state_get` / `policy_state_set`（**不含** `fs_write` / `shell_exec` / `http_*`）。

### 9.3 `/policy` 命令族与自演化闭环

| 命令 | 作用 |
|---|---|
| `/policy` | 列出生效策略、导出函数与版本 |
| `/policy reload` | 内容 sha256 热重载（异常保留上一版） |
| `/policy metrics` | 最近 200 条遥测汇总（平均/最低命中率、压缩失败数、摘要复述均值） |
| `/policy eval <候选.ts>` | 影子评估，**只评估不生效** |
| `/policy promote <候选.ts> [目标名]` | 达标才落盘为正式策略（旧版备份 `.bak`）并热重载；未达标拒绝 |
| `/policy rollback <名>` | 用 `.bak` 回滚并重载 |
| `/policy path` | 打印策略目录 |

闭环：改 TS → `/policy eval` 回放（命中率跌幅 ≤1%、volatile 无剧烈抖动）→ `/policy promote` 达标生效 → 异常 `/policy rollback`。遥测落盘 `~/.mizar/logs/policy-telemetry.jsonl`，策略状态持久化到 `~/.mizar/policies/state.json`。

---

## 10. A2A（局域网 P2P 伙伴通道）配置与配对

内置插件 `extensions/a2a.ts`（**默认禁用**，需 `/plugins enable a2a` 或首次写入时启用）：
UDP 7801（组播 `239.255.42.99` + 广播 + 静态 peers 单播）上做无中心 P2P，按 `name` 收发消息。

### 配置文件：`a2a.json`（每个 profile 一份）

| 字段 | 说明 |
|---|---|
| `name` | 本机在集群里的名字（**默认 = profile 名**：default/dev/jragent/jtt/novel） |
| `role` | 角色说明（dev / jragent …，只作文档用） |
| `port` / `group` | 默认 `7801` / `239.255.42.99`。**同机多 profile 必须改不同 port**，否则单播回包打不准 |
| `priv` / `pub` | Ed25519 身份密钥（**首次启动自动生成**）。`priv` 只留本机、**绝不外传**；`pub` 随名片广播 |
| `trusted` | 已人工确认的伙伴公钥 `{名字: {pub, since, ip, mac, last}}` |
| `pending_trust` | 待确认的首次配对 `{名字: {pub, first, last, count, ip, mac, keychange}}`（上限 30） |
| `blocklist` | 黑名单条目（名字 / instance id / ip / mac，任一命中即丢弃整包） |
| `mode` | `manual`（默认，只进 inbox 提示）／`auto`（收到就喂 AI） |
| `auto_from` | `mode=auto` 的白名单（只有名单内的 `from` 才自动喂 AI；空 = 不限） |
| `input_mode` | auto 的投递方式：`steer`（插话，默认）／`queue`（排队） |
| `idle_show` | manual + 空闲时用 `ui_say` 直接显示消息全文（默认 on） |
| `peers` | 静态对端地址（跨网段必需，组播出不去），如 `10.1.11.194:7801` |
| `relay` / `relay_maxhops` | 是否当跳板转发别人的包（默认 on，2 跳） |
| `secret` | **老式共享密钥**，只在对方是「无 pub 的老节点」时降级用；建议全集群升级后 `/a2a secret off` |
| `inbox` | 收到的消息（最多 200 条，含 `read` / `unverified` / `trust` / `fromIP`） |

### 首次配对流程（**这一步不做，消息只会降级、永不自动执行**）

1. **两边都配好**：各机 `a2a.json` 有 `name` + 已启用插件（首次启动会自动生成 `priv`/`pub`）。
2. **互发一包**：任一方 `/a2a discover`（或正常发一条 `a2a_send`）→ 对端收到后
   在 `pending_trust` 里记下「名字 + 公钥 + 来源 IP」，并推一条「🆕 A2A 首次配对待确认」。
3. **人工确认**：在对端执行 `/a2a trust`（看清单：本机公钥 / 已信任 / 待确认）
   → 核对名字与公钥（可让对方 `/a2a status` 报自己的公钥）→ `/a2a trust accept <名字>`
   （批量：`/a2a trust accept all`）。
4. **双向都要确认**：A 信任 B ≠ B 信任 A，两边各自做一次。
5. 之后 `mode=auto` 才会真正自动投喂 AI；未确认前**一定**只降级到 inbox。

> ⚠ 为什么不自动信任（纯 TOFU）：公钥随名片广播，谁都能自称「dev」并带上自己的公钥 ——
> 自动信任就是「先到先得」，冒名者抢先发一包就把名字占了。所以确认动作必须由人来做。

### 常用命令

`/a2a`（状态）｜`/a2a peers`（带 `✔已信任` / `⏳待确认` 标记）｜`/a2a trust [accept <名字|all>|remove <名字>|show <名字>|reset yes]`｜
`/a2a inbox [all]`｜`/a2a read <序号|id>`｜`/a2a accept <序号|id>`（把 inbox 那条当用户输入交给 AI）｜
`/a2a block add|del|clear <条目>`｜`/a2a mode manual|auto`｜`/a2a input steer|queue`｜
`/a2a autofrom <名字...|all>`｜`/a2a secret <值|off>`｜`/a2a discover`｜`/a2a peer add <ip:port>`｜
`/a2a idleshow on|off`｜`/a2a heartbeat <秒|off>`｜`/a2a relay on|off`｜`/a2a clear`。

### 改完什么时候生效

| 改动 | 生效方式 |
|---|---|
| `a2a.json` 里的 name/port/mode/trusted/blocklist… | **重启 mizar**（插件启动时读一次，之后走内存缓存） |
| `extensions/a2a.ts` | 热重载（写入即生效；用 bash 改则调 `reload_plugins`） |
| `mode` / `autofrom` / `trust` / `block` | 聊天里 `/a2a …` 立刻生效（并落盘） |

### 同机多 profile 的两个坑

1. **端口必须分开**（default 7801 / dev 7802 / jragent 7803 / jtt 7804 / novel 7805）：
   多个进程都绑 7801 时，单播回包只会打到其中一个 socket（组播因 SO_REUSEADDR 会复制给全部，
   所以症状是「半通」——有人收到有人没收到）。
2. **同 profile 多进程共用一份 `a2a.json`**：`-serve` 与 `-gateway` 都用 default 身份时，
   两个进程各自持有同一对密钥、互相会看到「自己的包」。插件已显式忽略「同名 + 同公钥」的包，
   但**并发写同一个 a2a.json 仍有风险** —— 生产上建议同 profile 只让一个进程开 a2a
   （或给 `-serve` 用单独的 profile）。

### 安全要点（别踩）

- `mode=auto` = 收到消息直接喂 AI 输入；**必须配合 `trusted`（公钥确认）+ `auto_from` 白名单**。
  单独开 auto 等于「谁都能驱动你的 Agent」。
- `permission_mode=auto`（出厂默认）下 AI 能直接执行命令 —— auto 模式的入口务必只留给内网可信伙伴。
- 未确认身份的消息一律降级（进 inbox 标 `[待确认配对]`/`[老节点]`/`[签名无效]`），**不投 AI**；
  要人工 `/a2a accept <序号>` 才会交给 AI。
- 通知与写入都限速（同 key 10 分钟 1 条通知、60s 6 条全局、收包每秒 300 包上限、pending 30 条、
  peers 200 条）—— UDP 是无认证入站面，不限速就能被用来刷屏/打满磁盘。
