# 知乎软文：Mizar（开阳）—— 一个 90MB 的单文件 AI Agent

> 存稿位置：docs/zhihu-promo.md。可直接复制到知乎编辑器，标题任选其一。
> 配套封面：docs/zhihu-cover.png / .jpg（1200×675，16:9，知乎推荐比例）；重绘用 `python3 scripts/gen_zhihu_cover.py [输出路径]`（改文案改脚本里的字面量即可）。

## 标题候选

1. 我把 AI Agent 做成了一个 90MB 的单文件：拷到内网机器上，`./mizar` 就能跑
2. 没有 npm、没有 Python、没有 Docker——一个能自己写插件扩展自己的 Agent
3. 在知乎搜「mizar agent」搜不到，只能自荐了：开阳 (Mizar)，单文件可自举的 AI Agent
4. 内网离线环境里想用 AI Agent？我做了个拷一个文件就能跑的

---

## 正文

先说结论：我在知乎搜「mizar agent」，一条都搜不到。行吧，那我自己来写。

**开阳（Mizar）** 是我从零写的一个 AI Agent 框架，用 Go 写的，**产物就是一个静态二进制文件**，大约 90MB，拷过去 `chmod +x` 就能跑。

GitHub：https://github.com/icefairy/mizar_agent
Gitee 镜像：https://gitee.com/icefairy/mizar

### 为什么要再造一个轮子

现在 AI Coding Agent 不缺：Claude Code、Codex、Cursor、Cline……都不错。但我遇到的问题很具体：

- 我在内网干活。目标机器上没有外网、没有 Node、没有 Python、没有 Docker，甚至没有包管理器。
- 装一套 npm 依赖，光 `node_modules` 就几百 MB，还要担心供应链。
- 想让它记住「这台机器上数据库在 8091 端口」这种项目背景，它记不住。
- 想让它多开几个任务并行跑，一不小心就把我的工作区搞乱了。
- 最要命的是：让它做的东西，十次有三次是「能力不够、工具没有、只能放弃」。

所以我按这五条，把它反着做了一遍。

### 优势一：安装 = 下载一个文件

```
curl -O http://192.168.1.10:8080/mizar-linux-amd64
chmod +x mizar-linux-amd64 && ./mizar
```

就这两行。没有 npm install，没有 pip install，没有 Dockerfile，没有 `.env` 要调。

因为它本来就**没有运行时依赖**：TS 插件内嵌 esbuild 编译，JS 免编译直接走 goja 解释器，内置插件和技能 `go:embed` 进二进制，首次运行只补缺不覆盖。

而且它还**内嵌了 Zig 工具链**（`/zig` 可见，可关）。系统里没有 python、没有 jq、没有 ffmpeg，又需要一个解析器？直接 `zig build-exe tool.zig -OReleaseSmall` 造一个，纯标准库、无依赖、可交叉编译。

### 优势二：插件 = 一个 .ts 文件，而且 Agent 自己会写

```ts
/** 每天晚上九点检查磁盘占用。参数: {threshold: number} */
export function tool_disk_watch(args: string): string { ... }
```

把 `.ts` 丢进 `~/.mizar/extensions/`，**自动热重载**，立刻变成一个 Agent 能调的工具。写错了再改，改完再自动生效，整个过程不用重启。

更关键的一句：**它会自己给自己写插件**。你说「写个插件，每天 9 点查磁盘，超 80% 发飞书告警」，它自己建文件、自己写实现、自己重载、自己试跑。这就是「自举」两个字的意思——主星（Go 核心）定接口，辅星（插件/技能/MCP）不断变强。

名字也来自这儿：开阳是北斗第六星，肉眼看是一颗星，实际是双星系统，伴星叫「辅」。古人测视力就看能不能分辨出辅星。主星运转、辅星扩展，双星互相成全。

### 优势三：技能 = 一个 .md 文件，兼容第三方生态

纯文本 `SKILL.md`，跟 Anthropic / Hermes 的技能生态兼容——别人写好的技能，直接抄过来能用。索引注入（默认只放目录，正文按需加载），既省 token 又对前缀缓存友好。

而且它有**后台沉淀**：聊过的项目会自动总结成 `project-<目录名>` 技能，增量更新，不覆盖你手写的内容。踩过的坑、查过的端口、定过的约定，下次进来它自己记得。

### 优势四：工具 = MCP，客户端和服务端都能当

- 作为 **MCP 客户端**：`/mcp add|list|scan|import|test` 接任意语言写的 MCP 服务器；也支持 `mcp_call` 直连，不用为每个 server 写适配插件。
- 作为 **MCP 服务端**：`mizar --serve --token xxx` 之后，`POST /mcp` 就能把你本机这个 Agent 的工具暴露给 Claude / Cursor / CodeBuddy 之类的客户端。

