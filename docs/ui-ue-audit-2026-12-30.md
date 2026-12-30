# Mizar UI / UE 全面检查（2026-12-30）

范围：WebUI（`internal/server/webui/{app.js,index.html,style.css}` + `internal/server/webui.go` 等）、
内部斜杠命令体系（`cmd/mizar/main.go` 全量注册点 + `internal/agent/commands.go`）、TUI（`cmd/mizar/tui.go`）。
方式：三路只读审查（前端 / 命令与 TUI / 服务端）+ 交叉核对，逐条带 `文件:行号` 证据。
本文只列问题与建议，不做改动。

---

## P0（正确性 / 安全 / 卡死类，建议先修）

### 1. 通过 `/model xxx` 等斜杠命令改动状态后，WebUI 界面不刷新（用户举的例子）
- 证据：`app.js:523` `setModelTag()` 只在 4 处调用 —— 登录 `app.js:831`、打开设置 `app.js:1989`、
  保存设置 `app.js:2016`、`providerAction` 切换后 `app.js:2144`。
- 斜杠命令走 `/web/api/chat` 或 `/web/api/run`（`webui.go:777/861`），响应只回 `{reply, command:true}`，
  前端 `runTurn()`（`app.js:1647`）只把 reply 渲染成气泡，**不重拉 `/web/api/me` 或 `/web/api/settings`**。
- 受影响：头部 `#modelTag`（`index.html:72`）、快捷参数行 `qkModel`（`index.html:177`）、
  设置面板 `setModel`/`setThinking`、`curSettings` 里 `model`/`thinking` 全是旧值。
  `/think`、`/provider`、`/config`、`/cd`（状态栏项目行靠 1.5s 轮询，能变，其余不能）同理。
- 建议：① 服务端执行完斜杠命令后广播一个 `settings_changed`/`status_changed` WS 事件；
  ② 或最简：前端对 `{command:true}` 的响应统一 `api("/web/api/me")` 一次重刷 `modelTag/qkModel/qkThinking/curSettings`。

### 2. 中文输入法（IME）组合期间按 Enter 直接发消息
- 证据：`app.js:1791` `if (e.key === "Enter" && !e.shiftKey) { e.preventDefault(); send(); return; }`；
  全文件 0 处 `isComposing` / `compositionstart`（已 grep 确认）。
- 影响：拼音/五笔上屏候选词那一下就把半截文字发出去了，中文用户必踩。
- 建议：加 `&& !e.isComposing && e.keyCode !== 229`。

### 3. WebSocket 慢客户端自我死锁（可让整个会话永久 409）
- 证据：`internal/server/ws.go:105` `send()` 里 `c.sendMu.Lock()`，队列满分支 `ws.go:113-118` 调 `c.close()`；
  `close()`（`ws.go:121-131`）里 `closeOnce.Do` 又 `c.sendMu.Lock()` → 同一 goroutine 二次加锁，永不返回。
- 影响：`wsSendQueue=512`，流式 token 每个增量一条事件，手机切后台很容易打满 → 调用 `emit` 的正是
  `agent.Run` 的流式钩子线程 → 卡死 → `acquireRunFor` 永不释放 → 该会话之后全是 409；
  `handleWS` 的 `defer hub.remove`（`ws.go:234`）同样卡死，goroutine 泄漏。
- 建议：队列满只置 `dead` 并异步 close（不要持 `sendMu` 调 `close()`）。

### 4. WebUI 下 `/reset` `/new` `/session` `/sessions` `/fork` `/export` `/handoff` 假成功或错位
- 结构根因：所有命令闭包捕获的是**基座 agent `a` 与进程级 `*sessionID`**（`cmd/mizar/main.go`），
  而 WebUI 的真实会话历史在 `webStore`（`webui.json`），Agent 模式每轮把
  `ag.Initial = conversationInitial(c)` 重新灌进每会话克隆（`webui.go:1116-1120`）。
- 具体：
  - `/reset`（`main.go:2696` → `agent.Reset()` `steer.go:113-120`）返回「✓ 会话已重置（历史已清空）」，
    但 webStore 历史原封不动，下一轮仍整段发给 LLM。
  - `/new`（`main.go:2681`）、`/session`（`main.go:4731`）、`/sessions`（`main.go:4700`）、
    `/fork`（`main.go:4794` → `forkcmd.go:34-66`）、`/export`（`main.go:3776`）都操作 TUI 会话库。
  - `/handoff`（`main.go:2309`，`handoff.go:118-130` 读 `a.CurrentTask()`）在 WebUI 里生成空上下文交接文档。
