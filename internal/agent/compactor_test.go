package agent

import (
	"strings"
	"testing"
)

// buildMsgs 构造测试消息流。
func buildMsgs(n int) []Message {
	var msgs []Message
	for i := 0; i < n; i++ {
		msgs = append(msgs,
			Message{Role: RoleUser, Content: "用户问题 " + strings.Repeat("中", 20) + " " + string(rune('a'+i%26)) + strings.Repeat("x", 40)},
			Message{Role: RoleAssistant, Content: "{\"action\":\"tool\",\"tool\":\"calc\",\"args\":\"1+1\"}", Kind: KindToolCall},
			Message{Role: RoleUser, Content: "工具结果: {\"tool_name\":\"calc\",\"output\":\"2\"}", Kind: KindToolResult},
		)
	}
	return msgs
}

func TestEstimateTokens(t *testing.T) {
	// 中文按字符 1 token，英文按 3.5 字符 1 token（上取整）
	m := Message{Role: RoleUser, Content: "你好世界"}
	if got := EstimateTokens(m); got != 4 {
		t.Errorf("EstimateTokens(你好世界) = %d, want 4", got)
	}
	m2 := Message{Role: RoleUser, Content: "abc"}
	if got := EstimateTokens(m2); got != 1 {
		t.Errorf("EstimateTokens(abc) = %d, want 1", got)
	}
	// 40 个 ASCII 字符：4 字符/token 会算成 10（偏低），3.5 应为 12
	m3 := Message{Role: RoleUser, Content: strings.Repeat("x", 40)}
	if got := EstimateTokens(m3); got != 12 {
		t.Errorf("EstimateTokens(40 x) = %d, want 12", got)
	}
	// 中英混合：4 中文 + 7 ASCII → 4 + 2 = 6
	m4 := Message{Role: RoleUser, Content: "你好世界" + strings.Repeat("x", 7)}
	if got := EstimateTokens(m4); got != 6 {
		t.Errorf("EstimateTokens(4中文+7x) = %d, want 6", got)
	}
}

func TestFindCutPointNeverCutsToolResult(t *testing.T) {
	c := DefaultCompactor(func([]Message) (string, error) { return "s", nil })
	c.KeepRecentTokens = 100 // 很小，强制切点往前
	msgs := buildMsgs(10)
	cut := c.FindCutPoint(msgs)
	if cut < 0 {
		t.Fatalf("expected a cut point")
	}
	// 切点处必须是合法切点（不能是 tool_result / summary）
	if !msgs[cut].IsCutPoint() {
		t.Errorf("cut index %d is not a cut point: %+v", cut, msgs[cut])
	}
	// 从切点往后，tool_result 必须紧跟在它的 tool_call 后（配对完整性）
	for i := cut; i < len(msgs); i++ {
		if msgs[i].Kind == KindToolResult {
			if i-1 < cut || msgs[i-1].Kind != KindToolCall {
				t.Errorf("broken tool pair at %d: tool_result without preceding tool_call", i)
			}
		}
	}
}

func TestFindCutPointRespectsBudget(t *testing.T) {
	c := DefaultCompactor(func([]Message) (string, error) { return "s", nil })
	msgs := buildMsgs(50) // 每 3 条约 65+ tokens，50 组 ≈ 3200
	c.KeepRecentTokens = 300
	cut := c.FindCutPoint(msgs)
	if cut < 0 {
		t.Fatal("expected cut")
	}
	kept := EstimateMessages(msgs[cut:])
	if kept > 300*2 { // 允许一定误差（切点粒度）
		t.Errorf("kept tokens %d exceeds budget*2", kept)
	}
}

func TestCompactInsertsSummaryAfterSystem(t *testing.T) {
	var summarized []Message
	c := DefaultCompactor(func(msgs []Message) (string, error) {
		summarized = msgs
		return "## Goal\n测试", nil
	})
	c.KeepRecentTokens = 100
	msgs := append([]Message{{Role: RoleSystem, Content: "sys"}}, buildMsgs(8)...)
	out, err := c.Compact(msgs)
	if err != nil {
		t.Fatal(err)
	}
	// 结构: [system, summary, keep...]
	if out[0].Role != RoleSystem {
		t.Errorf("out[0] should be system")
	}
	if out[1].Kind != KindSummary || !strings.Contains(out[1].Content, "Goal") {
		t.Errorf("out[1] should be summary, got %+v", out[1])
	}
	if len(summarized) == 0 {
		t.Error("summarize should have been called")
	}
	// out = [system, summary, keep...]；keep 从切点开始
	cut := c.FindCutPoint(msgs)
	want := 2 + (len(msgs) - cut)
	if len(out) != want {
		t.Errorf("length mismatch: out=%d want=%d (cut=%d)", len(out), want, cut)
	}
}

