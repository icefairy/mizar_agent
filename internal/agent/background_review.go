// Package agent 实现 BackgroundReview：每轮结束后后台分析对话，自动沉淀 skill 或 memory。
//
// 复刻 hermes background_review.py：
//   - 每轮 LLM 响应后，在后台 goroutine 中 fork 一个辅助 agent
//   - 辅助 agent 只查看当前对话 snapshot，判断是否产生了可复用的 skill 或 memory
//   - 写入 ~/.mizar/skills/ 或 ~/.mizar/memory.md
//   - 主对话完全不受影响（🟢 ImpactSafe）
package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// ============================================================================
// BackgroundReviewConfig
// ============================================================================

// BackgroundReviewConfig 后台review配置。
type BackgroundReviewConfig struct {
	// Enabled 是否启用（nil=默认开启）。
	Enabled *bool
	// MinTurnsBetweenReviews 至少隔多少轮才触发一次 review（默认 3）。
	MinTurnsBetweenReviews int
	// AuxLLM 辅助模型（用于 review 分析，nil=不启用）。
	AuxLLM AuxiliaryLLM
	// SkillsDir 技能目录路径。
	SkillsDir string
	// MemoryFile 持久化 memory 文件路径（空=不写 memory）。
	//
	// 注意（2026-11-15 审计）：MEMORY.md 已升级为结构化四分类格式（internal/memory），
	// 直接 append 裸行会破坏文件结构。因此优先用 OnMemory 回调写进结构化存储；
	// MemoryFile 仅作为「没有回调时的兼容兜底」。
	MemoryFile string
	// OnMemory 记忆写入回调（推荐）。返回 error 只记录不重试。
	// main.go 会接成 memoryStore.Add("project", entry)，写入即刷新系统提示。
	OnMemory func(entry string) error
	// WorkDir 当前工作目录（用于识别「在哪个项目里干活」）。
	// review 会把项目名带进提示词，让模型产出/更新**项目技能**——
	// 下次在同个项目里开工时，这条技能一加载就等于恢复了相关记忆。
	WorkDir string
	// ProjectSkillPrefix 项目技能名前缀（默认 "project-"）。
	// 项目技能一律落在全局技能库（SkillsDir），不写进项目目录——
	// 这样换个机器/换个 checkout 也还在。
	ProjectSkillPrefix string
	// OnReview 回调：每次 review 完成后调用（可选）。
	// convID 是触发该复盘的会话 id（可能为空）——调用方据此把 UI 轻提示投到
	// 对应会话，而不是进程级「最后一个在跑的会话」（多会话并发时会串台）。
	OnReview func(convID, summary string)
}

// DefaultBackgroundReviewConfig 返回默认配置。
func DefaultBackgroundReviewConfig() BackgroundReviewConfig {
	return BackgroundReviewConfig{
		MinTurnsBetweenReviews: 5,
		SkillsDir:              "", // 由调用方设置
		ProjectSkillPrefix:     "project-",
	}
}

// ============================================================================
// BackgroundReview
// ============================================================================

// minReviewInterval 两次后台复盘之间的最小真实时间间隔：即使轮次/迭代计数器已到期，
// 也不在短时间内重复发起。复盘请求体量大（技能正文 + 多轮对话快照）、每次内容都不同
// 因而前缀缓存必然 0 命中，过于频繁会显著抬高单位成本（小 prompt + 0 命中的单价反而
// 比十几万 token 的大请求高得多）。15 分钟是「够及时沉淀、又不至于刷屏」的折中。
const minReviewInterval = 15 * time.Minute

// BackgroundReview 管理后台 review goroutine。
type BackgroundReview struct {
	cfg                  BackgroundReviewConfig
	mu                   sync.Mutex
	turnsSinceLastReview int
	lastReviewAt         time.Time // 上次真正发起复盘的时刻（时间闸用）
}

