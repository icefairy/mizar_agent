package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mizar/internal/agent"
	"mizar/internal/session"
)

// fakeAdapter 记录投递出去的文本；Serve 只阻塞到 ctx 结束。
type fakeAdapter struct {
	mu       sync.Mutex
	sent     []string
	replyTo  []string
	serveErr error
	stopped  bool
}

func (f *fakeAdapter) Name() string { return "feishu" }

func (f *fakeAdapter) Serve(ctx context.Context) error {
	<-ctx.Done()
	return f.serveErr
}

func (f *fakeAdapter) Send(chatID, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, text)
	f.replyTo = append(f.replyTo, "")
	return nil
}

func (f *fakeAdapter) Reply(messageID, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, text)
	f.replyTo = append(f.replyTo, messageID)
	return nil
}

func (f *fakeAdapter) Stop() {
	f.mu.Lock()
	f.stopped = true
	f.mu.Unlock()
}

func (f *fakeAdapter) sentTexts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.sent...)
}

// waitSends 等到第 n 条投递出现（发送是异步的，测试不能假设立刻可见）。
func (f *fakeAdapter) waitSends(t *testing.T, n int, timeout time.Duration) []string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		got := f.sentTexts()
		if len(got) >= n {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("等待 %d 条投递超时，实际 %d 条: %#v", n, len(f.sentTexts()), f.sentTexts())
	return nil
}

func (f *fakeAdapter) waitIdle(t *testing.T, n int, d time.Duration) []string {
	t.Helper()
	time.Sleep(d)
	got := f.sentTexts()
	if len(got) != n {
		t.Fatalf("投递条数应为 %d，实际 %d: %#v", n, len(got), got)
	}
	return got
}

// newTestGateway 造一个不依赖 LLM/网络的网关：
// run 被替换成 fake，只验证路由/准入/去重/排队/命令这些网关自身的逻辑。
func newTestGateway(t *testing.T, cfg *Config, run func(text string) (string, error)) (*Gateway, *fakeAdapter) {
	t.Helper()
	if cfg == nil {
		cfg = &Config{}
	}
	if cfg.Access.AllowAll == false && len(cfg.Access.AllowedUsers) == 0 {
		cfg.Access.AllowAll = true // 多数用例不关心准入，单独有用例覆盖
	}
	dir := t.TempDir()
	g := New(Options{
		Template:  nil, // 故意不给模板：Agent 克隆在用例里不参与
		Store:     session.New(filepath.Join(dir, "sessions")),
		Config:    cfg,
		Version:   "test",
		Logf:      func(string, ...any) {},
		IndexPath: filepath.Join(dir, "index.json"),
	})
	g.run = func(s *chatSession, text string) (string, error) { return run(text) }
	ad := &fakeAdapter{}
	g.Register(ad)
	return g, ad
}

// dm 一条私聊消息。chat_id 由 user 决定 —— 同一个人的多条消息必须落进同一个
// 会话（否则用例里「同一会话」其实每次都在开新会话，测不到路由与串行）。
func dm(msgID, user, text string) Inbound {
	return Inbound{Platform: "feishu", ID: msgID, ChatID: "oc_dm_" + user, ChatType: "dm", UserID: user, Text: text}
}

// group 一条群聊消息（同一个群）。
func group(msgID, user, text string, mentioned bool) Inbound {
	return Inbound{Platform: "feishu", ID: msgID, ChatID: "oc_group", ChatType: "group", UserID: user, Text: text, Mentioned: mentioned}
}

// ---- 会话路由 ----

func TestSessionKeyDMAndGroup(t *testing.T) {
	// 私聊：按 chat_id 一条会话
	if k := SessionKey(dm("a", "ou_1", "x"), true); k != "feishu:dm:oc_dm_ou_1" {
		t.Fatalf("私聊 key 错: %s", k)
	}
	// 群聊默认再按用户细分：同一个群里两个人各有上下文
	k1 := SessionKey(group("g1", "ou_1", "x", true), true)
	k2 := SessionKey(group("g2", "ou_2", "x", true), true)
	if k1 == k2 {
		t.Fatal("同群不同用户应是不同会话")
	}
	if !strings.Contains(k1, "ou_1") {
		t.Fatalf("群 key 应含用户 id: %s", k1)
	}
	// 关掉 group_per_user：整群共享一条
	if SessionKey(group("g1", "ou_1", "x", true), false) != SessionKey(group("g2", "ou_2", "x", true), false) {
		t.Fatal("关闭按用户细分后同群应共享会话")
	}
}

func TestSessionIDStableAndPersisted(t *testing.T) {
	g, _ := newTestGateway(t, nil, func(string) (string, error) { return "ok", nil })
	s1 := g.sessionFor(dm("a", "ou_1", "第一句"))
	s2 := g.sessionFor(dm("b", "ou_2", "第二句")) // 不同的人 = 不同私聊
	if s1.convID == "" {
		t.Fatal("应生成会话 id")
	}
	if s1.convID == s2.convID {
		t.Fatal("不同聊天应是不同会话")
	}
	// 同一 chat 再来消息沿用同一 id
	if g.sessionFor(dm("a2", "ou_1", "第三句")).convID != s1.convID {
		t.Fatal("同一聊天必须复用会话 id，否则历史会散")
	}
	// 索引落盘后可被重载（重启进程不丢映射）
	g.persistIndex()
	reloaded := loadIndex(g.idxPath)
	if reloaded.ByKey[s1.key] != s1.convID {
		t.Fatalf("索引未持久化: %+v", reloaded.ByKey)
	}
}

