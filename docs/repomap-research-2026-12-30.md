# RepoMap / 仓库代码结构化 —— 2026-12 最新论文调研与 mizar 落地建议

> 调研日：2026-12-30。检索通道：arXiv API 在本机被网络阻断（`export.arxiv.org` 直连与 proxychains 均超时），
> 改用 OpenAlex `title_and_abstract.search` + `from_publication_date:2025-06-01` 检索（覆盖 arXiv 预印本与期刊/Zenodo）。
> 结论按「共识 / 反共识 / 对 mizar 的取舍」三段给出。

## 1. 现状（mizar 已有）

| 能力 | 位置 | 形态 |
|---|---|---|
| `repo_map` 工具 | `internal/builtins/repo.go` + `internal/repo/repo_map.go` | **纯文件清单**：目录分组 + 文件名 + 体积，`maxFiles` 截断 |
| `/repomap` 斜杠命令 | `cmd/mizar/repomapcmd.go`（本次新增） | 人可自查，与工具同源 |
| 仓库地图摘要自动注入 | `internal/agent/repo_mapprompt.go`（本次新增） | 启动 / `/cd` 后写入 `Agent.RepoMapPrompt`，进 volatile 层 |

差距：**没有符号（signature）、没有相关度排序、没有 token 预算、没有变更感知**。
而 2026 下半年的论文集群几乎一致地指出：文件路径级地图「信息密度」太低，
真正省 token 的是「签名 + 行号 + 按任务相关度截断到 token 预算」的那一层。

## 2. 关键论文（按时间和相关性）

### 2.1 强正结果

- **AST-Compressed Code Graphs for Gemma 4 Agents: What a Small Local Model Gains from a Budgeted Repository Map**
  （2026-11-03, doi:10.5281/zenodo.23927441）
  - tree-sitter AST → 抽取**签名 + 行号范围**（可选 call 边、控制流计数）→ 按 issue 相关度排序 → **按 token 预算**填充。
  - 2k token 预算下，**纯签名地图 file Acc@1 = 0.527**，函数片段 RAG 0.380，裸 top-k 文件 0.280，BM25 0.267。
  - **加 call 边/控制流计数反而更差**：file -0.04（不显著）、function -0.09（Holm p=0.002）。
  - 两段式提示（先给地图，再让模型点候选文件）把 function 准确率从 0.042 拉到 0.229。

- **cgraphy: Which Graph Signals Pay for Their Tokens?**
  （2026-07-18, doi:10.5281/zenodo.21422934）
  - 语言无关的 token 预算子图抽取 + git co-change 边 + 「agent 自己写内容哈希键的语义摘要」自富化 + 编辑环工具（预算内读符号、blast-radius 影响面、diff→符号）。
  - 9 仓库平均 hit@10：**lexical 0.602 → 信号叠加 0.733**。
  - 明确方法论：**逐个信号验证「这个信号值不值得它的 token」**，不要一次堆满。

- **How Should Agents See Code? Rethinking Code Representations for Agentic SE**
  （2026-11-05, arXiv:2611.07286）
  - 五种 representation workflow（AST / call graph / 模块依赖 / 文档增强检索 / 混合），以 Claude Code + Haiku 4.5 对比裸工具基线。
  - LinuxFLBench 定位：**五种全部提升 recall@10（0.757–0.829 vs 0.717），token 降 25–39%**。
  - SWE-bench Pro 修 bug：解决率 44.3–50.6% vs 基线**基本持平**。
  - 结论：**仓库地图是「省 token 的定位工具」，不是「提升写码正确率」的银弹**；定位是瓶颈时收益最大。

- **OmniGraph: Local-First Polyglot Code Graphs and Change-Aware Notes**
  （2026-12-22, doi:10.5281/zenodo.25537373）
  - 单个 SQLite 文件、**索引阶段零 LLM**；AST anchor 做「变更感知」：50 个真实 Python commit，AST anchor 精确标出 25 个真正改了函数逻辑的（F1 1.00），而文件哈希会把所有 commit 都标成失效。
  - SWE-bench Lite 224 例盲测：**检索 alone 78.1% File Acc@5 vs BM25 63.4%**，但**大部分领先来自「把测试文件降权」**，只有模块级领先是稳健的。
  - **重要成本结论**：Claude Code 预加载 MCP schema 时，MCP server 比「不用工具」多花 **54%–170% token**；同一能力做成 **CLI skill 比 MCP 少 20%，对大模型省 44%**。

- **Deterministic Context Maps (DCM)**
  （2026-11-04, doi:10.63363/aijfr.2026.v07i06.8742）
  - 仓库内**版本化**的 `key → pointer`（键是项目稳定词：功能/概念/符号/配置，值是文件路径+锚点，**不塞正文**），CI 合并即更新，所以新鲜度由构造保证。
  - 键未命中就回退普通 agentic 搜索，并**把未命中记为候选键**（自改进）。
  - 痛点描述与我们高度一致：每个新会话、每个 agent、每个反复出现的键都要重新付一次「探索税」。