// NewBackgroundReview 创建后台 review 控制器。
func NewBackgroundReview(cfg BackgroundReviewConfig) *BackgroundReview {
	if cfg.MinTurnsBetweenReviews <= 0 {
		cfg.MinTurnsBetweenReviews = 5
	}
	return &BackgroundReview{cfg: cfg}
}

// Advance 每轮调用一次（在 turn 结束后）——复盘「是否触发」只在此处一轮结束时决定。
//
// 语义修正（2026-11-15 审计）：此前 must 先 Start() 才工作，而 Start() 全仓从未
// 被调用 → 该功能实际完全失效。现在 Enabled() 只看配置（默认开启），不再依赖
// 后台 loop 是否启动——review 本身就是「每 N 轮起一个一次性 goroutine」，
// 不需要常驻循环。
//
// skillDue：本轮内工具调用迭代是否已达到技能复盘阈值（由调用方从 ReviewSignals
// 读得）。传 true 时，即便轮次未到期也会在本轮结束时发起一次复盘。返回是否真正发起。
func (br *BackgroundReview) Advance(lastResponse string, msgs []Message, skillDue bool) bool {
	return br.AdvanceFor("", lastResponse, msgs, skillDue)
}

// AdvanceFor 与 Advance 相同，但带上触发复盘的会话 id（convID），复盘完成后的
// UI 轻提示会投递到该会话（多会话并发时不再串台）。convID 可为空。
func (br *BackgroundReview) AdvanceFor(convID, lastResponse string, msgs []Message, skillDue bool) bool {
	if !br.Enabled() || br.cfg.AuxLLM == nil {
		return false
	}
	br.mu.Lock()
	br.turnsSinceLastReview++
	// 统一在「一轮结束后」判定：轮次到期，或本轮累计工具迭代已达技能阈值
	// （skillDue 由调用方从 ReviewSignals 读得），任一成立才发起一次复盘。
	shouldReview := br.turnsSinceLastReview >= br.cfg.MinTurnsBetweenReviews || skillDue
	if shouldReview {
		br.turnsSinceLastReview = 0
	}
	br.mu.Unlock()
	if !shouldReview {
		return false
	}
	return br.tryStartReview(convID, lastResponse, msgs)
}

// ForceReview 立即触发一次复盘（显式调用，仍受最小时间间隔约束）。
func (br *BackgroundReview) ForceReview() {
	br.ForceReviewWith("", nil)
}

// ForceReviewWith 带对话素材的立即复盘（显式路径，仍受最小时间间隔约束）。
// 注意：主循环已改为「一轮结束后统一判定」（见 Advance），不再在工具调用中途
// 调用本方法触发复盘——中途频繁发起是「小 prompt、0 命中、单价反而更高」的主因。
func (br *BackgroundReview) ForceReviewWith(lastResponse string, msgs []Message) {
	if br == nil || !br.Enabled() || br.cfg.AuxLLM == nil {
		return
	}
	br.tryStartReview("", lastResponse, msgs)
}

// tryStartReview 过最小时间间隔闸后异步发起一次复盘，返回是否真正发起。
// 时间闸在此统一判定：无论轮次到期、技能迭代到期还是显式 Force，都受同一个
// 15 分钟下限约束，避免短时间重复发起大且 0 命中的旁路请求。
func (br *BackgroundReview) tryStartReview(convID, lastResponse string, msgs []Message) bool {
	if !br.Enabled() || br.cfg.AuxLLM == nil {
		return false
	}
	br.mu.Lock()
	if !br.lastReviewAt.IsZero() && time.Since(br.lastReviewAt) < minReviewInterval {
		br.mu.Unlock()
		return false
	}
	br.lastReviewAt = time.Now()
	br.mu.Unlock()
	go br.triggerReview(convID, lastResponse, msgs)
	return true
}

