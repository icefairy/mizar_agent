package builtins

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"mizar/internal/plugins"
	"mizar/internal/utils"
)

// headBytes 取内容头部 n 字节（文件类型嗅探只需要开头几十字节）。
func headBytes(b []byte, n int) []byte {
	if len(b) <= n {
		return b
	}
	return b[:n]
}

// toolGrep 内容搜索（对齐 pi 的 grep：pattern + path + glob + ignoreCase + literal + context）。
func toolGrep() plugins.Tool {
	const desc = "Search file contents. Args: {pattern: string(regex), path?: string(default cwd), glob?: string, ignoreCase?: bool, literal?: bool, context?: number(lines)}. Relative path resolves against cwd; absolute path searches ANY directory on disk (no workspace boundary). Returns matches with line numbers. Skips binary files (images/executables/archives, detected by magic number) and reports how many were skipped."
	run, runInDir := dualRun(func(cwd, args string) (string, error) {
		var p struct {
			Pattern    string `json:"pattern"`
			Path       string `json:"path"`
			Glob       string `json:"glob"`
			IgnoreCase bool   `json:"ignoreCase"`
			Literal    bool   `json:"literal"`
			Context    int    `json:"context"`
		}
		if err := json.Unmarshal([]byte(args), &p); err != nil || p.Pattern == "" {
			return "", fmt.Errorf("grep: args {pattern} required")
		}
		if p.Path == "" {
			p.Path = "."
		}
		var rerr error
		if p.Path, rerr = resolvePath(cwd, p.Path); rerr != nil {
			return "", fmt.Errorf("grep: %w", rerr)
		}
		var re *regexp.Regexp
		if p.Literal {
			re, _ = regexp.Compile(regexp.QuoteMeta(p.Pattern))
		} else {
			re, _ = regexp.Compile(p.Pattern)
		}
		if re == nil {
			return "", fmt.Errorf("grep: invalid pattern")
		}
		if p.IgnoreCase {
			re, _ = regexp.Compile("(?i)" + re.String())
		}
		// 收集硬上限：一条匹配「行」可能是几 MB（二进制文件被当文本读、整文件一行），
		// 加 context 还会把同一行重复 7 遍 → 不设上限会把内存和上下文一起打爆。
		const grepMaxCollectBytes = 4 << 20
		var sb strings.Builder
		var matched int
		var hit200, hitBytes bool
		// 被跳过的二进制文件（图片/可执行/压缩包/Office 文档…）：按文本搜索它们只会有乱码。
		var skipped []string
		var skippedCount int
		err := filepath.Walk(p.Path, func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return nil
			}
			// glob 过滤（相对路径匹配）
			if p.Glob != "" {
				ok, _ := filepath.Match(p.Glob, info.Name())
				if !ok {
					return nil
				}
			}
			b, err := os.ReadFile(path)
			if err != nil || len(b) > 4<<20 {
				return nil // 读不到 / 超大文件不搜
			}
			// 二进制文件跳过不搜（头部魔数 → NUL 字节 → 扩展名兜底，见 utils.IsBinary）。
			// 历史教训：grep 加 context 扫到 PNG 内容，一条 3.4MB 的「匹配行」进了
			// 会话（≈98 万 token），既贵又让压缩压不下去。
			if utils.IsBinary(headBytes(b, 8192), info.Name()) {
				skippedCount++
				if len(skipped) < 5 {
					if rel, rerr := filepath.Rel(p.Path, path); rerr == nil {
						skipped = append(skipped, rel)
					} else {
						skipped = append(skipped, info.Name())
					}
				}
				return nil
			}
			lines := strings.Split(string(b), "\n")
			for i, line := range lines {
				if !re.MatchString(line) {
					continue
				}
				matched++
				if sb.Len() >= grepMaxCollectBytes {
					hitBytes = true
					return filepath.SkipAll
				}
				// context 前后行
				if p.Context > 0 {
					start := i - p.Context
					if start < 0 {
						start = 0
					}
					end := i + p.Context + 1
					if end > len(lines) {
						end = len(lines)
					}
					for j := start; j < end; j++ {
						fmt.Fprintf(&sb, "%s:%d|%s\n", path, j+1, lines[j])
					}
					fmt.Fprintln(&sb, "---")
				} else {
					fmt.Fprintf(&sb, "%s:%d|%s\n", path, i+1, line)
				}
				if matched >= 200 {
					hit200 = true
					return filepath.SkipAll
				}
			}
			return nil
		})
		if err != nil {
			return "", err
		}
		// 跳过二进制文件的说明（哪怕是「无匹配」也要告诉模型：不是没有，是没搜）
		skipNote := ""
		if skippedCount > 0 {
			more := ""
			if skippedCount > len(skipped) {
				more = fmt.Sprintf(" 等 %d 个", skippedCount)
			}
			skipNote = fmt.Sprintf("(跳过 %d 个二进制文件：%s%s —— 文本搜索不适用于二进制，"+
				"图片用 image_describe，其它用 bash 的 file/xxd/strings 看)\n",
				skippedCount, strings.Join(skipped, ", "), more)
		}
		if matched == 0 {
			return "no matches\n" + skipNote, nil
		}
		out := fmt.Sprintf("%d match(es):\n%s", matched, sb.String())
		if hit200 {
			out += "(truncated at 200 matches)\n"
		}
		if hitBytes {
			out += fmt.Sprintf("(停止收集：输出达到 %d MB 上限)\n", grepMaxCollectBytes>>20)
		}
		out += skipNote
		// 与 bash 同一套：50KB / 2000 行双限截断，完整输出落盘到临时文件。
		// 不这样做的话，一条超大匹配结果（几 MB）会被原样塞进会话历史 —— 既贵又会让
		// 压缩切点落在这条巨无霸前面（「压缩成功但占用不降」）。
		if truncated, show, truncBy, totalLines, totalBytes := truncateOutput(out); truncated {
			if path, werr := dumpToTemp(out); werr == nil {
				return fmt.Sprintf("truncated (%s): showing %d of %d lines / %d of %d bytes. Full output: %s",
					truncBy, show, totalLines, bashMaxBytes, totalBytes, path), nil
			}
			return fmt.Sprintf("truncated (%s): %d of %d lines / %d of %d bytes (temp dump failed); "+
				"请缩小搜索范围：加 glob / 缩小 path / 减小 context / 更精确的 pattern",
				truncBy, show, totalLines, bashMaxBytes, totalBytes), nil
		}
		return out, nil
	})
	return plugins.Tool{Name: "grep", Description: desc, Run: run, RunInDir: runInDir}
}

