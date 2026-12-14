package main

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"

	"mizar/internal/config"
	"mizar/internal/engine"
)

func cand(name, command, url string, exists bool) config.MCPCandidate {
	c := config.MCPCandidate{Exists: exists, Sources: []string{"/tmp/home/.claude.json"}}
	c.Conf.Name = name
	c.Conf.Command = command
	c.Conf.URL = url
	return c
}

func TestParseMCPImportArgs(t *testing.T) {
	ow, sel := parseMCPImportArgs([]string{"1,3", "--overwrite", "all"})
	if !ow {
		t.Error("应识别 --overwrite")
	}
	if strings.Join(sel, "|") != "1|3|all" {
		t.Errorf("逗号选择项解析错误: %v", sel)
	}
	ow, sel = parseMCPImportArgs(nil)
	if ow || len(sel) != 0 {
		t.Errorf("空参数应无覆盖无选择: %v %v", ow, sel)
	}
}

func TestResolveMCPImportPicks(t *testing.T) {
	cands := []config.MCPCandidate{
		cand("alpha", "npx", "", false),
		cand("beta", "", "http://b/mcp", false),
		cand("alpine", "npx", "", false),
	}
	// 序号（1 基）+ 逗号已在 parse 阶段拆开
	picks, err := resolveMCPImportPicks(cands, []string{"1", "2"})
	if err != nil || len(picks) != 2 || picks[0] != 0 || picks[1] != 1 {
		t.Fatalf("序号解析失败: %v %v", picks, err)
	}
	// all
	picks, err = resolveMCPImportPicks(cands, []string{"all"})
	if err != nil || len(picks) != 3 {
		t.Fatalf("all 应选中全部: %v %v", picks, err)
	}
	// 名字精确
	picks, err = resolveMCPImportPicks(cands, []string{"beta"})
	if err != nil || len(picks) != 1 || picks[0] != 1 {
		t.Fatalf("名字解析失败: %v %v", picks, err)
	}
	// 名字前缀歧义（alpha/alpine）
	if _, err := resolveMCPImportPicks(cands, []string{"alp"}); err == nil {
		t.Error("歧义前缀应报错")
	}
	// 序号越界
	if _, err := resolveMCPImportPicks(cands, []string{"9"}); err == nil {
		t.Error("越界序号应报错")
	}
	// 不存在的名字
	if _, err := resolveMCPImportPicks(cands, []string{"nope"}); err == nil {
		t.Error("不存在的名字应报错")
	}
}

func TestMCPImportPlan(t *testing.T) {
	servers := []engine.MCPServerConf{{Name: "keep", Command: "x"}}
	cands := []config.MCPCandidate{
		cand("new1", "npx", "", false),
		cand("keep", "npx-new", "", true), // 同名已存在
		cand("new2", "", "http://n2/mcp", false),
	}
	// 默认：同名跳过
	merged, imported, skipped := mcpImportPlan(servers, cands, []int{0, 1, 2}, false)
	if strings.Join(imported, ",") != "new1,new2" {
		t.Errorf("imported 错误: %v", imported)
	}
	if strings.Join(skipped, ",") != "keep" {
		t.Errorf("skipped 错误: %v", skipped)
	}
	if len(merged) != 3 {
		t.Errorf("合并后应有 3 条: %+v", merged)
	}
	// 原切片不应被修改
	if len(servers) != 1 || servers[0].Command != "x" {
		t.Errorf("入参 servers 被改写: %+v", servers)
	}
	// --overwrite：替换同名
	merged, imported, skipped = mcpImportPlan(servers, cands, []int{1}, true)
	if strings.Join(imported, ",") != "keep" || len(skipped) != 0 {
		t.Errorf("覆盖导入结果错误: %v %v", imported, skipped)
	}
	if merged[0].Command != "npx-new" {
		t.Errorf("应替换同名配置: %+v", merged[0])
	}
}

func TestMCPScanText(t *testing.T) {
	txt := mcpScanText(nil)
	if !strings.Contains(txt, "未发现") {
		t.Errorf("空候选应提示未发现:\n%s", txt)
	}
	cands := []config.MCPCandidate{
		cand("alpha", "npx", "", false),
		cand("beta", "", "http://b/mcp", true),
	}
	txt = mcpScanText(cands)
	for _, want := range []string{"alpha", "beta", "stdio", "http", "已存在", "/mcp import", "--overwrite"} {
		if !strings.Contains(txt, want) {
			t.Errorf("清单缺少 %q:\n%s", want, txt)
		}
	}
}