// Interval 返回复盘间隔轮数（供 ReviewSignals 复用同一阈值，避免两处真相）。
func (br *BackgroundReview) Interval() int {
	if br == nil {
		return 3
	}
	if br.cfg.MinTurnsBetweenReviews <= 0 {
		return 3
	}
	return br.cfg.MinTurnsBetweenReviews
}

// Enabled 报告后台自学习是否启用：显式 false 才关闭（nil = 默认开启）。
func (br *BackgroundReview) Enabled() bool {
	if br == nil {
		return false
	}
	if br.cfg.Enabled != nil && !*br.cfg.Enabled {
		return false
	}
	return true
}

// SetWorkDir 更新复盘用的工作目录（gateway 模式启动时配置 workdir 后同步）。
// 须在 agent 开始接收会话前调用；内部加锁与 SetEnabled 保持一致。
func (br *BackgroundReview) SetWorkDir(wd string) {
	if br == nil {
		return
	}
	br.mu.Lock()
	br.cfg.WorkDir = wd
	br.mu.Unlock()
}

// SetEnabled 运行期开关后台自学习（供 /config skill_evolution 即时生效）。
func (br *BackgroundReview) SetEnabled(on bool) {
	if br == nil {
		return
	}
	br.mu.Lock()
	v := on
	br.cfg.Enabled = &v
	br.mu.Unlock()
}

func (br *BackgroundReview) triggerReview(convID, lastResponse string, msgs []Message) {
	if !br.Enabled() {
		return
	}
	if br.cfg.AuxLLM == nil {
		return
	}
	// 时间闸已上移到 tryStartReview 统一判定（轮次/技能/显式 Force 共用同一闸）。

	// 本轮归属的项目：优先 cfg.WorkDir，其次从对话里推断实际在操作的仓库。
	// 网关常从 /root 启动（WorkDir 是家目录），此前 projectSkillName() 返回空 →
	// 提示词里没有项目技能名，模型自己起个 "pinyincraft"，写出来的技能既没有
	// project- 前缀（不受项目隔离、跨项目乱召回）、正文也缺 frontmatter。
	convText := conversationText(lastResponse, msgs)
	projDir, projSkill := br.reviewProject(convText)

	// 构建 review prompt
	reviewPrompt := br.buildReviewPromptFor(projDir, projSkill, lastResponse, msgs)
	reply, err := br.cfg.AuxLLM.Chat([]Message{
		{Role: RoleSystem, Content: buildReviewSystemPrompt()},
		{Role: RoleUser, Content: reviewPrompt},
	})
	if err != nil {
		return // 静默失败，不影响主循环
	}

	// 解析结果
	result, err := parseReviewResult(reply)
	if err != nil {
		return
	}

	// 执行写操作
	// update_skill：显式覆盖已有项目技能（模型已按提示做过合并，写回整份即可）。
	// new_skill：只在不存在时创建，避免把别人（或自己上次）写的内容冲掉。
	var wrote []string
	if result.NewSkill != "" {
		name := normalizeSkillName(result.NewSkillName, projSkill)
		if name != "" {
			body := ensureSkillFrontmatter(name, projDir, br.triggersFor(projDir), result.NewSkill)
			if written := br.writeSkill(name, body, result.Action == "update_skill"); written != "" {
				wrote = append(wrote, "技能 "+written) // 报实际落盘名，而不是模型嘴上说的
			}
		}
	}
	if result.MemoryEntry != "" {
		br.writeMemory(result.MemoryEntry)
		wrote = append(wrote, "记忆")
	}
	// 无写入则静默：既不重载技能、也不推 UI 提示（C：仅在确有沉淀时提示）。
	if len(wrote) == 0 {
		return
	}
	if br.cfg.OnReview != nil {
		br.cfg.OnReview(convID, "已沉淀 "+strings.Join(wrote, " + "))
	}
}