- 建议：给 `agent.Command` 加 `WebUI` 支持度标记（`ok` / `web-only 实现` / `不支持`），
  `dispatchWebCommand` 里按标记路由或明确回「WebUI 不支持，请用侧栏」。

### 5. markdown 渲染的 HTML 属性注入（XSS）
- 证据：`app.js:10-13` `esc()` 只转义 `& < >`，**不转义引号**；`app.js:80-83` 把文本直接拼进
  `<img src="$2" ...>` / `<a href="$2">`，且不校验 URL 协议。
- 影响：模型输出（常来自被读的网页/仓库内容）里带 `"` 就能跳出属性执行脚本；`javascript:` 链接未拦。
- 建议：`esc()` 补 `"`→`&quot;`、`'`→`&#39;`；link/img 的 URL 做 `https?://|/|./` 白名单。

### 6. webStore 整文件非原子落盘 + 解析失败静默当空库
- 证据：`internal/server/webstore.go:183-195`（`os.WriteFile` 直接截断重写，无 tmp+rename 无备份）；
  `webstore.go:155-180`（`json.Unmarshal` 失败直接 return，`s.Convs` 变 nil，无日志）。
- 影响：写入中途崩溃 → webui.json 截断 → 重启后静默空库 → 首次写入把"只有一条会话"写回，历史全丢。
- 建议：`tmp + fsync + rename` 原子写；解析失败另存 `.corrupt` 并 `logf`。

---

## P1（明显影响可用性/一致性）

### 状态同步类
7. **`quickSave` 用过期快照把模型写回旧值**：`app.js:2010-2018` `saveSettings(patch)` 是
   `Object.assign({}, curSettings, patch)` 整份 POST；`curSettings` 只在登录/开设置/保存时刷新。
   在设置里切了供应商（`app.js:2143-2147` 只改 `qkModel/setModel` 不改 `curSettings`）或执行过 `/model` 后，
   随手改一下思考等级 → 模型被静默改回上一个。建议：`quickSave` 前先 GET 一次 settings。
8. **`/web/api/me`、`/web/api/settings`、`/web/api/status` 各自组装同一份状态**：
   `webui.go:476-481` 的 `/me` 直接返 `store.getSettings()` 原样（含过期 `model`/`thinking`，
   与同响应的 `"model": s.agent.Model()` 可能冲突）；另两处返运行时值。建议抽 `settingsView()` 共用。
9. **`show_cache_miss` 重启后静默失效**：`webui.go:1422` 只在 POST 时 `setCacheMissEnabled`；
   `ApplyStoredSettings`（`webui.go:1520-1531`）不含该调用。建议补一行。
10. **`applySettings` 无法「清空/复位」参数**：`webui.go:1476-1484` 三个参数全 nil 就跳过 `SetParams`，
    `*llm.OpenAI.Params` 保留上次值 → Agent 模式仍按旧温度发请求，与 chat 模式不一致。
11. **思考等级有两个数据源**：chat 模式用 `set.Thinking`（`webui.go:1016`，可能来自 webstore 旧值），
    Agent 模式用运行时 `ThinkingEnabled()`。TUI 改过 thinking 后，WebUI 显示新值但 chat 模式按旧值发。
12. **`top_p` 在 chat 模式完全不生效**：`webui.go:1018-1021` 是空操作（`_ = set.TopP`），
    而 `llm/openai.go:1061-1077` 的 `AIChatStream` 没有调 `applyParams`（只有 `chatStream` 在 1049 调）。
13. **`settings.system` 只在普通对话生效**：`webui.go:977` 用它；Agent 模式用 `a.System`
    （`agent/system_admission.go:158`）。UI 上没写"仅普通对话"，用户以为在 Agent 模式也生效。
14. **运行中改设置/切 provider 直接写共享 `*llm.OpenAI` 字段**：写侧 `llm/openai.go:118/1726/1809`，
    读侧 `llm/openai.go:1047/177/1100` 并发进行，`-race` 必报，且可能拿到"新模型+旧温度"的半更新组合。
15. **用量/速度统计用全局 `runStartAt` + 共享 `LastUsage()`**：`server.go:94,607-640`，
    A/B 两会话并发时 A 读到 B 的 usage，`/status` 的 tokens/speed/cache_hit 失真。
