package policy

import (
	"fmt"
	"os"
	"path/filepath"
)

// PromoteCandidate 把已通过影子评估的候选策略落盘为正式策略（旧版备份 .bak）。
func PromoteCandidate(candidatePath, targetPath string) error {
	src, err := os.ReadFile(candidatePath)
	if err != nil {
		return fmt.Errorf("读取候选策略失败: %w", err)
	}
	if ext := filepath.Ext(targetPath); ext != ".ts" {
		return fmt.Errorf("目标策略必须以 .ts 结尾: %s", targetPath)
	}
	if err := os.MkdirAll(filepath.Dir(targetPath), 0755); err != nil {
		return err
	}
	if old, err := os.ReadFile(targetPath); err == nil {
		if _, statErr := os.Stat(targetPath + ".bak"); statErr != nil {
			_ = os.WriteFile(targetPath+".bak", old, 0644)
		}
	}
	return os.WriteFile(targetPath, src, 0644)
}