func (br *BackgroundReview) buildReviewPrompt(lastResponse string, msgs []Message) string {
	dir, skill := br.reviewProject(conversationText(lastResponse, msgs))
	return br.buildReviewPromptFor(dir, skill, lastResponse, msgs)
}

// buildReviewPromptFor 拼复盘提示词。dir/skill 是本轮归属的项目目录与项目技能名
// （空表示「不在任何项目里」，此时只允许沉淀通用技能）。
func (br *BackgroundReview) buildReviewPromptFor(projDir, projSkill, lastResponse string, msgs []Message) string {
	var sb strings.Builder

	// 项目上下文：告诉模型「你在哪个项目里干活」以及该项目的技能叫什么。
	// 这是「聊过一个项目 → 沉淀成技能 → 下次加载即恢复记忆」的关键。
	if projSkill != "" {
		sb.WriteString("当前工作目录（项目）：" + projDir + "\n")
		sb.WriteString("本项目对应的技能名：**" + projSkill + "**\n\n")
		if body := br.readProjectSkill(projSkill); body != "" {
			sb.WriteString("该技能当前内容（请在其基础上**增量更新**，不要丢掉已有内容）：\n```markdown\n")
			sb.WriteString(truncate(body, 2000))
			sb.WriteString("\n```\n\n")
		} else {
			sb.WriteString("（该技能尚不存在——如果这轮确实产生了项目相关的可复用知识，就创建它）\n")
			if trs := br.triggersFor(projDir); len(trs) > 0 {
				sb.WriteString("创建时 frontmatter 请写 `triggers: [" + strings.Join(trs, ", ") + "]`，")
				sb.WriteString("这样用户以后提到项目名时这条技能能被检索召回。\n")
			}
			sb.WriteString("\n")
		}
	}

	sb.WriteString("最近一轮 AI 回复：\n")
	sb.WriteString(truncate(lastResponse, 1200))
	sb.WriteString("\n\n")
	sb.WriteString("对话上下文（最近 3 条消息）：\n")
	start := len(msgs) - 3
	if start < 0 {
		start = 0
	}
	for _, m := range msgs[start:] {
		role := string(m.Role)
		content := truncate(m.Content, 300)
		sb.WriteString(fmt.Sprintf("[%s] %s\n", role, content))
	}
	return sb.String()
}

// conversationText 把本轮回复 + 对话上下文拼成一段文本，供「从对话里推断项目」用。
func conversationText(lastResponse string, msgs []Message) string {
	var sb strings.Builder
	sb.WriteString(lastResponse)
	sb.WriteString("\n")
	start := len(msgs) - 8
	if start < 0 {
		start = 0
	}
	for _, m := range msgs[start:] {
		sb.WriteString(m.Content)
		sb.WriteString("\n")
	}
	return sb.String()
}

// normalizeSkillName 把模型给的技能名归一化：
//   - slug 化（小写、非字母数字转 '-'）——顺带堵住 "../evil" 这类路径穿越
//   - 若本轮归属某个项目、且模型给的名字正是该项目的 slug（少了 project- 前缀），
//     自动补前缀：模型被要求用 project-xxx，但偶尔会自作主张只写 xxx，这样产出的
//     技能不会被当成项目技能（不受 CurrentProject 隔离，还会跨项目误召回）。
//
// projSkill 为空（不在项目里）时只做 slug 化。
func normalizeSkillName(name, projSkill string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	slug := sanitizeSkillSlug(name)
	if slug == "" || slug == "unnamed" {
		// 纯非 ASCII 名字（如「拼音项目」）：slug 退化成 unnamed，别拿它当目录名
		return ""
	}
	if projSkill != "" && slug != projSkill {
		// 模型有时写成项目名本身（pinyincraft）或项目名开头的长长名字
		// （"PinyinCraft project notes"）——都归到该项目的项目技能下。
		if kw := strings.TrimPrefix(projSkill, projectPrefixOf(projSkill)); kw != "" &&
			(slug == kw || strings.HasPrefix(slug, kw+"-")) {
			return projSkill
		}
	}
	return slug
}

