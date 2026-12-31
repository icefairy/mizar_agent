package engine

// a2a 插件「自动模式」端到端验证（真的把 a2a.ts 编译进引擎跑一遍）：
//   mode=auto + input_mode=steer → 收到伙伴的 msg 包后直接调宿主函数 ai_input(prompt, "steer")；
//   input_mode=queue  → 同样调 ai_input，但第二个参数是 "queue"；
//   mode=manual（默认）→ 不调 ai_input（保持「只提示不注入」的默认安全约定）。
//
// 用自建端口 + 假组播组，避免碰到真实在跑的 a2a 集群。没有 a2a.ts 的环境直接跳过。

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func runA2AAutoCase(t *testing.T, mode, inputMode string, port int) (aiText, aiMode string, calls int, inboxRead bool, notices []string) {
	t.Helper()
	src, err := os.ReadFile("/root/.mizar/extensions/a2a.ts")
	if err != nil {
		t.Skip("没有 /root/.mizar/extensions/a2a.ts，跳过")
	}
	home := t.TempDir()
	t.Setenv("MIZAR_HOME", home)
	t.Setenv("MIZAR_PROFILE", "")
	dir := filepath.Join(home, ".mizar")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// v1.7.0 起：auto 模式只对「已确认公钥（trusted）」的伙伴自动投喂，
	// 所以这里预置 alice 的公钥为 trusted，并用它的私钥签名报文。
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	pubHex := hex.EncodeToString(pub)
	state := map[string]any{
		"name": "tester", "port": port, "group": "239.255.42.250",
		"mode": mode, "input_mode": inputMode, "heartbeat_sec": 0,
		"inbox": []any{},
		"trusted": map[string]any{
			"alice": map[string]any{"pub": pubHex, "since": time.Now().Unix()},
		},
	}
	b, _ := json.Marshal(state)
	if err := os.WriteFile(filepath.Join(dir, "a2a.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}

	host := &HostFuncs{
		Log: func(m string) { t.Logf("[plugin] %s", m) },
		// 插件读写 a2a.json 走 fs_read/fs_write —— 不注入这两个宿主函数，
		// 插件会拿不到状态文件（静默回落默认值），测试就测了个寂寞。
		FSRead: func(p string) (string, error) {
			b, err := os.ReadFile(p)
			return string(b), err
		},
		FSWrite:     func(p, content string) error { return os.WriteFile(p, []byte(content), 0o644) },
		Env:         os.Getenv,
		UISetStatus: func(string, string) bool { return false },
		UINotify:    func(text string) { notices = append(notices, text) },
		AIInput: func(text, m string) bool {
			calls++
			aiText, aiMode = text, m
			return true
		},
		UDPBridge: NewUDPBridge(),
	}
	e, err := New(host)
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	defer e.Close()
	js, err := CompileTS("a2a.ts", string(src))
	if err != nil {
		t.Fatalf("编译 a2a.ts 失败: %v", err)
	}
	if err := e.RunScript("a2a.ts", js); err != nil {
		t.Fatalf("执行 a2a.ts 失败: %v", err)
	}
	if _, err := e.Call("plugin_init"); err != nil {
		t.Fatalf("plugin_init: %v", err)
	}
	defer func() { _, _ = e.Call("plugin_cleanup") }()

	// 模拟已确认的伙伴 alice 发来一条**签名有效**的消息
	//（instance 要不同，否则会被当成自己的环回包丢掉）
	ts := time.Now().Unix()
	body := "帮我看看 PR"
	pkt, _ := json.Marshal(map[string]any{
		"t": "msg", "id": "msg-auto-1", "from": "alice", "role": "dev",
		"instance": "other-instance", "to": "tester", "project": "",
		"body": body, "pub": pubHex, "ts": ts,
		"sig": hex.EncodeToString(ed25519.Sign(priv,
			[]byte(strings.Join([]string{"msg", "msg-auto-1", "alice", "tester", body, strconv.FormatInt(ts, 10), pubHex}, "\x1f")))),
	})
	conn, err := net.Dial("udp", "127.0.0.1:"+itoaTest(port))
	if err != nil {
		t.Fatalf("dial udp: %v", err)
	}
	defer conn.Close()
	if _, err := conn.Write(pkt); err != nil {
		t.Fatalf("send udp: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for calls == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // 让 handleMsg 收尾（落盘 inbox / 提示）

	// inbox 里的这条是否已被标成已读（auto 且注入成功 → read=true）
	raw, _ := os.ReadFile(filepath.Join(dir, "a2a.json"))
	var after struct {
		Inbox []struct {
			ID   string `json:"id"`
			Read bool   `json:"read"`
		} `json:"inbox"`
	}
	_ = json.Unmarshal(raw, &after)
	for _, m := range after.Inbox {
		if m.ID == "msg-auto-1" {
			inboxRead = m.Read
		}
	}
	return aiText, aiMode, calls, inboxRead, notices
}

func itoaTest(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// TestA2APluginAutoModeSteer auto + steer（默认输入方式）：直接喂进 AI 输入，prompt 带来源与消息正文。
func TestA2APluginAutoModeSteer(t *testing.T) {
	text, mode, calls, read, _ := runA2AAutoCase(t, "auto", "steer", 7891)
	if calls != 1 {
		t.Fatalf("auto 模式应调一次 ai_input，实际 %d 次", calls)
	}
	if mode != "steer" {
		t.Errorf("input_mode=steer 时应传 steer，实际 %q", mode)
	}
	for _, want := range []string{"alice", "帮我看看 PR", "a2a_send"} {
		if !strings.Contains(text, want) {
			t.Errorf("prompt 应包含 %q，实际：%s", want, text)
		}
	}
	if !read {
		t.Error("已被自动处理的消息应标成已读（不再挂未读计数）")
	}
}

// TestA2APluginAutoModeQueue auto + queue：同样注入，但 mode 要透传 queue。
func TestA2APluginAutoModeQueue(t *testing.T) {
	_, mode, calls, _, _ := runA2AAutoCase(t, "auto", "queue", 7892)
	if calls != 1 {
		t.Fatalf("auto 模式应调一次 ai_input，实际 %d 次", calls)
	}
	if mode != "queue" {
		t.Errorf("input_mode=queue 时应传 queue，实际 %q", mode)
	}
}

// TestA2APluginManualModeNoInject 默认 manual：绝不注入 AI 输入，只提示用户去看。
func TestA2APluginManualModeNoInject(t *testing.T) {
	_, _, calls, read, notices := runA2AAutoCase(t, "manual", "steer", 7893)
	if calls != 0 {
		t.Fatalf("manual 模式不该调 ai_input，实际 %d 次", calls)
	}
	if read {
		t.Error("manual 模式下消息应保持未读，等用户 /a2a read")
	}
	if len(notices) == 0 || !strings.Contains(notices[0], "/a2a read") {
		t.Errorf("manual 模式应提示用户 /a2a read 查看，实际 %v", notices)
	}
}
