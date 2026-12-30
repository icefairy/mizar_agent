// Package skills 实现 SKILL.md 技能加载：解析 frontmatter，渲染进系统提示。
// 兼容 Anthropic Agent Skills / Hermes / Claude Code 的 SKILL.md 格式。
package skills

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// Skill 一个技能。
type Skill struct {
	Name        string
	Description string
	Body        string // frontmatter 之后的正文
	Source      string // 文件名
	Path        string // 绝对路径（索引注入时供 read 工具加载）
	// Category 分类（来自目录布局 <category>/<skill>/SKILL.md 的父目录名）。
	// 空串表示未分类（顶层 `<skill>/SKILL.md` 或 `<name>.md`）。
	// 对齐 Hermes 的做法：分类即目录，不写进 frontmatter，避免两处真相。
	Category string
	// Related 关联技能名（frontmatter `related_skills`，对齐 hermes learning_graph）。
	// 用于技能图谱连边；引用不存在的技能忽略。
	Related []string
	// CreatedBy 创建者（frontmatter `created_by`，如 agent / user / learn）。
	// 技能图谱用它区分「学来的」与「预置的」。
	CreatedBy string
	// Triggers 触发词（frontmatter `triggers: [a, b]`），用于**相关性检索**。
	// 项目技能会自动带上项目名/路径片段，保证「聊到 xx 项目」能召回它。
	Triggers []string
	// SearchText 预计算的检索文本（name + description + triggers + category 小写）。
	// 相关性打分用它，避免每次现拼。
	SearchText string
	// DescTokens 描述的分词缓存（懒计算，见 relevance.go Score）。
	DescTokens map[string]bool
	// AlwaysOn 是否常驻注入（frontmatter `always: true`）。
	// 用于少数必须总在视野里的技能；默认 false——技能按相关性按需注入。
	AlwaysOn bool
}

// Render 生成注入 system prompt 的文本。
func (s *Skill) Render() string {
	return fmt.Sprintf("[技能:%s]\n%s", s.Name, s.Body)
}

// RenderIndex 生成索引式注入文本（缓存友好，参照 pi/pi-cache-guardian）：
// 只列出 name/description/路径，正文由 Agent 用 read 工具按需加载。
// 技能文件内容变化不会破坏 System prompt 前缀缓存。
func (s *Skill) RenderIndex() string {
	return fmt.Sprintf("[技能:%s] %s (路径: %s)", s.Name, s.Description, s.Path)
}

// Manager 管理技能目录。
type Manager struct {
	mu     sync.RWMutex
	dir    string
	skills map[string]Skill
	// disabled 被禁用的技能名（来自 skill_stats 周报；禁用后不再注入系统提示）。
	// 2026-11-15 审计修复：此前禁用名单被误传给 plugins.SetDisabledTools（那是
	// 屏蔽**工具**的），技能渲染完全不看它 → 「禁用技能」实际无效。
	disabled map[string]bool
}

// NewManager 创建技能管理器。
func NewManager(dir string) *Manager {
	return &Manager{dir: dir, skills: make(map[string]Skill), disabled: make(map[string]bool)}
}

// SetDisabled 设置被禁用的技能集合（技能名 → 是否禁用）。禁用只影响注入与列举，
// 不影响磁盘文件（随时可恢复）。
func (m *Manager) SetDisabled(names map[string]bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.disabled = make(map[string]bool, len(names))
	for k, v := range names {
		if v {
			m.disabled[k] = true
		}
	}
}

// IsDisabled 报告某技能是否被禁用。
func (m *Manager) IsDisabled(name string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.disabled[name]
}

// SetDisabledFromList 便捷版：从字符串列表生成禁用集合。
func (m *Manager) SetDisabledFromList(names []string) {
	set := make(map[string]bool, len(names))
	for _, n := range names {
		set[n] = true
	}
	m.SetDisabled(set)
}

// skillCand 一个候选技能文档。
type skillCand struct {
	rel  string // 相对技能根目录的路径，如 "devops/x/SKILL.md"、"handoff/SKILL.md"、"db.md"
	file string // 完整路径
}