另外开箱自带 30+ 内置工具：`bash` / `grep` / `find` / `read` / `write` / `edit`、`todo`（带 `blocked_by` 依赖的待办）、`delegate_task`（子代理并行委派）、`worktree_create`（git worktree 隔离）、`tool_search`（BM25 延迟加载工具）、`session_search`（SQLite FTS5 跨会话全文搜索）、`memory`、LSP 客户端/服务端、PDF/DOCX/XLSX 解析、多模态图片识别。

### 优势五：真的在优化成本，不是嘴上说

这点我觉得是很多开源方案最缺的。Mizar 把「**前缀缓存不变式**」当成一条硬契约，用回归测试锁死：

- 技能正文、memory 变更、时间注入，全都不许改动历史前缀——动了就是缓存全失效、钱直接烧掉。
- 工具有**延迟加载**：核心工具直注，其余按名称/关键词由 `tool_search` 拉 schema，不再是 40 个工具的 schema 全塞系统提示。
- 上下文快满时**自动压缩成结构化摘要**并落盘（原始对话不丢），还能逐级「压缩 → 硬截断 → 递进裁剪」自愈。
- 没有死循环：Loop Guard 会对重复工具调用渐进提醒。
- 状态栏实时显示「上下文占用 / 缓存命中」，花多少一眼看得见。

一个工程细节：它自己修的 bug 里有一条是「压缩别把撑破预算的超大消息原样留在保留段」——因为 `/compact` 成功了但占用没降，等于钱白花。这种事只有自己天天用才在意。

### 优势六：并行、隔离、有边界

- `delegate_task` 一次派多个子代理，**角色隔离**（leaf / implement / explore / plan / review 五选一）。
- **权限逐跳收窄**：给子代理传 `allowed_tools: ["read","grep","bash"]` 是硬白名单——不在清单里的工具压根不注册进子代理，写类边界不靠提示词，靠工具层强制；孙任务只能取交集，不能放大。只读调研任务就别想偷偷改你的代码。
- 配 `worktree_create`，子代理的 `bash`/`read`/`write`/`grep` 全锚定在那个独立 git worktree 里，改动不污染主工作区。
- 有有序依赖就写进 todo（`blocked_by`），完成回灌自动解锁后继。

还有 `/plan` 计划模式（先出方案再动手）和 `/grill` 拷问模式（动手前把需求问清楚）——AI 干活最贵的成本是跑偏，这两个模式就是刹车。

### 优势七：一个 Agent，七八个入口

同一套内核、同一份会话历史：

| 入口 | 用途 |
|---|---|
| TUI | 终端里直接聊，鼠标滚轮、流式输出、等待期可排队/打断 |
| WebUI | 多会话、模型切换、工作空间管理、`ask_user_question` 弹窗 |
| OpenAI 兼容 API | `POST /v1/chat/completions`，任意 OpenAI SDK 改个 base_url |
| JSON-RPC 2.0 | `POST /rpc`，`agent.run` / `agent.steer` / `agent.abort` |
| WebSocket | 实时事件流 + 中途实时纠正 |
| 飞书网关 | `mizar -gw-scan` 扫码建应用，在飞书里给机器人发消息，长连接免公网回调 |
| MCP 服务端 | 把本机 Agent 暴露给别的客户端 |

那个 WebSocket 的「实时纠正」值得单说：跑偏了你不用等它跑完、也不用 kill 掉重来，直接发一句「方向错了，改成……」，它就带着修正继续。

### 我自己天天在用它做的事

```bash
./mizar --serve --addr :3003 --token <token>          # 起服务 + WebUI
./mizar -gateway                                     # 挂到飞书上
./mizar "写一个插件：每天 9 点检查磁盘占用，超 80% 发飞书告警"
mizar -tool grep -tool-args '{"pattern":"TODO","path":"."}'   # 命令行单次调内置工具，能进管道
```

那个 `mizar -tool` 是我最喜欢的偷懒设计：内置工具能用命令行单独调，可以塞进 bash 循环里一次跑完 N 轮检索，stdout 只有结果本身，直接进管道。

### 适合谁，不适合谁

**适合**：内网/离线/私有化部署；讨厌依赖和供应链的；想拿一个 Agent 当基础设施二次开发（API/网关/MCP 全开放）；喜欢折腾插件和技能的。

**不适合**：想开箱就用云上最强模型的（它自带 OpenAI 兼容协议，模型你自己接，好坏取决于你接谁）；完全不想碰命令行的。

### 最后

Mizar 现在是 **v1.0.3**，AGPL v3 开源，我一个人在写，还在快速迭代（changelog 按版本排，一天一来）。

我知道在知乎搜不到自己的产品是件挺尴尬的事，所以这篇既是自荐也是邀请：

- 仓库：https://github.com/icefairy/mizar_agent （Gitee 镜像 https://gitee.com/icefairy/mizar）
- 有问题、想要某个能力，评论区直接说，或者提 issue。
- 如果你也在内网/离线环境下折腾 Agent，下载一个文件试十分钟，比看我这篇一千五百字实在。

北斗第六星在这儿，缺个伴星——这句话我写在 README 第一行，是真的。
