---
version: 1.0.0
name: repo-map
description: 用 repo_map 给不熟悉的项目画「仓库地图」：先看系统提示里的摘要，再用 query 做符号级定位（函数/类型名 + 行号 + 签名，按 token 预算截断），摸清后把结构写进项目技能 project-<名>。何时用：接手一个新项目/陌生仓库、不知道该读哪个文件、找「哪些文件跟这个任务相关」时。
triggers: [repo_map, repomap, 仓库地图, 项目结构, 陌生项目, 新项目, 代码结构, 符号查找]
---

# 仓库地图（repo_map）

目标：让「第一次进这个项目」的成本从「grep 十几次」降到「看一眼地图」。
结论来自 2026 下半年的一批实测（见 `docs/repomap-research-2026-12-30.md`）：
**签名 + 行号 + 按相关度排序 + token 预算** 这一层最划算；PPR/静态图重要度在有 grep
的 agent 面前并不划算；预算要按 token 而不是按文件数。

## 四条路径（同一个数据源 `internal/repo`）

| 入口 | 怎么用 | 场景 |
|---|---|---|
| 自动摘要 | 启动 / `/cd` 换目录时，系统提示 volatile 层自动多一段「## 仓库地图摘要」 | 开局就有坐标系（语言分布 / 顶层目录 / 清单入口），零工具调用 |
| 工具（结构视图） | `repo_map {"path":".","maxFiles":50}` | 看目录结构与文件体积 |
| 工具（符号视图） | `repo_map {"path":".","query":"超时重试 逻辑","tokens":1500}` | **找「哪些文件/函数跟这个任务相关」——首选** |
| 斜杠命令 | `/repomap` · `/repomap internal/agent 200` · `/repomap -- 关键词` | 人自己想看一眼（TUI/REPL/WebUI 聊天框都行） |

摘要自动注入的前提：目录不是家目录，且「有 .git」或「顶层有源码文件」。非代码目录不注入。

## 符号视图长什么样

```
## Repo Map · query「系统提示 volatile 注入」· 预算 500 tokens（774 文件 / 6296 符号）

### internal/agent/loop.go
  L597-599 func (a *Agent) VolatilePrompt() string
  L623-737 func (a *Agent) buildVolatileSection() string

### internal/agent/system_admission.go
  L31-36 func VolatileBudget() int
```

- 打分是**词法**：query 词在「符号名」与「路径」里的 IDF 加权命中（query 会拆驼峰/下划线，
  CJK 补 2-gram）；**测试文件 ×0.25 降权**（先看实现，别一头扎进 test）。
- 按 token 预算截断（默认 1500，约 4~5k 字符），同一文件只写一次文件头，
  文件顺序 = 该文件最高分命中的顺序。
- query 切不出词（或为空）时自动退化为目录结构视图。

## 标准流程（接手新项目）

1. 先读系统提示里的「仓库地图摘要」（已自动带上）；不够就 `/repomap`。
2. 有具体目标 → `repo_map {"query":"<任务里的关键词>","tokens":1500}` 直接要点位；
   拿到 `路径:行号` 再去 `read`（offset/limit 精确取），别全盘 grep。
3. 定位入口：优先 `README.md` / `AGENTS.md` / `go.mod` / `package.json` / `Makefile`。
4. **沉淀**：把「模块划分、关键入口、构建/测试命令、约定与坑」写进项目技能
   `project-<名>`（`skill_manage` 或直接写 `~/.mizar/skills/project-<名>/SKILL.md`）。
   这一步决定了下一次是「直接命中」还是「重新摸索」。
5. 跨会话事实（服务器/凭据/约定）用 MCP hmem 的 `memory_write` 记一条。

## 实现位置（要改代码时看这里）

- `internal/repo/repo_map.go`：`Build`（扫描；跳过 `.` 开头与 node_modules/vendor/dist/build/target/__pycache__ 等，文件数上限 20000）、`Render(maxFiles)`（结构视图）、`Summary(maxChars)`（摘要）。
- `internal/repo/symbols.go`：符号抽取——Go 用 `go/parser`（func/method/type/const/var + 行号区间 + 签名），TS/JS/Python 用逐行正则（只抽顶层，缩进算嵌套）。`IsTestFile` 也在这一层。
- `internal/repo/rank.go`：`RenderQuery(query, tokens)`（打分 + token 预算 + 按文件聚合）、`queryTokens`（驼峰/下划线拆分 + CJK 2-gram + 停用词）、`estimateTokens`（ASCII 4 字符/token，CJK 1 字/token）。
- `internal/repo/cache.go`：符号缓存 `~/.mizar/cache/repomap/<sha1(仓库绝对路径)>.json`，**按文件 size+mtime 失效**，只重算改过的文件；坏缓存/无家目录一律当没有缓存（绝不报错）。`cacheVersion` 改了 `Symbol` 结构要 +1。
- `internal/builtins/repo.go`：`repo_map` 工具（`query`/`tokens` 参数）。
- `cmd/mizar/repomapcmd.go`：`/repomap` 斜杠命令（`-- <query>` 语法）。
- `internal/agent/repo_mapprompt.go`：`RepoMapSummary(dir)` + `looksLikeCodeProject`，写入 `Agent.RepoMapPrompt`，在 `buildVolatileSection()` 注入；刷新点是 main.go 启动、网关 workdir、`internal/agent/workdir.go` 的 `Set()`（/cd）。

## 坑

- 摘要必须放 volatile（`RepoMapPrompt`），**不要**塞进 system：换目录会改写 messages[0]，让整段历史的前缀缓存失效。
- 新增 Agent 字段记得同步 `internal/agent/clone.go`，否则 WebUI 会话（`pool.forConv()` 克隆）拿不到。
- `stableBasePrompt` 是原始字符串（反引号包裹），往里加提示词**不能出现反引号**，否则编译报 syntax error。
- `repo.Build` 跳过 `bin/`、`dist/` 等目录：结构视图里看不到构建产物是预期行为（但符号缓存按文件粒度，改一个文件只重解析那一个）。
- 符号抽取是「够用」而不是「精确」：TS/Python 的 `End` 行是「下一个顶层符号前一行」的近似；
  Go 用 AST 所以准。多行签名会被拼成一行（到 `{` 为止）。
