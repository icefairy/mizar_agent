// Package repo 提供仓库级别的代码索引工具。
//
// RepoMap 生成项目文件级别地图，供 Agent 快速了解代码结构。
package repo

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// RepoMap 文件级仓库地图。
type RepoMap struct {
	Root    string
	Desc    string // 一句话简介（来自 README 首段；没有则空）
	Files   []FileInfo
	Dirs    []string
	LangMap map[string][]string // 扩展名 → 文件列表
}

// FileInfo 单个文件的信息。
type FileInfo struct {
	Path     string
	RelPath  string
	Ext      string
	Size     int64
	Language string
	Mtime    int64    // 修改时间（unix 秒）；符号缓存失效判据之一
	Lines    int      // 行数（LoadSymbols 后填充）
	Symbols  []Symbol // 顶层符号（LoadSymbols 后填充；不支持的语言为 nil）
}

// Build 从 root 目录递归构建 RepoMap。
func Build(root string) (*RepoMap, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}

	rm := &RepoMap{
		Root:    root,
		Desc:    repoDesc(root),
		Files:   make([]FileInfo, 0),
		Dirs:    make([]string, 0),
		LangMap: make(map[string][]string),
	}

	err = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // 跳过无法访问的文件
		}

		rel, _ := filepath.Rel(root, path)
		if rel == "." {
			return nil
		}

		if info.IsDir() {
			// 跳过隐藏目录与公认的依赖/产物目录（.git / node_modules / vendor …）：
			// 它们不构成「代码结构」，却能让一次扫描从毫秒变成分钟。
			if skipDir(info.Name()) {
				return filepath.SkipDir
			}
			rm.Dirs = append(rm.Dirs, rel)
			return nil
		}

		// 跳过隐藏文件和构建产物
		name := info.Name()
		if strings.HasPrefix(name, ".") {
			return nil
		}

		finfo := FileInfo{
			Path:     path,
			RelPath:  rel,
			Ext:      strings.ToLower(filepath.Ext(path)),
			Size:     info.Size(),
			Language: langFromExt(filepath.Ext(path)),
			Mtime:    info.ModTime().Unix(),
		}
		rm.Files = append(rm.Files, finfo)
		rm.LangMap[finfo.Ext] = append(rm.LangMap[finfo.Ext], rel)
		// 兜底上限：单仓扫描超过 maxScanFiles 就停，宁要残缺的地图也不要卡死启动。
		if len(rm.Files) >= maxScanFiles {
			return fs.SkipAll
		}
		return nil
	})

	sort.Strings(rm.Dirs)
	sort.Slice(rm.Files, func(i, j int) bool { return rm.Files[i].RelPath < rm.Files[j].RelPath })
	for ext := range rm.LangMap {
		sort.Strings(rm.LangMap[ext])
	}
	return rm, err
}

// Render 生成可读的仓库地图：**顶层目录统计 + 重要文件清单**，不逐个列文件。
//
// 为什么不列文件：几百上千个文件名对「我该读哪个文件」几乎没帮助，反而把重点
// （目录骨架、README/Makefile 这类入口）淹掉。要文件级/符号级细节就用 RenderQuery
// 按相关度定位。maxDirs 为顶层目录的列出上限（<=0 取默认 20）。
func (rm *RepoMap) Render(maxDirs int) string {
	if rm == nil {
		return ""
	}
	if maxDirs <= 0 {
		maxDirs = 20
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("## Repo Map (%s)\n\n", rm.Root))
	if rm.Desc != "" {
		sb.WriteString("简介: " + rm.Desc + "\n\n")
	}
	sb.WriteString(fmt.Sprintf("目录 %d 个 / 文件 %d 个\n\n", len(rm.Dirs), len(rm.Files)))

	stats := rm.topDirStats()
	sb.WriteString("### 顶层目录（按文件数）\n")
	shown := 0
	for _, d := range stats {
		if shown >= maxDirs {
			break
		}
		line := fmt.Sprintf("  %-26s %5d 文件", d.Name, d.Files)
		if d.Subs > 0 {
			line += fmt.Sprintf("（一级子目录 %d 个）", d.Subs)
		}
		sb.WriteString(line + "\n")
		shown++
	}
	if len(stats) > shown {
		rest := 0
		for _, d := range stats[shown:] {
			rest += d.Files
		}
		sb.WriteString(fmt.Sprintf("  … 另有 %d 个顶层目录 / %d 文件（maxFiles 或 /repomap <n> 可多列）\n",
			len(stats)-shown, rest))
	}

	if imp := rm.importantFiles(); len(imp) > 0 {
		sb.WriteString("\n### 重要文件\n")
		for _, f := range imp {
			sb.WriteString(fmt.Sprintf("  - %s (%s)\n", f.RelPath, humanSize(f.Size)))
		}
	}
	sb.WriteString("\n单个文件/符号: repo_map 带 query（或 /repomap -- <关键词>）。\n")
	return sb.String()
}