// maxSkillDepth 技能目录的最大层级：0=顶层，4 层足够
// （mlops/cloud/modal/SKILL.md 是 3 层）。再深基本是杂物（node_modules 之类）。
const maxSkillDepth = 4

// excludedSkillDirs 不当作技能目录的目录名（与 Hermes 的 EXCLUDED_SKILL_DIRS 对齐）。
var excludedSkillDirs = map[string]bool{
	".git": true, ".github": true, ".hub": true, ".archive": true,
	".curator_backups": true, ".locks": true, ".venv": true, "venv": true,
	"node_modules": true, "site-packages": true, "__pycache__": true,
	".tox": true, ".nox": true, ".pytest_cache": true, ".mypy_cache": true,
	".ruff_cache": true, ".hidden": true,
}

// skillSupportDirs 技能包内部的附属目录：里面的 .md 是参考资料，不是技能。
var skillSupportDirs = map[string]bool{
	"references": true, "templates": true, "assets": true, "scripts": true,
}

// walkSkillDocs 递归找 SKILL.md（从 dir 往下 depth 层）。
//
// 为什么递归而不是只扫两层：Hermes 的 dev profile 里有 3 层分类
// （mlops/cloud/modal/SKILL.md），只扫两层会漏掉 17 个技能。
func (m *Manager) walkSkillDocs(root, dir string, depth int, cands *[]skillCand) {
	if depth > maxSkillDepth {
		return
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	// 本目录是技能目录（含 SKILL.md）：记下它，且不再往下找（技能包内部是资料）。
	if depth > 0 {
		if p := findSkillDoc(dir); p != "" {
			if rel, err := filepath.Rel(root, p); err == nil {
				*cands = append(*cands, skillCand{rel: rel, file: p})
			}
			return
		}
	}
	for _, e := range ents {
		if !isDirOrSymlinkDir(filepath.Join(dir, e.Name()), e) {
			continue
		}
		name := e.Name()
		if excludedSkillDirs[name] {
			continue
		}
		// 技能包内部的附属目录（references/…）不是技能树，别往里扫。
		if skillSupportDirs[name] {
			if p := findSkillDoc(dir); p != "" {
				continue
			}
		}
		m.walkSkillDocs(root, filepath.Join(dir, name), depth+1, cands)
	}
}

// isDirOrSymlinkDir 目录或「指向目录的符号链接」都算目录。
//
// 为什么要跟符号链接：Hermes 的技能库里有一批 skill 是指向别处的软链
// （anidoodle -> /root/.agents/skills/anidoodle），不跟就会漏掉它们。
func isDirOrSymlinkDir(full string, e os.DirEntry) bool {
	if e.IsDir() {
		return true
	}
	if e.Type()&os.ModeSymlink == 0 {
		return false
	}
	st, err := os.Stat(full)
	return err == nil && st.IsDir()
}

// LoadAll 加载技能目录下的技能。
//
// 支持多种布局（可混用）：
//  1. 顶层单文件：`<name>.md`
//  2. 子目录（可携带 references/ 等附属文件）：`<name>/SKILL.md`
//  3. 分类子目录（对齐 Hermes）：`<category>/<name>/SKILL.md`，Category=category
//  4. 多级分类（如 mlops/cloud/modal/SKILL.md）：Category = 全部父目录用 / 拼起来
//
// 同名时层级深的优先。跳过 README.md 与不含 SKILL.md 的目录（分类目录本身不是技能）。
//
// 目录遍历跳过与 Hermes 同一套「不是技能」的目录（EXCLUDED_SKILL_DIRS）与
// 技能包内部的附属目录（references/templates/assets/scripts）——后者里的 .md
// 是资料不是技能，扫进来会把技能库灌爆。
// 递归深度上限 maxSkillDepth，避免 node_modules 之类的深树把启动拖死。
func (m *Manager) LoadAll() (loaded []string, failed map[string]error) {
	failed = make(map[string]error)
	if _, err := os.ReadDir(m.dir); err != nil {
		failed["<dir>"] = err
		return nil, failed
	}
	var cands []skillCand
	// 顶层单文件（<name>.md）
	if entries, err := os.ReadDir(m.dir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			if strings.HasSuffix(name, ".md") && !strings.EqualFold(name, "README.md") {
				cands = append(cands, skillCand{rel: name, file: filepath.Join(m.dir, name)})
			}
		}
	}
	// 递归找 SKILL.md（1..maxSkillDepth 层目录）
	m.walkSkillDocs(m.dir, m.dir, 0, &cands)
	sort.Slice(cands, func(i, j int) bool {
		di := strings.Count(cands[i].rel, string(os.PathSeparator))
		dj := strings.Count(cands[j].rel, string(os.PathSeparator))
		if di != dj {
			return di < dj // 浅层在前，深层在后（深层优先，最后写入覆盖同名）
		}
		return cands[i].rel < cands[j].rel
	})

	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range cands {
		body, err := os.ReadFile(c.file)
		if err != nil {
			failed[c.rel] = err
			continue
		}
		s, err := parseSkill(c.rel, string(body))
		if err != nil {
			failed[c.rel] = err
			continue
		}
		s.Path = c.file
		s.Category = categoryFromRel(c.rel)
		s.SearchText = buildSearchText(s)
		s.DescTokens = tokenize(s.Description) // 预计算，避免每次打分现切
		m.skills[s.Name] = s
		loaded = append(loaded, c.rel)
	}
	return loaded, failed
}