16. **切会话不清空输入框、草稿互相串台**：`app.js:877-922` `selectConv()` 只 `clearLog()`；
    `restoreInputDraft()` 带 `if (v && !S.inputText)`（`app.js:1784`）→ A 会话打的字会被当成 B 的草稿，
    一不小心发给 B。建议：切前先把当前草稿写回旧 key，再无条件应用新会话草稿。

### 易用性 / 反馈类
17. **compact（移动端默认）下 `flashQuick` 的所有反馈都看不见**：`#quickMsg` 在 `.quickbar` 里
    （`index.html:196`），`.composer.compact .quickbar{display:none}`（`style.css:406-407`），
    移动端默认 compact（`app.js:1733-1741`）。「已排队」「上传失败：…」「停止失败」全隐形。
18. **附件上传（📎/拖拽/粘贴）无进度、不可取消**：进度条只渲染在 `#wsPanel` 里（`index.html:372`），
    而 `uploadFiles()` 写的是 `S.wsProgress`/`wsUploadMsg`（`app.js:1866-1881`），面板没开时看不见。
19. **会话重命名后端已有、前端无入口**：`webui.go:604-618` PATCH 支持 `{title}` 并置 `title_manual`，
    但 `app.js` 全文 0 处 PATCH 调用，侧栏项只有「✕ 删除」（`index.html:43`）。
20. **会话管理缺口**：无搜索框、无批量删除、无导出；排序固定 `updated_at`（`app.js:546`）。
21. **`/stop` `/abort` 只在精确匹配时被前端拦**：`app.js:1568` 正则 `^/(stop|abort|停止|取消)$`；
    带参数时落到 `main.go:2940-2975`，非 TUI 分支调基座 `a.Running()/a.Abort()`（真实运行在 clone），
    回「当前没有正在运行的任务」，任务照跑。
22. **`/queue` 在 WebUI 同时给「✓ 命令已执行」和 409**：`webui.go:868-870`（out 空即回成功）
    + `webui.go:1072-1086` 取 kickoff 后继续走 run，`acquireRunFor` 忙 → 409（`webui.go:1091`）。
23. **`/apikey <key>` 在 WebUI 把明文密钥写进会话历史并送 LLM**：`main.go:2549-2560` 直接收 args；
    `webui.go:783-785` 落盘、`webui.go:998-1007` 送模型。建议 WebUI 拦截带参 `/apikey`。
24. **命令输出在 WebUI 的落盘语义不一致**：chat 分支 `webui.go:782-787` 把命令原文+输出 appendMsg 成
    user/assistant，`chatOnce` 又把全量 history 送模型（`/help` 几十行进 LLM 上下文）；
    agent 分支无 kickoff 时不落盘（`webui.go:1068-1076`），刷新/切会话后命令反馈凭空消失。
    → 建议命令回合打 `Kind=command`，不进 LLM 历史，两条路径统一落盘。
25. **WebUI 没有 `/` 提示、没有 Tab 补全，`ArgComplete` 完全没用上**：TUI 有（`tui.go:2233-2252`、
    `cmdcomplete.go:111-228`，24 个命令挂了补全器）；WebUI 是纯 textarea（`index.html:214`）。
    也没有 `/web/api/commands` 这类清单接口。→ 用户发现不了 55+ 命令，也敲不对参数。
26. **交互式 picker 在 WebUI 退化，提示语仍指向 TUI**：`/model` 的 ↑↓ 选择只在 TUI
    （`tui.go:2610-2621`），WebUI 打印清单后写「（TUI 下直接输入 /model 可用 ↑↓ 选择）」（`modelcmd.go:100`）；
    `/mcp import` 多选、`/color`（`main.go:3060,3069` 提"重启 TUI"）、`/mouse` 同理。
27. **`/quit` `/mouse` `/color` 在 WebUI 空转**：`/quit` 只 `return "再见"`（`main.go:2996-3001`），
    真退出靠 TUI 拦截（`tui.go:2587-2591`）；`/mouse` 只改 TUI 鼠标上报（`mousecmd.go:41-61`）。
28. **`/cd` 是进程级全局**：`main.go:3972-3986` → `agent.WorkDirs().Set`（`workdir.go:1-23` 会 `os.Chdir`
    并同步所有存活 Agent）→ 一个 WebUI 会话切目录，另外所有会话与 IM 网关的 bash cwd 全被改。
