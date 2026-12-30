package assets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 释放后：文件应存在，版本相同则再次释放不覆盖。
func TestReleaseNoOverwrite(t *testing.T) {
	ext := t.TempDir()
	sk := t.TempDir()
	r1 := Release(ext, sk)
	if len(r1.Written) == 0 {
		t.Fatal("首次释放应写入文件")
	}
	// db.ts 应存在
	if _, err := os.Stat(filepath.Join(ext, "db.ts")); err != nil {
		t.Fatalf("db.ts 未释放: %v", err)
	}
	// 子目录技能
	if _, err := os.Stat(filepath.Join(sk, "handoff", "SKILL.md")); err != nil {
		t.Fatalf("handoff/SKILL.md 未释放: %v", err)
	}
	// 再释一次：内容一致 → 啥都不动
	r2 := Release(ext, sk)
	if len(r2.Written) != 0 || len(r2.Updated) != 0 {
		t.Fatalf("重复释放不应写入/更新，实际 written=%v updated=%v", r2.Written, r2.Updated)
	}
	// 删掉一个文件，再次释放应补回
	os.Remove(filepath.Join(ext, "db.ts"))
	r3 := Release(ext, sk)
	if len(r3.Written) == 0 {
		t.Fatal("缺失文件应被补回")
	}
}

// skill_market.ts 必须随二进制内嵌，且只导出技能市场的 3 个工具。
// 命名不带厂商前缀（与 WorkBuddy 无关），专家市场非公开接口故不接入。
func TestEmbeddedSkillMarket(t *testing.T) {
	data, err := FS.ReadFile("extensions/skill_market.ts")
	if err != nil {
		t.Fatalf("skill_market.ts 未内嵌: %v", err)
	}
	src := string(data)
	for _, want := range []string{
		"tool_market_skill_search", "tool_market_skill_show", "tool_market_skill_install",
		"command_market", "api.skillhub.cn",
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("skill_market.ts 缺少 %q", want)
		}
	}
	// 不应残留专家市场/厂商前缀代码
	for _, unwanted := range []string{"wb_expert", "wb_skill", "expert-marketplace", "expert_center"} {
		if strings.Contains(src, unwanted) {
			t.Fatalf("skill_market.ts 不应包含 %q", unwanted)
		}
	}
	if _, err := FS.ReadFile("extensions/wb_market.ts"); err == nil {
		t.Fatal("旧文件 wb_market.ts 应已删除")
	}
}

