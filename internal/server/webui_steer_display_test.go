package server

import (
	"strings"
	"testing"
)

// TestWebUISteerSealsReplyBubble 守「纠正后 AI 的响应另起一条回复、显示在插话下一行」：
// 用户反馈——运行中发纠正后，AI 响应纠正的文本没有立马出现在纠正下面，
// 因为流式增量还被 ensureReply() 塞进插话上方那条旧回复气泡里。
// 修法：steer 成功后 sealLiveReply()（封口当前回复气泡，清 liveReply/streamBuf）。
func TestWebUISteerSealsReplyBubble(t *testing.T) {
	b, err := webuiFS.ReadFile("webui/app.js")
	if err != nil {
		t.Fatalf("读取内嵌 app.js: %v", err)
	}
	js := string(b)
	for _, want := range []string{
		"function sealLiveReply()",
		"liveReply = null;",
		"streamBuf = \"\";",
		"streamStep = -1;",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js 缺少 %q", want)
		}
	}
	// steer 成功分支里必须是「先画插话气泡、再封口」，顺序反了 AI 响应就会跑到插话上面
	iSteer := strings.Index(js, "addSteerMsg(convId, text, sentAttach);\n              sealLiveReply();")
	if iSteer < 0 {
		t.Fatalf("steer 成功后必须在 addSteerMsg 之后调用 sealLiveReply()")
	}
}
