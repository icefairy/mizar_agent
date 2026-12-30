# 知乎文章：给 AI Agent 画一张「仓库地图」——mizar 的 repo_map 设计笔记

> 存稿位置：docs/zhihu-repomap.md。可直接复制到知乎编辑器，标题任选其一。
> 配套封面：docs/zhihu-repomap-cover.png（1200×675）；重绘用 `python3 scripts/gen_zhihu_cover_repomap.py [输出路径]`。

## 标题候选

1. 让 AI 少烧一半 token 的第一步：给它一张「仓库地图」
2. 你的 Coding Agent 还在 grep 乱撞？我给它做了张符号级地图：785 个文件、6400 个符号，500 token 定位到函数
3. 仓库地图不是文件清单：为什么只做「签名 + 行号 + token 预算」就够了
4. 我翻了 2026 下半年 8 篇论文，把 Agent 的「代码导航」这件事重做了一遍

---

## 正文

先说一个每天都在发生的场景。

你打开一个新仓库，问 Agent：「系统提示的 volatile 注入是在哪实现的？」

它的第一步通常是 `grep`。撞对了，一轮定位；撞错了，`prompt.go`、`system.go`、`context.go` 挨个打开——这几个文件加起来几千行，全读进来，token 白烧，还容易读偏。

AI Coding Agent 的瓶颈很多时候不在「写代码」，而在「找代码」。找错了，后面全是白干。

所以我给开阳（Mizar）做了个 `repo_map`。这篇讲它的特性、设计取舍，以及背后那些**反直觉的论文数据**——有些结论跟我一开始想做的正好相反。

---

### 一、一张地图，两种形态

**结构视图**（不带 query）：给 Agent 一个坐标系，一屏看完「这是什么项目」。

```
## Repo Map (/data/codes/mizar)

简介: 开阳 (Mizar) 是一个极简、零依赖、单文件、可自举的 AI Agent 框架。

目录 76 个 / 文件 791 个

### 顶层目录（按文件数）
  internal/                    585 文件（一级子目录 44 个）
  cmd/                         127 文件（一级子目录 2 个）
  docs/                         36 文件（一级子目录 1 个）
  tools/                        14 文件（一级子目录 3 个）
  scripts/                       8 文件

### 重要文件
  - README.md (26 KB)
  - go.mod (3 KB)
  - Makefile (15 KB)
  - cmd/mizar/main.go (213 KB)
```

**符号级相关度地图**（带 `query`）：这才是重头戏。它直接回答「**哪些文件里的哪几个函数**跟这件事相关」。

上面那个问题，500 token 预算下的真实输出（791 文件 / 6439 个符号里筛出来的）：

```
## Repo Map · query「系统提示 volatile 注入」· 预算 500 tokens（791 文件 / 6439 符号）

### internal/agent/hook_actions.go
  L60-73 func (a *Agent) hookVolatileExtra() string

### internal/agent/loop.go
  L598-600 func (a *Agent) VolatilePrompt() string
  L624-738 func (a *Agent) buildVolatileSection() string

### internal/agent/system_admission.go
  L24 volatileBudgetDefault = 24000 // volatile 单条 user 消息字符上限（~6K token）
  L31-36 func VolatileBudget() int
  L93-110 func (g *cacheAffinityGuard) checkVolatile(s string, budget int) string

### internal/agent/volatile_prompt_test.go
  L11-31 func TestVolatileNotInSystem(t *testing.T)
```

看到没有：**路径 + 行号区间 + 一行签名**。Agent 拿到这张地图，下一步就是 `read` 那个文件的 624-738 行，一次命中，不用先把 213KB 的 `main.go` 读一遍。

---

### 二、六个设计选择（和它们的论文依据）

#### 1. 只做「签名 + 行号」，**不做** call graph

我一开始想做调用图——毕竟「代码图谱」听着高级。翻了论文之后改主意了。