// 版本号解析：TS 注释形式与 SKILL.md frontmatter 形式都要认。
func TestAssetVersionParsing(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want [3]int
	}{
		{"ts 注释", "// @version 1.2.0\nexport function f() {}\n", [3]int{1, 2, 0}},
		{"ts 注释无修订号", "// @version 2.1\n", [3]int{2, 1, 0}},
		{"frontmatter", "---\nversion: 1.0.3\nname: x\n---\n# x\n", [3]int{1, 0, 3}},
		{"无版本号", "export function f() {}\n", [3]int{0, 0, 0}},
		{"正文里的版本号不算", strings.Repeat("// note\n", 20) + "// @version 9.9.9\n", [3]int{0, 0, 0}},
	}
	for _, c := range cases {
		if got := assetVersion([]byte(c.src)); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

// 版本号语义：内置版本比现场新 → 覆盖（备份 .bak）；现场版本 >= 内置 → 保留。
func TestReleaseByVersion(t *testing.T) {
	ext := t.TempDir()
	sk := t.TempDir()
	if r := Release(ext, sk); len(r.Written) == 0 {
		t.Fatal("首次释放应写入文件")
	}
	target := filepath.Join(ext, "db.ts")
	builtin, _ := os.ReadFile(filepath.Join("extensions", "db.ts"))
	bv := assetVersion(builtin)
	if !newerVersion(bv, [3]int{0, 9, 0}) {
		t.Fatalf("内置 db.ts 版本 %v 应高于 0.9.0", bv)
	}

	// 现场是更旧的内置副本（0.9.0 且内容也不同）→ 应被覆盖并备份
	old := "// @version 0.9.0\n// 旧版内置副本\nexport function tool_db_query(){return ''}\n"
	os.WriteFile(target, []byte(old), 0o644)
	r2 := Release(ext, sk)
	if len(r2.Updated) == 0 {
		t.Fatalf("旧版现场应被覆盖为内置版，实际 updated=%v skipped=%v", r2.Updated, r2.Skipped)
	}
	if got, _ := os.ReadFile(target); string(got) != string(builtin) {
		t.Fatal("覆盖后内容应为内置版")
	}
	if got, _ := os.ReadFile(target + ".bak"); string(got) != old {
		t.Fatalf(".bak 应是被替换掉的现场内容，got=%q", got)
	}
	os.Remove(target + ".bak")

	// 现场版本更高（用户自己升过）→ 保留
	newer := "// @version 99.0.0\n// 用户自己改的\n"
	os.WriteFile(target, []byte(newer), 0o644)
	r3 := Release(ext, sk)
	if len(r3.Updated) != 0 {
		t.Fatalf("现场版本更高时不应覆盖，updated=%v", r3.Updated)
	}
	if got, _ := os.ReadFile(target); string(got) != newer {
		t.Fatal("现场内容被覆盖了")
	}

	// 现场没有版本号 → 视为 0.0.0，视为老副本被覆盖（.bak 保底）
	os.WriteFile(target, []byte("// 用户手改但没写版本号\n"), 0o644)
	r4 := Release(ext, sk)
	found := false
	for _, u := range r4.Updated {
		if u == "extensions/db.ts" {
			found = true
		}
	}
	if !found {
		t.Fatalf("无版本号现场应被视为老副本并覆盖，updated=%v skipped=%v", r4.Updated, r4.Skipped)
	}
	if got, _ := os.ReadFile(target + ".bak"); string(got) != "// 用户手改但没写版本号\n" {
		t.Fatalf("覆盖前必须留 .bak，got=%q", got)
	}
}

// 旧哈希清单不再写，见到就清掉（不留无用的隐藏状态）。
func TestLegacyManifestRemoved(t *testing.T) {
	ext := t.TempDir()
	sk := t.TempDir()
	legacy := filepath.Join(ext, legacyManifestName)
	os.WriteFile(legacy, []byte(`{"db.ts":"deadbeef"}`), 0o644)
	Release(ext, sk)
	if _, err := os.Stat(legacy); err == nil {
		t.Fatal("旧清单文件应被清掉")
	}
}

// 所有内置资产都必须自带版本号，否则老机器永远收不到它的更新。
func TestEmbeddedAssetsDeclareVersion(t *testing.T) {
	check := func(path string) {
		b, err := FS.ReadFile(path)
		if err != nil {
			t.Fatalf("内嵌资产读不到 %s: %v", path, err)
		}
		if v := assetVersion(b); v == [3]int{} {
			t.Errorf("%s 缺版本号声明（TS 写 // @version x.y.z；SKILL.md frontmatter 写 version: x.y.z）", path)
		}
	}
	for _, f := range []string{
		"extensions/a2a.ts", "extensions/browser_use.ts", "extensions/db.ts",
		"extensions/image_vision.ts", "extensions/memory.ts", "extensions/memory_hmem.ts",
		"extensions/pc_use.ts", "extensions/skill_market.ts", "extensions/time_context.ts",
		"policies/context_policy.ts", "policies/compaction_policy.ts", "policies/tool_guard.ts",
		"skills/a2a/SKILL.md", "skills/auto-cd/SKILL.md", "skills/browser-use/SKILL.md",
		"skills/database/SKILL.md", "skills/handoff/SKILL.md", "skills/mcp-connect/SKILL.md",
		"skills/memory/SKILL.md", "skills/mizar-config/SKILL.md", "skills/repo-map/SKILL.md",
	} {
		check(f)
	}
}