// ---------------------------------------------------------------------------
// 多选选择器状态机
// ---------------------------------------------------------------------------

func TestMCPImportPickerDefaults(t *testing.T) {
	cands := []config.MCPCandidate{
		cand("a", "npx", "", false),
		cand("b", "npx", "", true), // 已存在
		cand("c", "npx", "", false),
	}
	p := newMCPImportPicker(cands, 10)
	if got := p.Selected(); len(got) != 2 || got[0] != 0 || got[1] != 2 {
		t.Errorf("默认应勾选未存在的项: %v", got)
	}
	// 空格切换当前项
	p.Toggle()
	if got := p.Selected(); len(got) != 1 || got[0] != 2 {
		t.Errorf("Toggle 后应取消第 1 项: %v", got)
	}
	// 移动并勾选已存在项（用户显式覆盖）
	p.Move(1)
	p.Toggle()
	if got := p.Selected(); len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Errorf("勾选已存在项失败: %v", got)
	}
	// a：还有未勾选的 → 全选
	p.ToggleAll()
	if got := p.Selected(); len(got) != 3 {
		t.Errorf("ToggleAll 应全选: %v", got)
	}
	// 再按 a：全不选
	p.ToggleAll()
	if got := p.Selected(); len(got) != 0 {
		t.Errorf("ToggleAll 应全不选: %v", got)
	}
}

func TestMCPImportPickerViewport(t *testing.T) {
	var cands []config.MCPCandidate
	for i := 0; i < 10; i++ {
		cands = append(cands, cand("s"+string(rune('a'+i)), "npx", "", false))
	}
	p := newMCPImportPicker(cands, 3)
	p.Move(9)
	lo, hi := p.Lines()
	if lo > p.cursor || p.cursor >= hi {
		t.Errorf("光标应在可见窗口内: cursor=%d lines=[%d,%d)", p.cursor, lo, hi)
	}
	if hi-lo != 3 {
		t.Errorf("可见行数应为 3: [%d,%d)", lo, hi)
	}
}

func TestHandleMCPImportPickerKey(t *testing.T) {
	m := newTUIForQueueTest()
	cands := []config.MCPCandidate{
		cand("a", "npx -y a", "", false),
		cand("b", "npx -y b", "", true),
	}
	m.mcpImportPickerActive = newMCPImportPicker(cands, 10)

	// 空格取消第 1 项
	if handled, _ := m.handleMCPImportPickerKey(tcell.NewEventKey(tcell.KeyRune, ' ', tcell.ModNone)); !handled {
		t.Fatal("空格应被选择器处理")
	}
	if got := m.mcpImportPickerActive.Selected(); len(got) != 0 {
		t.Errorf("空格后应无勾选项: %v", got)
	}
	// ↓ 移动 → 空格勾选第 2 项（已存在）
	m.handleMCPImportPickerKey(tcell.NewEventKey(tcell.KeyDown, 0, tcell.ModNone))
	m.handleMCPImportPickerKey(tcell.NewEventKey(tcell.KeyRune, ' ', tcell.ModNone))
	if got := m.mcpImportPickerActive.Selected(); len(got) != 1 || got[0] != 1 {
		t.Errorf("应勾选第 2 项: %v", got)
	}
	// Esc 关闭
	if handled, _ := m.handleMCPImportPickerKey(tcell.NewEventKey(tcell.KeyEsc, 0, tcell.ModNone)); !handled {
		t.Fatal("Esc 应被处理")
	}
	if m.mcpImportPickerActive != nil {
		t.Error("Esc 后选择器应关闭")
	}
	// 未激活时按键不处理
	if handled, _ := m.handleMCPImportPickerKey(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone)); handled {
		t.Error("未激活时不应处理按键")
	}
}

func TestRenderMCPImportPicker(t *testing.T) {
	m := newTUIForQueueTest()
	cands := []config.MCPCandidate{
		cand("alpha", "npx -y a", "", false),
		cand("beta", "", "http://b/mcp", true),
	}
	m.mcpImportPickerActive = newMCPImportPicker(cands, 10)
	m.renderMCPImportPicker()

	text := m.textView.GetText(true)
	for _, want := range []string{"alpha", "beta", "[x]", "[ ]", "▸", "已存在", "Enter 导入"} {
		if !strings.Contains(text, want) {
			t.Errorf("渲染缺少 %q:\n%s", want, text)
		}
	}
}