29. **危险/不可逆命令零二次确认**：`/reset`、`/new`、`/session new`、`/fork`、`/memory clear`、
    `/trust reset`、`/plugins disable` 全部一句话直接写盘；WebUI 又没补全，更容易敲错。
30. **`/help` 在 WebUI 是一坨无分组纯文本**：`main.go:3128-3139` 单循环 `fmt "  /%-12s %s"`；
    `app.js:92` 把 `\n` 换 `<br>`，HTML 会把连续空格折叠 → 列对齐被毁、55+ 条挤成散文。
    （Bug 也在 TUI 之外的渲染层：建议 WebUI 对命令输出用 `white-space: pre-wrap`。）

---

## P2（健壮性 / 性能 / 细节）

31. **`/web/api/status` 轮询开销与生命周期**：`app.js:998-1029` 空闲 1.5s / 运行中 0.7s 一次，不看
    `document.hidden`；服务端 `webproviders.go:222-227` 每次 `collectGitInfo()` → `gitinfo.go:60-64`
    `exec.Command("git")` **无超时**，每请求 fork 2-3 个 git 进程；`?id=` 时 `store.get()` 全量拷消息
    + `conversationInitial` + `EstimateMessages` 全字符扫一遍（`webproviders.go:208-213`）。
    `showLogin()`（`app.js:825-828`）只关 ws，**不清 `statusTimer`** → 登出后仍在打 401。
32. **删除运行中的会话不拦截**：`webui.go:509-522` 无 `runLiveFor` 检查，直接 `st.delete` +
    `removeConvWorkspace`（`workspace.go:178` `os.RemoveAll`）+ `pool.drop` → 正在跑的结果静默丢失，
    工作目录被删。建议运行中返回 409。
33. **`/web/api/run|abort|steer` 不校验会话存在**：`webui.go:1091/1307/1339` 直接 `s.agentFor(convID)`，
    `agentpool.go:37-62` 对未知 id 也 Clone 并常驻 `byConv`（只有 DELETE 才 drop）→ 无上限。
34. **`evtLog` 每会话 buf/seq 永不淘汰**：`evtlog.go:29-52` 只增，唯一清理是 `reset`
    （`webui.go:820,1107`），会话删除路径不触碰 → 长跑进程内存只涨不落。
35. **`cleanup` 的 `days` 校验是死代码，且会删活会话的附件**：`workspace.go:627-634`（`days<1` 先被
    改成 30，400 永远走不到）；`639-646` 只跳 `Running`，`conv_live` 照删；扫描与 `RemoveAll`
    之间无锁。另外 `notice[:300]` 按字节切中文（`workspace.go:345-348`）可能切出非法 UTF-8，
    缩略图 `image.Decode` 无像素上限（`workspace.go:682-717`，解压炸弹）。
36. **参数校验缺失**：`webui.go:1377-1398` 对 `temperature`/`top_p`/`max_tokens` 无范围校验；
    `webui.go:500-507` `mode` 无白名单；`evtlog.go:111` `after` 解析失败静默按 0（全量重放 4000 条）。
37. **错误码不统一 + 路由清单漏项**：会话不存在时 `/workspace/files` 404（`workspace.go:202-205`），
    `/workspace/download|file|upload` 走 `workspaceTarget` 回 400（`workspace.go:468-482`）；
    `/web/login-ticket` 已注册（`webui.go:315`）但 `routemeta.go` 表里没有 → `/admin/routes` 与 openapi 漂移。
38. **按钮无 loading/disabled，可重复提交**：`index.html:352`（保存并应用）、`:258`（保存收藏）、
    `:339-340`（扫描/确认清理）、`:267`（拉取模型）都没有 `:disabled`；`cleanScan` 里
    `S.cleanHint = "扫描中…"` 被重复赋两次（`app.js:2071-2073`）。
39. **删除会话/删除文件失败被静默吞**：`app.js:938-943` `try{...}catch(e){}`（对比 `wsDelete` 有提示）。
40. **没有 WS 连接/离线指示**：`app.js:1083-1147` 静默重连，断线期间界面看着一切正常。
41. **键盘可达性 / 对比度 / 触摸目标**：`index.html:137,144` 可点 div 无 `tabindex`/`role`；
    `.msg-actions{opacity:0}` 只在 `:hover` 显形（`style.css:133-134`）；`#settings` 无 Esc 无 `@click.self`
    （`#wsPanel` 有）；`--text-dim:#8a9099` 在白底约 3.2:1 却用于 11px 小字（`style.css:11,289`）；
    附件移除按钮 20×20px（`style.css:457-461`）。
