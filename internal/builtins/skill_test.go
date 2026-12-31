package builtins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSkillManage(t *testing.T) {
	dir := t.TempDir()

	call := func(args string) (string, error) {
		return skillManage(dir).Run(args)
	}

	// create（内容含重复片段用于歧义测试）
	out, err := call(`{"operation":"create","name":"disk-watch","description":"监控磁盘空间","content":"检查 df -h 检查"}`)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if !strings.Contains(out, "创建") {
		t.Fatalf("create output: %s", out)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "disk-watch", "SKILL.md"))
	if !strings.Contains(string(b), "监控磁盘空间") {
		t.Fatalf("SKILL.md missing desc: %s", b)
	}

	// list
	out, err = call(`{"operation":"list"}`)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if !strings.Contains(out, "disk-watch") {
		t.Fatalf("list output: %s", out)
	}

	// patch 唯一匹配（"df -h" 只出现一次）
	out, err = call(`{"operation":"patch","name":"disk-watch","find":"df -h","replace":"df -h --total"}`)
	if err != nil {
		t.Fatalf("patch: %v", err)
	}
	// patch 歧义拒绝（"检查" 出现两次）
	_, err = call(`{"operation":"patch","name":"disk-watch","find":"检查","replace":"X"}`)
	if err == nil || !strings.Contains(err.Error(), "歧义") {
		t.Fatalf("patch should reject ambiguous, got %v", err)
	}

	// inspect
	out, err = call(`{"operation":"inspect","name":"disk-watch"}`)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if !strings.Contains(out, "df -h --total") {
		t.Fatalf("inspect output: %s", out)
	}

	// delete
	out, err = call(`{"operation":"delete","name":"disk-watch"}`)
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "disk-watch")); !os.IsNotExist(err) {
		t.Fatalf("skill dir should be gone: %v", err)
	}

	// 非法名
	_, err = call(`{"operation":"create","name":"Bad_Name","description":"x"}`)
	if err == nil {
		t.Fatal("invalid name should fail")
	}
}

func TestSkillManageNotTouchPlugins(t *testing.T) {
	// skill_manage 只写 skills 目录，绝不写插件目录
	dir := t.TempDir()
	plugDir := filepath.Join(dir, "..", "extensions-"+t.Name())
	_ = plugDir // 仅验证 skillsDir 参数内操作
	out, err := skillManage(dir).Run(`{"operation":"create","name":"test-skill","description":"x","content":"y"}`)
	if err != nil || !strings.Contains(out, "创建") {
		t.Fatalf("create: %v %v", out, err)
	}
	// 没有写出 dir 外
	if _, err := os.Stat(filepath.Join(dir, "..", "test-skill")); !os.IsNotExist(err) {
		t.Fatal("skill leaked outside skills dir")
	}
}

// skill_manage / skill_manager 写技能后必须触发变更回调（main 接到「重载技能库」）。
// 2026-12-30 审计：此前写盘后没人重载荷 skm → 新建的技能 /skills、skill_search 查不到。
func TestSkillManageNotifiesChanged(t *testing.T) {
	dir := t.TempDir()
	var got []string
	SetSkillChangedHook(func(p string) { got = append(got, p) })
	defer SetSkillChangedHook(nil)

	if _, err := skillManage(dir).Run(`{"operation":"create","name":"hook-test","description":"d","content":"BODYTEXT-ONE"}`); err != nil {
		t.Fatalf("create: %v", err)
	}
	if len(got) != 1 || !strings.Contains(got[0], "hook-test") {
		t.Fatalf("create 后应回调一次（带 SKILL.md 路径），got %v", got)
	}
	if _, err := skillManage(dir).Run(`{"operation":"patch","name":"hook-test","find":"BODYTEXT-ONE","replace":"BODYTEXT-TWO"}`); err != nil {
		t.Fatalf("patch: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("patch 后应再回调一次，got %v", got)
	}
	if _, err := skillManage(dir).Run(`{"operation":"delete","name":"hook-test"}`); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("delete 后应再回调一次，got %v", got)
	}
}

// TestSkillManageCategorized 分类目录里的技能：patch/edit/delete 都要找得到，
// list 要能列出（此前只扫顶层，分类技能全都摸不到）。
func TestSkillManageCategorized(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "devops", "docker-ops")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(sub, "SKILL.md")
	if err := os.WriteFile(p, []byte("---\nname: docker-ops\ndescription: docker 运维\n---\n旧正文\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sm := skillManage(dir)
	if out, err := sm.Run(`{"operation":"list"}`); err != nil || !strings.Contains(out, "devops/docker-ops") {
		t.Fatalf("list 应列出分类技能: out=%q err=%v", out, err)
	}
	if out, err := sm.Run(`{"operation":"patch","name":"docker-ops","find":"旧正文","replace":"新正文"}`); err != nil {
		t.Fatalf("patch 分类技能失败: %v (%s)", err, out)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "新正文") {
		t.Fatalf("patch 未落到分类目录文件: %s", b)
	}
	if _, err := sm.Run(`{"operation":"delete","name":"docker-ops"}`); err != nil {
		t.Fatalf("delete 分类技能失败: %v", err)
	}
	if _, err := os.Stat(p); err == nil {
		t.Fatal("分类技能未删除")
	}
	if _, err := os.Stat(filepath.Join(dir, "devops")); err == nil {
		t.Fatal("空分类目录应顺手清掉")
	}
}