func projectPrefixOf(projSkill string) string {
	if strings.HasPrefix(projSkill, "project-") {
		return "project-"
	}
	if i := strings.Index(projSkill, "-"); i > 0 {
		return projSkill[:i+1]
	}
	return ""
}

// ensureSkillFrontmatter 确保写盘内容带 frontmatter（name/description/triggers）。
//
// 为什么不靠模型自觉：缺 frontmatter 时 skills.parseSkill 会退化成「用第一个 #
// 标题当技能名」，于是 /skills 里显示成 "PinyinCraft project notes" 而不是
// 目录名，triggers 也丢了（项目技能无法按项目名召回）。
func ensureSkillFrontmatter(name, projDir string, triggers []string, body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	lines := strings.Split(body, "\n")
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		// 已有 frontmatter：补齐缺失的 name（避免 body 里 name 写成标题）
		for i := 1; i < len(lines); i++ {
			if strings.TrimSpace(lines[i]) == "---" {
				inner := strings.Join(lines[1:i], "\n")
				if strings.Contains(inner, "name:") {
					return body
				}
				return strings.Join(append([]string{lines[0], "name: " + name}, lines[1:]...), "\n")
			}
		}
		// 未闭合的 frontmatter：原样返回（交给 parseSkill 报错，不擅自改写模型内容）
		return body
	}
	desc := name
	for _, l := range lines {
		if t := strings.TrimSpace(strings.TrimLeft(l, "#")); strings.HasPrefix(strings.TrimSpace(l), "#") && t != "" {
			desc = truncate(t, 120)
			break
		}
	}
	var sb strings.Builder
	sb.WriteString("---\nname: " + name + "\ndescription: " + desc + "\n")
	if len(triggers) > 0 {
		sb.WriteString("triggers: [" + strings.Join(triggers, ", ") + "]\n")
	}
	if projDir != "" {
		sb.WriteString("created_by: agent\n")
	}
	sb.WriteString("---\n")
	sb.WriteString(body)
	return sb.String()
}

// reviewProject 返回本轮复盘应归属的项目：目录 + 对应的项目技能名。
//
// 优先用 cfg.WorkDir（网关/CLI 的工作目录）；WorkDir 为空或就是家目录时
// （网关常从 /root 启动，见 isHomeLikeDir），退一步从**本轮对话文本**里推断
// 实际在操作的仓库路径——否则「/root 里聊 pinyincraft」会被当成「没有项目」，
// 沉淀出的技能既没 project- 前缀、也不受项目隔离。
func (br *BackgroundReview) reviewProject(convText string) (dir, skill string) {
	if d := strings.TrimSpace(br.cfg.WorkDir); d != "" {
		if skill := br.projectSkillNameFor(d); skill != "" {
			return filepath.Clean(d), skill
		}
	}
	if d := projectFromConversation(convText); d != "" {
		return d, br.projectSkillNameFor(d)
	}
	return "", ""
}

// absPathRe 粗匹配绝对路径（/data/codes/pinyincraft/web/app.js）。
var absPathRe = regexp.MustCompile(`/(?:[A-Za-z0-9_.\-]+/)*[A-Za-z0-9_.\-]+`)

// projectRootMarkers 判定「这个目录是个项目根」的标记文件/目录。
var projectRootMarkers = []string{".git", "go.mod", "package.json", "pyproject.toml", "Cargo.toml", "pom.xml"}

// isProjectRoot 报告 dir 是否像一个项目根目录。
func isProjectRoot(dir string) bool {
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return false
	}
	for _, m := range projectRootMarkers {
		if _, err := os.Stat(filepath.Join(dir, m)); err == nil {
			return true
		}
	}
	return false
}