func TestCompactNoSummarizeWhenUnderBudget(t *testing.T) {
	c := DefaultCompactor(func([]Message) (string, error) { return "s", nil })
	c.ContextWindow = 1000000
	msgs := buildMsgs(5)
	if c.ShouldCompact(EstimateMessages(msgs)) {
		t.Error("should not compact under budget")
	}
	out, err := c.Compact(msgs)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != len(msgs) {
		t.Errorf("no-op compact should return same length")
	}
}

func TestCompactorNil(t *testing.T) {
	var c *Compactor
	msgs := buildMsgs(3)
	if c.ShouldCompact(100) {
		t.Error("nil compactor never compacts")
	}
	out, err := c.Compact(msgs)
	if err != nil || len(out) != len(msgs) {
		t.Error("nil compact no-op")
	}
}

// 回归：一条超大消息（如 grep 扫到二进制文件产生的 3MB 输出，≈98 万 tokens）
// 不能被「保留最近」原样留下——否则 /compact 提示成功但估算几乎不降，
// 用户看到的是「压缩成功，上下文占用还是 100%（或 200%）」。
func oversizeMsgs() ([]Message, string) {
	giant := strings.Repeat("x", 350000) // ≈100k tokens（ASCII 按 3.5 字符/token）
	msgs := []Message{
		{Role: RoleUser, Content: "帮我找一下查找功能"},
		{Role: RoleAssistant, Content: "{\"action\":\"tool\"}", Kind: KindToolCall},
		{Role: RoleUser, Content: giant, Kind: KindToolResult},
		{Role: RoleAssistant, Content: "看完了，改好了"},
		{Role: RoleUser, Content: "继续"},
		{Role: RoleAssistant, Content: "好"},
	}
	return msgs, giant
}

func TestCompactForceDropsOversizedRecentMessage(t *testing.T) {
	msgs, giant := oversizeMsgs()
	c := &Compactor{
		ContextWindow:    100000,
		ReserveTokens:    20000,
		KeepRecentTokens: 15000,
		Summarize:        func(ms []Message) (string, error) { return "摘要", nil },
	}
	if est := EstimateMessages(msgs); est < c.ContextWindow-c.ReserveTokens {
		t.Fatalf("前置条件：估算应超阈值，实际 %d", est)
	}
	out, err := c.CompactForce(msgs, c.KeepRecentTokens)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range out {
		if len(m.Content) >= len(giant) {
			t.Fatalf("超大消息被原样保留（压缩等于没做）: %d 字符", len(m.Content))
		}
	}
	if est := EstimateMessages(out); est > c.KeepRecentTokens*2 {
		t.Fatalf("压缩后估算应大幅下降，实际 %d tokens", est)
	}
}

// 同一根因的自动压缩路径（FindCutPoint）也要把超大消息摘要掉。
func TestCompactDropsOversizedMessage(t *testing.T) {
	msgs, giant := oversizeMsgs()
	c := &Compactor{
		ContextWindow:    100000,
		ReserveTokens:    20000,
		KeepRecentTokens: 15000,
		Summarize:        func(ms []Message) (string, error) { return "摘要", nil },
	}
	out, err := c.Compact(msgs)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range out {
		if len(m.Content) >= len(giant) {
			t.Fatalf("超大消息被原样保留: %d 字符", len(m.Content))
		}
	}
	if est := EstimateMessages(out); est > c.KeepRecentTokens*2 {
		t.Fatalf("压缩后估算应大幅下降，实际 %d tokens", est)
	}
}

// 图片附件要计入估算：只算 Content 会让多模态历史被系统性低估（压缩偏晚、
// 撞上游 400 才走溢出兜底）。
func TestEstimateTokensCountsImages(t *testing.T) {
	imgs := []ImagePart{{URL: "data:image/png;base64,AAA"}, {URL: "data:image/png;base64,BBB"}}
	m := Message{Role: RoleUser, Content: "看图", Images: imgs}
	want := EstimateTokens(Message{Role: RoleUser, Content: "看图"}) + 2*imageTokensPerImage
	if got := EstimateTokens(m); got != want {
		t.Errorf("EstimateTokens(含 2 张图) = %d, want %d", got, want)
	}
	// 纯图片消息（Content 为空）也不能算成 0
	only := Message{Role: RoleUser, Images: imgs[:1]}
	if got := EstimateTokens(only); got != imageTokensPerImage {
		t.Errorf("EstimateTokens(纯图消息) = %d, want %d", got, imageTokensPerImage)
	}
}