42. **CSS 变量写错**：`style.css:310` `var(--muted)` 全局未定义（只此一处）。
43. **发送历史只在内存**：`app.js:442` `let historyList=[]`，刷新即失。
44. **多标签页互不感知**：`saveQueue`/草稿整份覆盖 localStorage（`app.js:1497-1514`，`loadQueue` 只在登录时调）；
    `refreshAfterReconnect` 只重拉会话列表（`app.js:1237-1240`）；版本号只在启动/登录时取。
45. **TUI 默认 5s 命令超时会误杀网络命令**：`tui.go:2633` `DispatchAsync(s, 5*time.Second)`；
    `/model` 列表要发网络但无 `Timeout`（`modelcmd.go:147`）、`/provider` 显式 `Timeout: 0` 仍落回 5s
    （`providercmd.go:140`）。建议默认提到 30-60s。
46. **TUI 补全覆盖不全**：`cmdcomplete.go:111-228` 只有 24 项；`/plan`、`/grill`、`/update full`、
    `/fork <n>`、`/export` 路径、`/apikey` 无 ArgComplete。
47. **TUI 状态栏单行过密**：`tui.go:585-748` 全部拼一行靠自动换行，上下文占比被挤到换行处。
48. **`/templates` 自述用法不可用**：`main.go:2354` 与 `prompts.go:333` 写「输入 /name [args] 展开」，
    但只有 `/template <name>` 会展开（`main.go:2361-2379`）→ 照提示敲必得「未知命令」。
49. **命名重叠/噪音**：`/stop` 与 `/abort` 两份复制实现（`main.go:2940-2975`）；
    `/plugins` + 4 个别名全出现在 `/help`（`main.go:3149-3178`）；`/new` ≡ `/session new`；
    `/think` ≡ `/config thinking_level`；`/plan` 模式与 `/permission plan` 同名相撞。

---

## 建议的修复批次（供确认）

| 批次 | 内容 | 规模 |
|---|---|---|
| A · 状态同步（用户痛点） | #1、#7、#8、#5（WS 事件或前端重刷，二者择一先做最简版） | 小 |
| B · 输入与渲染 | #2（IME）、#5（XSS）、#17（compact 反馈） | 小 |
| C · 服务端健壮性 | #3（WS 死锁）、#6（webStore 原子写）、#31（status 轮询） | 中 |
| D · 命令在 WebUI 的语义 | #4（reset/new/session/fork/export/handoff 白名单）、#21（/stop）、#22（/queue）、#23（/apikey）、#24（命令落盘） | 中 |
| E · 易用性补缺 | #19（重命名）、#20（搜索）、#25（命令补全/`/web/api/commands`）、#30（/help 分组+pre-wrap） | 中大 |
| F · 设置项链路 | #9、#10、#11、#12、#13（top_p / system / show_cache_miss / 清空参数 / thinking 单一真源） | 中 |
| G · P2 批量 | #32-#49 按需挑 | 累加 |

---

# 增补：A2A / 插件管理 / 技能管理 / 技能市场（market）在 WebUI 的缺口

（2026-12-30 追加。检查范围：`internal/server/webui/{app.js,index.html}`、`internal/server/webui.go`、`internal/server/routemeta.go`、
`cmd/mizar/{main.go,pluginscmd.go,helpers.go}`、`internal/agent/{clone.go,loop.go,commands.go}`、`internal/assets/extensions/{a2a.ts,skill_market.ts}`、
`internal/builtins/{skill.go,skill_search_tool.go}`、`internal/skills/*`）

**一句话结论：这四类能力在 WebUI 里几乎零界面 —— 全站 `app.js` / `index.html` 里
`skill|plugin|a2a|market` 出现次数为 0；`/web/api/*` 路由表（routemeta.go:41-128）里
也没有任何 skills / plugins / market / a2a 端点。** 目前只能靠在聊天框里敲斜杠命令看纯文本，
且斜杠命令在 WebUI 下的执行语义还有几处会让「看起来没生效」。

## P0

