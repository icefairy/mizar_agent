<p align="center">
  <img src="docs/banner.svg" alt="Mizar 开阳 —— 北斗第六星 · 双星系统" width="100%">
</p>

# Mizar (开阳)

> 北斗第六星 · 双星系统 —— 主星与辅星，互为陪伴，缺一不可

**当前版本：`v1.0.9`**

[![Version](https://img.shields.io/badge/version-v1.0.9-blue.svg)](#版本号从哪来)
[![License](https://img.shields.io/badge/License-AGPL%20v3-blue.svg)](LICENSE)

**开阳 (Mizar)** 是一个极简、零依赖、单文件、可自举的 AI Agent 框架。

- **核心**：单个静态 Go 二进制（**默认内嵌 TinyCC 编译器**，仅 +0.8MB，开箱即可现场编译 C；可选内嵌 Zig 工具链，不嵌约 71MB、内嵌约 120~170MB，GitHub Release 提供预编译包；无运行时依赖，无需 npm / Python / Docker）
- **插件**：TypeScript / JavaScript 文件 —— 内嵌 esbuild 编译 TS，JS 免编译直跑 goja，支持热重载
- **技能**：纯文本 SKILL.md 文件（兼容 Anthropic/Hermes 第三方技能生态）
- **工具**：MCP 协议 —— 接入任意语言实现的 MCP 服务器
- **可自举**：Agent 自行编写插件并扩展自身能力

**适用场景**：内网 / 离线 / 私有化部署 —— 拷一个文件到目标机器即可运行，零依赖、零 npm、零外网。

```
安装  = 下载一个文件
插件  = 一个 .ts/.js 文件
技能  = 一个 .md 文件
工具  = 一个 MCP 服务器
```

---

## 为什么是"开阳"

<p align="center">
  <img src="docs/logo.svg" alt="Mizar 开阳 logo" width="140">
</p>

北斗七星：天枢、天璇、天玑、天权、**开阳**、玉衡、瑶光。开阳是肉眼可见的分光双星，伴星名为"辅"（Alcor），古人以能否辨出辅星测试视力。这个双星结构恰是本项目的灵魂：

| 星 | 角色 | 项目对应 |
|---|---|---|
| 开阳（主星） | Agent 本体 | Go 核心二进制 |
| 辅（伴星） | 扩展能力 | TS 插件 / SKILL.md 技能 / MCP 工具 |

主星负责运转，辅星负责扩展；主星定义了辅星的接口，辅星让主星不断变强——这正是"自举"的星象学表达。

> 🎧 项目介绍语音版：[docs/mizar-intro.ogg](docs/mizar-intro.ogg)（TTS 合成，约 20 秒）

姊妹项目 [璇玑 (Xuanji)](https://github.com/icefairy/xuanji) 取北斗一二星（枢纽之意），负责 AI 网关汇聚与路由；Mizar 取北斗第六星（辅星相伴之意），负责 Agent 本体与自举扩展。一枢纽，一自举，同源同构。

---

## 核心特性

### 1. 交互式 TUI
基于 tview 构建的终端界面：鼠标滚轮滚动与拖选即复制、状态栏（项目/git/会话/模型/上下文/缓存命中）、多行输入与 Tab 补全、流式输出、翻页快捷键、聊天区翻页与等待期间消息排队/打断（steer）。

- **本地 bash 直执行**：`!` 开头的输入直接在本地执行（不经模型），输出只展示、**不进对话历史**（与斜杠命令同口径）
- **跨平台自适应**：自动探测 shell 与能力（Android / Termux / root / 精简容器亦可用），`/shell` 查看与切换；`/mouse` 控制鼠标上报

### 2. 内置工具（30+ 个）
基础工具 `bash` / `grep` / `find` / `read` / `write` / `edit` / `ls` / `skill_manage`，以及：

| 工具 | 作用 |
|---|---|
| `todo` | 会话待办清单，支持 `blocked_by` 依赖，随会话持久化（`/todos`） |
| `ask_user_question` | 向用户提问并等待回答（TUI 编号选项 / WebUI 弹窗） |
| `delegate_task` | 子代理并行委派，支持角色隔离、进度推送与独立工作目录 |
| `skill` / `skill_search` | 按名加载技能全文 / 按关键词检索技能 |
| `job_list` / `job_output` / `job_kill` | 后台任务管理 |
| `memory` | 结构化长期记忆读写（四分类，写后立即注入系统提示） |
| `worktree_create` / `worktree_leave` / `worktree_list` | git worktree 隔离 |
| `tool_search` | 延迟工具加载（BM25 检索，按需加载 schema） |
| `session_search` | 跨历史会话全文检索（SQLite FTS5 增量索引） |
| `open_url` | 用默认浏览器打开 OAuth/登录 URL，交给用户本人授权 |
| `mcp_call` / `mcp_tools` | 直连已配置的 MCP server，无需 per-server 插件 |

其它：大文件有界分段读取、PDF/DOCX/XLSX 解析、图片读取（多模态网关，`image_read`）、原生 OpenAI function calling。

### 3. 宿主函数（Host Functions）
通过 Go 暴露给插件使用的内置能力：文件系统（`fs_read_range`）、数据库（`db_query` / `db_exec_batch`，SQLite/MySQL/PostgreSQL）、网络（TCP/FTP/WebSocket/**UDP 组播 `udp_listen`/`udp_send`**/`lan_scan`/`lan_ips`）、HTTP（`http_request`）、浏览器（CDP 直连客户机已有的 Chrome/Chromium/Edge/Brave，不下载内核）、中文分词、纯函数（time/uuid/base64/sha256/path/url/**Ed25519 `ed25519_keygen`/`ed25519_sign`/`ed25519_verify`**）、`count_tokens`、`mcp_call`、`ai_input`/`ui_say`/`is_busy`/`notify_user`/`status_bar`（前端交互扇出）。

Mizar 也可作为 MCP 服务端：`--serve --token` 后 `POST /mcp` 把工具暴露给 Claude/CodeBuddy/Cursor 等客户端（见 [`docs/mcp-server.md`](docs/mcp-server.md)）。

### 4. 插件系统
- **热重载**：修改 `.ts` / `.js` 后自动生效；支持 `plugin_init` / `plugin_cleanup` 生命周期钩子与 LSP Provider 扩展
- **统一入口 `/plugins`**：列出、启停、重载、查看导出工具与命令；禁用状态持久化
- **内置资产自动释放**：内置插件与技能随二进制 `go:embed`，启动时按**版本号**同步（文件头 `// @version` 比现场新才覆盖，覆盖前备份 `.bak`；策略模板只补缺不覆盖；`--no-assets` 可关闭）

| 插件 | 工具 | 作用 |
|---|---|---|
| `browser_use.ts` | `browser_use` | 真实浏览器自动化（零依赖 CDP） |
| `db.ts` | `db_query` 等 | PostgreSQL / MySQL / SQLite |
| `image_vision.ts` | `image_describe` | 多模态图片识别 |
| `memory.ts` / `memory_hmem.ts` | `mem_*` | 长期记忆（二选一，见下） |
| `skill_market.ts` | `market_skill_*` + `/market` | 云技能市场（SkillHub，免鉴权） |
| `time_context.ts` | — + `/time_context` | 时间感知（默认禁用） |
| `a2a.ts` | `a2a_send` / `a2a_inbox` / `a2a_read` / `a2a_peers` / `a2a_discover` / `a2a_status` / `a2a_relay` + `/a2a` | 局域网 P2P 智能体协作（**默认禁用**，见 §6.7） |

导出 `prompt_<name>()` 的插件可向 volatile 层注入动态上下文片段（详见 `docs/architecture.md` 10.5）。

#### 4.1 记忆后端（本地 SQLite / HMEM 服务端，二选一）

| 插件 | 后端 | 特点 | 默认 |
|---|---|---|---|
| `memory.ts` | 本地 SQLite | 零外部服务，开箱即用；中文 bigram 分词检索 | ✅ 启用 |
| `memory_hmem.ts` | [HMEM Server](https://github.com/icefairy/hmem_hermes_agent) | 向量+关键词混合检索、反思引擎、知识图谱，多 agent 共用记忆 | ⛔ 禁用 |

```bash
/disable_plugin memory.ts
/enable_plugin memory_hmem.ts
```

HMEM 连接配置：环境变量 `MIZAR_HMEM_API_URL` / `MIZAR_HMEM_API_KEY` / `MIZAR_HMEM_NAMESPACE`，或 `/mem config set apiUrl <实际服务地址>`（插件默认 `http://localhost:8000` 仅作占位，请按你的 HMEM 实例填写，如真机 8091）。

### 5. 技能系统
SKILL.md 纯文本技能，支持索引注入（缓存友好）、分类目录、使用统计与 `skill_manage` 自动沉淀。

- **注入策略 `skill_inject_mode`**：`index`（默认，系统提示只放索引，正文按需 `read`/`skill` 加载）| `full`（全量注入，适合技能 <5 个）
- **分类目录**：`~/.mizar/skills/<category>/<name>/SKILL.md`，分类取父目录名；创建时传 `category`，读写支持简写
- **内置技能 `mizar-config`**：`~/.mizar/` 配置地图与字段表、命令行开关、斜杠命令、环境变量与迁移配方，随启动释放。功能有较大变动时需同步更新该技能，`skill_config_drift_test.go` 会校验字段一致性

### 6. Server 模式（持久运行 + 多种接入方式）
```bash
./mizar --serve --addr :3003 --token your-token \
  --base-url http://127.0.0.1:3002/v1 --model deepseek-flash
```
> 首次 `-serve` 自动生成 Web UI 登录密码并打印在启动横幅里，同时写入 `~/.mizar/config.json` 的 `web.password`。

| 接入方式 | 端点 | 用法 |
|---|---|---|
| OpenAI 兼容 | `POST /v1/chat/completions` | 任意 OpenAI SDK 改 `base_url` |
| JSON-RPC 2.0 | `POST /rpc` | `agent.run` / `agent.steer` / `agent.abort` / `tools.list` / `system.ping` |
| 插件 REST | `GET/POST /ext/<name>` | 插件导出的 `rpc_<name>`（Bearer） |
| WebSocket | `GET /ws` | 实时事件流 + 中途快速纠正 |
| Web UI | `GET /web/` | 多会话 / 模型切换 / 流式输出 / 工作空间管理 |
| 路由清单 | `GET /admin/routes` | 机器可读端点总表 |

> 📖 完整 API 文档：[`docs/api.md`](docs/api.md) ｜ 机器可读 schema：[`docs/openapi.json`](docs/openapi.json)（`mizar -gen-openapi`）
> 自定义前端：`mizar -webui-out -` 释放到 `~/.mizar/webui/`，外部目录优先于内嵌版本。

运行期动态开关服务：`curl -X POST localhost:3003/admin/switch -d '{"service":"ws","enabled":false}' -H "Authorization: Bearer your-token"`

### 6.5 IM 网关模式（在飞书里驱动 Agent）
```bash
mizar -gw-scan     # 扫码建应用 + 自动落盘凭据 + 自检
mizar -gateway     # 起网关，在飞书里给机器人发消息
mizar -gw-probe    # 自检：凭据 / 机器人身份 / 长连接
```
飞书长连接（WSS），无需公网回调与验签解密；会话与 CLI 同历史，支持运行中实时纠正、`/status` `/stop` `/new` `/id` `/help` 与白名单准入。详见 [`docs/im-gateway.md`](docs/im-gateway.md)。

⚠️ 不要和其它机器人框架共用同一个 `app_id`（消息会被随机抢走）。

### 6.6 Windows 原生窗口外壳（`-mode gui`，Windows 默认模式）
```bash
mizar                    # Windows 双击 exe 即此模式：本地 Web UI + 原生窗口
mizar -mode gui -addr :3003
mizar -mode serve        # 想用浏览器打开时指定
```
窗口用系统自带的 Edge **WebView2** 承载同一套 Web UI（标题「开阳 Mizar」、1280×860、数据目录 `~/.mizar/webview2`），**免登**（加载一次性 `/web/login-ticket` 链接）；关闭窗口即优雅关闭服务并退出，控制台黑框在窗口开起来后自动隐藏。

- **Windows 未配置 `-mode` / `run_mode` 时默认就是 `gui`**（其它平台仍默认 `interactive` 终端）
- 别名：`desktop` / `window` / `app`；也可以用 `~/.mizar/config.json` 的 `"run_mode": "gui"` 显式固定
- **回退**：目标机没装 WebView2 Runtime（Win7 / 精简系统）时自动退回默认浏览器打开，并打印地址
- 原生外壳只 Windows 有；其它平台 `-mode gui` 提示后同样回退浏览器
- 纯 Go 实现（`github.com/jchv/go-webview2`，内嵌 `WebView2Loader.dll`），**不需要 cgo**，交叉编译链不变
- **exe 图标 + 清单**：由 `docs/logo.svg` 生成的 `docs/logo.ico` 与 `cmd/mizar/mizar.exe.manifest` 一起编进 `cmd/mizar/rsrc_windows_amd64.syso`（窗口/任务栏/资源管理器都显示 logo，DPI 感知 PerMonitorV2）；换图标跑 `make icon`

### 6.7 A2A 局域网协作（让几个 Agent 互相说话，**默认禁用**）

UDP 组播（`239.255.42.99:7801`）+ 广播 + 静态 peer 单播，做**无中心** P2P：
一个 AI 喊一嗓子，同网段的另一个 AI 听见了接着干。不用 Redis / 不用中心服务 / 不需要外网。
每个节点一份状态文件 `~/.mizar/a2a.json`（profile 隔离时在 `profiles/<名>/a2a.json`）。

```bash
/plugins enable a2a        # 默认禁用：要开 UDP 组播口，先手动打开
/a2a discover              # 广播一轮 hello，同网段节点会回话
/a2a peers                 # 谁在线（● 在线 / ○ 离线 + 信任状态）
/a2a trust                 # 本机公钥 + 已信任伙伴 + 待确认的首次配对
/a2a trust accept dev      # 人工确认对方公钥（不确认它的消息永远进不了 AI）
/a2a mode auto             # 收到消息直接喂 AI 输入（需 trusted + autofrom 配合）
/a2a send dev 接口好了没？ # 也可以直接说人话：「问一下 dev 接口好了没」→ AI 自己调 a2a_send
/a2a accept 3              # 把 inbox 第 3 条当用户输入交给 AI 执行（免复制粘贴）
```

**身份与安全**（v1.5.0 → v1.9.0 逐版加固，因为这是**无认证入站面**）：

| 机制 | 作用 |
|---|---|
| **Ed25519 签名 + 首次配对人工确认** | 每节点一对密钥（首启自动生成，私钥只留本机、公钥随名片广播）。验签四态 `trusted / pending / legacy / bad`，**只有 `trusted` 才能 `mode=auto` 自动投喂 AI**；未确认只进 `pending_trust` + 通知你确认（杜绝「先到先得」冒名）。IP 变了只记录不撤信任，公钥变了才重新待确认 |
| **验签失败降级** | 未验签的 `msg` 仍进 inbox 但标 `unverified`，**永不自动投喂 AI**（要 `/a2a accept`）；`hello/beat` 未验签直接丢；未验签一律不转发 |
| **黑名单** `/a2a block` | 按**名字 / instance id / IP（支持 `192.168.1.*`）/ MAC**（查本机 ARP 表）任一命中即整包丢弃，连 inbox 都不进 |
| **防刷屏 / 防 DoS** | 通知频控（同人 10 分钟 1 条 · 全局 60s 6 条）、收包每秒 300 包上限、`pending_trust` 30 / `peers` 200 上限、hello 回话限速（防放大）、`saveState` 合并写盘 |
| **`auto_from` 白名单** | `mode=auto` 时只有名单内的伙伴才自动投喂，其余只进 inbox |

其它：`/a2a relay`（双网卡节点自动当跨网段跳板，默认开，最多 2 跳）、`/a2a peer add <ip:port>`（跨网段静态地址）、
`/a2a input steer|queue`（插话 / 排队）、`/a2a project`（项目分组，`#项目id` 群发）、`/a2a idleshow on|off`（空闲时用 `ui_say` 直接显示消息全文）。

> 完整操作手册见 [`docs/zhihu-a2a.md`](docs/zhihu-a2a.md)（A2A 专题知乎稿，含下载→配模型→启插件→扫描→配对→一句话驱动→三个落地案例），
> 配置字段表与配对流程见技能 `mizar-config` §10，模型侧用法见技能 `a2a`。

### 7. 会话记忆
- 按工作目录自动恢复/创建会话（path-scoped），JSONL 持久化，每条消息带毫秒时间戳
- 退出时记账到 `~/.mizar/sessions/last-session.json`，`mizar -c` 续接全局最后一次会话
- **时间感知**：会话消息自带毫秒时间戳；默认由上游璇玑网关（`InjectTimeLine`）注入当前时间与隔天续接提示（客户端为保护前缀缓存不再逐轮注入）。另有可选内置插件 `time_context.ts`（默认禁用，`/plugins enable time_context` 开启）定期往 volatile 层注入时间
- **会话压缩与自愈**：接近窗口上限时自动压缩为结构化摘要并落盘（原始对话不丢）；上下文超限时按模型专属窗口逐级强制压缩 → 硬截断 → 递进裁剪，结果落盘。压缩的**开始 / 成功 / 退避**提示以内联系统消息落进对话流（不靠一闪而过的 toast），连续失败三次退避并提示手动 `/compact`
- **直连对话 `/chat`**：零注入（无 system/工具/技能/历史）直接问模型，纯旁路
- **本地命令 `!`**：输入以 `!` 开头直接执行 shell 命令，输出只展示、不进对话历史（模型要看命令结果由它自己调 bash 工具）
- **WebUI 交互**：`/stop` 一键停止并清空残留纠正；等待期间发的消息显示在待处理栏；`ask_user_question` 弹窗作答（无超时、断线恢复）
- **鼠标与 shell**：TUI 默认开启鼠标上报，`/mouse` 控制；`/shell` 查看/切换执行器并展示能力矩阵

### 8. 其它能力
- **LSP**：客户端（gopls/tsserver 等，`lsp_diagnostics` / `lsp_definition` / `lsp_references` / `lsp_completion`）+ 服务器（`--lsp-server`）
- **仓库地图 `repo_map` / `/repomap`**（符号级，可带 query）：
  - 不带 `query` = 结构视图（一句话简介 + 顶层目录统计 + 清单/入口文件）；带 `query` = **符号级相关度地图**
    （`路径 + L起-止 + 签名`，词法 IDF 打分、测试文件 ×0.25 降权、按 **token 预算**截断，默认 1500）
  - 符号抽取：Go 走 stdlib `go/parser`（func/method/type/const/var + 行号区间 + 签名），TS/JS/Python 走逐行正则；**不引 tree-sitter**
  - 符号缓存 `~/.mizar/cache/repomap/<sha1>.json`，按**文件 size+mtime** 失效，只重算变更文件
  - 进入新项目 / `/cd` 时自动生成的**仓库地图摘要**（≤800 字符）注入 **volatile 层**（不动 system 前缀，保缓存）
- **网络层**：TCP 服务端/客户端、FTP 客户端、WebSocket 客户端，带 panic 隔离与超时
- **循环卫生守卫（Loop Guard）**：重复工具调用渐进提醒，避免死循环
- **计划模式 `/plan` / 拷问模式 `/grill`**：先出方案再动手 / 动手前把需求问清楚
- **会话目标 / 定时提醒**：`get_goal`/`create_goal`/`update_goal` + `/goal`；`schedule_create`/`list`/`delete`（after/at/every）
- **结构化长期记忆（C-7）**：`~/.mizar/memory/MEMORY.md` 四分类（user/feedback/project/reference）事实清单，每会话自动注入，写入即生效（`/memory`）
- **git worktree 隔离（C-8）**：`worktree_create`/`leave`/`list`，配合 `delegate_task.working_dir` 真正锚定子代理的工具路径
- **延迟工具加载（C-9）**：`tool_inject_mode=index`（默认），核心工具直注、其余按名称/关键词由 `tool_search` 加载
- **`mizar -tool`**：命令行单次调用内置工具，可写进 bash 循环批量执行，stdout 只有结果本身
- **项目信任（P-5）**：首次进入含项目级 `AGENTS.md` 等资源的目录询问一次，`/trust` 管理
- **会话导出 HTML（P-6）**：`mizar -export` / `/export` 生成单文件自包含 HTML
- **图片读取（P-7）**：`image_read: true` 时 `read` 遇图片转为视觉附件
- **学习闭环（H-7）**：`/learn graph` 技能图谱、`/learn reflect` 反思洞察
- **后台项目技能沉淀**：聊过的项目自动总结为 `project-<目录名>` 技能，增量更新不覆盖手写内容
- **上下文窗口按模型取值**：优先级 **模型专属 `model_context_windows[model]` → 供应商覆盖 `providers[].context_window` → 全局 `context_window` → 默认 128000**；切换模型（`/model` / `/provider use` / WebUI 设置）时自动重算并 `TuneForWindow`（双向自适应 reserve / keep，大窗口放大保留段养长前缀缓存）。`/web/api/status` 返回 `context.window` / `context.window_source`（状态栏「上下文%」悬停可见），供应商窗口与全局打架时保存设置会弹告警
- **网关工具调用摘要**：`gateway.json` 的 `session.tool_notice`（**默认开**）——每次工具调用发一行 `🔧 工具 · 参数摘录(80字)`，失败 `✗ 工具 · 参数 → 错误摘要`；`/toolnotice on|off` 随时切
- **自动更新**：启动时异步查 GitHub + Gitee 的最新 Release，有新版推一条轻提示；`/update` 按平台下载并替换二进制（详见「构建与发布」）

---

## 快速开始

```bash
# 内网服务器，无外网、无 Node、无 Python
curl -O http://192.168.1.10:8080/mizar-linux-amd64   # 或 scp 一个文件
chmod +x mizar
./mizar

# 启动后常用命令
  # /provider add <名> <url> [key] [model]  收藏供应商；/provider use <名> 切换
  # /model <name>                   切换模型（自动列出可用模型）
  # /think <level>                  思考等级（auto/off/low/medium/high/xhigh/max/cycle）
  # /config                         查看配置（max_steps / context_window / user_agent）
  # /mcp list|add|scan|import|test|reload    MCP server 管理
  # /templates / /template           prompt 模板列表与展开
  # /grill / /plan                  拷问模式 / 计划模式
  # /permission                     权限门禁（auto|default|acceptEdits|plan）
  # /subagents                      查看子代理状态
  # /compact                        立即压缩上下文
  # /chat <内容>                     零注入直连对话
  # !ls -la                         本地 bash 直执行
  # /checkupdate                    检查新版本（只提醒，不自动更新）
  # /zig [init|path|new-mcp]        内嵌 Zig 工具链（full 版；base 版会提示改用内嵌 tcc）
  # /plugins enable a2a            开启局域网智能体协作（默认禁用；先 /a2a discover 扫、/a2a trust accept 配对）
  # /repomap [query]               符号级仓库地图（带 query 按相关度给「路径+行号+签名」）

# 也可用命令行 flag 一次性指定（默认 Chat Completions；-api-mode responses 走 Responses API）
./mizar -base-url http://127.0.0.1:3002/v1 -api-key sk-xxxx -model deepseek-flash
```

```bash
# Agent 自举：让它写一个插件
./mizar "写一个插件：每天 9 点检查磁盘占用，超过 80% 发飞书告警"
ls extensions/
#   disk_watch.ts
```

### WebSocket 快速纠正示例
```python
import websocket, json
ws = websocket.create_connection("ws://localhost:3003/ws",
    header=["Authorization: Bearer your-token"])
ws.send(json.dumps({"jsonrpc":"2.0","id":"r1","method":"agent.run","params":{"task":"..."}}))
# 发现输出不对 →
ws.send(json.dumps({"jsonrpc":"2.0","id":"s1","method":"agent.steer",
    "params":{"message":"方向错了，改成..."}}))
```

---

## 项目结构

```
mizar/
├── cmd/mizar/              # 入口
├── internal/
│   ├── agent/              # Agent 循环（任务规划/工具调用/错误修复/压缩自愈）
│   ├── assets/             # go:embed 内置插件与技能（首次运行自动释放）
│   ├── builtins/           # 内置工具实现
│   ├── config/             # 配置加载（~/.mizar/config.json）
│   ├── context/            # 上下文估算与裁剪
│   ├── diag/               # 诊断日志
│   ├── engine/             # goja JS 引擎 + esbuild 编译管线 + 宿主桥
│   ├── jobs/               # 后台任务管理
│   ├── lifecycle/          # 生命周期钩子
│   ├── exporter/           # 会话导出 HTML
│   ├── llm/                # LLM 客户端（OpenAI 兼容协议）
│   ├── lsp/                # LSP 客户端 + 服务器
│   ├── learninggraph/      # 技能图谱
│   ├── memory/             # 结构化长期记忆（四分类 MEMORY.md）
│   ├── mcp/                # MCP 客户端（stdio/HTTP）
│   ├── plugins/            # 插件加载器
│   ├── prompts/            # Prompt 模板
│   ├── reflect/            # 反思引擎
│   ├── repo/               # 仓库地图
│   ├── schedule/           # 定时提醒
│   ├── server/             # HTTP/RPC/WebSocket 服务器
│   ├── session/            # 会话管理（JSONL + 压缩记录）
│   ├── sessionsearch/      # 会话全文搜索（FTS5）
│   ├── skills/             # SKILL.md 加载器
│   ├── trust/              # 项目信任
│   ├── worktree/           # git worktree 隔离
│   ├── tccboot/            # 内嵌 TinyCC（轻量版现场编译器，~800KB）
│   └── zigboot/            # 内嵌 Zig 工具链（full 版）
├── extensions/             # 插件目录
├── skills/                 # 技能目录
├── scenarios/              # 验证场景（开发 70 / 运维 30）
├── docs/                   # 设计文档
└── go.mod
```

详细设计见 [docs/architecture.md](docs/architecture.md)。

---

## 版本号从哪来

**唯一真源**：`cmd/mizar/main.go` 的 `var version = "v1.0.9"`。改版本只改这一处，其余或自动派生、或需手改：

| 位置 | 如何获取 | 是否手改 |
|---|---|---|
| `mizar --version` / TUI 横幅 / WebUI | 二进制内置的 `version` | ❌ 自动 |
| `Makefile` 的 `VERSION`（发布包命名） | `sed` 从 `main.go` 解析 | ❌ 自动 |
| `/web/api/version`、`/web/api/me` | `server.cfg.Version` | ❌ 自动 |
| 本 README 顶部版本与徽章 | — | ✅ 需手改 |
| `index.html` 顶部版本号与快速开始下载链接 | — | ✅ 需手改 |
| `docs/changelog.md` 版本标题 | — | ✅ 需手改 |

> ⚠️ 发版四步：① 改 `main.go` ② `docs/changelog.md` 顶部新增版本段 ③ 同步本 README 顶部两行 ④ 同步 `index.html` 顶部版本号与下载链接。

### 发版：推一个 tag 就出包（GitHub Actions 自动编译）
```bash
git commit -am "chore: bump version to vX.Y.Z"
git push github main
git tag -a vX.Y.Z -m "vX.Y.Z: <一句话>"
git push github vX.Y.Z
```
`.github/workflows/release-assets.yml` 监听 `v*` tag，编译打包并上传 GitHub Release（**不再叠加 xz**，直接上传裸二进制：base 版 UPX 后 ~28MB，xz 再压收益有限还多一道解压）。每次 release 同时出两种口径的资产：

- **base 版**：不带 Zig（现场编译走内嵌 tcc）、**UPX 压缩过**，文件名带 `-upx` 后缀（如 `mizar-linux-amd64-upx`，~28MB）
- **full 版**：内嵌 Zig 工具链（可 `/zig init` 离线编译），文件名带 `-full` 后缀（如 `mizar-linux-amd64-full`）

> 老 release 上的同名资产仍带 `.xz`；`/update` 先找裸名、找不到会自动回退 `.xz` 并解压（老版 mizar 的 `/update` 只认 `.xz`，升级到新版即可）。

Win7 按需（`with_win7`）时同样两份。也可在 Actions 页面手动 `workflow_dispatch` 指定 tag 重跑。

**Gitee 制品（本地编译上传，Gitee CI/CD 收费）**：发完 GitHub Release 后，在本机出资产并用
`python3 tools/gitee_release_upload.py create vX.Y.Z --notes-file /tmp/notes.md` 上传到 Gitee Release
（凭据 `~/.mizar/gitee-token`，Gitee 是国内站直连、不走代理）。**Gitee 只传 base 版（`-upx` 裸二进制，3 平台各 ~28MB）**——
full 版 66~107MB 超过 Gitee 附件体积限制，不传，要 full 去 GitHub 下。

**自动更新**：`mizar` 启动时会异步查 GitHub + Gitee 的最新 Release，有新版会推一条轻提示；
`/update` 下载并替换当前二进制（优先 Gitee 直连，失败回退 GitHub；`/update full` 取 full 版）。
替换前会跑 `<新二进制> -version` 自检，Unix 上旧版本备份为 `<exe>.bak`。

---

## 构建与发布

```bash
make build      # 默认 strip，不嵌 Zig
make release    # strip + 多平台发布构建（默认不嵌 Zig；linux-amd64 + windows-amd64）
make release ZIG=1  # 同上，但每个平台内嵌自己那份 Zig 归档（GitHub Actions 出的就是这份）
make icon       # 重生成 Windows exe 图标 + DPI 清单（docs/logo.svg → logo.ico → rsrc .syso）
./mizar --help
```

> Win7 SP1 兼容版只在明确要求时构建：`make release-windows-win7`（或 `make release-windows-both`）。常规 `make release` 与 tag 触发的 GitHub Actions 都**不出** Win7 产物（Actions 手动 `workflow_dispatch` 勾 `with_win7` 才编）。

---

## 内嵌 TinyCC（轻量版的现场编译器）

内网目标机不一定自带编译器。**Mizar 默认内嵌 TinyCC（tcc）**——随二进制发布、随 bash 自动释放，
子进程里直接 `tcc foo.c -o foo` 即可现场编译 C（产物是独立可执行文件，**不涉及 cgo，不破坏单文件部署模型**）。

- **体积**：4 个平台归档共约 800KB（linux-amd64 174KB / linux-arm64 178KB / linux-arm 146KB / windows-amd64 308KB），全部入库在 `internal/tccboot/tccdist/`
- **零操作**：不需要 `/xxx init`——`bash` 工具每次执行前检查，未释放则自动解压到 `~/.cache/mizar/tcc/<平台>/` 并前置进 PATH（`MIZAR_TCC_CACHE` 可改缓存位置）
- **支持的平台**：linux-amd64 / linux-arm64 / linux-arm(armhf) / windows-amd64；Windows ARM64 官方未出 tcc，走 x64 模拟
- **归档来源**：Linux 取 Debian/Ubuntu 的 `tcc 0.9.27+git20200814` .deb（含 glibc `va_list` 补丁，0.9.27 原始发行版在 glibc 下编不过 `stdarg.h`）；Windows 取 savannah 官方 `tcc-0.9.27-win64-bin.zip`
- **为什么不用 Zig 替代**：Zig 归档 55~60MB/平台，full 版才内嵌；tcc 只有它 1/100，所以**默认（轻量）版就用 tcc 顶上 Zig 的位置**，需要 Zig（跨架构编译、Zig 语言）再下 full 版
- 源码：`internal/tccboot/tccboot.go`（`Release` 原子解压 / `Env` 注入 PATH / `Binary` 查路径）

---

## 内嵌 Zig 工具链（内网现场编译 C/Zig）

内网目标机不一定自带编译器。Mizar 可把官方 Zig 归档内嵌进二进制，`/zig init` 释放后即可现场编译 C/Zig（`zig cc` 也是 C 编译器），产物以独立进程运行——**不涉及 cgo，不破坏纯静态单文件部署模型**。

- **默认不带 Zig、base 版默认 UPX**：`make build` / `make release` 默认 `ZIG=0`（不内嵌，产物小 50MB+）且 `UPX=1`（base 版 `upx -1` 压到 ~28MB）；要带 Zig 传 `ZIG=1`（此时 `UPX` 自动为 0，可显式 `UPX=1` 覆盖）。**GitHub / Gitee Release 同时带两种口径**：base（`-upx` 后缀）与 full（`-full` 后缀，内嵌 Zig），按需用哪份下哪份
- **一包一架构**：`ZIG=1` 时用 `scripts/zigdist-select.sh <平台>` 重排 `internal/zigboot/zigdist/`，每个二进制只带自己那份归档
- **目标侧命令**：`/zig` 状态、`/zig init` 原子释放到 `~/.cache/mizar/zig/<平台>/`（`MIZAR_ZIG_CACHE` 可改，`-f` 强制）、`/zig path`、`/zig clean`、`/zig new-mcp ./myserver` 生成 MCP server 骨架
- **发版侧命令**：`make zig-fetch` / `make zig-embed` / `make zig-clean`，或 `scripts/fetch-zig.sh --arch x86_64-linux|aarch64-linux|x86_64-windows`（32 路并发分片下载）
- **Windows 产物**：Win8.1/10/11（`mizar-windows-amd64.exe`，官方 SDK）是常规发布产物；Win7 SP1 兼容版（`mizar-win7.exe`，go-win7 补丁 SDK）业务代码一致、仅编译器不同，**按需构建**（`make release-windows-win7`，或 Actions 手动跑时勾 `with_win7`），常规发版不带它；`-version` 与日志会显示构建标识

完整说明见 [docs/zig-plugin-forms.md](docs/zig-plugin-forms.md)。

---

## 与 Pi 的对比

参考 [Pi Agent](https://github.com/mariozechner/pi) 的设计理念，用 Go 重写以实现零依赖离线部署：

| 特性 | Pi | Mizar |
|---|---|---|
| 核心语言 | TypeScript (Node.js) | Go |
| 运行时依赖 | npm + node_modules | 零依赖 |
| 插件格式 | TS 扩展 | TS / JS（goja + esbuild） |
| 技能格式 | SKILL.md | SKILL.md（兼容） |
| 离线部署 | ❌ | ✅ |
| 会话记忆 | 全局 JSONL | Path-Scoped JSONL |
| LSP | 内置 | 客户端 + 服务器双模式 |
| 循环卫生 | — | RepeatGuard（渐进提醒） |
| 后台任务 / todo / 计划模式 / 目标 / 定时提醒 | 部分 | ✅ 全部支持 |
| 多智能体局域网协作（A2A） | — | ✅ UDP 无中心 P2P + Ed25519 配对信任（默认禁用，§6.7） |

完整对比见 [docs/pi-comparison.md](docs/pi-comparison.md)。

## 与 Hermes Agent 的对比

[Hermes Agent](https://github.com/NousResearch/hermes-agent) 定位不同：云端常驻的多平台消息机器人 + 自进化研究代理（Python）。Mizar 主打「拷一个文件到内网就跑」。

| 维度 | Hermes | Mizar |
|---|---|---|
| 定位 | 云端常驻 / 多平台消息 / 研究代理 | 离线内网 CLI 编码 Agent |
| 部署 | Python + venv + node_modules（3.2G） | 静态 Go 二进制，零依赖 |
| 内嵌编译器 | — | ✅ TinyCC（base 版）/ Zig 工具链（full 版） |
| 插件 | Python + manifest | TS/JS 单文件热重载 |
| 消息平台网关 | ✅ 22 个 | 🟡 内置飞书长连接网关（[IM 网关](docs/im-gateway.md)），其余平台靠 MCP/插件外挂 |
| 会话全文搜索 / 学习闭环 / 子代理委派 | ✅ | ✅ |
| 多模态 / 终端后端 | ✅ 全量 | 🟡 图片识别与读取 / 仅本地 shell |
| 多智能体局域网协作（A2A） | — | ✅ UDP 无中心 P2P + Ed25519 配对信任（默认禁用，§6.7） |

完整逐项对比见 [docs/hermes-comparison.md](docs/hermes-comparison.md)。

---

## 关联项目

| 项目 | 仓库 | 说明 |
|---|---|---|
| **开阳 Agent** | [icefairy/mizar_agent](https://github.com/icefairy/mizar_agent) | 本项目：终端 AI 编码助手，单个静态二进制，零依赖离线运行 |
| **璇玑网关** | [icefairy/xuanji](https://github.com/icefairy/xuanji) | API 网关，提供多供应商模型路由、鉴权与流量管理 |
| **飞鹤输入法** | [icefairy/feihe](https://github.com/icefairy/feihe) | 开源输入法，支持自定义词库与插件扩展 |
| **HMEM 记忆系统** | [icefairy/hmem_hermes_agent](https://github.com/icefairy/hmem_hermes_agent) | 分布式长期记忆后端（见 §4.1） |
