package main

// ctxwindow.go —— 上下文窗口「按模型取值」的共用逻辑。
//
// 背景：原来全局只有一个 context_window（压缩触发线），但各模型上限差一个数量级
// （32K / 128K / 1M）。全局配小了白扔上下文，配大了（小模型场景）会持续撞 400。
//
// 现在的口径：
//   - model_context_windows: {模型名: 窗口}  —— 模型专属，优先级最高
//   - providers[].context_window            —— 该供应商的覆盖（兼容已有字段）
//   - context_window                        —— 全局兜底值
//   - DefaultContextWindow                  —— 都没配时的默认
//
// 于是「切模型」这一步必须重算窗口，否则 /model 换到 32K 的模型还按 1M 算。
// 本文件把这个重算收敛成一个函数，各切换点（/model、/provider use、/config、
// /reload、WebUI）都调它，避免各处自己拼一套。

import (
	"fmt"
	"sort"
	"strings"

	"mizar/internal/agent"
	"mizar/internal/config"
)

// applyEffectiveWindow 按当前模型重算上下文窗口，写回 *ctxWindow 并同步压缩器。
//
// providerWindow 传 0 时按 cfg.ActiveProviderWindow() 取（通常都这么用）。
// 返回实际生效的窗口值。
func applyEffectiveWindow(cfg *config.Config, model string, ctxWindow *int, a *agent.Agent) int {
	pw := 0
	if cfg != nil {
		pw = cfg.ActiveProviderWindow()
	}
	w := cfg.EffectiveContextWindow(model, pw)
	if ctxWindow != nil {
		*ctxWindow = w
	}
	if a != nil && a.Compactor != nil {
		a.Compactor.TuneForWindow(w)
	}
	return w
}

// windowSource 说明当前生效窗口的来源（给用户看，排障时最省时间）。
func windowSource(cfg *config.Config, model string) string {
	if cfg == nil {
		return "默认值"
	}
	if _, ok := cfg.ModelContextWindowOf(model); ok {
		return "模型专属（model_context_windows）"
	}
	if pw := cfg.ActiveProviderWindow(); pw > 0 {
		return "供应商覆盖（providers[].context_window）"
	}
	if cfg.ContextWindow > 0 {
		return "全局（context_window）"
	}
	return "默认值"
}

// renderModelWindows 渲染 model_context_windows 的当前内容（/config 显示用）。
// 按模型名排序，输出 `名称=窗口` 逗号分隔，便于再粘回 /config 修改。
func renderModelWindows(cfg *config.Config) string {
	if cfg == nil || len(cfg.ModelContextWindows) == 0 {
		return "（未设置，全部走全局 context_window）"
	}
	names := make([]string, 0, len(cfg.ModelContextWindows))
	for k := range cfg.ModelContextWindows {
		names = append(names, k)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, n := range names {
		parts = append(parts, fmt.Sprintf("%s=%d", n, cfg.ModelContextWindows[n]))
	}
	return strings.Join(parts, ",")
}

// applyModelWindows 解析并应用 `/config model_context_windows <设置>`。
//
// 设置语法（与显示格式一致，可复制粘贴回改）：
//
//	model_context_windows gpt-4o=128000,qwen3=262144   设置/覆盖两项
//	model_context_windows gpt-4o=default               删除该模型的专属值（回退全局）
//	model_context_windows all                          清空全部
//
// 校验：窗口必须在 4096-10000000 之间（与 /config context_window 同口径）。
func applyModelWindows(cfg *config.Config, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("用法: /config model_context_windows 模型=窗口[,...]（或 all 清空）")
	}
	if strings.EqualFold(raw, "all") || strings.EqualFold(raw, "clear") {
		n := len(cfg.ModelContextWindows)
		cfg.ModelContextWindows = nil
		return fmt.Sprintf("已清空 %d 个模型的专属窗口（全部回退全局）", n), nil
	}
	if cfg.ModelContextWindows == nil {
		cfg.ModelContextWindows = map[string]int{}
	}
	var sets, dels, skipped []string
	for _, item := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == '\n' || r == '\t' }) {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		name, val, ok := strings.Cut(item, "=")
		name = strings.TrimSpace(name)
		val = strings.TrimSpace(val)
		if !ok || name == "" {
			skipped = append(skipped, item)
			continue
		}
		if isUnsetToken(val) {
			if _, had := cfg.ModelContextWindows[name]; had {
				delete(cfg.ModelContextWindows, name)
				dels = append(dels, name)
			} else {
				skipped = append(skipped, item+"（本来就没设）")
			}
			continue
		}
		n, err := parseIntStrict(val)
		if err != nil || n < 4096 || n > 10_000_000 {
			skipped = append(skipped, item+"（窗口需为 4096-10000000 的整数）")
			continue
		}
		cfg.ModelContextWindows[name] = n
		sets = append(sets, fmt.Sprintf("%s=%d", name, n))
	}
	if len(sets) == 0 && len(dels) == 0 {
		return "", fmt.Errorf("没有可应用的项: %s", strings.Join(skipped, "; "))
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "模型专属窗口已更新: 设置 %d 项", len(sets))
	if len(sets) > 0 {
		fmt.Fprintf(&sb, "（%s）", strings.Join(sets, ", "))
	}
	if len(dels) > 0 {
		fmt.Fprintf(&sb, "，删除 %d 项（%s）", len(dels), strings.Join(dels, ", "))
	}
	if len(skipped) > 0 {
		fmt.Fprintf(&sb, "\n⚠ 跳过 %d 项: %s", len(skipped), strings.Join(skipped, "; "))
	}
	return sb.String(), nil
}
