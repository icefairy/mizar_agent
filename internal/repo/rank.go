package repo

// rank.go —— 按 query 相关度排序 + token 预算填充的「符号级地图」。
//
// 依据（2026-11 的两篇实测）：
//   - 签名 + 行号 + 按相关度排序 + token 预算 这一层最划算（2k token 下 file Acc@1
//     0.527，函数片段 RAG 0.380，裸 top-k 文件 0.280）；
//   - **不要** PPR / 静态图重要度（129 题 bug 定位里 PPR 全部输给关键词搜索）；
//   - 预算必须显式按 token，而不是按文件数（综述点名的空位）。
//
// 所以打分就是「词法」：query token 在**符号名**与**路径**里的 IDF 加权命中；
// 测试文件降权（论文里那截白捡的指标）；最后按「每 token 得分」填充预算。

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode"
)

// defaultQueryTokens 不指定 tokens 时的预算（约 1500 token ≈ 4~5k 字符）。
const defaultQueryTokens = 1500

// QueryOptions 查询式地图参数。
type QueryOptions struct {
	Tokens int // token 预算（0 = 默认 1500）
}

// stopWords 查询里没信息量的词（中英各一点，别太长）。
var stopWords = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "that": true, "this": true,
	"from": true, "are": true, "was": true, "not": true, "but": true, "you": true,
	"how": true, "why": true, "what": true, "when": true, "which": true, "does": true,
	"can": true, "should": true, "into": true, "then": true, "than": true, "there": true,
	"的": true, "了": true, "是": true, "在": true, "和": true, "与": true, "把": true,
	"怎么": true, "如何": true, "为什么": true, "这个": true, "那个": true,
}

// queryTokens 把查询切成可匹配的词：小写、按非字母数字切、去停用词、拆驼峰/下划线。
func queryTokens(q string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(w string) {
		w = strings.ToLower(strings.TrimSpace(w))
		if len([]rune(w)) < 2 || stopWords[w] || seen[w] {
			return
		}
		seen[w] = true
		out = append(out, w)
	}
	for _, raw := range strings.FieldsFunc(q, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
	}) {
		add(raw)
		for _, part := range splitIdent(raw) {
			add(part)
		}
		// CJK：没有空格切分，补 2-gram 当词用
		if hasCJK(raw) {
			rs := []rune(raw)
			for i := 0; i+1 < len(rs); i++ {
				add(string(rs[i : i+2]))
			}
		}
	}
	return out
}

func hasCJK(s string) bool {
	for _, r := range s {
		if r >= 0x2E80 {
			return true
		}
	}
	return false
}

// splitIdent 把标识符拆成小写片段：Agent.Run → agent, run；loop.go → loop, go。
func splitIdent(s string) []string {
	var parts []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			parts = append(parts, strings.ToLower(string(cur)))
			cur = nil
		}
	}
	for i, r := range []rune(s) {
		switch {
		case r == '_' || r == '.' || r == '-' || r == '/' || r == ' ':
			flush()
		case unicode.IsUpper(r) && i > 0 && !unicode.IsUpper([]rune(s)[i-1]):
			flush()
			cur = append(cur, r)
		default:
			cur = append(cur, r)
		}
	}
	flush()
	return parts
}

// estimateTokens 粗略 token 估计：ASCII 4 字符 ≈ 1 token，非 ASCII（CJK）1 字 ≈ 1 token。
// 只要能做预算裁量就够，不必与具体 tokenizer 对齐。
func estimateTokens(s string) int {
	ascii, other := 0, 0
	for _, r := range s {
		if r < 128 {
			ascii++
		} else {
			other++
		}
	}
	t := ascii/4 + other
	if t == 0 && len(s) > 0 {
		return 1
	}
	return t
}

// hit 一条候选（文件内的一个符号，或文件级条目）。
type hit struct {
	file   *FileInfo
	sym    *Symbol // nil = 文件级
	score  float64
	isTest bool
}