// ---- 准入与 gating ----

func TestAdmissionWhitelist(t *testing.T) {
	cfg := &Config{Access: AccessConfig{AllowedUsers: []string{"ou_ok"}}}
	g, ad := newTestGateway(t, cfg, func(string) (string, error) { return "答案", nil })

	if err := g.Handle(dm("m1", "ou_bad", "跑个任务")); !errors.Is(err, ErrDenied) {
		t.Fatal("白名单外的用户应被拒")
	}
	got := ad.waitSends(t, 1, time.Second)
	if !strings.Contains(got[0], "白名单") || !strings.Contains(got[0], "ou_bad") {
		t.Fatalf("拒绝提示要告诉用户怎么放行: %q", got[0])
	}
	// 同一个人再犯：不再重复刷屏
	if err := g.Handle(dm("m2", "ou_bad", "再试")); !errors.Is(err, ErrDenied) {
		t.Fatal("仍应被拒")
	}
	ad.waitIdle(t, 1, 80*time.Millisecond)

	// 白名单内正常执行
	if err := g.Handle(dm("m3", "ou_ok", "跑个任务")); err != nil {
		t.Fatal(err)
	}
	ad.waitSends(t, 2, time.Second)
}

func TestGroupRequiresMention(t *testing.T) {
	g, ad := newTestGateway(t, nil, func(string) (string, error) { return "答案", nil })
	if err := g.Handle(group("g1", "ou_1", "随便聊聊", false)); err != nil {
		t.Fatal(err)
	}
	ad.waitIdle(t, 0, 80*time.Millisecond) // 没 @ 我：一条都不发

	if err := g.Handle(group("g2", "ou_1", "帮我看看", true)); err != nil {
		t.Fatal(err)
	}
	ad.waitSends(t, 1, time.Second)
}

func TestGroupMentionNotRequiredWhenDisabled(t *testing.T) {
	off := false
	cfg := &Config{Access: AccessConfig{AllowAll: true, GroupRequireMention: &off}}
	g, ad := newTestGateway(t, cfg, func(string) (string, error) { return "答案", nil })
	if err := g.Handle(group("g1", "ou_1", "帮我看看", false)); err != nil {
		t.Fatal(err)
	}
	ad.waitSends(t, 1, time.Second)
}

// ---- 幂等 ----

func TestDuplicateMessageIgnored(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	g, ad := newTestGateway(t, nil, func(string) (string, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		return "答案", nil
	})
	for i := 0; i < 3; i++ {
		if err := g.Handle(dm("same", "ou_1", "只该跑一次")); err != nil {
			t.Fatal(err)
		}
	}
	ad.waitSends(t, 1, time.Second)
	ad.waitIdle(t, 1, 120*time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Fatalf("同一消息 id 只能跑一次，实际 %d 次", calls)
	}
}

// ---- 命令 ----

func TestSlashCommandsBypassBusy(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})
	g, ad := newTestGateway(t, nil, func(string) (string, error) {
		close(started)
		<-release
		return "", nil
	})
	if err := g.Handle(dm("c1", "ou_1", "跑个慢任务")); err != nil {
		t.Fatal(err)
	}
	<-started // 确认已进入执行
	// 任务跑着时 /status 必须立刻有回应（不能被排队吞掉）
	if err := g.Handle(dm("c2", "ou_1", "/status")); err != nil {
		t.Fatal(err)
	}
	got := ad.waitSends(t, 1, time.Second)
	if !strings.Contains(got[0], "正在跑任务") {
		t.Fatalf("/status 应反映运行中: %q", got[0])
	}
	// /id 要给出会话 id 与 chat id：这是「在 IM 里配好、回服务器续接」的桥
	if err := g.Handle(dm("c3", "ou_1", "/id")); err != nil {
		t.Fatal(err)
	}
	got = ad.waitSends(t, 2, time.Second)
	if !strings.Contains(got[1], "mizar -session") || !strings.Contains(got[1], "home_channel") {
		t.Fatalf("/id 输出要含续接与推送配置线索: %q", got[1])
	}
	close(release)
}