// toolFind 文件查找（对齐 pi 的 find：pattern(glob) + path + limit）。
func toolFind() plugins.Tool {
	const desc = "Find files by glob pattern. Args: {pattern: string(glob like '**/*.ts'), path?: string(default cwd), limit?: number(default 1000)}. Relative path resolves against cwd; absolute path searches ANY directory on disk (no workspace boundary)."
	run, runInDir := dualRun(func(cwd, args string) (string, error) {
		var p struct {
			Pattern string `json:"pattern"`
			Path    string `json:"path"`
			Limit   int    `json:"limit"`
		}
		if err := json.Unmarshal([]byte(args), &p); err != nil || p.Pattern == "" {
			return "", fmt.Errorf("find: args {pattern} required")
		}
		if p.Path == "" {
			p.Path = "."
		}
		var rerr error
		if p.Path, rerr = resolvePath(cwd, p.Path); rerr != nil {
			return "", fmt.Errorf("find: %w", rerr)
		}
		if p.Limit <= 0 {
			p.Limit = 1000
		}
		var out []string
		err := filepath.Walk(p.Path, func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return nil
			}
			rel, _ := filepath.Rel(p.Path, path)
			ok, _ := filepath.Match(p.Pattern, rel)
			if !ok {
				ok, _ = filepath.Match(p.Pattern, info.Name())
			}
			if ok {
				out = append(out, rel)
			}
			if len(out) >= p.Limit {
				return filepath.SkipAll
			}
			return nil
		})
		if err != nil {
			return "", err
		}
		sort.Strings(out)
		if len(out) == 0 {
			return "no files found", nil
		}
		return fmt.Sprintf("%d file(s):\n%s", len(out), strings.Join(out, "\n")), nil
	})
	return plugins.Tool{Name: "find", Description: desc, Run: run, RunInDir: runInDir}
}
