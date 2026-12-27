package server

import (
	"strings"
	"testing"
)

// TestWebUIStepsAutoscroll 锁定「WebUI 过程面板跟着新内容自动滚动」这条前端契约。
//
// 面板位于输入框上方（#procPanel，常驻），按「轮」分组（.proc-round）；
// 对话流（#log）里只剩正式文本。面板限高 + 内部滚动，滚动跟随是面板 body
// 级的（不再是每条答复里的小 .steps）：
//  1. scroll 事件异步派发：程序设完 scrollTop 后内容又长了一截，事件到的时候
//     scrollTop 还是旧值 → 误判「用户手动上翻」→ 从此不跟随。所以程序滚完
//     要记下 lastAutoTop，scroll 事件里只有滚动位置真的对不上才判上翻。
//  2. thinking 增量只改 textContent、没调 scrollStepsToEnd → 面板停在旧位置。
func TestWebUIStepsAutoscroll(t *testing.T) {
	b, err := webuiFS.ReadFile("webui/app.js")
	if err != nil {
		t.Fatalf("读取内嵌 app.js: %v", err)
	}
	js := string(b)

	cases := []struct{ name, want string }{
		{"面板级滚动位置记录", "panelLastAutoTop = procPanelBody.scrollTop;"},
		{"scroll 事件里比对 lastAutoTop 才判上翻", "if (panelLastAutoTop >= 0 && Math.abs(procPanelBody.scrollTop - panelLastAutoTop) <= 2) return;"},
		{"贴底时清掉上翻标记", "panelUserUp = false;"},
		{"自动滚动关闭时不动面板", "if (!stepsAutoScroll) return;"},
		{"thinking 增量也跟随", "thinkStepEl.textContent = thinkStepBuf;"},
	}
	for _, c := range cases {
		if !strings.Contains(js, c.want) {
			t.Errorf("%s：app.js 缺少 %q", c.name, c.want)
		}
	}
	// thinking 分支里紧跟 textContent 之后必须有一次 scrollStepsToEnd
	idx := strings.Index(js, "thinkStepEl.textContent = thinkStepBuf;")
	if idx < 0 {
		t.Fatal("找不到 thinking 文本更新处")
	}
	tail := js[idx:]
	if end := strings.Index(tail, "return;"); end > 0 {
		tail = tail[:end]
	}
	if !strings.Contains(tail, "scrollStepsToEnd(sb)") {
		t.Error("thinking 增量更新后应调用 scrollStepsToEnd(sb)，否则过程面板不跟随滚动")
	}
}

// TestWebUIProcPanel 锁定「工具过程进输入框上方常驻面板、对话流只留正式文本」契约。
//
// 回归点（本轮改动）：
//  - 对话流里答复气泡不再内嵌 .steps（ensureReply 只建 .text）；
//  - 步骤统一进 .proc-round-body（ensureSteps 懒建 .proc-round 分组）；
//  - 切会话/新建会话清空面板（clearLog → clearProcPanel），随后历史回放重建；
//  - 面板头可整体收起，状态持久化。
func TestWebUIProcPanel(t *testing.T) {
	b, err := webuiFS.ReadFile("webui/app.js")
	if err != nil {
		t.Fatalf("读取内嵌 app.js: %v", err)
	}
	js := string(b)

	for _, want := range []string{
		"function ensureProcRound(prepend, title)",
		"function clearProcPanel()",
		// 答复气泡只含 .text，不再含 .steps
		"'<div class=\"text\"></div></div>'",
		// 步骤进轮分组
		`r.querySelector(".proc-round-body")`,
		// 切会话/新建清空面板
		"clearProcPanel();",
		// 面板收起态持久化
		"localStorage.setItem(\"mizar-proc-collapsed\"",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js 缺少过程面板契约 %q", want)
		}
	}
	// 旧契约必须消失：答复气泡不再内嵌 .steps
	if strings.Contains(js, `'<div class="text"></div><div class="steps"></div></div>'`) {
		t.Error("ensureReply 仍内嵌 .steps，应只放 .text（过程已进常驻面板）")
	}

	// HTML 里面板必须挂在 composer（输入框）上方
	h, err := webuiFS.ReadFile("webui/index.html")
	if err != nil {
		t.Fatalf("读取内嵌 index.html: %v", err)
	}
	hs := string(h)
	for _, want := range []string{`id="procPanel"`, `id="procPanelHead"`, `id="procPanelBody"`} {
		if !strings.Contains(hs, want) {
			t.Errorf("index.html 缺少 %s", want)
		}
	}
	// 顺序：procPanel 必须在 composer 之前（渲染在输入框上方）
	if !strings.Contains(hs, "queueBar") {
		t.Fatal("找不到 queueBar")
	}
	if strings.Index(hs, "id=\"procPanel\"") > strings.Index(hs, "id=\"composer\"") {
		t.Error("procPanel 必须在 composer 之前，否则渲染到输入框下方")
	}
}

// TestWebUIProcPanelCSS 锁定面板样式契约：限高 + 内部滚动 + 空面板收起。
func TestWebUIProcPanelCSS(t *testing.T) {
	b, err := webuiFS.ReadFile("webui/style.css")
	if err != nil {
		t.Fatalf("读取内嵌 style.css: %v", err)
	}
	css := string(b)
	for _, want := range []string{
		".proc-panel-body {",
		"max-height: 180px; overflow-y: auto;",
		".proc-panel-body:empty { display: none; }",
		".proc-panel.collapsed .proc-panel-body { display: none; }",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("style.css 缺少 %q", want)
		}
	}
}