// steer 只在「会话正在跑且尚未有未消费的纠正」时注入，且确实落到 Agent 槽位。
func TestSteerUsesAgentSlot(t *testing.T) {
	g, _ := newTestGateway(t, nil, func(string) (string, error) { return "x", nil })
	s := g.sessionFor(dm("S1", "ou_1", "任务"))
	// 直接放一个空 Agent 进槽位：steer 只用到 Agent 的 steer 槽与 pending 判定
	s.mu.Lock()
	s.ag = &agent.Agent{}
	s.mu.Unlock()
	// 空闲时不注入（否则消息会被循环吞掉而不是开新任务）
	if s.steer("太早了") {
		t.Fatal("空闲时不该走 steer")
	}
	// 模拟一轮正在跑
	s.mu.Lock()
	s.busy = true
	s.mu.Unlock()
	if !s.steer("换成这样") {
		t.Fatal("忙时应注入实时纠正")
	}
	if s.steer("再多一句") {
		t.Fatal("槽位已被占时应返回 false（交给排队），不该覆盖上一条纠正")
	}
	s.mu.Lock()
	s.busy = false
	s.mu.Unlock()
}

// steer 注入的纠正要落盘到会话历史（与 WebUI handleWebSteer 的 appendMsg 对齐）：
// 否则下一轮回灌 Initial 时历史里只有答复、没有纠正原文。
func TestSteerPersistsToStore(t *testing.T) {
	g, _ := newTestGateway(t, nil, func(string) (string, error) { return "x", nil })
	s := g.sessionFor(dm("S1", "ou_1", "任务"))
	s.mu.Lock()
	s.ag = &agent.Agent{}
	s.busy = true
	s.mu.Unlock()
	if !s.steer("换成这样") {
		t.Fatal("忙时应注入实时纠正")
	}
	msgs, err := g.store.Load(s.convID)
	if err != nil {
		t.Fatalf("load store: %v", err)
	}
	if len(msgs) == 0 {
		t.Fatal("steer 后会话历史为空")
	}
	last := msgs[len(msgs)-1]
	if last.Role != agent.RoleUser || last.Content != "换成这样" {
		t.Fatalf("steer 文本应落盘为 user 消息，got %+v", last)
	}
}

func TestUnknownSlashGoesToAgent(t *testing.T) {
	var got string
	g, ad := newTestGateway(t, nil, func(text string) (string, error) {
		got = text
		return "当普通消息处理了", nil
	})
	if err := g.Handle(dm("u1", "ou_1", "/非命令 正文")); err != nil {
		t.Fatal(err)
	}
	ad.waitSends(t, 1, time.Second)
	if got != "/非命令 正文" {
		t.Fatalf("未知斜杠命令应原样交给 Agent: %q", got)
	}
}

func TestStopCommandAborts(t *testing.T) {
	// 没有真实 Agent 时 /stop 不能崩溃（Agent 是延迟克隆的）
	g, ad := newTestGateway(t, nil, func(string) (string, error) { return "x", nil })
	if err := g.Handle(dm("s1", "ou_1", "/stop")); err != nil {
		t.Fatal(err)
	}
	got := ad.waitSends(t, 1, time.Second)
	if !strings.Contains(got[0], "停止") {
		t.Fatalf("/stop 要有反馈: %q", got[0])
	}
}

func TestNewCommandClearsHistory(t *testing.T) {
	g, ad := newTestGateway(t, nil, func(string) (string, error) { return "答复", nil })
	if err := g.Handle(dm("n1", "ou_1", "第一句")); err != nil {
		t.Fatal(err)
	}
	ad.waitSends(t, 1, time.Second)
	s := g.sessionFor(dm("n1b", "ou_1", ""))
	msgs, err := g.store.Load(s.convID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) == 0 {
		t.Fatal("跑完一轮应有历史")
	}
	if err := g.Handle(dm("n2", "ou_1", "/new")); err != nil {
		t.Fatal(err)
	}
	ad.waitSends(t, 2, time.Second)
	msgs, _ = g.store.Load(s.convID)
	if len(msgs) != 0 {
		t.Fatalf("/new 应清空历史，仍有 %d 条", len(msgs))
	}
	// 会话 id 不变（/id 打印的还能用）
	if g.sessionFor(dm("n3", "ou_1", "")).convID != s.convID {
		t.Fatal("清空上下文不该换会话 id")
	}
}

// ---- 排队与并发 ----

// 忙时收到的消息不能丢：没有可注入的实时纠正槽位时排队，本轮跑完接着处理。
// （实时纠正 steer 需要真实 Agent 实例，见 TestSteerUsesAgentSlot。）
func TestBusySessionQueuesFollowUp(t *testing.T) {
	var mu sync.Mutex
	var ran []string
	release := make(chan struct{})
	first := make(chan struct{})
	g, ad := newTestGateway(t, nil, func(text string) (string, error) {
		mu.Lock()
		ran = append(ran, text)
		firstRound := len(ran) == 1
		mu.Unlock()
		if firstRound {
			close(first)
			<-release
		}
		return "答复:" + text, nil
	})
	if err := g.Handle(dm("q1", "ou_1", "慢任务")); err != nil {
		t.Fatal(err)
	}
	<-first

	// 正在跑：直接发消息 = 实时纠正（本会话此时没有 Agent 实例，走排队路径）
	if err := g.Handle(dm("q2", "ou_1", "换个别的做法")); err != nil {
		t.Fatal(err)
	}
	// 排队应给出反馈（否则用户以为机器人没听见）
	if got := ad.waitSends(t, 1, time.Second); !strings.Contains(got[0], "排队") {
		t.Fatalf("排队应有提示: %q", got[0])
	}
	close(release)
	// 排队/续跑的消息最终都要被处理
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(ran)
		mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(ran) < 2 || ran[1] != "换个别的做法" {
		t.Fatalf("忙时的消息必须被续跑，实际: %#v", ran)
	}
}