// projectFromConversation 从对话文本里推断本轮实际在操作的项目目录。
//
// 做法：扫出文本里的绝对路径，逐级往上找最近的「项目根」（.git/go.mod/…），
// 按出现次数取最多的那个（并列取先出现的）。只读文件系统元数据，不解析内容。
func projectFromConversation(text string) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	seen := map[string]bool{}
	counts := map[string]int{}
	var order []string
	for _, m := range absPathRe.FindAllString(text, -1) {
		root := nearestProjectRoot(filepath.Clean(m), seen)
		if root == "" {
			continue
		}
		if counts[root] == 0 {
			order = append(order, root)
		}
		counts[root]++
	}
	best, bestN := "", 0
	for _, r := range order {
		if counts[r] > bestN {
			best, bestN = r, counts[r]
		}
	}
	return best
}

// nearestProjectRoot 从 p 开始逐级向上找项目根。cache 为本次调用内的判定缓存
// （值 true=是项目根，false=不是），避免同一目录被反复 stat。
func nearestProjectRoot(p string, cache map[string]bool) string {
	for cur := p; cur != "" && cur != "."; cur = filepath.Dir(cur) {
		parent := filepath.Dir(cur)
		if parent == cur {
			return "" // 到盘根了
		}
		if isRoot, ok := cache[cur]; ok {
			if isRoot {
				return cur
			}
			continue
		}
		isRoot := isProjectRoot(cur)
		cache[cur] = isRoot
		if isRoot {
			return cur
		}
	}
	return ""
}

// projectSkillTriggers 由 WorkDir 推导项目技能的触发词（项目名 + 路径片段）。
//
// 为什么必须自动带：项目技能靠「任务里提到项目名」召回。如果只写 description
// 里一句泛泛的说明，用户说「帮我改下 mizar」时词法可能匹配不上——把项目目录名
// 及其各级父目录名都塞进 triggers，召回率立刻上来（这是召回优先的取舍）。
func (br *BackgroundReview) projectSkillTriggers() []string {
	if br == nil || strings.TrimSpace(br.cfg.WorkDir) == "" {
		return nil
	}
	return triggersForDir(br.cfg.WorkDir)
}

// triggersFor 返回某项目目录的触发词；没有项目则返回 nil。
func (br *BackgroundReview) triggersFor(dir string) []string {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	return triggersForDir(dir)
}

// triggersForDir 由项目目录推导触发词（目录名 + 非通用的父目录名）。
func triggersForDir(dir string) []string {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	clean := filepath.Clean(dir)
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	base := filepath.Base(clean)
	add(base)
	// 父目录名有时才是用户称呼（如 /data/codes/mizar 里的 codes 太泛，跳过单字符/通用词）
	parent := filepath.Base(filepath.Dir(clean))
	for _, generic := range []string{"codes", "code", "src", "data", "home", "root", "work", "projects", "www", "opt", "tmp", ".", "/"} {
		if strings.EqualFold(parent, generic) {
			parent = ""
			break
		}
	}
	// 纯数字（如 t.TempDir() 的 /tmp/TestX/001）或单字符父目录没有信息量，不当触发词。
	if parent != "" && (len([]rune(parent)) < 3 || strings.Trim(parent, "0123456789") == "") {
		parent = ""
	}
	add(parent)
	return out
}

// isHomeLikeDir 判断 dir 是否为用户家目录——这类目录不是「项目」，
// 不该据此产出 project-* 技能。
//
// 背景：gateway 模式常从家目录启动（Windows 双击 exe 时 cwd 就是用户目录），
// 此时 WorkDir=家目录，此前会把所有沉淀都命名成 project-<家目录名>
// （如 project-root / project-Users），把本该通用的技能错误地归到「家目录项目」下。
func isHomeLikeDir(dir string) bool {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" {
		return false
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" && clean == filepath.Clean(home) {
		return true
	}
	return false
}