### 2.2 强负结果 / 警示（很值得听）

- **When Structure Hurts and Meaning Helps**（2026-12-02, arXiv:2612.04270）
  - 129 题 bug 定位：**关键词搜标识符**把 gold function 放进 top-5 的比例 48.7%；
    **任何 PPR 变体（含更丰富 AST 图）都更差，31.6–36.8%（p≤0.003 每对比较）**。
  - 47% 的题是自然语言描述，此时最好的结构/词法方法只有 29.1%。
  - 结构图上的节点 embedding 高度同质（cos 0.988），与代码文本几乎无关（r=0.03）。
  - 反手：**用现成 embedding 模型嵌 issue 文本，gold file top-10 命中 96.6%（关键词 83.8%，p=0.0001）**，与关键词融合后 gold function top-10 71.8%。
  - 教训：**PageRank 式「静态图重要度」在 agent 有 grep 的情况下并不划算；语义（embedding / 自然语言）比结构更值钱。**

- **Do Code Graphs Help Coding Agents Find Code?（TypeTrace，预注册评估）**（2026-11-19, doi:10.5281/zenodo.24363177）
  - 拿三个 TypeScript 仓库（6k–763k 行，64 任务）比：类型检查器解析的 call graph + lexical/dense，Recall@10 0.33–0.69，两个流行开源 code-graph 工具 ≤0.31。
  - **call graph 自身的边际贡献是有条件的**：TS 上 +0.24/+0.05/+0.16 Recall@10，集中在跨模块任务（Holm p=0.019）。
  - 且明确指出 MCP code-graph 工具宣传的「省 63× token」换了基线。
  - 教训：**图的收益要挂在「词法检索」之上算增量，别单独吹。**

- **Navigating Code Knowledge Graphs to Optimise LLM Token Budgets**（2026-12-01 综述，25 篇）
  - 现有方法三选一：① request-agnostic 的静态图排序；② LLM 驱动的 agent 循环（成本/延迟无界）；③ 抽图上下文但**没有显式 token 预算**。
  - 正式提出 **token-budgeted repository retrieval** 这个问题设定，方案（GraphMind）尚未实现。
  - 这是目前最明确的研究空位，也是 mizar 该直奔的坐标。

- **HRONO: 分层知识库**（2026-11-11）
  - 把异构来源按语法感知切片聚类成主题摘要树（brief），增量更新，同时以「召回页 + 导出地图」两种形式给 agent。
  - 对照：纯代码、扁平检索、生成式 wiki、代码知识图谱、**repository map** 五种做法。
  - 教训：预生成 LLM 摘要（wiki/brief 树）有增量维护与成本问题，mizar 现在不适合走这条。

## 3. 共识提炼

1. **地图的价值主要是「省 token 的定位」**，不是提高写码正确率；定位是瓶颈的场景（找文件、找函数、跨模块）收益最大，token −25~−39%。
2. **最划算的一层是「签名 + 行号 + 按相关度排序 + token 预算」**（AST-compressed 那篇的 0.527 Acc@1 就是这一层）。
3. **堆图信号要谨慎**：call/control-flow 边在小模型上负收益；PPR 静态排序在有 grep 的 agent 面前输给关键词。
4. **token 预算必须显式**，而不是「按文件数截断」（综述点名的空位）。
5. **传输入口要便宜**：MCP schema 很贵（+54~170% token），CLI/内置工具更省（−44%）。mizar 现在「内置工具 + 斜杠命令」的形态是对的，**不要为了 repo map 引入 MCP server**。
6. **变更感知值得做但要用 AST anchor/符号哈希**，文件级哈希太钝（会把所有 commit 都判成失效）。
7. **降权测试文件能白捡一截指标**（OmniGraph 的领先主要来自这里）。
8. 语义（embedding / 自然语言）在「自然语言描述的 issue」上远胜结构（29.1% vs 96.6% top-10），这块要留给检索层，而不是硬塞进 repo map。

## 4. 对 mizar 的建议（分阶段）

### P0 — 符号级 + token 预算（直接照抄论文最优配置）

- `internal/repo`：给 `Build` 增加**轻量符号抽取**（不引 tree-sitter，用各语言的正则/AST 抽取顶层声明）：
  - Go：`func` / `type` / `const` / `var` 顶层声明 + 行号区间（可直接用 stdlib `go/parser`，零依赖、最准）。
  - TS/JS：`class` / `function` / `interface` / `export const` + 行号。
  - Python：`def` / `class` + 行号。
  - 其余语言退化为「文件级」条目（保持现在的行为）。
