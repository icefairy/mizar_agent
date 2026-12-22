# `ts` 分支能力总览：用户现场自演化（相对 `main`）

> 基线：`main` = `2fdd5b1`（移除 wasm 内核 + TUI 本会话历史无限）
> `ts` = `ffea4b1`，共 8 个提交、36 个文件、约 +2988 行，全量构建/测试通过，三远端（`origin` / `gitea` / `github`）已推送。
>
> 设计公理：**Go 守不变量与执行，TS 出策略与建议**。不内嵌 Node、不迁内核、不依赖发版。

---

## 一句话总结

`main` 的扩展方式是「写插件 → 调宿主函数」，`ts` 分支新增了第二条正交轴线：

> **在 Agent 主循环的关键决策点，用 TS 返回结构化受控动作，让 Agent 的行为策略在用户现场可热替换、可评估、可回滚、可自演化。**

它把「缓存命中率掉档」「上下文压缩反复失败」「工具误调用」「委派预算失控」这类**强环境相关、无法在发版时写死**的策略，从 Go 代码挪到用户可编辑的 `.ts` 文件里。

---

## 1. 统一 hook 总线（dsh 分层，核心能力）

学 [dsh](https://github.com/dsh) 的分层：**Go 提供基础能力原语，TS 用统一 `hook_on` 总线自由组合策略**。新增策略能力不再需要改 Go 的 struct 与调用点。

- 源码：`internal/hookbus/`（Registry / Dispatch / ParseActions / Shield）
- 挂载方式：`~/.mizar/extensions/*.ts` 中 `hook_on(event, cb)`；`cb(ctxJSON)` 返回动作 JSON（单对象或数组），经 `bridgeHook` 统一派发
- `ctxJSON` 注入实时只读 `metrics`（`samples` / `avg_hit_rate` / `min_hit_rate` / `compact_fails` / `avg_echo_ratio`），策略可据此自适应，且不暴露完整消息历史

### 受控动作白名单（Go 侧 schema 校验 + clamp）

| 动作 `op` | 能力 | Go 侧不变量 |
|---|---|---|
| `volatile.append` / `delegation.hint` | 向 volatile 层追加文本 | 单次 ≤2000 字符，只失效本轮 turn，不动 system/历史前缀 |
| `volatile.limit` | 收紧 volatile 长度 | ≤100000 |
| `tool.decision` | `allow` / `deny` 工具调用 | 走既有 tool_call 配对结果逻辑，配对不破损 |
| `tool.rewrite` | 改写 `tool` / `args` | 改写后仍经权限门禁与 guard 判定 |
| `compaction.keep` | 压缩保留 token 收紧 | 只收紧不放大，单次生效并复原 |
| `delegation.limit` | 子代理步数/超时收紧 | 只收紧不放大，单次消费 |
| `state.set` | 持久化 KV（空值删键） | key≤256 / value≤4096 / 总量≤64KB |
| `metrics.query` | 只读遥测查询 | 无副作用 |

**硬护栏**：未知动作直接拒绝并记日志，绝不执行；单事件动作数 ≤16；回调异常/超时只记日志不阻断主循环；`tool_call` 与 `tool_result` 严格配对、权限门禁、会话真相、轨迹落盘等不变量全部由 Go 守住。

### 现场示例
`/root/.mizar/extensions/hookbus_demo.ts`（已放置并自动热重载）：样本 ≥20 且平均缓存命中率 ≥92% 时注入稳定短提示；命中率下滑时保持 volatile 零变化，避免破坏前缀缓存。

```ts
hook_on("LLMRequest", (ctxJSON: string): string => {
  const ctx = JSON.parse(ctxJSON);
  if ((ctx.metrics?.samples || 0) >= 20 && (ctx.metrics?.avg_hit_rate || 0) >= 0.92) {
    return JSON.stringify([{ op: "volatile.append", text: "STABLE_CACHE_HINT" }]);
  }
  return "{}";
});
```

---

## 2. 旧 `internal/policy` 四决策点（保留兼容，作为 hook 总线的 sugar）

目录 `~/.mizar/policies/*.ts`，内置模板由 `//go:embed` 释放（只补缺不覆盖，保护用户改动）：

| 决策点 | TS 导出函数 | 返回决策 | Go 侧消费 |
|---|---|---|---|
| `LLMRequest` | `policy_llm_request` | `volatile_extra` / `max_volatile_chars` | 追加 volatile 层并按上限截断 |
| `CompactionBefore` | `policy_compaction_before` | `keep_recent_tokens` | 单次压缩收紧，defer 复原（不泄漏到后续轮） |
| `ToolCallDecision` | `policy_tool_decision` | `decision` / `reason` / `tool` / `args` | 与 userhooks 同语义，配对结果 |
| `PreDelegation` | `policy_pre_delegation` | `delegation_hint` / `max_subagent_steps` / `timeout_subagent_secs` | 提示追加 volatile、预算只收紧不放大 |

`ctxJSON` 含 `event / step / session_id / est_tokens / context_window / model / recent_hit_rate / compact_fails / keep_recent_tokens / tool / args`；宿主子集只读：`count_tokens` / `time_unix` / `log` / `metrics_query` / `policy_state_get` / `policy_state_set`，**不含 `fs_write` / `shell_exec` / `http_*`**。

---

## 3. 遥测与自演化闭环

- **遥测落盘**：`~/.mizar/logs/policy-telemetry.jsonl`（append-only JSONL，失败静默、零外部依赖）
  - `llm_usage`：`prompt_tokens` / `cached_tokens` / `hit_rate` / `volatile_extra_len`
  - `compact`：`compact_fail` / `summary_echo_ratio`（摘要复述原文重合度）/ `keep_recent_tokens`
- **影子评估**：`internal/policy/shadow.go` 在最近 500 条遥测上隔离编译候选策略回放，对比基线命中率与 volatile 字符增量。硬门禁：预计命中率跌幅 ≤1%、volatile 长度突变 >200 字符不超过 2 次、样本非空；保守估计 volatile 每增 10 万字符扣 1% 命中率（封顶 10%）
- **持久化状态**：`~/.mizar/policies/state.json`（按策略名 scope 隔离），让策略跨轮/热重载记住上次注入时间、命中率基线等

### `/policy` 命令族
| 命令 | 作用 |
|---|---|
| `/policy` | 列出生效策略、导出函数与版本 |
| `/policy reload` | 内容 sha256 热重载（同毫秒改写也能检出，异常保留上一版） |
| `/policy metrics` | 最近 200 条遥测汇总（平均/最低命中率、压缩失败数、摘要复述均值） |
| `/policy eval <候选.ts>` | 影子评估，**只评估不生效** |
| `/policy promote <候选.ts> [目标名]` | 达标才落盘为正式策略（旧版备份 `.bak`）并热重载；未达标直接拒绝 |
| `/policy rollback <名>` | 用 `.bak` 回滚并重载 |
| `/policy path` | 打印策略目录 |

闭环：**改 TS → `/policy eval` 回放评估 → `/policy promote` 达标生效 → 异常 `/policy rollback`**，全程不依赖发版。

---

## 4. 与 `main` 的能力对照

| 维度 | `main` (`2fdd5b1`) | `ts` (`ffea4b1`) |
|---|---|---|
| 扩展方式 | 插件 `tool_*` / `command_*` / `prompt_*` + `hook_on` 旁路观察（返回值仅记日志） | 新增 `hook_on` 受控动作总线 + `/policy` 策略层，hook 返回值可**受控生效** |
| 主循环可调项 | 编译期写死（volatile 注入、压缩阈值、工具裁决、委派预算） | 缓存命中率自适应注入、压缩 keep 收紧、工具 deny/rewrite、委派提示与预算收紧 |
| 上下文与压缩可观测 | 状态栏 / 日志 / `request_log` | 追加结构化遥测 JSONL + `metrics` 注入 hook 上下文 |
| 策略上线流程 | 改 Go → 重新编译 → 发版 | 改 TS → 热重载 → `/policy eval` 评估 → `/policy promote` 达标生效 / `rollback` 回退 |
| 策略安全边界 | 插件宿主函数集（含 I/O） | 独立最小宿主子集，白名单动作 + 硬 clamp + 单次消费复原 |
| 单二进制 / `CGO_ENABLED=0` | ✅ | ✅（goja 不变，不内嵌 Node） |

---

## 5. 解锁的新可能

1. **缓存命中率自愈**：命中率下滑时自动减少 volatile 注入、稳定前缀；回升后再逐步放开——针对本地 `time_context` 分钟级扰动的动态对冲。
2. **压缩有效性自适应**：`summary_echo_ratio` 高时策略自动收紧 `keep_recent_tokens` 或提示换压缩口径，避免「压缩后未变小」白烧摘要 LLM 调用。
3. **工具护栏现场演进**：按项目/会话动态 deny 危险命令或 rewrite 参数（如自动补 cwd、规范化路径），无需改权限门禁代码。
4. **委派预算动态调节**：长会话/高负载时由策略收紧子代理步数与超时，配合已有的并发槽/排队超时机制。
5. **用户专属 Agent 性格**：每个用户维护自己的 `~/.mizar/extensions/*.ts` 与 `~/.mizar/policies/*.ts`，行为策略随使用环境演化，而 Go 底座保持单一稳定二进制。
6. **面向未来的自动演化**：遥测 + 影子评估已备齐，下一步可接「后台复盘自动生成候选策略 → 自动 eval → 达标 promote」的无人值守闭环。

---

## 6. 架构与文档索引

- 详细设计：[docs/adr-ts-policy-kernel.md](adr-ts-policy-kernel.md)（含「统一 hook 总线」ADR 补充）
- hook 内核：`internal/hookbus/hookbus.go`
- 策略层：`internal/policy/`（加载器、schema、遥测、影子评估、持久化状态）
- 主循环接入：`internal/agent/hook_actions.go` / `loop.go` / `policy_context.go` / `telemetry.go`
- 接线：`cmd/mizar/main.go`（Shield 注入 + `bridgeHook` 统一派发）

## 7. 关键提交（main..ts）

| commit | 内容 |
|---|---|
| `0f067d9` | TS 策略层接入 main loop（goja 最小闭环 + ADR） |
| `647f1c9` | `/policy` 命令与内容哈希热重载 |
| `66d7833` | 遥测采集 + `metrics_query` + `/policy metrics` |
| `d388d55` | 影子评估 + `/policy eval|promote` 门禁 |
| `3baec1f` | 策略上下文喂饱 + 修 `KeepRecentTokens` 泄漏 + 压缩遥测 |
| `fe187cf` | PreDelegation 决策点 + 持久化策略状态 |
| `b26b596` | 统一 hook 总线（学 dsh 分层） |
| `ffea4b1` | 消除双触发，bridgeHook 统一注入 metrics |
