package builtins

import (
	"os"
	"path/filepath"
	"strings"
)

// resolveSkillPath 按技能名在技能目录里定位 SKILL.md（跨分类）。
//
// 技能目录有两种布局（可混用）：
//   - 未分类：<skillsDir>/<name>/SKILL.md
//   - 分类：  <skillsDir>/<category>/<name>/SKILL.md（分类=父目录名，对齐 Hermes）
//
// name 也可写成 "cat/name" 或 "cat:name" 直接指定分类。
// 返回 (SKILL.md 绝对路径, 分类名)；找不到时 path 为空。
func resolveSkillPath(skillsDir, name string) (path, category string) {
	name = strings.TrimSpace(strings.ReplaceAll(name, ":", "/"))
	if name == "" {
		return "", ""
	}
	parts := strings.Split(filepath.ToSlash(name), "/")
	for _, p := range parts {
		if safeSegment(p) != nil {
			return "", ""
		}
	}
	switch len(parts) {
	case 1:
		n := parts[0]
		// 1) 顶层：<name>/SKILL.md
		if p := filepath.Join(skillsDir, n, "SKILL.md"); fileExists(p) {
			return p, ""
		}
		// 2) 顶层单文件：<name>.md
		if p := filepath.Join(skillsDir, n+".md"); fileExists(p) {
			return p, ""
		}
		// 3) 各分类目录：<cat>/<name>/SKILL.md
		if ents, err := os.ReadDir(skillsDir); err == nil {
			for _, e := range ents {
				if !e.IsDir() {
					continue
				}
				if p := filepath.Join(skillsDir, e.Name(), n, "SKILL.md"); fileExists(p) {
					return p, e.Name()
				}
			}
		}
		return "", ""
	case 2:
		p := filepath.Join(skillsDir, parts[0], parts[1], "SKILL.md")
		if fileExists(p) {
			return p, parts[0]
		}
		return "", ""
	default:
		return "", ""
	}
}

// skillCategoryOf 返回已存在技能的分类名（未分类返回空串）。
func skillCategoryOf(skillsDir, name string) string {
	_, cat := resolveSkillPath(skillsDir, name)
	return cat
}
