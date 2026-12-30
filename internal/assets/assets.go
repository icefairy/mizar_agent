// Package assets 内嵌随二进制发布的默认插件与技能，首次运行时释放到用户目录。
//
// 设计原则：
//   - **按版本号同步**（extensions / skills）：目标文件不存在 → 写入；存在则比较
//     「文件头声明的版本号」（TS：`// @version 1.2.0`；技能 SKILL.md：frontmatter
//     的 `version: 1.0.0`），内置版本比现场新就覆盖（覆盖前备份 .bak），否则保留。
//     现场没有版本号 → 视为 0.0.0（老副本会被新版覆盖，.bak 兜底）。
//   - **改内置资产必须升 @version**：不升版本号等于没改，老机器收不到。
//   - **策略模板只补缺**（ReleaseTree）：~/.mizar/policies 是用户自演化区，现场文件
//     就是用户的代码，一律保留不动，只把缺的补上。
//   - **可强制**：Release(..., force=true) 覆盖全部内置文件（覆盖前备份 .bak）。
//   - **可关闭**：调用方可通过 CLI 开关（--no-assets）跳过释放。
//   - **只放通用资产**：不含密钥、不绑定特定主机/平台的插件与技能才可内嵌。
//
// 历史：最早是「只补缺」，内置插件修好也送不到老机器；后来改成按目录级
// `.assets-manifest.json` 记内容哈希判「用户是否改过」，但现场一旦被手工拷过
// （哈希与清单不符）就永久冻结——194 上 a2a.ts 卡在 1.0.0，`/a2a mode` 一直没有。
// 现在只看版本号：判据写在文件里，人眼可见，不再有隐藏状态。
package assets

import (
	"embed"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

//go:embed all:extensions all:skills all:policies
var FS embed.FS

// legacyManifestName 是旧机制留下的哈希清单，留着没用，释放时顺手清掉。
const legacyManifestName = ".assets-manifest.json"

// ReleaseResult 释放结果统计。
type ReleaseResult struct {
	Written []string // 新释放的文件（相对内嵌根）
	Updated []string // 覆盖为更新内置版的文件（相对内嵌根）
	Skipped []string // 已存在且保留不动的文件（相对内嵌根）
	Errors  []error
}

// Release 把内嵌资产释放到 extDir / skillDir（按版本号判更新）。
func Release(extDir, skillDir string) ReleaseResult {
	return ReleaseWith(extDir, skillDir, false)
}

// ReleaseWith 同 Release，可指定 force 强制覆盖（覆盖前备份为 <name>.bak）。
func ReleaseWith(extDir, skillDir string, force bool) ReleaseResult {
	var res ReleaseResult
	releaseTree(&res, "extensions", extDir, force, false)
	releaseTree(&res, "skills", skillDir, force, false)
	return res
}

// ReleaseTree 释放内嵌的指定子树到 dst，**只补缺**：已存在的文件一律保留不动。
// 用于 ~/.mizar/policies 这类「用户自演化」目录——现场文件就是用户自己的代码。
// force=true 时改为按内置版覆盖（备份 .bak）。
func ReleaseTree(sub, dst string, force bool) ReleaseResult {
	var res ReleaseResult
	releaseTree(&res, sub, dst, force, !force)
	return res
}

// assetVersion 解析文件头声明的版本号，形如 [1 2 0]。
// 两种写法：注释 `// @version 1.2.0`；技能 SKILL.md frontmatter 的 `version: 1.0.0`。
// 只看前 16 行（版本号必须写在头部），解析不出返回零值。
func assetVersion(b []byte) [3]int {
	var v [3]int
	lines := strings.SplitN(string(b), "\n", 17)
	for _, ln := range lines {
		s := strings.TrimSpace(ln)
		s = strings.TrimSpace(strings.TrimLeft(s, "/*#"))
		var rest string
		switch {
		case strings.HasPrefix(s, "@version"):
			rest = s[len("@version"):]
		case strings.HasPrefix(s, "version:"):
			rest = s[len("version:"):]
		default:
			continue
		}
		i := 0
		for i < len(rest) && (rest[i] == '.' || rest[i] == ' ' || (rest[i] >= '0' && rest[i] <= '9')) {
			i++
		}
		n := 0
		for _, p := range strings.Split(strings.TrimSpace(rest[:i]), ".") {
			if n > 2 {
				break
			}
			x := 0
			for _, c := range p {
				if c < '0' || c > '9' {
					x = 0
					break
				}
				x = x*10 + int(c-'0')
			}
			v[n] = x
			n++
		}
		return v
	}
	return v
}

// newerVersion 报告 a 是否比 b 新（逐段比主/次/修订号）。
func newerVersion(a, b [3]int) bool {
	for i := 0; i < 3; i++ {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

// releaseTree 释放 embed 里 sub 子树到 dst 目录。
//
// 覆盖判据（简单到人眼可查）：
//
//	目标不存在             → 写入
//	onlyFill（策略模板）    → 已存在就保留
//	force                 → 覆盖（先备份 .bak）
//	内置版本 > 现场版本     → 覆盖（先备份 .bak）
//	其它（含现场无版本号）  → 保留不动
func releaseTree(res *ReleaseResult, sub, dst string, force, onlyFill bool) {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		res.Errors = append(res.Errors, err)
		return
	}
	// 旧哈希清单已无用途，见到就删
	_ = os.Remove(filepath.Join(dst, legacyManifestName))

	err := fs.WalkDir(FS, sub, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		rel, _ := filepath.Rel(sub, path)
		target := filepath.Join(dst, rel)
		data, readErr := FS.ReadFile(path)
		if readErr != nil {
			res.Errors = append(res.Errors, readErr)
			return nil
		}

		if disk, statErr := os.ReadFile(target); statErr == nil {
			if string(disk) == string(data) {
				return nil // 内容已是最新
			}
			if onlyFill || (!force && !newerVersion(assetVersion(data), assetVersion(disk))) {
				res.Skipped = append(res.Skipped, sub+"/"+rel)
				return nil
			}
			// 覆盖前备份现场（.bak 只写一次，留住最早被替换掉的那份）
			if _, e := os.Stat(target + ".bak"); e != nil {
				_ = os.WriteFile(target+".bak", disk, 0o644)
			}
			if wErr := os.WriteFile(target, data, 0o644); wErr != nil {
				res.Errors = append(res.Errors, wErr)
				return nil
			}
			res.Updated = append(res.Updated, sub+"/"+rel)
			return nil
		}

		// 目标不存在 → 写入
		if mkErr := os.MkdirAll(filepath.Dir(target), 0o755); mkErr != nil {
			res.Errors = append(res.Errors, mkErr)
			return nil
		}
		if wErr := os.WriteFile(target, data, 0o644); wErr != nil {
			res.Errors = append(res.Errors, wErr)
			return nil
		}
		res.Written = append(res.Written, sub+"/"+rel)
		return nil
	})
	if err != nil {
		res.Errors = append(res.Errors, err)
	}
}
