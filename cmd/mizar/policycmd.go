package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"mizar/internal/agent"
	"mizar/internal/policy"
)

// newPolicyCommand 构造 /policy 命令：查看、热重载、回滚与启用/禁用策略脚本。
//
// 用法：
//
//	/policy                 列出当前生效的策略、导出函数与版本
//	/policy reload          扫描策略目录并热重载（失败保留旧版）
//	/policy rollback <名>   把策略文件回滚到上一版备份（<名>.bak）
//	/policy path            打印策略目录路径（~/.mizar/policies）
func newPolicyCommand(pm *policy.Manager, tel *policy.Telemetry) agent.Command {
	return agent.Command{
		Name:        "policy",
		Description: "TS 策略层管理：/policy 查看 · /policy eval <文件> 影子评估 · /policy promote <文件> [目标名] 达标后启用 · /policy reload · /policy rollback <名> · /policy metrics · /policy path",
		Run: func(args string) (string, error) {
			return runPolicyDispatch(pm, tel, args)
		},
	}
}

func runPolicyDispatch(pm *policy.Manager, tel *policy.Telemetry, args string) (string, error) {
	fields := strings.Fields(strings.TrimSpace(args))
	sub := ""
	if len(fields) > 0 {
		sub = strings.ToLower(fields[0])
	}
	dir := pm.Dir()
	switch sub {
	case "":
		names := pm.Names()
		if len(names) == 0 {
			return "（当前无生效策略；模板位于 " + dir + "）", nil
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "生效策略 %d 个（%s）：\n", len(names), dir)
		for _, name := range names {
			info, ok := pm.Info(name)
			if !ok {
				continue
			}
			fmt.Fprintf(&sb, "  %-20s %s  导出: %s\n", name+".ts", info.VersionLabel(), strings.Join(info.Exports, ", "))
		}
		return strings.TrimRight(sb.String(), "\n"), nil
	case "reload":
		loaded, failed := pm.Reload()
		var sb strings.Builder
		fmt.Fprintf(&sb, "✓ 策略重载完成：新增/更新 %d 个", len(loaded))
		if len(loaded) > 0 {
			fmt.Fprintf(&sb, "（%s）", strings.Join(loaded, ", "))
		}
		if len(failed) > 0 {
			keys := make([]string, 0, len(failed))
			for k := range failed {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			sb.WriteString("\n⚠ 失败（保留上一版）：")
			for _, k := range keys {
				fmt.Fprintf(&sb, "\n  %s: %v", k, failed[k])
			}
		}
		return sb.String(), nil
	case "eval", "promote":
		if len(fields) < 2 {
			return "", fmt.Errorf("用法: /policy %s <候选.ts> [目标策略名]", sub)
		}
		cand := expandHome(strings.TrimSpace(fields[1]))
		src, err := os.ReadFile(cand)
		if err != nil {
			return "", fmt.Errorf("读取候选策略失败: %w", err)
		}
		evs, err := tel.Recent(500)
		if err != nil {
			evs = nil // 无遥测时 EvaluateShadow 会给「样本不足」的明确拒绝
		}
		rep, err := policy.EvaluateShadow(pm, cand, src, evs)
		if err != nil {
			return "", err
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "影子评估 %s：样本 %d · 基线命中率 %.1f%% → 预计 %.1f%% · volatile 增量 %d 字符\n",
			filepath.Base(cand), rep.Samples, rep.BaselineHit*100, rep.ProjectedHit*100, rep.DeltaVolatile)
		for _, w := range rep.Warnings {
			fmt.Fprintf(&sb, "  ⚠ %s\n", w)
		}
		for _, r := range rep.Reasons {
			fmt.Fprintf(&sb, "  %s\n", r)
		}
		if sub == "eval" {
			if rep.Passed {
				sb.WriteString("✓ 通过，可用 /policy promote <候选.ts> [目标名] 启用")
			} else {
				sb.WriteString("✗ 未通过，候选策略未被启用")
			}
			return strings.TrimRight(sb.String(), "\n"), nil
		}
		// promote：必须达标才落盘为正式策略
		if !rep.Passed {
			sb.WriteString("✗ 影子评估未通过，拒绝 promote")
			return strings.TrimRight(sb.String(), "\n"), nil
		}
		targetName := strings.TrimSuffix(filepath.Base(cand), filepath.Ext(cand))
		if len(fields) >= 3 {
			targetName = strings.TrimSuffix(strings.TrimSpace(fields[2]), ".ts")
		}
		if strings.ContainsAny(targetName, `/\`) || targetName == "" || targetName == "." || targetName == ".." {
			return "", fmt.Errorf("非法目标策略名: %q", targetName)
		}
		target := filepath.Join(dir, targetName+".ts")
		if err := policy.PromoteCandidate(cand, target); err != nil {
			return "", err
		}
		if _, errs := pm.Reload(); len(errs) > 0 {
			return "", fmt.Errorf("promote 已写入但重载失败: %v", errs[targetName])
		}
		sb.WriteString("✓ 已 promote 为 " + targetName + ".ts（旧版备份 .bak）")
		return strings.TrimRight(sb.String(), "\n"), nil
	case "path":
		return dir, nil
	case "metrics":
		evs, err := tel.Recent(200)
		if err != nil {
			return "（暂无遥测数据：" + err.Error() + "）", nil
		}
		s := policy.ComputeSummary(evs)
		return fmt.Sprintf("遥测（最近 %d 条，文件 %s）：\n  LLM 请求样本: %d\n  平均缓存命中率: %.1f%%  最低: %.1f%%\n  压缩失败: %d  摘要复述均值: %.0f%%",
			len(evs), tel.Path(), s.Samples, s.AvgHitRate*100, s.MinHitRate*100, s.CompactFails, s.AvgEchoRatio*100), nil
	case "rollback":
		if len(fields) < 2 {
			return "", fmt.Errorf("用法: /policy rollback <策略名>（将 <名>.bak 覆盖回 <名>.ts）")
		}
		name := strings.TrimSuffix(strings.TrimSpace(fields[1]), ".ts")
		if strings.ContainsAny(name, `/\`) || name == "" || name == "." || name == ".." {
			return "", fmt.Errorf("非法策略名: %q", name)
		}
		target := filepath.Join(dir, name+".ts")
		bak := target + ".bak"
		data, err := os.ReadFile(bak)
		if err != nil {
			return "", fmt.Errorf("找不到 %s 的备份（%s）: %w", name, bak, err)
		}
		if err := os.WriteFile(target, data, 0644); err != nil {
			return "", err
		}
		if _, errs := pm.Reload(); len(errs) > 0 {
			return "", fmt.Errorf("回滚文件已写入但重载失败: %v", errs[name])
		}
		return fmt.Sprintf("✓ 策略 %s 已回滚到上一版（%s）", name, bak), nil
	default:
		return "", fmt.Errorf("未知 /policy 子命令 %q；支持: 查看 / eval <候选.ts> / promote <候选.ts> [目标名] / reload / rollback <名> / metrics / path", sub)
	}
}
