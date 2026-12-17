package plugins

// 插件版本号（对齐技能/程序都带版本的做法）。
//
// 为什么需要：插件热重载频繁，用户最常问的两句是「我改的那版生效了吗」
// 「这台机器上的 anysearch.ts 是哪个版本」——没有版本号只能靠 diff 猜。
//
// 约定（写在插件源码的注释里，跟 @timeout/@ack 同一套注解风格）：
//
//	// @version 1.2.3
//
// 扫描范围：整个文件的前 versionScanLines 行（插件头部说明块一般都在那里）。
// 没写就是空串（/plugins 里显示 `-`，不编造）。

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// versionScanLines 只在文件前这么多行里找 @version（避免把代码字符串里的
// "@version" 误当元数据）。
const versionScanLines = 40

var versionRe = regexp.MustCompile(`@version\s+([0-9][0-9A-Za-z.\-+]*)`)

// ParsePluginVersion 从插件源码里提取 @version 标注（没有返回空串）。
func ParsePluginVersion(src string) string {
	lines := strings.Split(src, "\n")
	if len(lines) > versionScanLines {
		lines = lines[:versionScanLines]
	}
	for _, ln := range lines {
		if m := versionRe.FindStringSubmatch(ln); len(m) == 2 {
			return m[1]
		}
	}
	return ""
}

// PluginVersion 返回某个插件的版本号（未标注/读不到返回空串）。
func (m *Manager) PluginVersion(filename string) string {
	src, err := os.ReadFile(filepath.Join(m.dir, filename))
	if err != nil {
		return ""
	}
	return ParsePluginVersion(string(src))
}
