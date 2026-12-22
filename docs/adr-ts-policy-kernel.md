# ADR：TS 策略层接入 main loop（自演化策略内核）

## 背景与目标
mizar 是 Go 不可变底座 + goja 内置 TS 运行时。用户希望 Agent 核心能在**用户现场自演化**，不依赖发版，典型场景是缓存命中率掉档、上下文压缩反复失败这类强环境相关的问题。

因此不迁内核、不内嵌 Node，而是把「策略决策」从 Go 里分离出来，放到可热替换的 TS 策略层：

> **Go 守不变量与执行，TS 出策略与建议。**

## 决策点（最小集）
| 挂载点 | TS 回调 | 返回决策 JSON | Go 侧消费 |
|---|---|---|---|
| `LLMRequest` | `policy_llm_request(ctxJSON)` | `{"volatile_extra": "...", "max_volatile_chars": N}` | 追加到 volatile 层末尾（不进历史，不动 system/历史前缀） |
| `CompactionBefore` | `policy_compaction_before(ctxJSON)` | `{"keep_recent_tokens": N}` | 仅作为 Compactor.KeepRecentTokens 的收缩建议（有 clamp） |
| `ToolCallDecision` | `policy_tool_decision(ctxJSON)` | `{"decision":"allow|deny|rewrite", "reason": "...", "tool": "...", "args": "..."}` | 与 userhooks 同语义 |

`ctxJSON` 暴露：event、step、session_id、task、tool、args、est_tokens、context_window、keep_recent_tokens 等只读元信息。**不暴露完整消息历史**（避免策略层体积膨胀与敏感信息外泄）。

## 不变量（TS 改不动）
1. `system` / 历史 / `volatile` 分层边界：volatile 变化只失效本轮 turn，不破坏历史前缀缓存；
2. `tool_call` 与 `tool_result` 严格配对；
3. 压缩结果回写会话（`historyTrimmed` 不得断链）；
4. 权限门禁、askMu 串行化、并发槽与取消语义；
5. 会话真相与轨迹落盘。

策略返回值一律经 Go 侧 schema 校验；非法、超时或异常 → 忽略该条并回退默认行为，记日志。

## 加载与隔离
- 策略目录：`~/.mizar/policies/*.ts`（用户覆盖层），内置默认策略由 `//go:embed` 随二进制发布；
- 与插件体系分离：复用 `engine.CompileTS` + goja，但**只注册最小宿主子集**（`metrics_query` / `count_tokens` / `time_unix` / `log`），不给 `fs_write` / `shell_exec` / `http_*`；
- 热重载：按文件 mtime 触发，编译/运行失败则保留上一版快照（原子替换）；支持 `@version` 标注；
- 默认关闭：无策略文件时零行为变化。

## 自演化闭环（后续）
遥测（cache hit / compact_fail / summaryEchoRatio）→ 后台复盘产出候选策略 → 影子评估（在历史轨迹上回放，指标不低于基线）→ promote + 版本快照 + `/policy rollback`。

## 影响范围
- 新增 `internal/policy/`（加载器、schema、宿主子集）
- `internal/agent/hooks.go` / `loop.go`（决策回传，默认 nil 零变化）
- `cmd/mizar/main.go`（接线）
- `internal/assets/policies/`（内置默认策略）

---

# ADR 补充：统一 hook 总线（dsh 分层，2026-12-23）

## 演进动机
`internal/policy` 的 4 个固定决策点（LLMRequest / CompactionBefore / ToolCallDecision / PreDelegation）验证了「Go 守不变量、TS 出策略」可行，但每加一种策略能力仍要改 Go 的 struct 与调用点，与「用户现场自演化」相悖。

用户明确方向：**学 dsh——Go 只提供基础能力原语，TS 层用统一 hook 总线自由组合 hook 能力。**

## 新分层
- `internal/hookbus`：统一 hook 内核（注册表、事件派发、动作 schema 校验、Shield 不变量、单次动作上限 16 / 单文本 2000 字符）。
- TS 侧：`~/.mizar/extensions/*.ts` 用 `hook_on(event, cb)` 注册，cb 返回受控动作 JSON 数组（或单对象）。
- 旧 `internal/policy/*.ts` 保留兼容（4 个决策点继续生效），新能力优先写 hook_on。

## 受控动作白名单（Go 侧校验 + clamp）
| 动作 op | 能力 | 不变量 |
|---|---|---|
| `volatile.append` / `delegation.hint` | 追加 volatile 文本 | 2000 字符上限，只失效本轮 turn |
| `volatile.limit` | 限制 volatile 长度 | 上限 100000 |
| `tool.decision` | allow/deny 工具 | 走既有 tool_call 配对结果逻辑 |
| `tool.rewrite` | 改写 tool/args | 改写后经权限门禁与 guard 判定 |
| `compaction.keep` | 压缩保留 token 收紧 | 只收紧不放大，单次生效并复原 |
| `delegation.limit` | 子代理步数/超时收紧 | 只收紧不放大 |
| `state.set` | 持久化 KV（空值删键） | key≤256 / value≤4096 / 总量≤64KB |
| `metrics.query` | 只读遥测查询 | 注入 ctxJSON.metrics，无副作用 |

`ctxJSON` 注入实时 `metrics`（avg_hit_rate / min_hit_rate / compact_fails / avg_echo_ratio），策略可据此自适应。未知动作直接拒绝并记录，绝不执行；回调异常/超时只记日志不阻断主循环。

## 影响范围
- 新增 `internal/hookbus/`（内核 + 测试）
- `internal/plugins/hooks.go` / `loader.go`（hook_on 从私有 hookReg 迁到 hookbus，保留热重载快照/回滚）
- `internal/agent/hooks.go` / `hook_actions.go` / `loop.go`（HookActionSink 消费受控动作）
- `cmd/mizar/main.go`（接线 Shield，注入 metrics 与持久化 KV）
