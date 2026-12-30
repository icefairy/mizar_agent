package agent

// repo_mapprompt.go —— 仓库地图摘要的自动注入（volatile 层）。
//
// 为什么需要：进入一个**没有项目技能**的新项目时，模型第一反应是 grep/find 乱撞。
// 启动（或 /cd 切换目录）时自动生成一份紧凑摘要塞进 volatile 层，模型开局就有
// 坐标系：语言分布 / 顶层目录 / 清单入口文件。完整地图仍由 repo_map 工具按需取。
//
// 为什么放 volatile 而不是 system：摘要随工作目录变化，放 system 会改写 messages[0]、
// 作废其后全部历史的前缀缓存（见 loop.go 的 systemAdmission 说明）。

import (
	"os"
	"path/filepath"
	"strings"

	"mizar/internal/repo"
)

// repoMapSummaryMaxChars 摘要字符上限（volatile 有预算，宁少勿多）。
const repoMapSummaryMaxChars = 800

// RepoMapSummary 生成注入用的仓库地图摘要；不像代码项目时返回空串。
// 任何错误都吞掉返回空串——绝不因为「画不出地图」而影响启动。
func RepoMapSummary(dir string) string {
	if !looksLikeCodeProject(dir) {
		return ""
	}
	rm, err := repo.Build(dir)
	if err != nil {
		return ""
	}
	return rm.Summary(repoMapSummaryMaxChars)
}

// looksLikeCodeProject 快速判断目录值不值得扫：不是家目录，且有 .git 或顶层有源码文件。
// 目的：避免在家目录、/data 这类「容器目录」上白扫一遍。
func looksLikeCodeProject(dir string) bool {
	if dir == "" {
		return false
	}
	if home, err := os.UserHomeDir(); err == nil && filepath.Clean(home) == filepath.Clean(dir) {
		return false
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		return true
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	n := 0
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		switch strings.ToLower(filepath.Ext(e.Name())) {
		case ".go", ".py", ".js", ".ts", ".tsx", ".jsx", ".rs", ".java",
			".c", ".cc", ".cpp", ".rb", ".php", ".sh", ".cs", ".kt", ".swift":
			if n++; n >= 1 {
				return true
			}
		}
	}
	return false
}