// projectSkillName 由 WorkDir 推导项目技能名（如 /data/codes/mizar → project-mizar）。
// 目录名为空/不可用/是家目录时返回空串（此时不做项目技能沉淀，只沉淀通用技能）。
func (br *BackgroundReview) projectSkillName() string {
	if br == nil || strings.TrimSpace(br.cfg.WorkDir) == "" || isHomeLikeDir(br.cfg.WorkDir) {
		return ""
	}
	return br.projectSkillNameFor(br.cfg.WorkDir)
}

// projectSkillNameFor 由任意目录推导项目技能名（不要求它是 cfg.WorkDir）。
// 家目录/空/盘根返回空串。
func (br *BackgroundReview) projectSkillNameFor(dir string) string {
	if strings.TrimSpace(dir) == "" || isHomeLikeDir(dir) {
		return ""
	}
	base := filepath.Base(filepath.Clean(dir))
	if base == "." || base == string(filepath.Separator) || base == "" {
		return ""
	}
	prefix := ""
	if br != nil {
		prefix = br.cfg.ProjectSkillPrefix
	}
	if prefix == "" {
		prefix = "project-"
	}
	return prefix + sanitizeSkillSlug(base)
}

// sanitizeSkillSlug 把目录名转成安全的技能名片段（小写，非字母数字转连字符）。
func sanitizeSkillSlug(s string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(s) {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if ok {
			b.WriteRune(r)
			prevDash = false
			continue
		}
		if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "unnamed"
	}
	return out
}

