package server

import (
	"strings"
	"testing"
)

// TestWebUIStepsAutoscroll 锁定「WebUI 过程框（steps 面板）跟着新内容自动滚动」这条前端契约。
//
// 回归点：面板是限高 + 内部滚动（style.css .msg.assistant .steps）。
// 之前两处会让人以为卡住：
//  1. scroll 事件是异步派发的：程序设完 scrollTop 后内容又长了一截，事件到的时候
//     scrollTop 还是旧值而 scrollHeight 已变大 → atEnd 为假 → 被误判成「用户手动上翻」
//     → 之后再也不跟随。所以程序滚完要记下 lastAutoTop，scroll 事件里只有滚动位置
//     真的对不上（用户动的）才判上翻。
//  2. thinking 增量只改 textContent、没调 scrollStepsToEnd → 面板停在旧位置。
func TestWebUIStepsAutoscroll(t *testing.T) {
	b, err := webuiFS.ReadFile("webui/app.js")
	if err != nil {
		t.Fatalf("读取内嵌 app.js: %v", err)
	}
	js := string(b)

	cases := []struct{ name, want string }{
		{"记录程序滚到的位置", "st.lastAutoTop = sb.scrollTop;"},
		{"scroll 事件里比对 lastAutoTop 才判上翻", "if (st.lastAutoTop >= 0 && Math.abs(sb.scrollTop - st.lastAutoTop) <= 2) return;"},
		{"贴底时清掉上翻标记", "st.userUp = false;"},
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
		t.Error("thinking 增量更新后应调用 scrollStepsToEnd(sb)，否则过程框不跟随滚动")
	}
}