- 有篇 2026-11 的 **AST-Compressed Code Graphs** 研究拿 2k token 预算做对比：
  **纯签名地图 file Acc@1 = 0.527**，而「函数片段 RAG」只有 0.380，「裸 top-k 文件」0.280，BM25 0.267。
  **再加 call 边 / 控制流计数反而更差**：file −0.04、function −0.09。
- 更狠的是 **When Structure Hurts and Meaning Helps**（129 题 bug 定位）：
  关键词搜标识符能把 gold function 放进 top-5 的占 **48.7%**，而**任何 PPR 变体（包括更丰富的 AST 图）都只有 31.6–36.8%**。

结论：**在 Agent 手上有 grep 的情况下，静态图重要度并不划算。**
所以 mizar 的打分就是老老实实的**词法**：query 分词（拆驼峰/下划线、中文 2-gram、去停用词）后，在**符号名**和**文件路径**里做 IDF 加权命中。零模型、零索引、零额外依赖。

#### 2. 预算按 **token**，不按文件数

写工具时最省事的做法是 `maxFiles: 20`——截断得整齐，但跟模型的实际成本没关系：20 个 5 行的小文件可能 300 token，20 个大文件的签名能到 8000 token。

而 2026-12 那篇 **Navigating Code Knowledge Graphs to Optimise LLM Token Budgets**（25 篇综述）把「**token-budgeted repository retrieval**」直接点名为研究空位。

mizar 的做法：`tokens` 参数显式给预算（**默认 1500**，可给 300/500/2000），填充时按「**每 token 得分**」从高到低塞，塞到预算就停。
字符→token 的估算是朴素的（ASCII 4 字符/token、中文 1 字/token），够了，不用请 tokenizer。

#### 3. 测试文件 ×0.25 降权

这条来自 **OmniGraph**（SWE-bench Lite 224 例盲测）：它的检索领先 BM25 一大截（78.1% vs 63.4% File Acc@5），但作者诚实地指出——**大部分领先来自「把测试文件降权」**。

纯赚的一截，照抄。你要找「volatile 怎么注入」，先给你实现，再给你测试。

#### 4. 不引 tree-sitter：符号抽取要零依赖

仓库地图是给「单个静态二进制」的 Agent 用的，不能为了它塞进一个解析器框架。所以：

| 语言 | 怎么抽 | 精度 |
|---|---|---|
| Go | stdlib `go/parser` | 最准（能拿到接收者，输出 `func (a *Agent) VolatilePrompt() string`）|
| TS / JS / Python | 逐行正则，**只抽顶层**（缩进视为嵌套） | 够用，误差只在行号区间的尾巴 |
| 其它 | 不抽，退化成文件级条目 | 保持原行为 |

超过 512KB 的文件直接跳过抽符号（生成物、压缩过的 JS 抽了也没意义），签名一律压成单行、≤120 字符——**输出预算友好**。

#### 5. 缓存按 `size + mtime` 失效，只重算变更文件

符号索引落在 `~/.mizar/cache/repomap/<sha1(仓库绝对路径)>.json`。
判失效用**文件 size + mtime**，不读全文算哈希——「只重算变过的那一个文件」的收益，不能被哈希自己吃掉一半。

包内实测：**774 个文件冷启 ~20ms，第二次 ~18ms 且 774/774 全命中；改 1 个文件就只重算那 1 个。**
缓存是纯加速：读不到 / 坏了 / 版本不符，一律当「没有缓存」，重新扫一遍，**绝不报错**。

#### 6. 摘要进 `volatile` 层，**不进 system**

Mizar 有「前缀缓存不变式」这条硬契约：system 消息一改，后面全部历史的前缀缓存就作废，钱直接烧掉。

所以进入新项目（或 `/cd` 切目录）时自动生成的**仓库地图摘要**（≤800 字符：语言分布 + 顶层目录统计 + 清单/入口文件）放在 **volatile user 消息**里，而不是塞进 system。摘要随工作目录变，前缀不动。

顺便说，摘要只在「像代码项目」时才生成（有 `.git` 或顶层有源码文件），家目录、`/data` 这种容器目录直接跳过——不在那儿白扫一遍。

---

### 三、人和模型看到的是同一份地图

