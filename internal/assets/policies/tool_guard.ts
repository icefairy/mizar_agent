// @version 1.0.0
/** 内置默认工具裁决策略模板：放行所有调用（可复制后改为 deny/rewrite）。 */
export function policy_tool_decision(ctx: string): string {
  return JSON.stringify({ decision: "allow" });
}
