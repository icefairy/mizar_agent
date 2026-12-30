package repo

// repo_desc.go —— 仓库地图的「一句话简介」。
//
// 背景：/repomap 只给文件清单，读者（人/模型）看完还是不知道「这个项目是干啥的」。
// 简介取 README 首段——那是作者自己写的高度概括，比从目录结构猜准得多；
// 提取不到就留空，宁可没有也不瞎猜。

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// descMaxRunes 简介字数上限（高度概括，一句话）。
const descMaxRunes = 100

// readmeNames 顶层 README 的候选文件名（按优先级）。
var readmeNames = []string{
	"README.md", "readme.md", "Readme.md", "README.MD",
	"README_zh.md", "README.zh-CN.md", "README.rst", "README.txt", "README",
}

// repoDesc 从 root 下的 README 提取一句话简介；提取不到返回空串。
func repoDesc(root string) string {
	for _, n := range readmeNames {
		b, err := os.ReadFile(filepath.Join(root, n))
		if err != nil {
			continue
		}
		if d := descFromText(string(b)); d != "" {
			return d
		}
	}
	return ""
}

// descIsPattern 「是什么」句式：优先选这类句子当简介。
var descIsPattern = regexp.MustCompile(`(是[一]?[个款套]|是一款|是用于|旨在|用于|is an? |provides|a [a-z]+ (framework|library|tool|toolkit))`)

// descFromText 从 README 文本里抽出「是什么」那一句。
func descFromText(text string) string {
	if text == "" {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if len(lines) > 200 {
		lines = lines[:200] // 只看头部：简介在第一屏
	}

	// 按空行/标题/装饰行切段，收集候选段落
	var cands []string
	var cur []string
	flush := func() {
		if len(cur) == 0 {
			return
		}
		if s := cleanDesc(strings.Join(cur, " ")); len([]rune(s)) >= 6 {
			cands = append(cands, s)
		}
		cur = nil
	}
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if t == "" || skipDescLine(t) {
			flush()
			continue
		}
		cur = append(cur, t)
		if len(cands) >= 8 {
			break
		}
	}
	flush()
	if len(cands) == 0 {
		return ""
	}
	// 优先「X 是一个……」这类句子，否则退化为第一段
	for _, c := range cands {
		if descIsPattern.MatchString(strings.ToLower(c)) {
			return clipDesc(c)
		}
	}
	return clipDesc(cands[0])
}

// skipDescLine 该行不参与「简介段落」：标题、徽章/图片、HTML、表格、代码围栏、分隔线。
func skipDescLine(t string) bool {
	switch {
	case strings.HasPrefix(t, "#"):
		return true
	case strings.HasPrefix(t, "<"):
		return true
	case strings.HasPrefix(t, "|"):
		return true
	case strings.HasPrefix(t, "```"):
		return true
	case strings.HasPrefix(t, "!["), strings.HasPrefix(t, "[!["):
		return true // 徽章
	case strings.HasPrefix(t, "---"), strings.HasPrefix(t, "==="), strings.HasPrefix(t, "***"):
		return true
	}
	return false
}

var (
	reHTMLTag   = regexp.MustCompile(`<[^>]+>`)
	reImage     = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)
	reLink      = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	reQuote     = regexp.MustCompile(`^>+\s*`)
	reListMark  = regexp.MustCompile(`^[-*+]\s+`)
	reSpaceRuns = regexp.MustCompile(`\s+`)
)

// cleanDesc 去掉 markdown 修饰，得到纯文本一句话。
func cleanDesc(s string) string {
	s = reImage.ReplaceAllString(s, "")
	s = reLink.ReplaceAllString(s, "$1")
	s = reHTMLTag.ReplaceAllString(s, "")
	s = reQuote.ReplaceAllString(s, "")
	s = reListMark.ReplaceAllString(s, "")
	for _, bad := range []string{"**", "__", "`", "*"} {
		s = strings.ReplaceAll(s, bad, "")
	}
	return strings.TrimSpace(reSpaceRuns.ReplaceAllString(s, " "))
}

// clipDesc 截到 descMaxRunes 字以内；能在句末截断就句末截断。
func clipDesc(s string) string {
	r := []rune(s)
	if len(r) <= descMaxRunes {
		return s
	}
	head := r[:descMaxRunes]
	for i := len(head) - 1; i >= 8; i-- {
		switch head[i] {
		case '。', '！', '？', '.', '!', '?':
			return string(head[:i+1])
		}
	}
	return string(head) + "…"
}