// RenderQuery 按 query 相关度生成符号级地图，按 token 预算截断。
// query 为空（或切不出词）时退化为结构视图（Render）。
func (rm *RepoMap) RenderQuery(query string, maxTokens int) string {
	if rm == nil {
		return ""
	}
	if maxTokens <= 0 {
		maxTokens = defaultQueryTokens
	}
	qts := queryTokens(query)
	if len(qts) == 0 {
		return rm.Render(200)
	}

	// 若还没抽符号，就地抽（不落缓存：调用方要走缓存请先 LoadSymbols）。
	if rm.symbolsEmpty() {
		rm.LoadSymbols(false)
	}

	// 1) df：token 出现在多少个文件里（路径 或 任一符号名）
	df := make(map[string]int, len(qts))
	fileTexts := make([]string, len(rm.Files))
	symTexts := make([][]string, len(rm.Files))
	for i := range rm.Files {
		f := &rm.Files[i]
		pathText := strings.ToLower(f.RelPath + " " + strings.Join(splitIdent(f.RelPath), " "))
		symText := make([]string, 0, len(f.Symbols))
		all := pathText
		for _, s := range f.Symbols {
			st := strings.ToLower(s.Name + " " + strings.Join(splitIdent(s.Name), " "))
			symText = append(symText, st)
			all += " " + st
		}
		fileTexts[i] = pathText
		symTexts[i] = symText
		for _, t := range qts {
			if strings.Contains(all, t) {
				df[t]++
			}
		}
	}
	n := float64(len(rm.Files))
	idf := make(map[string]float64, len(qts))
	for _, t := range qts {
		idf[t] = math.Log(1 + n/(1+float64(df[t])))
	}

	// 2) 打分：符号名命中主导，路径命中做加成（路径命中会带出同文件的所有符号）
	hits := make([]hit, 0, len(rm.Files)*2)
	for i := range rm.Files {
		f := &rm.Files[i]
		pathScore := 0.0
		for _, t := range qts {
			if strings.Contains(fileTexts[i], t) {
				pathScore += idf[t]
			}
		}
		test := IsTestFile(f.RelPath)
		penalty := 1.0
		if test {
			penalty = 0.25 // 测试文件降权：论文里这截指标是白捡的
		}
		if len(f.Symbols) == 0 {
			if pathScore > 0 {
				hits = append(hits, hit{file: f, score: pathScore * 0.6 * penalty, isTest: test})
			}
			continue
		}
		matched := false
		for si := range f.Symbols {
			nameScore := 0.0
			for _, t := range qts {
				if strings.Contains(symTexts[i][si], t) {
					nameScore += idf[t]
				}
			}
			sc := nameScore + 0.35*pathScore
			if sc <= 0 {
				continue
			}
			matched = true
			hits = append(hits, hit{file: f, sym: &f.Symbols[si], score: sc * penalty, isTest: test})
		}
		// 路径命中但没有任何符号命中 → 记一条文件级条目（至少告诉模型这文件在哪）
		if !matched && pathScore > 0 {
			hits = append(hits, hit{file: f, score: pathScore * 0.5 * penalty, isTest: test})
		}
	}

	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		if hits[i].file.RelPath != hits[j].file.RelPath {
			return hits[i].file.RelPath < hits[j].file.RelPath
		}
		return symLine(hits[i]) < symLine(hits[j])
	})

	// 3) 按「文件」聚合（文件顺序 = 该文件最高分命中的顺序），同一文件只写一次文件头
	type group struct {
		rel  string
		hits []hit
	}
	var groups []*group
	byRel := map[string]*group{}
	for _, h := range hits {
		g := byRel[h.file.RelPath]
		if g == nil {
			g = &group{rel: h.file.RelPath}
			byRel[h.file.RelPath] = g
			groups = append(groups, g)
		}
		g.hits = append(g.hits, h)
	}

	// 4) 按 token 预算填充
	var sb strings.Builder
	head := fmt.Sprintf("## Repo Map · query「%s」· 预算 %d tokens（%d 文件 / %d 符号）\n",
		clipQuery(query), maxTokens, len(rm.Files), rm.symbolCount())
	if rm.Desc != "" {
		head += "简介: " + rm.Desc + "\n"
	}
	head += "\n"
	sb.WriteString(head)
	used := estimateTokens(head)

	shown := 0
	full := false
	for _, g := range groups {
		if full {
			break
		}
		header := fmt.Sprintf("\n### %s\n", g.rel)
		if used+estimateTokens(header) > maxTokens {
			break
		}
		sb.WriteString(header)
		used += estimateTokens(header)
		for _, h := range g.hits {
			line := renderHit(h)
			cost := estimateTokens(line)
			if used+cost > maxTokens {
				full = true
				break
			}
			sb.WriteString(line)
			used += cost
			shown++
		}
	}
	if shown == 0 {
		sb.WriteString("\n（query 没有命中任何符号或路径——换几个更具体的词，或用 repo_map 不带 query 看结构视图）\n")
		return sb.String()
	}
	tail := fmt.Sprintf("\n（已用约 %d/%d tokens，命中 %d 条；完整地图去掉 query 参数即可）\n", used, maxTokens, shown)
	sb.WriteString(tail)
	return sb.String()
}

func symLine(h hit) int {
	if h.sym == nil {
		return 0
	}
	return h.sym.Line
}

// renderHit 渲染一条候选：`  L210-260 [func] name — sig`。
func renderHit(h hit) string {
	if h.sym == nil {
		if h.file.Lines > 0 {
			return fmt.Sprintf("  · %s（文件级，%d 行）\n", h.file.Language, h.file.Lines)
		}
		return fmt.Sprintf("  · %s（文件级）\n", h.file.Language)
	}
	s := h.sym
	sig := s.Sig
	if sig == "" {
		sig = s.Name
	}
	loc := fmt.Sprintf("L%d", s.Line)
	if s.End > s.Line {
		loc = fmt.Sprintf("L%d-%d", s.Line, s.End)
	}
	return fmt.Sprintf("  %s %s\n", loc, sig)
}

func clipQuery(q string) string {
	q = strings.Join(strings.Fields(q), " ")
	if r := []rune(q); len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return q
}

// symbolsEmpty 是否还没抽过符号（LoadSymbols 之前）。
func (rm *RepoMap) symbolsEmpty() bool {
	for i := range rm.Files {
		if len(rm.Files[i].Symbols) > 0 {
			return false
		}
	}
	// 全是无符号语言（如纯 Markdown 仓库）时不算空，避免每次都重抽
	for i := range rm.Files {
		if rm.Files[i].Lines > 0 {
			return false
		}
	}
	return true
}

// symbolCount 全仓符号总数。
func (rm *RepoMap) symbolCount() int {
	n := 0
	for i := range rm.Files {
		n += len(rm.Files[i].Symbols)
	}
	return n
}