### A1. Agent 克隆丢了 `SkillRelevant` → WebUI 的 Agent 模式完全不按任务相关性注入技能
- 证据：`internal/agent/loop.go:207` 定义 `SkillRelevant`，`cmd/mizar/main.go:1727` 赋值；
  `internal/agent/clone.go:20-70` 的 `Clone()` 字段清单里**没有** `SkillRelevant`（也没有
  `Policy` / `PolicyTelemetry` / `PolicyMetrics`）。
  已用最小测试复现：`Clone()` 后 `SkillRelevant == nil`、`Policy == nil`。
- 影响：WebUI 每个会话跑的都是 `s.pool.forConv()` 克隆实例（`webui.go:1096`），
  `loop.go:867` 的「按任务相关性注入技能段」永不触发 → TUI 里那种
  「## 可用技能 …另 161 个未列出」在 WebUI 会话里看不到，技能基本只靠 `skill_search` 碰。
  同源问题：TS 策略层（`~/.mizar/policies/*.ts`）与策略遥测在 WebUI 会话也不生效。
- 建议：`Clone()` 补齐这三个字段（都是进程级共享服务，按 clone.go 顶部注释本就该共享）。

### A2. 技能启停（`/skills disable|enable`）只影响新建会话，老会话里技能索引不变
- 证据：`internal/agent/clone.go:27` `SkillsPrompt: a.SkillsPrompt` 是**值拷贝**；
  `/skills` 命令改的是基座 `a.SkillsPrompt`（`cmd/mizar/main.go:2656,2668`）。
  已实测：base 改 SkillsPrompt 后，已存在 clone 仍是旧串。
- 影响：在 WebUI 里禁用了某个技能，已开的会话系统提示里那个技能还在（还能被模型读到）；
  状态栏/提示都说「✓ 已禁用」。反过来 `/market install` 装的新技能，老会话也不会出现。
- 建议：`Clone()` 里改成指针共享，或把 `SkillsPrompt` 改成函数（每次 `Run` 取最新）。

### A3. `/market` 在 WebUI 是同步阻塞 HTTP 请求（最长几分钟），前端无超时 = 界面像卡死
- 证据：`internal/server/webui.go:861` `s.agent.Commands.Dispatch(trimmed)`（同步）；
  对照 TUI 走 `tui.go:2633` `DispatchAsync(s, 5*time.Second)`；
  `skill_market.ts:310` 声明 `@timeout 300s`（生效在插件引擎 `CallWithTimeout` 层），
  但外层 HTTP handler 一直挂着；前端 `api()`（`app.js:602`）是裸 `fetch`，无 AbortController/超时。
- 影响：`/market 关键词`、`/market install 1 2 3` 期间请求挂住，界面只有一条 ack 提示，
  没有进度、不能取消；多目标安装很容易几十秒到几分钟。
- 建议：WebUI 走 `DispatchAsync` + WS 事件回传进度；或前端给命令请求加超时与「运行中」。

### A4. 技能市场安装完成后不重载技能库 → 新技能「装了但用不了」
- 证据：`skill_market.ts:212-247` `tool_market_skill_install()` 只做 `fs_write` 落盘，
  文案写「（技能目录自动发现，无需重启）」（同文件 240 行）；
  但 `skm.LoadAll()` 只在启动（`main.go:1684`）、后台复盘（`:2032`）、
  `/skills enable`（`:2667`）、`/learn`（`:3682`）调用 —— 全仓库就这 4 处（已 grep）。
- 影响：装完在 `/skills`、`skill_search`、系统提示里都看不到新技能，得 `/skills enable <name>`
  或重启；同样的坑 `skill_manage` 工具写技能后也有（`builtins/skill.go` 不碰 skm）。
- 建议：插件安装成功后触发一次技能重载（宿主函数或让 `/market` 命令自己调 `skm.LoadAll()` + 重建 `SkillsPrompt`）。

## P1

### A5. A2A 完全没有界面：收件箱 / peer 列表 / 模式切换都只能手敲 `/a2a ...`
- 证据：`/root/.mizar/extensions/a2a.ts:826-850` `command_a2a` 子命令（peers/discover/inbox/read/send/
  project/peer/name/role/heartbeat/mode/input/clear）；`app.js` / `index.html` 0 处 a2a；
  `/web/api/*` 无 a2a 端点；状态文件 `~/.mizar/a2a.json`（本机 inbox 0 / peers 2）。
- 影响：看不到「谁在线、有什么消息、当前 manual/auto」，只能盲敲命令；消息多了没法翻页。
- 建议：加 `/web/api/a2a`（状态+inbox+peers，读 a2a.json）+ 侧栏 A2A 面板；
  `/a2a` 命令的 `@complete` 候选（a2a.ts:937-942）在 WebUI 完全没被用上。

