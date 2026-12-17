package skills

import (
	"os"
	"path/filepath"
	"testing"
)

// writeSkillRel 在 dir 下的相对路径写入 SKILL.md 内容（支持多级目录）。
func writeSkillRel(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// skillDoc 生成一个带 frontmatter 的 SKILL.md 正文。
func skillDoc(name, desc string) string {
	return "---\nname: " + name + "\ndescription: " + desc + "\n---\n\n# " + name + "\n正文\n"
}

// TestLoadCategorized 分类布局 <category>/<skill>/SKILL.md 应被加载且带 Category。
func TestLoadCategorized(t *testing.T) {
	dir := t.TempDir()
	writeSkillRel(t, dir, "devops/docker-ops/SKILL.md", skillDoc("docker-ops", "Docker 运维"))
	writeSkillRel(t, dir, "reverse/ida-tips/SKILL.md", skillDoc("ida-tips", "IDA 技巧"))
	writeSkillRel(t, dir, "flat-skill/SKILL.md", skillDoc("flat-skill", "无分类技能"))

	m := NewManager(dir)
	loaded, failed := m.LoadAll()
	if len(failed) > 0 {
		t.Fatalf("failed: %v", failed)
	}
	if len(loaded) != 3 {
		t.Fatalf("loaded=%v, want 3", loaded)
	}
	cases := map[string]string{
		"docker-ops": "devops",
		"ida-tips":   "reverse",
		"flat-skill": "", // 顶层单层目录 → 无分类
	}
	for name, wantCat := range cases {
		s, ok := m.Get(name)
		if !ok {
			t.Fatalf("skill %q 未加载", name)
		}
		if s.Category != wantCat {
			t.Errorf("skill %q Category=%q, want %q", name, s.Category, wantCat)
		}
	}
}

// TestLoadThreeLevelIgnoredAsSkill 分类目录本身不含 SKILL.md，不能变成技能。
func TestLoadThreeLevelIgnoredAsSkill(t *testing.T) {
	dir := t.TempDir()
	// 分类目录里只有子技能，没有自己的 SKILL.md
	writeSkillRel(t, dir, "devops/a/SKILL.md", skillDoc("a", "A"))
	writeSkillRel(t, dir, "devops/b/SKILL.md", skillDoc("b", "B"))

	m := NewManager(dir)
	loaded, _ := m.LoadAll()
	if len(loaded) != 2 {
		t.Fatalf("loaded=%v, want 2（分类目录不能算技能）", loaded)
	}
	if _, ok := m.Get("devops"); ok {
		t.Fatal("分类目录 devops 被误当成技能")
	}
}

// TestRenderIndexShowsCategory 索引注入要带分类，便于模型按领域筛选。
func TestRenderIndexShowsCategory(t *testing.T) {
	dir := t.TempDir()
	writeSkillRel(t, dir, "devops/docker-ops/SKILL.md", skillDoc("docker-ops", "Docker 运维"))
	m := NewManager(dir)
	m.LoadAll()
	out := m.RenderIndex()
	if !contains(out, "devops") {
		t.Fatalf("RenderIndex 未出现分类: %s", out)
	}
	if !contains(out, "docker-ops") {
		t.Fatalf("RenderIndex 未出现技能名: %s", out)
	}
}

// TestCategories 分类清单去重排序。
func TestCategories(t *testing.T) {
	dir := t.TempDir()
	writeSkillRel(t, dir, "devops/a/SKILL.md", skillDoc("a", "A"))
	writeSkillRel(t, dir, "devops/b/SKILL.md", skillDoc("b", "B"))
	writeSkillRel(t, dir, "reverse/c/SKILL.md", skillDoc("c", "C"))
	writeSkillRel(t, dir, "flat/SKILL.md", skillDoc("flat", "无分类"))
	m := NewManager(dir)
	m.LoadAll()
	cats := m.Categories()
	want := []string{"devops", "reverse"}
	if len(cats) != len(want) {
		t.Fatalf("Categories=%v, want %v", cats, want)
	}
	for i := range want {
		if cats[i] != want[i] {
			t.Fatalf("Categories=%v, want %v", cats, want)
		}
	}
}

// TestAllByCategory 按分类过滤。
func TestAllByCategory(t *testing.T) {
	dir := t.TempDir()
	writeSkillRel(t, dir, "devops/a/SKILL.md", skillDoc("a", "A"))
	writeSkillRel(t, dir, "reverse/c/SKILL.md", skillDoc("c", "C"))
	m := NewManager(dir)
	m.LoadAll()
	got := m.AllByCategory("devops")
	if len(got) != 1 || got[0].Name != "a" {
		t.Fatalf("AllByCategory(devops)=%v", got)
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})()
}

