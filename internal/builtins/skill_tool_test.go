package builtins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSkillToolLoad(t *testing.T) {
	dir := t.TempDir()
	skillBody := `---
name: test-skill
description: 一个测试技能

# 正文
这是技能的正文内容。
`
	if err := os.WriteFile(filepath.Join(dir, "test-skill.md"), []byte(skillBody), 0o644); err != nil {
		t.Fatalf("write skill: %v", err)
	}
	st := toolSkill(dir)
	out, err := st.Run("test-skill")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "这是技能的正文内容") {
		t.Fatalf("expected body in output: %q", out)
	}
	if !strings.Contains(out, "[技能:test-skill]") {
		t.Fatalf("expected header in output: %q", out)
	}
}

func TestSkillToolNotFound(t *testing.T) {
	dir := t.TempDir()
	st := toolSkill(dir)
	_, err := st.Run("no-such-skill")
	if err == nil {
		t.Fatal("expected error for unknown skill")
	}
}

func TestSkillToolEmptyName(t *testing.T) {
	dir := t.TempDir()
	st := toolSkill(dir)
	_, err := st.Run("")
	if err == nil {
		t.Fatal("expected error for empty name")
	}
}

// TestSkillToolJSONArgs 原生 function calling 下工具参数是 JSON 对象字符串，
// model 会传 {"name":"project-feihe"} 而非裸技能名；必须能正确解析。
func TestSkillToolJSONArgs(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "project-feihe"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "project-feihe", "SKILL.md"),
		[]byte("---\nname: project-feihe\ndescription: feihe 项目技能\n---\n正文内容\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := toolSkill(dir)
	for _, args := range []string{`{"name": "project-feihe"}`, `{"skill": "project-feihe"}`, `project-feihe`} {
		out, err := st.Run(args)
		if err != nil {
			t.Fatalf("args=%q unexpected error: %v", args, err)
		}
		if !strings.Contains(out, "正文内容") {
			t.Fatalf("args=%q expected body in output: %q", args, out)
		}
	}
	// 找不到时错误信息应给出正确用法，而非误导成 /reload
	_, err := st.Run(`{"name": "no-such-skill"}`)
	if err == nil || !strings.Contains(err.Error(), `{"name":`) {
		t.Fatalf("not found error should hint JSON args shape, got: %v", err)
	}
}

// TestSkillToolArgsSchema 必须有明确的 name 参数 schema，
// 否则 ArgsSchema 退化为 additionalProperties:true，模型会瞎包一层 JSON。
func TestSkillToolArgsSchema(t *testing.T) {
	schema := toolSkill(t.TempDir()).ArgsSchema()
	if schema == nil {
		t.Fatal("skill ArgsSchema should not be nil")
	}
	props, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("expected properties, got %#v", schema)
	}
	if _, ok := props["name"]; !ok {
		t.Fatalf("expected name property, got %#v", props)
	}
	if req, ok := schema["required"].([]string); !ok || len(req) != 1 || req[0] != "name" {
		t.Fatalf("expected required=[name], got %#v", schema["required"])
	}
}

// TestSkillToolCategorized 分类布局 <category>/<name>/SKILL.md 也必须能按名加载
// （此前只找顶层，分类后的技能 skill 工具一律「not found」）。
func TestSkillToolCategorized(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "devops", "docker-ops")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "SKILL.md"),
		[]byte("---\nname: docker-ops\ndescription: docker 运维\n---\n分类技能正文\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := toolSkill(dir)
	out, err := st.Run(`{"name":"docker-ops"}`)
	if err != nil {
		t.Fatalf("分类技能应能按名加载: %v", err)
	}
	if !strings.Contains(out, "分类技能正文") {
		t.Fatalf("未返回分类技能正文: %q", out)
	}
}