- 新工具参数：`repo_map {"path":".","query":"issue 文本","tokens":1500}`：
  - 打分 = 符号名/文件名/路径与 query token 的匹配（词法，参考 Aider 的 IDF 加权，但**不做 PPR**——负结果太硬）。
  - 按分数 per-token 填充，**预算用 token 而不是文件数**（默认 1500 tokens ≈ 4k chars，可调）。
  - 输出格式：`path (L120-160): func (a *Agent) Run(ctx) error`，测试文件单独降权/折叠。
  - `query` 为空时退化为「按目录 + 大小」的结构视图（保持现有 `/repomap` 体验）。
- `/repomap <dir> [query]`：同步支持。

### P1 — 缓存 + 变更感知

- 结果缓存到 `~/.mizar/cache/repomap/<sha1(abs path)>.json`，按 **文件 mtime+size** 判定失效，只重算变更文件（AST anchor 级别的失效判断留到 P2）。
- 摘要注入继续走 volatile（已实现），只放「顶层结构 + 语言分布 + 入口清单」，**不要**把符号地图塞进系统提示（那是按需取的工具结果）。

### P2 — 可选增强（有数据支持再上）

- 与 hmem 打通：`query` 走语义检索（embedding）而不是纯词法 —— **只对自然语言 issue 有明显收益**，属于检索层而非地图层。
- 把「关键入口/模块边界」按 DCM 思路沉淀成仓库内 `docs/repomap.keys.json`（key → pointer），由 `/repomap save` 生成，命中即省一轮搜索。

### 明确不做

- 不做全量 call graph / 控制流图（论文负收益 + 解析成本高）。
- 不做 LLM 预生成 wiki/brief 树（成本与新鲜度不划算）。
- 不为仓库地图引入 MCP server（token 开销实测最差）。

## 5. 参考链接

- AST-Compressed Code Graphs: https://doi.org/10.5281/zenodo.23927441
- cgraphy (token-budgeted code KG): https://doi.org/10.5281/zenodo.21422934
- How Should Agents See Code?: https://doi.org/10.48550/arxiv.2611.07286
- OmniGraph: https://doi.org/10.5281/zenodo.25537373
- Deterministic Context Maps: https://doi.org/10.63363/aijfr.2026.v07i06.8742
- When Structure Hurts and Meaning Helps: https://doi.org/10.48550/arxiv.2612.04270
- TypeTrace / Do Code Graphs Help Coding Agents Find Code?: https://doi.org/10.5281/zenodo.24363177
- Navigating Code Knowledge Graphs to Optimise LLM Token Budgets: https://doi.org/10.55041/ijsrem70490
- HRONO: https://doi.org/10.70286/isu-11.11.2026.009

## 6. 落地进度（2026-12-30 当日实现）

### P0 ✅ 已完成

- `internal/repo/symbols.go`：顶层符号抽取——Go 走 stdlib `go/parser`（func/method/type/const/var，
  带接收者基数如 `Foo.Do` 与行号区间），TS/JS/Python 走逐行正则（只抽顶层，缩进视为嵌套）；
  签名统一压成一行（到 `{` 为止，多行签名会被拼回）。`IsTestFile` 同层判定。
- `internal/repo/rank.go`：`RenderQuery(query, tokens)` —— query 分词（驼峰/下划线拆分 + CJK 2-gram
  + 停用词）→ 符号名/路径的 IDF 加权命中 → **测试文件 ×0.25 降权** → 按 token 预算填充
  （默认 1500，`estimateTokens`：ASCII 4 字符/token、CJK 1 字/token）→ 按文件聚合输出
  `路径` + `L起-止 签名`；无命中时给可操作提示；空 query 退化结构视图。
- 入口：`repo_map {"query":"…","tokens":1500}`（`internal/builtins/repo.go`）、
  `/repomap [dir] -- <query>`（`cmd/mizar/repomapcmd.go`）。
- 真实仓库实测（mizar 自身）：774 文件 / 6296 符号；`query「系统提示 volatile 注入」` 500 token
  预算下前 5 个文件就是 `agent/loop.go`、`system_admission.go`、`hookbus.go`；
  `query「a2a relay 中转 转发」` 首个文件就是 `internal/assets/extensions/a2a.ts` 的 relay 函数群。

### P1 ✅ 已完成

- `internal/repo/cache.go`：符号缓存 `~/.mizar/cache/repomap/<sha1(仓库绝对路径)>.json`，
  **按文件 size+mtime 失效**，只重算变更过的文件；已删除文件条目顺带清理；
  坏缓存 / 没有家目录一律当「无缓存」，绝不报错（缓存只是加速）。
- 实测：冷启 20ms（774 文件），二次加载 18ms 且 774/774 命中；改 1 个文件 → 只重算那个。

### 未做（P2，留待需要时）

- 与 hmem 的语义检索打通（只对自然语言 issue 有明显收益，属于检索层）。
- `/repomap save` 生成 `docs/repomap.keys.json`（DCM 式 key → pointer）。

### 明确不做

全量 call graph / 控制流图（负收益）、LLM 预生成 wiki/brief 树、为仓库地图引入 MCP server。
