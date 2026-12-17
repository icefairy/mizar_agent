package gateway

import (
	"context"
	"strings"
	"sync"
	"testing"
)

// fakeStreamAdapter 同时实现 Messenger / Editor / Reactor 的假适配器。
type fakeStreamAdapter struct {
	mu        sync.Mutex
	sent      []string
	edits     []string
	reactions []string // "add:Typing" / "add:CrossMark" / "del:rc_1"
	nextID    int
}

func (f *fakeStreamAdapter) Name() string                       { return "feishu" }
func (f *fakeStreamAdapter) Serve(ctx context.Context) error    { <-ctx.Done(); return nil }
func (f *fakeStreamAdapter) Stop()                              {}
func (f *fakeStreamAdapter) Reply(messageID, text string) error { return nil }

func (f *fakeStreamAdapter) Send(chatID, text string) error {
	_, err := f.SendMessage(chatID, text)
	return err
}

func (f *fakeStreamAdapter) SendMessage(chatID, text string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	id := "om_" + string(rune('0'+f.nextID))
	f.sent = append(f.sent, text)
	return id, nil
}

func (f *fakeStreamAdapter) EditMessage(messageID, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.edits = append(f.edits, text)
	return nil
}

func (f *fakeStreamAdapter) AddReaction(messageID, emoji string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reactions = append(f.reactions, "add:"+emoji)
	return "rc_1", nil
}

func (f *fakeStreamAdapter) RemoveReaction(messageID, reactionID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reactions = append(f.reactions, "del:"+reactionID)
	return nil
}

func TestTurnStreamBuffersUntilEnoughText(t *testing.T) {
	ad := &fakeStreamAdapter{}
	ts := &turnStream{ad: ad, chat: "oc_1"}
	ts.Chunk("短")
	if len(ad.sent) != 0 {
		t.Fatalf("内容太少不该开流式消息，实际发了 %d 条", len(ad.sent))
	}
	// 攒够了才发首条，且带游标
	ts.Chunk(strings.Repeat("字", streamFirstSendAt))
	if len(ad.sent) != 1 {
		t.Fatalf("攒够阈值后应发出首条，实际 %d 条", len(ad.sent))
	}
	if !strings.HasSuffix(ad.sent[0], streamCursor) {
		t.Fatalf("中间态应带游标: %q", ad.sent[0])
	}
}

func TestTurnStreamFinishEditsInPlaceAndStripsCursor(t *testing.T) {
	ad := &fakeStreamAdapter{}
	ts := &turnStream{ad: ad, chat: "oc_1"}
	final := strings.Repeat("字", streamFirstSendAt+10)
	ts.Chunk(final)
	if ok := ts.Finish(final, false); !ok {
		t.Fatal("Finish 应报告已交付")
	}
	if len(ad.edits) == 0 {
		t.Fatal("终稿应通过编辑同一条消息交付")
	}
	last := ad.edits[len(ad.edits)-1]
	if strings.Contains(last, streamCursor) {
		t.Fatalf("终稿不该带游标: %q", last)
	}
	if last != final {
		t.Fatalf("终稿内容不符: %q", last)
	}
}

func TestTurnStreamFinishWithoutAnyMessageFallsBack(t *testing.T) {
	ad := &fakeStreamAdapter{}
	ts := &turnStream{ad: ad, chat: "oc_1"}
	if ok := ts.Finish("很短的回答", false); ok {
		t.Fatal("没发过流式消息时 Finish 应返回 false（走常规发送）")
	}
	if len(ad.sent) != 0 && len(ad.edits) != 0 {
		t.Fatalf("不该自己发消息: %#v %#v", ad.sent, ad.edits)
	}
}

func TestTurnStreamReactionLifecycle(t *testing.T) {
	ad := &fakeStreamAdapter{}
	ts := &turnStream{ad: ad, chat: "oc_1", userMsgID: "om_user"}
	ts.begin()
	ts.Finish("", false)
	if len(ad.reactions) < 2 || ad.reactions[0] != "add:Typing" || ad.reactions[1] != "del:rc_1" {
		t.Fatalf("表情应为「加 Typing → 删掉」: %#v", ad.reactions)
	}
	if strings.Contains(strings.Join(ad.reactions, ","), "CrossMark") {
		t.Fatalf("成功时不该加失败表情: %#v", ad.reactions)
	}

	ad2 := &fakeStreamAdapter{}
	ts2 := &turnStream{ad: ad2, chat: "oc_1", userMsgID: "om_user"}
	ts2.begin()
	ts2.Finish("", true)
	if !strings.Contains(strings.Join(ad2.reactions, ","), "add:CrossMark") {
		t.Fatalf("失败时应加 CrossMark: %#v", ad2.reactions)
	}
}

func TestTurnStreamNilSafe(t *testing.T) {
	var ts *turnStream
	ts.begin()
	ts.Chunk("x")
	ts.Break()
	ts.endReaction(true)
	if ts.Finish("x", false) {
		t.Fatal("nil turnStream 的 Finish 应返回 false")
	}
}

func TestTurnStreamBreakStartsNewBubble(t *testing.T) {
	ad := &fakeStreamAdapter{}
	ts := &turnStream{ad: ad, chat: "oc_1"}
	ts.Chunk(strings.Repeat("字", streamFirstSendAt))
	if len(ad.sent) != 1 {
		t.Fatalf("应先发出第一段: %d", len(ad.sent))
	}
	ts.Break()
	// 分段后的新内容应另开一条消息，而不是继续编辑第一条
	ts.Chunk(strings.Repeat("段", streamFirstSendAt))
	if len(ad.sent) != 2 {
		t.Fatalf("分段后应另开一条消息，实际 %d 条", len(ad.sent))
	}
}

func TestTurnStreamEditBudgetStopsRefreshing(t *testing.T) {
	ad := &fakeStreamAdapter{}
	ts := &turnStream{ad: ad, chat: "oc_1"}
	// 直接构造「已经编辑满预算」的状态：先发首条，再把预算耗尽后刷新
	ts.Chunk(strings.Repeat("字", streamFirstSendAt))
	ts.mu.Lock()
	ts.edits = streamMaxEdits
	ts.mu.Unlock()
	ts.Chunk("再加一点内容") // 内容变了才会走到预算判断
	ts.flush()
	if !ts.stopped {
		t.Fatalf("编辑预算用尽后应停止刷新（fn=flush, edits=%d）", ts.edits)
	}
}

func TestContinuationText(t *testing.T) {
	// 终稿为空（被中止）时，用已显示的内容定稿，不再发新消息
	ad := &fakeStreamAdapter{}
	ts := &turnStream{ad: ad, chat: "oc_1"}
	ts.Chunk(strings.Repeat("字", streamFirstSendAt))
	if ok := ts.Finish("", false); !ok {
		t.Fatal("终稿为空时应以已显示内容定稿并报告已交付")
	}
	if strings.Contains(ad.edits[len(ad.edits)-1], streamCursor) {
		t.Fatal("定稿不该带游标")
	}
}

func TestCloseFences(t *testing.T) {
	if got := closeFences("```go\nfmt.Println(1)"); !strings.HasSuffix(got, "\n```") {
		t.Fatalf("未闭合围栏应补一个，实际 %q", got)
	}
	ok := "```go\nx\n```"
	if got := closeFences(ok); got != ok {
		t.Fatalf("已闭合不该改动，实际 %q", got)
	}
}