### A6. A2A 收消息在 WebUI 只表现为一条 4 秒 toast，且多条互相覆盖、无留痕
- 证据：`a2a.ts:426-437` `notify_user(...)` → `main.go:99-109` `emitUINoticeFor` →
  `server.go:474-478` `EmitNotice` 发 `ui_notice` → `app.js:239-253` `showToast` 单元素
  `textContent` 覆盖 + 4s 后消失；`app.js:1228` ui_notice 分支只 `showToast`，不落会话历史。
- 影响：A2A 消息提示稍纵即逝，几条同时到只看到最后一条；关掉页面就没了（只能靠 `/a2a read`）。
- 建议：A2A 消息走「未读计数 + 收件箱」而不是 toast；toast 改队列/叠层（见主报告 #14）。

### A7. `/a2a mode auto` 在 WebUI 里"隐形执行"：确实跑了 AI，但用户看不到对话
- 证据：`a2a.ts` auto 模式调宿主 `ai_input(text, mode)` → `internal/server/ai_input.go:22-64`
  `SubmitAutoInput()` 跑的是**主 agent**（`s.agent.Run`，不是任何 WebUI 会话克隆），
  答复只 `EmitNotice("", "🤖 自动输入答复：…")`（截断 300 字，`ai_input.go:62`）。
- 影响：WebUI 用户只看到一条 300 字 toast，不知道模型做了什么、用了哪些工具；
  这段对话也不属于任何会话（不会进 webStore，刷新即失）。多会话并发时归属更乱。
- 建议：auto 模式投到当前/指定会话（或建一个「A2A」专用会话）并落盘，让对话可见可回溯。

### A8. A2A 未读数只在状态栏一段，而状态栏在 compact（移动端默认）下被隐藏
- 证据：`a2a.ts:204-207` `status_bar("a2a", "peer N msg M")` → `internal/uistatus` →
  `/web/api/status` 的 `status_items`（`webproviders.go:259`）→ `app.js:1047-1050` 渲染进状态栏；
  `style.css:406-407` `.composer.compact .statusbar{display:none}`，移动端默认 compact（`app.js:1733-1741`）。
- 影响：手机上完全看不到「有 3 条 A2A 未读」。
- 建议：未读数放 header（与主题/工作空间按钮同排），别只放状态栏。

## P1（插件管理）

### A9. 插件管理在 WebUI 零界面：加载失败/版本/禁用状态都看不到
- 证据：`/plugins` 命令的文本输出（`cmd/mizar/pluginscmd.go:98-126` listPlugins、
  `:160-190` pluginInfo）；`/web/api/*` 无 plugins 端点；`app.js` 0 处 plugin。
  失败原因（`pm.LoadAll()` 的 failed）只在启动日志 `main.go:1647-1652` 与 `/plugins` 文本里。
- 影响：WebUI 用户不知道装了几个插件、哪个加载失败（Windows 上曾整批失败）、哪些是禁用状态；
  启停/重载都得手敲 `/plugins disable memory.ts`（且 WebUI 无补全，易敲错）。
- 建议：加 `/web/api/plugins`（文件 / 版本 / 已加载 / 禁用 / 失败原因 / 导出工具与命令）+
  设置面板一个「插件」页签（开关 + 重载按钮）。

### A10. 插件技能状态与 `.disabled.json` 的关系在 WebUI 里不可见
- 证据：`internal/assets/extensions/.disabled.json` 内嵌的默认禁用清单是
  `memory_hmem.ts, time_context.ts, a2a.ts`（`internal/assets/extensions/.disabled.json`），
  而本机现场是 `memory_hmem.ts, time_context.ts` + `"enabled": ["a2a.ts"]`；
  WebUI 无从查看/编辑（只能看文件）。另 `main.go:1601` `pm.LoadDisabledPlugins()` 读它。
- 影响：新装机器上 a2a「没起来」，用户查不到原因；现场禁用状态无处可视化。
- 建议：插件页签里直接列禁用清单并提供开关（写回同一文件）。

## P1（技能管理）

### A11. 技能列表只能 `/skills` 文本：161 条一行一条，WebUI 里列对齐还被折叠
- 证据：`cmd/mizar/main.go:2618-2636` `fmt.Fprintf("  • %-24s [%s] %s")`；
  `app.js:92` `inline()` 把 `\n` 换 `<br>`，HTML 折叠连续空格 → 列对齐失效（同主报告 #30）。
  本机 `/root/.mizar/skills` 下 116 个目录 / 161 个技能（46MB）。