// 同一会话串行：同一时刻只能有一个 turn 在跑。
func TestSameSessionSerial(t *testing.T) {
	var mu sync.Mutex
	inflight, maxInflight, done := 0, 0, 0
	g, _ := newTestGateway(t, nil, func(string) (string, error) {
		mu.Lock()
		inflight++
		if inflight > maxInflight {
			maxInflight = inflight
		}
		mu.Unlock()
		time.Sleep(15 * time.Millisecond)
		mu.Lock()
		inflight--
		done++
		mu.Unlock()
		return "ok", nil
	})
	for i := 0; i < 6; i++ {
		if err := g.Handle(dm(string(rune('a'+i)), "ou_1", "消息")); err != nil {
			t.Fatal(err)
		}
	}
	// 必须等 6 轮全部跑完再收尾：否则测试结束时 worker 还在往 t.TempDir 写会话文件
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		finished := done == 6
		mu.Unlock()
		if finished {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	if done != 6 {
		mu.Unlock()
		t.Fatalf("6 条消息都应被处理，实际 %d", done)
	}
	mu.Unlock()
	mu.Lock()
	defer mu.Unlock()
	if maxInflight > 1 {
		t.Fatalf("同一会话必须串行，实际并发 %d", maxInflight)
	}
}

// 全局并发闸：不同会话也受 max_concurrent 约束。
func TestGlobalConcurrencyLimit(t *testing.T) {
	cfg := &Config{Access: AccessConfig{AllowAll: true}, MaxConcurrent: 2}
	var mu sync.Mutex
	inflight, maxInflight := 0, 0
	release := make(chan struct{})
	g, _ := newTestGateway(t, cfg, func(string) (string, error) {
		mu.Lock()
		inflight++
		if inflight > maxInflight {
			maxInflight = inflight
		}
		mu.Unlock()
		time.Sleep(10 * time.Millisecond)
		<-release
		mu.Lock()
		inflight--
		mu.Unlock()
		return "ok", nil
	})
	for i := 0; i < 5; i++ {
		if err := g.Handle(dm("p"+string(rune('a'+i)), "ou_"+string(rune('a'+i)), "任务")); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(120 * time.Millisecond)
	close(release)
	time.Sleep(200 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if maxInflight > 2 {
		t.Fatalf("并发上限 2，实际 %d", maxInflight)
	}
}

// ---- 投递 ----

func TestLongReplySplitWithIndex(t *testing.T) {
	long := strings.Repeat("很长的一段答复内容。", 1000)
	g, ad := newTestGateway(t, nil, func(string) (string, error) { return long, nil })
	if err := g.Handle(dm("L1", "ou_1", "写点东西")); err != nil {
		t.Fatal(err)
	}
	got := ad.waitSends(t, 2, 2*time.Second)
	for i, c := range got {
		if !strings.HasPrefix(c, "(") {
			t.Fatalf("第 %d 条应带 (i/n) 标号: %.20q", i, c)
		}
	}
	if len(got) > 2 && !strings.HasPrefix(got[len(got)-1], "(") {
		t.Fatal("所有分块都该标号")
	}
}

// 首条回复要挂在用户原消息下（群里看得出在回谁）。
func TestFirstChunkUsesReply(t *testing.T) {
	g, ad := newTestGateway(t, nil, func(string) (string, error) { return "短答复", nil })
	in := dm("R1", "ou_1", "问一句")
	in.ReplyToMessageID = "om_origin"
	if err := g.Handle(in); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		ad.mu.Lock()
		rt := append([]string(nil), ad.replyTo...)
		ad.mu.Unlock()
		if len(rt) >= 1 {
			if rt[0] != "om_origin" {
				t.Fatalf("首条应挂在原消息下，实际 %q", rt[0])
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("没有投递")
}

// ---- 历史落盘（IM 会话能被 CLI 续接的前提）----

func TestHistoryPersistedToStore(t *testing.T) {
	g, ad := newTestGateway(t, nil, func(string) (string, error) { return "这是最终答复", nil })
	if err := g.Handle(dm("H1", "ou_1", "帮我改代码")); err != nil {
		t.Fatal(err)
	}
	ad.waitSends(t, 1, time.Second)
	s := g.sessionFor(dm("H1b", "ou_1", ""))
	msgs, err := g.store.Load(s.convID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) < 2 {
		t.Fatalf("应落盘 user+assistant 两条，实际 %d", len(msgs))
	}
	if msgs[0].Role != agent.RoleUser || msgs[0].Content != "帮我改代码" {
		t.Fatalf("首条应是用户消息: %+v", msgs[0])
	}
	if msgs[len(msgs)-1].Role != agent.RoleAssistant || msgs[len(msgs)-1].Content != "这是最终答复" {
		t.Fatalf("末条应是最终答复: %+v", msgs[len(msgs)-1])
	}
}

// ---- 提问通路 ----

func TestAskUserRoutedToNextMessage(t *testing.T) {
	g, ad := newTestGateway(t, nil, func(string) (string, error) { return "x", nil })
	s := g.sessionFor(dm("A1", "ou_1", "开工"))
	// 真实入参形状：顶层数组（agent/builtins/permission 都 marshal 切片）
	q := `[{"id":"q1","question":"用哪个分支？","options":[{"label":"main"},{"label":"dev"}]}]`
	type res struct {
		got string
		err error
	}
	ch := make(chan res, 1)
	go func() {
		v, err := s.askUser(q)
		ch <- res{v, err}
	}()
	// 问题应该发到聊天里，且带编号选项
	got := ad.waitSends(t, 1, time.Second)
	if !strings.Contains(got[0], "用哪个分支") || !strings.Contains(got[0], "A. main") {
		t.Fatalf("提问渲染不对: %q", got[0])
	}
	// 下一条消息被当作答案（而不是新任务）
	if err := g.Handle(dm("A2", "ou_1", "2")); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-ch:
		if r.err != nil {
			t.Fatal(r.err)
		}
		if !strings.Contains(r.got, "dev") {
			t.Fatalf("序号 2 应解析成 dev: %s", r.got)
		}
		// 字段名必须是 value：权限门禁与 ask_user_question 都按 value 取值，
		// 写成别的名字会被判成「没答」而 fail-safe 拒绝。
		if !strings.Contains(r.got, `"value":"dev"`) {
			t.Fatalf("answers 必须用 value 字段: %s", r.got)
		}
		var out []map[string]any
		if err := json.Unmarshal([]byte(r.got), &out); err != nil || len(out) != 1 {
			t.Fatalf("答复应是合法 answers JSON: %s", r.got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("askUser 没拿到答复")
	}
}

func TestAskUserFreeTextAnswer(t *testing.T) {
	g, _ := newTestGateway(t, nil, func(string) (string, error) { return "x", nil })
	s := g.sessionFor(dm("A1", "ou_1", "开工"))
	q := `[{"id":"q1","question":"路径是什么？"}]`
	ch := make(chan string, 1)
	go func() {
		v, _ := s.askUser(q)
		ch <- v
	}()
	time.Sleep(20 * time.Millisecond)
	s.takeAnswer("/data/codes/mizar")
	select {
	case got := <-ch:
		if !strings.Contains(got, "/data/codes/mizar") {
			t.Fatalf("自由文本应作为答复透传: %s", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("没拿到答复")
	}
}

// ---- 关停 ----

func TestStopStopsAdaptersAndIgnoresInbound(t *testing.T) {
	g, ad := newTestGateway(t, nil, func(string) (string, error) { return "x", nil })
	g.Stop()
	if !ad.stopped {
		t.Fatal("Stop 应关停适配器")
	}
	if err := g.Handle(dm("z1", "ou_1", "hi")); err != nil {
		t.Fatal(err)
	}
	ad.waitIdle(t, 0, 60*time.Millisecond)
}

func TestServeReturnsOnContextCancel(t *testing.T) {
	g, _ := newTestGateway(t, nil, func(string) (string, error) { return "x", nil })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- g.Serve(ctx) }()
	time.Sleep(30 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("正常取消不该报错: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Serve 没随 ctx 退出")
	}
}

func TestServeWithoutAdapterFails(t *testing.T) {
	g, _ := newTestGateway(t, nil, func(string) (string, error) { return "x", nil })
	g.adapters = nil
	if err := g.Serve(context.Background()); err == nil {
		t.Fatal("没有平台时应明确报错，而不是静默空转")
	}
}

// ---- 配置 ----

func TestConfigEnvOverridesFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gateway.json")
	raw := `{"feishu":{"app_id":"cli_file","app_secret":"s_file","domain":"lark"}}`
	if err := writeTestFile(path, raw); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FEISHU_APP_ID", "cli_env")
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Feishu.AppID != "cli_env" {
		t.Fatalf("环境变量应覆盖配置文件: %s", cfg.Feishu.AppID)
	}
	if cfg.Feishu.AppSecret != "s_file" {
		t.Fatalf("未设的变量不该清掉文件值: %s", cfg.Feishu.AppSecret)
	}
	if !cfg.Ready() {
		t.Fatal("凭据齐了应判为就绪")
	}
	if cfg.feishuDomain() != "lark" {
		t.Fatalf("domain 应保持 lark: %s", cfg.feishuDomain())
	}
}

func TestConfigDefaults(t *testing.T) {
	cfg := &Config{}
	if !cfg.groupRequireMention() {
		t.Fatal("群聊默认必须 @ 机器人")
	}
	if !cfg.groupPerUser() {
		t.Fatal("群聊默认按用户隔离会话")
	}
	if cfg.maxConcurrent() != 4 {
		t.Fatalf("默认并发 4，实际 %d", cfg.maxConcurrent())
	}
	if cfg.Ready() {
		t.Fatal("空配置不该判为就绪")
	}
	if cfg.replyMode() != "stream" {
		t.Fatalf("默认回复模式应为 stream，实际 %q", cfg.replyMode())
	}
	cfg.Session.ReplyMode = "whole"
	if cfg.replyMode() != "whole" {
		t.Fatalf("whole 应归一化为 whole，实际 %q", cfg.replyMode())
	}
	if strings.Contains(cfg.Summary(), "panic") {
		t.Fatal("摘要不该包含奇怪内容")
	}
}

// /reply 命令：查模式、切 whole（写回 gateway.json 持久化）、切回 stream。
func TestReplyModeCommandSwitchesAndPersists(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "gateway.json")
	cfg := &Config{}
	cfg.Access.AllowAll = true
	g := New(Options{
		Config:     cfg,
		Version:    "test",
		Logf:       func(string, ...any) {},
		IndexPath:  filepath.Join(dir, "index.json"),
		ConfigPath: cfgPath,
		Store:      session.New(filepath.Join(dir, "sessions")),
	})
	ad := &fakeAdapter{}
	g.Register(ad)
	g.run = func(s *chatSession, text string) (string, error) { return "ok", nil }

	if err := g.Handle(dm("m1", "u1", "/reply")); err != nil {
		t.Fatal(err)
	}
	got := ad.waitSends(t, 1, 2*time.Second)
	if !strings.Contains(got[0], "流式编辑") {
		t.Fatalf("/reply 应报告当前模式为流式编辑，实际 %q", got[0])
	}

	if err := g.Handle(dm("m2", "u1", "/reply whole")); err != nil {
		t.Fatal(err)
	}
	ad.waitSends(t, 2, 2*time.Second)
	if g.replyMode() != "whole" {
		t.Fatalf("应为 whole，实际 %q", g.replyMode())
	}
	loaded, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.replyMode() != "whole" {
		t.Fatalf("whole 应写回 gateway.json，实际 %q", loaded.replyMode())
	}

	if err := g.Handle(dm("m3", "u1", "/reply on")); err != nil {
		t.Fatal(err)
	}
	ad.waitSends(t, 3, 2*time.Second)
	if g.replyMode() != "stream" {
		t.Fatalf("应为 stream，实际 %q", g.replyMode())
	}
}

func TestSaveConfigRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gw.json")
	cfg := &Config{Feishu: &FeishuConfig{Enabled: true, AppID: "cli_x", AppSecret: "secret"}}
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatal(err)
	}
	got, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Feishu.AppID != "cli_x" || got.Feishu.AppSecret != "secret" {
		t.Fatalf("往返不一致: %+v", got.Feishu)
	}
}

func writeTestFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o600)
}

// 回灌历史必须排除「本轮刚落盘的那条用户消息」——它会作为 task 由 Run 自己
// 加进去，留着就等于同一句话在请求里出现两次（模型会看到重复提问）。
func TestHistoryExcludesCurrentTurn(t *testing.T) {
	var seen []string
	g, ad := newTestGateway(t, nil, func(string) (string, error) { return "r1", nil })
	// 第一轮
	if err := g.Handle(dm("h1", "ou_1", "第一问")); err != nil {
		t.Fatal(err)
	}
	ad.waitSends(t, 1, time.Second)
	// 第二轮：执行时看到的 Initial 应只含第一轮的 user+assistant
	g2 := g
	g2.run = func(s *chatSession, text string) (string, error) {
		for _, m := range s.history() {
			seen = append(seen, m.Role+":"+m.Content)
		}
		return "r2", nil
	}
	if err := g.Handle(dm("h2", "ou_1", "第二问")); err != nil {
		t.Fatal(err)
	}
	ad.waitSends(t, 2, time.Second)
	want := []string{"user:第一问", "assistant:r1"}
	if strings.Join(seen, "|") != strings.Join(want, "|") {
		t.Fatalf("回灌历史不对:\n got=%v\nwant=%v", seen, want)
	}
}

// 提问通路：恰好一个会话在跑才问它；并发多个会话时宁可不问，
// 也绝不能把 A 群的问题发到 B 群里。
func TestAskUserRoutesOnlyWhenUnambiguous(t *testing.T) {
	g, ad := newTestGateway(t, nil, func(string) (string, error) { return "x", nil })
	q := `[{"id":"q1","question":"用哪个分支？","options":[{"label":"main"},{"label":"dev"}]}]`

	// 没有在跑的会话 → 降级文案（且必须是合法 answers JSON）
	got, err := g.AskUser(q)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "无法确定") || !strings.HasPrefix(got, "[") {
		t.Fatalf("空闲时应降级且返回合法 JSON: %s", got)
	}

	s1 := g.sessionFor(dm("X1", "ou_1", "任务"))
	s1.mu.Lock()
	s1.busy = true
	s1.mu.Unlock()

	done := make(chan string, 1)
	go func() {
		v, _ := g.AskUser(q)
		done <- v
	}()
	msgs := ad.waitSends(t, 1, time.Second)
	if !strings.Contains(msgs[0], "用哪个分支") {
		t.Fatalf("问题应发到在跑的那个会话: %q", msgs[0])
	}
	if err := g.Handle(dm("X2", "ou_1", "1")); err != nil {
		t.Fatal(err)
	}
	select {
	case v := <-done:
		if !strings.Contains(v, `"value":"main"`) {
			t.Fatalf("应解析成 main: %s", v)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("没拿到答复")
	}

	// 两个会话同时在跑 → 判不出归属，降级而不是乱投递
	s2 := g.sessionFor(dm("Y1", "ou_2", "另一个任务"))
	s2.mu.Lock()
	s2.busy = true
	s2.mu.Unlock()
	before := len(ad.sentTexts())
	v, err := g.AskUser(q)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(v, "无法确定") {
		t.Fatalf("多个会话在跑时应降级: %s", v)
	}
	if len(ad.sentTexts()) != before {
		t.Fatal("降级时不该往任何会话投递")
	}
}

// 降级文案必须是合法 []Answer JSON —— builtins 会按结构体解析回调结果，
// 返回裸文本会让工具直接报错，模型看不到该怎么办。
func TestDegradeAnswersIsValidJSON(t *testing.T) {
	raw := degradeAnswers(`[{"id":"a","question":"q"}]`, "测试提示")
	var out []struct {
		ID    string `json:"id"`
		Value string `json:"value"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("必须是合法 answers JSON: %s (%v)", raw, err)
	}
	if len(out) != 1 || out[0].ID != "a" || !strings.Contains(out[0].Value, "测试提示") {
		t.Fatalf("内容不对: %s", raw)
	}
	if degradeAnswers("不是 JSON", "x") != "[]" {
		t.Fatal("解析不出问题时至少要是空数组")
	}
}

// AskUser 的入参是**顶层数组**（agent/builtins/permission 三处都 marshal 切片）。
// 若按 {"questions":[...]} 解析就会渲染不出问题，这条测试锁住真实形状。
func TestFormatAskJSONHandlesTopLevelArray(t *testing.T) {
	out := formatAskJSON(`[{"id":"q1","question":"选哪个？","options":[{"label":"方案A","description":"快"},{"label":"方案B"}]}]`)
	if !strings.Contains(out, "选哪个？") || !strings.Contains(out, "A. 方案A — 快") || !strings.Contains(out, "B. 方案B") {
		t.Fatalf("渲染不对: %q", out)
	}
	// 兼容包装形状
	if !strings.Contains(formatAskJSON(`{"questions":[{"id":"q","question":"包装题"}]}`), "包装题") {
		t.Fatal("应兼容 {questions:[...]} 包装")
	}
	// 解析不出来时原样给出，不吞掉信息
	if !strings.Contains(formatAskJSON("坏 JSON"), "坏 JSON") {
		t.Fatal("解析失败要保留原文")
	}
}

// 回归：题号用数字、选项用字母——两套体系天然不同，用户一眼分得清。
// 题号【问题1】，选项 A./B.，绝不能出现数字选项号「1.」。
func TestFormatAskJSONDistinguishesQuestionAndOptionNumbers(t *testing.T) {
	raw := `[{"id":"q1","question":"选A还是B？","options":[{"label":"甲"},{"label":"乙"}]},` +
		`{"id":"q2","question":"选C还是D？","options":[{"label":"丙"},{"label":"丁"}]}]`
	out := formatAskJSON(raw)
	// 题号用数字【问题N】标记
	if !strings.Contains(out, "【问题1】选A还是B？") || !strings.Contains(out, "【问题2】选C还是D？") {
		t.Fatalf("题号应使用【问题N】标记，实际: %q", out)
	}
	// 选项号必须是字母 A./B.
	if !strings.Contains(out, "A. 甲") || !strings.Contains(out, "B. 乙") ||
		!strings.Contains(out, "A. 丙") || !strings.Contains(out, "B. 丁") {
		t.Fatalf("选项号应使用字母 A./B.: %q", out)
	}
	// 数字选项号「1.」「2.」不能出现（题号是【问题N】，不再是数字选项号）
	if strings.Contains(out, "\n  1. ") || strings.Contains(out, "\n  2. ") {
		t.Fatalf("选项号不该再用数字 N. 形式: %q", out)
	}
}

// 回归：用户照着新格式回「问题1=B」要能解析；旧的数字「问题1=2」也必须兼容。
func TestParseAnswerAcceptsQuestionLabelPrefix(t *testing.T) {
	raw := `[{"id":"q1","question":"选A还是B？","options":[{"label":"甲"},{"label":"乙"}]},` +
		`{"id":"q2","question":"选C还是D？","options":[{"label":"丙"},{"label":"丁"}]}]`
	for _, tc := range []struct {
		answer string
		want   []string
	}{
		{"问题1=B, 问题2=A", []string{"乙", "丙"}}, // 新格式：字母选项号
		{"问题1=2, 问题2=1", []string{"乙", "丙"}}, // 旧格式：数字选项号，仍兼容
		{"问题1：b, 问题2：a", []string{"乙", "丙"}}, // 全角冒号 + 小写
	} {
		got := parseAnswer(raw, tc.answer)
		var answers []struct {
			ID    string `json:"id"`
			Value string `json:"value"`
		}
		if err := json.Unmarshal([]byte(got), &answers); err != nil {
			t.Fatalf("解析结果不是合法 JSON: %s", got)
		}
		if len(answers) != 2 || answers[0].Value != tc.want[0] || answers[1].Value != tc.want[1] {
			t.Fatalf("答复 %q 解析错，期望 %v，实际: %s", tc.answer, tc.want, got)
		}
	}
}

// 回归：选项字母答复——单题回 B、多题按位置回「B,A」，都要解析；纯数字旧输入仍可用。
// 权限确认的「允许/拒绝」文本不能被误判成序号，须落到自由文本分支。
func TestParseAnswerAcceptsLetterOptions(t *testing.T) {
	raw := `[{"id":"q1","question":"选哪个？","options":[{"label":"main"},{"label":"dev"}]},` +
		`{"id":"q2","question":"再来？","options":[{"label":"是"},{"label":"否"}]}]`
	for _, tc := range []struct {
		answer string
		want   []string
	}{
		{"B", []string{"dev"}},         // 单题纯字母（只答第一题场景）
		{"B,A", []string{"dev", "是"}},  // 多题按位置
		{"2", []string{"dev"}},         // 旧纯数字仍兼容
		{"1,2", []string{"main", "否"}}, // 旧多题数字仍兼容
	} {
		got := parseAnswer(raw, tc.answer)
		var answers []struct {
			Value string `json:"value"`
		}
		if err := json.Unmarshal([]byte(got), &answers); err != nil {
			t.Fatalf("解析结果不是合法 JSON: %s", got)
		}
		if len(answers) < len(tc.want) {
			t.Fatalf("答复 %q 解析出 %d 项，期望至少 %d 项: %s", tc.answer, len(answers), len(tc.want), got)
		}
		for i, w := range tc.want {
			if answers[i].Value != w {
				t.Fatalf("答复 %q 第 %d 项期望 %q，实际: %s", tc.answer, i+1, w, got)
			}
		}
	}
}

// 权限门禁这类非结构化答复必须原样落到每题 value，不能被当序号吞掉。
func TestParseAnswerFreeTextFallback(t *testing.T) {
	raw := `[{"id":"q1","question":"允许吗？","options":[{"label":"允许"},{"label":"拒绝"}]}]`
	got := parseAnswer(raw, "允许，但要说明原因")
	var answers []struct {
		ID    string `json:"id"`
		Value string `json:"value"`
	}
	if err := json.Unmarshal([]byte(got), &answers); err != nil {
		t.Fatalf("解析结果不是合法 JSON: %s", got)
	}
	if len(answers) != 1 || answers[0].Value != "允许，但要说明原因" {
		t.Fatalf("自由文本应原样落到 value: %s", got)
	}
}

// fakeFileAdapter 额外实现 FileSender，用来测 /send 命令。
type fakeFileAdapter struct {
	fakeAdapter
	sentTo   string
	sentPath string
}

func (f *fakeFileAdapter) SendFile(chatID, path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sentTo, f.sentPath = chatID, path
	return nil
}

func (f *fakeFileAdapter) lastFile() (string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sentTo, f.sentPath
}

// /send <路径>：把服务器上的文件发到当前聊天（异步发送，不阻塞 ACK）。
func TestSendCommandSendsFile(t *testing.T) {
	dir := t.TempDir()
	cfg := &Config{}
	cfg.Access.AllowAll = true
	g := New(Options{
		Config:    cfg,
		Version:   "test",
		Logf:      func(string, ...any) {},
		IndexPath: filepath.Join(dir, "index.json"),
		Store:     session.New(filepath.Join(dir, "sessions")),
	})
	fa := &fakeFileAdapter{}
	g.Register(fa)
	g.run = func(s *chatSession, text string) (string, error) { return "ok", nil }

	f := filepath.Join(dir, "报告.txt")
	if err := os.WriteFile(f, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := g.Handle(dm("m1", "u1", "/send "+f)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	var to, path string
	for time.Now().Before(deadline) {
		if to, path = fa.lastFile(); path != "" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if path != f || to != "oc_dm_u1" {
		t.Fatalf("/send 应把文件发到当前聊天: to=%q path=%q", to, path)
	}
}

// /send 不给参数时只回用法提示。
func TestSendCommandUsage(t *testing.T) {
	g, ad := newTestGateway(t, nil, func(string) (string, error) { return "ok", nil })
	if err := g.Handle(dm("m1", "u1", "/send")); err != nil {
		t.Fatal(err)
	}
	got := ad.waitSends(t, 1, 2*time.Second)
	if !strings.Contains(got[0], "用法") {
		t.Fatalf("应回用法提示: %q", got[0])
	}
}