// skillFilePath 在技能目录里按名定位 SKILL.md（跨分类）：
// 顶层 <name>/SKILL.md 优先，其次各分类 <category>/<name>/SKILL.md。
// 找不到时返回默认顶层路径（新建时落点）。
func (br *BackgroundReview) skillFilePath(name string) string {
	top := filepath.Join(br.cfg.SkillsDir, name, "SKILL.md")
	if _, err := os.Stat(top); err == nil {
		return top
	}
	if ents, err := os.ReadDir(br.cfg.SkillsDir); err == nil {
		for _, e := range ents {
			if !e.IsDir() {
				continue
			}
			p := filepath.Join(br.cfg.SkillsDir, e.Name(), name, "SKILL.md")
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	return top
}

// readProjectSkill 读已有项目技能正文（不存在返回空串）。
func (br *BackgroundReview) readProjectSkill(name string) string {
	if br == nil || br.cfg.SkillsDir == "" || name == "" {
		return ""
	}
	b, err := os.ReadFile(br.skillFilePath(name))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func buildReviewSystemPrompt() string {
	return `You are a knowledge distillation assistant. Analyze an AI agent's recent conversation turn and decide whether anything worth remembering was produced.

Decide ONE of:
- "update_skill": The named project skill already exists and should be EXTENDED (add a rule, a pitfall, a path, a command). Output the FULL new SKILL.md body — merge old content with the new knowledge, never drop what was already there.
- "new_skill": A reusable procedural pattern worth capturing (a way to do a specific type of task), and no project skill exists yet. Output its name and full SKILL.md body.
- "memory": An important standalone fact worth remembering (preference, convention, external system). Output the entry.
- "nothing": Nothing worth persisting.

Reply ONLY with a single JSON object on one line:
{"action": "update_skill", "skill_name": "project-foo", "skill_body": "..."}
{"action": "new_skill", "skill_name": "my-skill", "skill_body": "..."}
{"action": "memory", "entry": "important fact here..."}
{"action": "nothing"}

PROJECT SKILLS (highest priority when a project is in play):
- If the prompt names a project skill and that skill already exists, prefer "update_skill" — the whole point
  is that next time the user works on this project, loading that one skill restores the relevant memory.
- Project skills are cumulative project notes. Good content: what this project is for, its layout and key
  files, build/test/run commands, conventions that must be followed, gotchas hit in practice, external
  endpoints/paths that matter. Bad content: one-off task results, timestamps, "today we fixed X".
- Patching beats rewriting: keep existing sections, add the new knowledge where it belongs. If a section
  would grow past ~30 lines, compress it to the rule rather than the transcript.
- If the project skill does NOT exist yet and this session produced real project knowledge, create it
  with "new_skill" using exactly the name the prompt suggests.

Rules:
- "new_skill" must be a general procedure, not a one-time task result.
- When the prompt names a project skill, ALWAYS use exactly that name (keep its "project-" prefix) —
  never shorten it to the bare project name.
- Every skill body must start with a YAML frontmatter block: a --- line, then name: <skill name>,
  description: <one line>, triggers: [..], then a closing --- line.
- "memory" must be a factual statement, not a plan or goal; one fact per entry.
- Never fabricate skills or memories that weren't clearly demonstrated in the conversation.
- If the session produced nothing durable, reply "nothing" — a wrong note misleads every future session.`
}

func parseReviewResult(text string) (struct {
	NewSkillName, NewSkill, MemoryEntry string
	Action                              string
}, error) {
	text = strings.TrimSpace(text)
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start == -1 || end == -1 {
		return struct {
			NewSkillName, NewSkill, MemoryEntry string
			Action                              string
		}{}, fmt.Errorf("no JSON in review output")
	}
	var result struct {
		Action    string `json:"action"`
		SkillName string `json:"skill_name"`
		SkillBody string `json:"skill_body"`
		Entry     string `json:"entry"`
	}
	if err := json.Unmarshal([]byte(text[start:end+1]), &result); err != nil {
		return struct {
			NewSkillName, NewSkill, MemoryEntry string
			Action                              string
		}{}, err
	}
	return struct {
		NewSkillName, NewSkill, MemoryEntry string
		Action                              string
	}{
		Action:       result.Action,
		NewSkillName: result.SkillName,
		NewSkill:     result.SkillBody,
		MemoryEntry:  result.Entry,
	}, nil
}

// writeSkill 写技能文件，返回实际落盘的技能名（空=没写）。
//
// 名称在写盘前经过 normalizeSkillName（slug 化 + 项目前缀兜底），因此即使模型
// 给了 "../evil" 或少了 project- 前缀的名字，也不会写飞或写出「假通用技能」。
//
// overwrite=false（new_skill）：目标已存在则**跳过**——后台复盘不该覆盖已有内容
// （可能是用户手写的、或上一轮更完整的版本）。
// overwrite=true（update_skill）：模型已按要求做过合并，整份写回。
func (br *BackgroundReview) writeSkill(name, body string, overwrite bool) string {
	name = normalizeSkillName(name, "")
	if name == "" || body == "" || br.cfg.SkillsDir == "" {
		return ""
	}
	path := br.skillFilePath(name)
	if !overwrite {
		if _, err := os.Stat(path); err == nil {
			return "" // 已存在，保留原样
		}
	}
	// 新建：项目技能统一归到 projects/ 分类（与既有 project-* 技能同处），
	// 通用技能仍落顶层。
	if _, err := os.Stat(path); err != nil && strings.HasPrefix(name, "project-") {
		path = filepath.Join(br.cfg.SkillsDir, "projects", name, "SKILL.md")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return ""
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		return ""
	}
	return name
}

// writeNewSkill 兼容旧调用点（等价于 writeSkill(..., false)）。
func (br *BackgroundReview) writeNewSkill(name, body string) {
	br.writeSkill(name, body, false)
}

func (br *BackgroundReview) writeMemory(entry string) {
	if entry == "" {
		return
	}
	// 优先走回调（结构化存储，写入即刷新系统提示）
	if br.cfg.OnMemory != nil {
		_ = br.cfg.OnMemory(entry)
		return
	}
	if br.cfg.MemoryFile == "" {
		return
	}
	f, err := os.OpenFile(br.cfg.MemoryFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s\n", entry)
}
