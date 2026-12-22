// @version 1.0.0
/**
 * 内置默认上下文策略（模板，默认不注入任何内容）。
 *
 * 用户现场自演化：复制本文件到 ~/.mizar/policies/context.ts 并修改
 * policy_llm_request 的返回，即可在不重新编译 Mizar 的前提下调整 volatile 注入。
 *
 * 不变量：本函数只返回决策 JSON，不改 Go 侧会话真相/前缀缓存边界；
 * 返回 volatile_extra 会追加到 volatile 层（不进历史，不动 system 前缀）。
 */
export function policy_llm_request(ctx: string): string {
  return JSON.stringify({ volatile_extra: "" });
}
