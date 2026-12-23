# 自愈规则引擎（Hook Chains）

事件驱动的失败恢复层，借鉴 openclaude `docs/hook-chains.md`，与 mizar 的
`hookbus`（Go 守不变量、TS 出策略）分层一致。

## 默认关闭

必须同时满足两个条件才生效：

1. 配置文件 `~/.mizar/hook-chains.json` 中 `"enabled": true`；
2. 环境变量 `MIZAR_ENABLE_HOOK_CHAINS=1`。

可用 `MIZAR_HOOK_CHAINS_CONFIG_PATH` 覆盖配置路径。配置缺失或非法时 fail-closed（保持关闭）。

## 配置示例

```json
{
  "version": 1,
  "enabled": true,
  "max_chain_depth": 2,
  "default_cooldown_ms": 30000,
  "default_dedup_window_ms": 30000,
  "rules": [
    {
      "id": "tool-timeout-hint",
      "enabled": true,
      "trigger": { "event": "ToolResult", "outcome": "failed" },
      "condition": {
        "tool_names": ["bash"],
        "error_includes": ["timeout"]
      },
      "actions": [
        {
          "type": "volatile.append",
          "prompt_template": "检测到 ${TOOL} 超时：${ERROR}；建议拆小命令或加 timeout 参数。"
        }
      ]
    }
  ]
}
```

## 事件与字段

- 触发事件：`ToolResult`（`outcome=success|failed`）、`Error`（`outcome=failed`）。
- 条件匹配：`tool_names`、`error_includes`、`event_field_equals`（点路径扁平键）。
- 模板变量：`${EVENT}` / `${OUTCOME}` / `${RULE_ID}` / `${TOOL}` / `${ERROR}`。

## 受控动作（不执行任意 shell）

| type | 对应 hookbus 动作 | 说明 |
|---|---|---|
| `volatile.append` | `volatile.append` | 追加到 volatile 层（≤2000 字符） |
| `delegation.hint` | `delegation.hint` | 委派策略提示 |
| `tool.decision` | `tool.decision` | `deny` / `allow` + 原因 |
| `compaction.keep` | `compaction.keep` | 压缩保留 token 收紧（只收紧） |

所有动作最终都过 `hookbus.ParseActions` 校验，未知动作硬拒绝。

## 四重护栏

- `max_chain_depth`（默认 2，上限 10）：防规则互相触发导致递归放大；
- `cooldown_ms`（默认 30s）：每条规则的最小触发间隔；
- `dedup_window_ms`（默认 30s）：基于事件指纹的动作去重，且**执行前写入**以防并发重复触发；
- 失败不破坏会话：配置非法、动作非法、受限动作均只记诊断日志，主流程零影响。

## 相关文件

- `internal/hookchains/hookchains.go` — 规则解析、条件匹配、护栏与动作生成
- `internal/agent/hooks.go` — `ToolResult` / `Error` 事件派发与受控动作落地
- `cmd/mizar/hookchain_adapter.go` — 包边界适配（避免子包反向依赖 agent）
