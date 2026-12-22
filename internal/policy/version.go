package policy

import (
	"regexp"
	"strings"
)

var versionRe = regexp.MustCompile(`@version\s+([0-9][0-9A-Za-z.\-+]*)`)

// parseVersion 从策略文件头部 @version 标注提取版本（无则空）。
func parseVersion(src string) string {
	lines := strings.Split(src, "\n")
	if len(lines) > 40 {
		lines = lines[:40]
	}
	for _, ln := range lines {
		if m := versionRe.FindStringSubmatch(ln); len(m) == 2 {
			return m[1]
		}
	}
	return ""
}