- **给模型的**：工具 `repo_map {"query":"…","tokens":1500}`
- **给人的**：斜杠命令 `/repomap -- <关键词>`（TUI 里自己看一眼，不用绕道让模型去调工具）
- 两者走**同一套** `repo.Build` 实现：人看到的就是模型看到的。

还有一个刻意的决定：**repo map 不做成 MCP server。**
OmniGraph 实测过这件事——客户端预加载 MCP schema 时，MCP server 比「不用工具」要多花 **54%–170% token**；同样的能力做成 CLI 形态能少 20%，对大模型少 44%。地图这种「每次都想调、schema 还不小」的工具，恰恰是最不该走 MCP 的。

---

### 四、明确不做的事（克制也是设计）

- ❌ **全量 call graph / 控制流图** —— 论文实测负收益，解析成本还高
- ❌ **LLM 预生成 wiki / brief 树** —— 增量和新鲜度都不划算
- ❌ **PPR 式静态图重要度** —— 有 grep 的 Agent 面前输给关键词
- ❌ **把 embedding 硬塞进地图** —— 语义是**检索层**的事：自然语言描述的 issue 上，现成 embedding 模型 top-10 命中 96.6%，而最好的结构/词法方法只有 29.1%。要打通就和 hmem 的语义检索打通，别塞进地图层

还有一句从论文里抄来的、值得贴在墙上的话：
**仓库地图是「省 token 的定位工具」，不是「提升写码正确率」的银弹。**
定位是瓶颈的场景（找文件、找函数、跨模块）收益最大，实测 token −25~−39%；瓶颈不在这儿时，它帮不上大忙。别把它当魔法。

---

### 五、怎么用

```bash
/repomap                            # 结构视图（当前目录，最多 20 个顶层目录）
/repomap /path/to/repo              # 指定目录
/repomap -- 前缀缓存 怎么保证        # 符号级相关度地图（默认 1500 token 预算）
/repomap <dir> -- <query>

# 命令行单独调（能进管道、能塞进 bash 循环）
mizar -tool repo_map -tool-args '{"query":"a2a 中转 转发","tokens":800}'
```

那个 `mizar -tool` 是我最喜欢的偷懒设计：内置工具能当命令行程序单独调，stdout 只有结果本身。

---

### 六、数据来源（都在这儿，自己看）

- AST-Compressed Code Graphs for Gemma 4 Agents — doi:10.5281/zenodo.23927441
- cgraphy: Which Graph Signals Pay for Their Tokens? — doi:10.5281/zenodo.21422934
- How Should Agents See Code? Rethinking Code Representations for Agentic SE — arXiv:2611.07286
- OmniGraph: Local-First Polyglot Code Graphs and Change-Aware Notes — doi:10.5281/zenodo.25537373
- Deterministic Context Maps (DCM) — doi:10.63363/aijfr.2026.v07i06.8742
- When Structure Hurts and Meaning Helps — arXiv:2612.04270
- TypeTrace / Do Code Graphs Help Coding Agents Find Code? — doi:10.5281/zenodo.24363177
- Navigating Code Knowledge Graphs to Optimise LLM Token Budgets（综述）— doi:10.55041/ijsrem70490

（完整调研笔记我放在仓库里了：`docs/repomap-research-2026-12-30.md`，正反结果都记。）

---

### 最后

**开阳（Mizar）** 是我一个人写的 AI Agent 框架：Go 写的单文件二进制，约 90MB，拷过去 `chmod +x` 就能跑，没有 npm / Python / Docker，还内嵌了 tcc（800KB）和可选内嵌的 Zig 工具链，内网现场就能编 C。

`repo_map` 是它最近的一个小功能，加上去只为了少烧 token、少读错文件。真要说野心，就是这句话：**每个新会话的第一次探索，不该由模型来交税。**

- 仓库：https://github.com/icefairy/mizar_agent （Gitee 镜像 https://gitee.com/icefairy/mizar ）
- 你已经有一张「仓库地图」的做法？或者觉得哪块我做反了？评论区聊聊，或者提 issue。
