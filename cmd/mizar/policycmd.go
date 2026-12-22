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
		Description: "TS 策略层管理：/policy 查看 · /policy reload 热重载 · /policy rollback <名> 回滚 · /policy metrics 遥测 · /policy path",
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
		return "", fmt.Errorf("未知 /policy 子命令 %q；支持: 查看 / reload / rollback <名> / metrics / path", sub)
	}
}