// buildSearchText 拼出技能的相关性检索文本（全部小写）。
// 刻意包含 name/description/triggers/category：项目技能的 triggers 里会带
// 项目名与路径片段，这样「聊到 xx 项目」能直接命中。
func buildSearchText(s Skill) string {
	parts := []string{s.Name, s.Description, s.Category}
	parts = append(parts, s.Triggers...)
	return strings.ToLower(strings.Join(parts, " "))
}

// categoryFromRel 从技能文档相对路径推导分类：
//   - "devops/docker-ops/SKILL.md"      → "devops"
//   - "mlops/cloud/modal/SKILL.md"      → "mlops/cloud"（多级分类用 / 拼）
//   - "handoff/SKILL.md"                → ""（单层目录=未分类）
//   - "db.md"                           → ""
func categoryFromRel(rel string) string {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) >= 3 {
		return strings.Join(parts[:len(parts)-2], "/")
	}
	return ""
}

// findSkillDoc 在技能子目录里找 SKILL.md（大小写不敏感），返回完整路径（无则空串）。
func findSkillDoc(dir string) string {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range ents {
		if !e.IsDir() && strings.EqualFold(e.Name(), "SKILL.md") {
			return filepath.Join(dir, e.Name())
		}
	}
	return ""
}

// Get 按名取技能。
func (m *Manager) Get(name string) (Skill, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.skills[name]
	return s, ok
}