// 多级分类（Hermes dev profile 的 mlops/cloud/modal/SKILL.md 就是这种）：
// 递归扫描要能找到，且 Category 是父目录拼起来的。
func TestLoadMultiLevelCategory(t *testing.T) {
	dir := t.TempDir()
	writeSkillRel(t, dir, "mlops/cloud/modal/SKILL.md", skillDoc("modal", "Modal 云"))
	writeSkillRel(t, dir, "mlops/inference/gguf/SKILL.md", skillDoc("gguf", "GGUF"))

	m := NewManager(dir)
	loaded, failed := m.LoadAll()
	if len(failed) > 0 {
		t.Fatalf("failed: %v", failed)
	}
	if len(loaded) != 2 {
		t.Fatalf("三层分类技能应被加载，loaded=%v", loaded)
	}
	s, ok := m.Get("modal")
	if !ok {
		t.Fatal("modal 未加载")
	}
	if s.Category != "mlops/cloud" {
		t.Fatalf("Category=%q，want mlops/cloud", s.Category)
	}
}

// 技能包内部的 references/ 等附属目录里的 .md 不是技能（不能把资料当技能灌进索引）。
func TestSupportDirsNotScannedAsSkills(t *testing.T) {
	dir := t.TempDir()
	writeSkillRel(t, dir, "reverse/SKILL.md", skillDoc("reverse", "逆向"))
	// references 里居然放了个 SKILL.md（Hermes 的包里就有参考资料是 md）
	writeSkillRel(t, dir, "reverse/references/deep/SKILL.md", skillDoc("deep-ref", "参考资料"))

	m := NewManager(dir)
	m.LoadAll()
	if _, ok := m.Get("deep-ref"); ok {
		t.Fatal("references/ 里的 SKILL.md 不该被当成技能")
	}
	if _, ok := m.Get("reverse"); !ok {
		t.Fatal("reverse 技能本身应加载")
	}
}

// .archive / node_modules 这类目录不扫（Hermes dev profile 有 5MB 的 .archive）。
func TestExcludedDirsNotScanned(t *testing.T) {
	dir := t.TempDir()
	writeSkillRel(t, dir, ".archive/old/SKILL.md", skillDoc("old-skill", "已归档"))
	writeSkillRel(t, dir, "pkg/node_modules/foo/SKILL.md", skillDoc("nm-skill", "依赖里的"))
	writeSkillRel(t, dir, "real/SKILL.md", skillDoc("real", "真技能"))

	m := NewManager(dir)
	m.LoadAll()
	if _, ok := m.Get("old-skill"); ok {
		t.Fatal(".archive 里的技能不该加载")
	}
	if _, ok := m.Get("nm-skill"); ok {
		t.Fatal("node_modules 里的技能不该加载")
	}
	if _, ok := m.Get("real"); !ok {
		t.Fatal("真技能应加载")
	}
}

// 指向目录的符号链接也算技能（Hermes 的技能库里有一批这种软链）。
func TestSymlinkSkillDirLoaded(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	writeSkillRel(t, outside, "linked/ext/SKILL.md", skillDoc("ext", "外部软链技能"))
	if err := os.Symlink(filepath.Join(outside, "linked"), filepath.Join(dir, "linked")); err != nil {
		t.Skipf("symlink 不可用: %v", err)
	}
	m := NewManager(dir)
	m.LoadAll()
	if _, ok := m.Get("ext"); !ok {
		t.Fatal("指向目录的符号链接技能应被加载")
	}
}