// dirStat 一个顶层目录的统计（Name 为 "./" 时表示根目录下的直接文件）。
type dirStat struct {
	Name  string
	Files int
	Subs  int // 一级子目录个数
}

// topDirStats 统计顶层目录：文件数降序、同数按名升序。
func (rm *RepoMap) topDirStats() []dirStat {
	files := map[string]int{}
	subs := map[string]int{}
	for _, f := range rm.Files {
		files[topName(f.RelPath)]++
	}
	for _, d := range rm.Dirs {
		i := strings.IndexByte(d, filepath.Separator)
		if i < 0 {
			continue // 顶层目录自身，不算「一级子目录」
		}
		if strings.IndexByte(d[i+1:], filepath.Separator) >= 0 {
			continue // 更深层
		}
		subs[d[:i]+"/"]++
	}
	seen := map[string]bool{}
	out := make([]dirStat, 0, len(files))
	for name, n := range files {
		seen[name] = true
		out = append(out, dirStat{Name: name, Files: n, Subs: subs[name]})
	}
	for name, s := range subs {
		if !seen[name] {
			out = append(out, dirStat{Name: name, Subs: s})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Files != out[j].Files {
			return out[i].Files > out[j].Files
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// topName RelPath 所属的顶层目录名；根目录下的直接文件记为 "./"。
func topName(rel string) string {
	if i := strings.IndexByte(rel, filepath.Separator); i >= 0 {
		return rel[:i] + "/"
	}
	return "./"
}

// manifestNames 顶层清单/入口文件候选（存在才列）。
var manifestNames = []string{
	"README.md", "README_zh.md", "README.rst", "AGENTS.md", "CLAUDE.md",
	"go.mod", "package.json", "pyproject.toml", "requirements.txt",
	"Cargo.toml", "pom.xml", "build.gradle", "Makefile", "justfile",
	"Taskfile.yml", "Dockerfile", "docker-compose.yml", "docker-compose.yaml",
}

// importantFiles 值得一眼看到的文件：顶层清单 + 入口（cmd/*/main.go、main.*、src/main.*）。
func (rm *RepoMap) importantFiles() []FileInfo {
	byPath := make(map[string]FileInfo, len(rm.Files))
	for _, f := range rm.Files {
		byPath[f.RelPath] = f
	}
	out := make([]FileInfo, 0, len(manifestNames)+4)
	seen := map[string]bool{}
	for _, n := range manifestNames {
		if f, ok := byPath[n]; ok {
			out = append(out, f)
			seen[n] = true
		}
	}
	entries := 0
	for _, f := range rm.Files {
		if entries >= 4 || seen[f.RelPath] || !isEntryFile(f.RelPath) {
			continue
		}
		out = append(out, f)
		entries++
	}
	return out
}

// isEntryFile 是否是程序入口（顶层 / cmd/<x>/ / src/ 下的 main.* 或 index.*）。
func isEntryFile(rel string) bool {
	rel = filepath.ToSlash(rel)
	base := filepath.Base(rel)
	isMain := base == "main.go" || base == "main.py" || base == "main.rs" ||
		base == "main.ts" || base == "main.js" || base == "index.ts" || base == "index.js"
	if !isMain {
		return false
	}
	switch strings.Count(rel, "/") {
	case 0:
		return true
	case 2:
		return strings.HasPrefix(rel, "cmd/")
	case 1:
		return strings.HasPrefix(rel, "src/")
	}
	return false
}

// humanSize 人类可读的文件大小。
func humanSize(n int64) string {
	switch {
	case n >= 1024*1024:
		return fmt.Sprintf("%.1f MB", float64(n)/1024/1024)
	case n >= 1024:
		return fmt.Sprintf("%d KB", n/1024)
	default:
		return fmt.Sprintf("%d bytes", n)
	}
}

// maxScanFiles 单次扫描的文件数上限（兜底，防止在超大目录上卡住）。
const maxScanFiles = 20000

// skipDirNames 扫描时整体跳过的目录名（依赖/产物/工具缓存）。
// 判断只看目录名，不看层级——这些名字在任何语言的项目里都不是「代码结构」。
var skipDirNames = map[string]bool{
	"node_modules": true, "vendor": true,
	"dist": true, "build": true, "target": true, "out": true,
	"__pycache__": true, ".venv": true, "venv": true,
	"obj": true, "bin": true, "coverage": true,
}

// skipDir 该目录是否应整体跳过（隐藏目录 + 依赖/产物目录）。
func skipDir(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	return skipDirNames[name]
}

// Summary 生成**紧凑**的仓库摘要（供系统提示 volatile 层注入，控制在 maxChars 内）。
//
// 与 Render 的区别：Render 是给人/模型细看的完整地图（可能上千行），
// Summary 只回答「这是什么样的仓库」——语言分布、顶层目录、入口/清单文件，
// 让模型在第一次调 repo_map / ls 之前就有坐标系。超出 maxChars 截断。
func (rm *RepoMap) Summary(maxChars int) string {
	if rm == nil || len(rm.Files) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("## 仓库地图摘要（" + rm.Root + "）\n")
	if rm.Desc != "" {
		sb.WriteString("简介: " + rm.Desc + "\n")
	}
	sb.WriteString(fmt.Sprintf("文件 %d 个 / 目录 %d 个\n", len(rm.Files), len(rm.Dirs)))

	// 语言分布：按文件数取前 4
	type lc struct {
		name string
		n    int
	}
	counts := map[string]int{}
	for _, f := range rm.Files {
		name := f.Language
		if name == "" {
			name = "其他"
		}
		counts[name]++
	}
	langs := make([]lc, 0, len(counts))
	for k, v := range counts {
		langs = append(langs, lc{k, v})
	}
	sort.Slice(langs, func(i, j int) bool {
		if langs[i].n != langs[j].n {
			return langs[i].n > langs[j].n
		}
		return langs[i].name < langs[j].name
	})
	if len(langs) > 4 {
		langs = langs[:4]
	}
	parts := make([]string, 0, len(langs))
	for _, l := range langs {
		parts = append(parts, fmt.Sprintf("%s ×%d", l.name, l.n))
	}
	sb.WriteString("语言: " + strings.Join(parts, " · ") + "\n")

	// 顶层目录（按文件数降序取前 8）
	top := map[string]int{}
	for _, f := range rm.Files {
		d := f.RelPath
		if i := strings.IndexByte(d, filepath.Separator); i >= 0 {
			top[d[:i]+"/"]++
		}
	}
	type dc struct {
		name string
		n    int
	}
	dirs := make([]dc, 0, len(top))
	for k, v := range top {
		dirs = append(dirs, dc{k, v})
	}
	sort.Slice(dirs, func(i, j int) bool {
		if dirs[i].n != dirs[j].n {
			return dirs[i].n > dirs[j].n
		}
		return dirs[i].name < dirs[j].name
	})
	if len(dirs) > 8 {
		dirs = dirs[:8]
	}
	if len(dirs) > 0 {
		dp := make([]string, 0, len(dirs))
		for _, d := range dirs {
			dp = append(dp, fmt.Sprintf("%s(%d)", d.name, d.n))
		}
		sb.WriteString("顶层: " + strings.Join(dp, " ") + "\n")
	}

	// 入口 / 清单文件（存在才列）
	if imp := rm.importantFiles(); len(imp) > 0 {
		keys := make([]string, 0, len(imp))
		for _, f := range imp {
			keys = append(keys, f.RelPath)
		}
		sb.WriteString("清单/入口: " + strings.Join(keys, " ") + "\n")
	}
	sb.WriteString("完整地图: repo_map 工具 或 /repomap；首次进入本项目时值得把要点写进项目技能（project-<名>）。\n")

	out := sb.String()
	if maxChars > 0 && len([]rune(out)) > maxChars {
		out = string([]rune(out)[:maxChars]) + "…\n"
	}
	return out
}

// langFromExt 从扩展名推断编程语言。
func langFromExt(ext string) string {
	ext = strings.ToLower(ext)
	switch ext {
	case ".go":
		return "Go"
	case ".py":
		return "Python"
	case ".js", ".jsx":
		return "JavaScript"
	case ".ts", ".tsx":
		return "TypeScript"
	case ".rs":
		return "Rust"
	case ".java":
		return "Java"
	case ".cpp", ".cc", ".cxx", ".c++", ".c":
		return "C/C++"
	case ".rb":
		return "Ruby"
	case ".php":
		return "PHP"
	case ".sh":
		return "Shell"
	case ".md":
		return "Markdown"
	case ".yaml", ".yml":
		return "YAML"
	case ".json":
		return "JSON"
	case ".toml":
		return "TOML"
	case ".html", ".htm":
		return "HTML"
	case ".css":
		return "CSS"
	case ".sql":
		return "SQL"
	default:
		return strings.TrimPrefix(ext, ".")
	}
}
