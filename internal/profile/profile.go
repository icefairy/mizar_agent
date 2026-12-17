// Package profile 解析 mizar 的「家目录 / profile 目录」。
//
// 为什么单独一个包：`~/.mizar` 这句路径被 config、diag、mcp、gateway、server
// 等好几个包各自硬编码过一遍，要让它们都跟着 profile 走，最省事的办法是把解析
// 规则收在一处再被它们 import。这些包之间本身有互相依赖（config→engine 等），
// 直接在 config 里加函数会让 diag/mcp 反向依赖它、有循环风险；而本包
// **只依赖标准库**，谁都能 import。
//
// 与 Hermes 的 profiles 机制对齐（~/.hermes/profiles/<name>）：
//
//	默认            → ~/.mizar
//	profile "dev"   → ~/.mizar/profiles/dev
//
// 一个 profile 目录里放的是与 ~/.mizar 同构的一套东西：
// config.json、gateway.json、skills/、extensions/、memory/、sessions/、mcp.json…
// 所以同一个二进制能按 profile 跑成多个互不干扰的「实例」（各自的模型、
// 各自的飞书机器人、各自的技能与记忆）。
package profile

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// EnvName 指定当前 profile 的环境变量名（命令行 -profile 会写它）。
const EnvName = "MIZAR_PROFILE"

// name 当前 profile 名（空=默认 root，即 ~/.mizar）。
var name string

// Resolve 按「显式参数 > 环境变量」决定 profile 名，返回清洗后的名字。
// 只接受 [A-Za-z0-9._-]（它会成为路径片段，必须挡住 ../ 之类）。
func Resolve(arg string) string {
	if n := sanitize(arg); n != "" {
		return n
	}
	return sanitize(os.Getenv(EnvName))
}

// SetName 设置当前 profile（进程级）。空串 = 回到默认 root。
func SetName(n string) { name = sanitize(n) }

// Name 当前 profile 名（空=默认）。
func Name() string {
	if name != "" {
		return name
	}
	return sanitize(os.Getenv(EnvName))
}

// sanitize 清洗 profile 名：非法字符直接判为空（宁可回退默认，也不要拼出
// 跑到别处的路径）。
func sanitize(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || s == "." || s == ".." {
		return ""
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.' || r == '_' || r == '-':
		default:
			return ""
		}
	}
	return s
}

// Home 用户家目录（拿不到就退 "."，与既有实现一致）。
func Home() string {
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		return h
	}
	return "."
}

// Root 默认配置根目录（~/.mizar）。
func Root() string { return filepath.Join(Home(), ".mizar") }

// ProfilesRoot profile 的父目录（~/.mizar/profiles）。
func ProfilesRoot() string { return filepath.Join(Root(), "profiles") }

// Dir 当前生效的配置根目录：有 profile → ~/.mizar/profiles/<name>，否则 ~/.mizar。
//
// 注意：这里**不做 os.MkdirAll**——只解析路径。目录由真正要写文件的调用方创建，
// 免得「只是启动一下 -version」就在磁盘上留下一堆空目录。
func Dir() string {
	n := Name()
	if n == "" {
		return Root()
	}
	return filepath.Join(ProfilesRoot(), n)
}

// DirOf 指定 profile 的目录（空名=默认 root）。
func DirOf(n string) string {
	if sanitize(n) == "" {
		return Root()
	}
	return filepath.Join(ProfilesRoot(), sanitize(n))
}

// List 列出已存在的 profile 名（按名排序；忽略 . 开头的目录）。
func List() []string {
	ents, err := os.ReadDir(ProfilesRoot())
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

// Ensure 创建当前 profile 的目录树（只建根目录，子目录按需由各模块建）。
func Ensure() error {
	return os.MkdirAll(Dir(), 0o755)
}
