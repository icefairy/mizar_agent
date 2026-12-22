// @version 1.0.0
/** 内置默认压缩策略模板：不改动 Compactor 行为（返回空决策）。 */
export function policy_compaction_before(ctx: string): string {
  return JSON.stringify({});
}