- 影响：WebUI 用户没法浏览/搜索/筛选技能，只能一坨文本里肉眼找；也没有 stats 视图。
- 建议：加 `/web/api/skills`（列表 + 搜索 + 禁用状态 + 使用统计）+ 侧栏或设置面板页签，
  开关直接调 `/skills disable|enable` 同一逻辑。

### A12. `skill_manage` / `skill_manager` 工具写技能后同样不刷新索引
- 证据：`internal/builtins/skill.go:20-50` 只写盘，不触碰 `skm`；`internal/agent/loop.go` 也不重扫。
- 影响：模型在 WebUI 里现场建了技能，同一会话里 `/skills`、`skill_search` 仍查不到（要重启/`/skills enable`）。

## P1（技能市场 / market）

### A13. market 的「编号选择」依赖全局单文件缓存，多会话/多标签会串号
- 证据：`skill_market.ts:54-55` `LAST_SEARCH = MIZAR_DIR + "/skill-market/last-search.json"`，
  `:283-300` `saveAndFormatRows` 覆盖写入、`resolveTarget` 读它把编号还原成 slug；
  文件是全 profile 共用的（本机 `/root/.mizar/skill-market/last-search.json`）。
- 影响：A 会话搜了「ppt」→ B 会话搜了「ui」→ A 再 `/market install 2` 装的是 B 的第 2 条。
  WebUI 天然多会话并发，这个串号概率比 TUI 高得多。
- 建议：搜索缓存按会话（或按 convID/标签页）分开，或直接让 `/market install` 收 slug。

### A14. market 装完的技能没有「来源/可卸载」记录，卸载只能自己删目录
- 证据：`skill_market.ts:212-247` 只落文件到 `<profile>/skills/<name>/`，不写来源元数据；
  `/skills` / skill_manage 也没有卸载入口（`builtins/skill.go` 的 delete 走模型工具）。
- 影响：WebUI 里装错/装重了没法一键移除；也不知道哪些技能是市场来的、哪些是自己沉淀的。
- 建议：安装时写 `.source.json`（slug/时间/来源），技能面板里给「卸载」按钮。

## P2

### A15. 插件/技能/市场没有任何「入口提示」——用户不知道这些命令存在
- 证据：WebUI 输入框无 `/` 提示、无补全（主报告 #25）；`/a2a` `/market` `/plugins` `/skills`
  只在 `/help` 纯文本里出现一次。a2a 状态段在 `status_items` 里没有可点击入口。
- 建议：与主报告 A 批的「命令补全 + `/web/api/commands`」一起做；侧栏加「技能 / 插件 / A2A」三个入口。

### A16. 插件导出工具清单在 WebUI 不可见
- 证据：`pluginscmd.go:160-190` `pluginInfo` 会列 tools/commands，但只能 `<name> 手敲`；
  系统提示里的工具索引（`loop.go:612` `buildVolatileSection`）也是注入给模型看的，人看不到。
- 影响：用户不知道「a2a_send 是哪个插件给的」，也不好判断能不能禁用某插件（怕断能力）。
- 建议：插件页签里贴 `pluginInfo` 的内容（工具/命令/版本/耗时）。

## 建议的落地批次（续主报告）

| 批次 | 内容 | 说明 |
|---|---|---|
| **A′（优先，纯 bug）** | A1 Clone 补 SkillRelevant/Policy/PolicyTelemetry/PolicyMetrics；A2 SkillsPrompt 改为指针/函数共享；A4/A12 技能写入后重载 skm | 这三条一改，「技能在 WebUI 没体现」就解掉一大半，改动集中在 `clone.go` 与两处写入点 |
| **B′（接口层）** | 新增 `/web/api/skills`、`/web/api/plugins`、`/web/api/a2a`、`/web/api/market/search`（均只读+少量写） | 有了接口前端才好做面板 |
| **C′（界面）** | 侧栏三入口（技能 / 插件 / A2A）+ market 搜索安装面板；A6/A8 通知与未读入口 | 可与主报告 E 批（重命名/搜索/补全）一起排 |
| **D′（健壮性）** | A3 命令异步化 + 进度事件；A13 market 缓存按会话隔离；A5 收件箱读 a2a.json | 多会话并发下的正确性 |