// All 返回全部技能（按名排序）。
func (m *Manager) All() []Skill {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Skill, 0, len(m.skills))
	for _, s := range m.skills {
		if m.disabled[s.Name] {
			continue // 被禁用的技能不参与注入/列举
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// AllWithDisabled 返回全部技能（**含被禁用的**，按名排序）+ 各自的禁用标记。
// 给「管理面板」用：All() 会跳过禁用项，面板上就再也点不回「启用」了。
func (m *Manager) AllWithDisabled() ([]Skill, map[string]bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Skill, 0, len(m.skills))
	for _, s := range m.skills {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	dis := make(map[string]bool, len(m.disabled))
	for k, v := range m.disabled {
		if v {
			dis[k] = true
		}
	}
	return out, dis
}

// RenderAll 渲染所有技能为提示文本。
func (m *Manager) RenderAll() string {
	all := m.All()
	var sb strings.Builder
	for _, s := range all {
		sb.WriteString(s.Render())
		sb.WriteString("\n\n")
	}
	return sb.String()
}

// RenderIndex 渲染索引式技能列表（缓存友好）：
//   - 只列出 name/description/分类/路径，正文由 read 工具按需加载
//   - 技能内容变化不破坏 System prompt 前缀缓存
//
// 对应 system prompt 中的技能说明段（与 pi 的 skills 注入一致）。
func (m *Manager) RenderIndex() string {
	all := m.All()
	if len(all) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("\n## 可用技能\n下面列出的技能提供特定任务的专业指令。任务匹配其描述时，用 `skill {\"name\": \"技能名\"}` 按名加载完整指令（或 read 路径对应的文件）。\n")
	for _, s := range all {
		sb.WriteString("- ")
		if s.Category != "" {
			sb.WriteString("[" + s.Category + "] ")
		}
		sb.WriteString(s.RenderIndex())
		sb.WriteString("\n")
	}
	return sb.String()
}

// Categories 返回已加载技能的分类清单（去重、排序；不含空分类）。
func (m *Manager) Categories() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	set := make(map[string]struct{}, 4)
	for _, s := range m.skills {
		if s.Category != "" {
			set[s.Category] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for c := range set {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// AllByCategory 返回指定分类下的技能（按名排序）；category 为空则返回未分类技能。
func (m *Manager) AllByCategory(category string) []Skill {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Skill, 0, 8)
	for _, s := range m.skills {
		if s.Category == category {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// parseSkill 解析 SKILL.md：frontmatter（--- 分隔的 YAML 子集）+ 正文。
func parseSkill(source, body string) (Skill, error) {
	s := Skill{Source: source}
	content := strings.TrimPrefix(body, "\uFEFF") // 去 BOM
	lines := strings.Split(content, "\n")
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		// 找结束的 ---
		end := -1
		for i := 1; i < len(lines); i++ {
			if strings.TrimSpace(lines[i]) == "---" {
				end = i
				break
			}
		}
		if end < 0 {
			return s, fmt.Errorf("unterminated frontmatter in %s", source)
		}
		for _, line := range lines[1:end] {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "{") {
				continue
			}
			parts := strings.SplitN(line, ":", 2)
			if len(parts) != 2 {
				continue
			}
			key := strings.TrimSpace(parts[0])
			val := strings.TrimSpace(parts[1])
			val = strings.Trim(val, `"'`)
			switch key {
			case "name":
				s.Name = val
			case "description":
				s.Description = val
			case "created_by", "createdBy":
				s.CreatedBy = val
			case "related_skills", "related":
				s.Related = parseRelatedList(val)
			case "triggers", "trigger", "keywords":
				s.Triggers = parseRelatedList(val)
			case "always", "always_on":
				s.AlwaysOn = strings.EqualFold(val, "true") || val == "1"
			}
		}
		rest := strings.Join(lines[end+1:], "\n")
		s.Body = strings.TrimSpace(rest)
	} else {
		// 无 frontmatter：用第一个 # 标题做 name，第一段做描述
		first := strings.TrimSpace(lines[0])
		if strings.HasPrefix(first, "#") {
			s.Name = strings.TrimSpace(strings.TrimPrefix(first, "#"))
		} else {
			s.Name = defaultSkillName(source)
		}
		s.Body = strings.TrimSpace(content)
		if len(s.Body) > 80 {
			s.Description = s.Body[:80]
		} else {
			s.Description = s.Body
		}
	}
	if s.Name == "" {
		s.Name = defaultSkillName(source)
	}
	if s.Description == "" {
		s.Description = s.Name
	}
	return s, nil
}

// parseRelatedList 解析 related_skills 的几种写法：
//
//	[a, b] / [a,b] / a, b / a
func parseRelatedList(val string) []string {
	val = strings.TrimSpace(val)
	val = strings.TrimPrefix(val, "[")
	val = strings.TrimSuffix(val, "]")
	var out []string
	for _, part := range strings.Split(val, ",") {
		p := strings.Trim(strings.TrimSpace(part), `"'`)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// defaultSkillName 从来源路径推断技能名：
//   - "handoff/SKILL.md" → "handoff"（子目录名）
//   - "db.md"            → "db"
func defaultSkillName(source string) string {
	base := filepath.Base(source)
	if strings.EqualFold(base, "SKILL.md") {
		// 取父目录名
		return filepath.Base(filepath.Dir(source))
	}
	return strings.TrimSuffix(base, ".md")
}
