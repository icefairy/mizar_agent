package engine

// a2a 插件「中转（relay）」端到端验证：真的把 a2a.ts 编译进引擎跑。
//   - 不是发给我的 msg → 转发出去（hops=1、via=[我]），自己 inbox 不记
//   - relay:false → 不转发
//   - to 精确等于我的名字 → 只本地收，不转发
//
// 观察方式：把静态 peer 指向测试自己的 UDP 监听端口（临时端口），转发时插件会
// 单播到 extraAddrs（含静态 peer），监听端就能收到转发出来的包。

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// startA2ARelayEngine 起一个监听 port 的 a2a 插件实例（state 里带静态 peer → 触发单播转发）。
func startA2ARelayEngine(t *testing.T, name string, port int, relayOn bool) *Engine {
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
	state := map[string]any{
		"name": name, "port": port, "group": "239.255.42.252",
		"heartbeat_sec": 0, "relay": relayOn,
		"peers": []string{"127.0.0.1:" + itoaTest(port+1)},
		"inbox": []any{},
	}
	b, _ := json.Marshal(state)
	if err := os.WriteFile(filepath.Join(dir, "a2a.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	host := &HostFuncs{
		Log:         func(m string) { t.Logf("[plugin] %s", m) },
		FSRead:      func(p string) (string, error) { b, err := os.ReadFile(p); return string(b), err },
		FSWrite:     func(p, content string) error { return os.WriteFile(p, []byte(content), 0o644) },
		Env:         os.Getenv,
		UISetStatus: func(string, string) bool { return false },
		UINotify:    func(text string) {},
		UDPBridge:   NewUDPBridge(),
	}
	e, err := New(host)
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	t.Cleanup(func() { e.Close() })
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
	t.Cleanup(func() { _, _ = e.Call("plugin_cleanup") })
	return e
}

// readRelayed 从监听 socket 里等一条指定 id 的包（跳过插件自己广播的 hello/beat）。
func readRelayed(t *testing.T, c *net.UDPConn, wantID string, wait time.Duration) map[string]any {
	t.Helper()
	buf := make([]byte, 65536)
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		_ = c.SetReadDeadline(deadline)
		n, _, err := c.ReadFromUDP(buf)
		if err != nil {
			return nil
		}
		var p map[string]any
		if json.Unmarshal(buf[:n], &p) != nil {
			continue
		}
		if p["id"] == wantID {
			return p
		}
	}
	return nil
}

// TestA2APluginRelayForwardsMsgNotForMe 不是发给我的 msg 要转发出去（且自己 inbox 不记）。
func TestA2APluginRelayForwardsMsgNotForMe(t *testing.T) {
	const port = 7894
	lc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: port + 1})
	if err != nil {
		t.Skipf("监听端口 %d 失败: %v", port+1, err)
	}
	defer lc.Close()

	startA2ARelayEngine(t, "hub", port, true)

	pkt, _ := json.Marshal(map[string]any{
		"t": "msg", "id": "relay-1", "from": "carol", "role": "",
		"instance": "other-instance", "to": "bob", "project": "",
		"body": "这条不是发给 hub 的", "ts": time.Now().Unix(),
	})
	conn, err := net.Dial("udp", "127.0.0.1:"+itoaTest(port))
	if err != nil {
		t.Fatalf("dial udp: %v", err)
	}
	defer conn.Close()
	if _, err := conn.Write(pkt); err != nil {
		t.Fatalf("send udp: %v", err)
	}

	got := readRelayed(t, lc, "relay-1", 3*time.Second)
	if got == nil {
		t.Fatal("中转没转发：监听端没收到 id=relay-1 的包")
	}
	if got["to"] != "bob" || got["from"] != "carol" {
		t.Errorf("转发后包内容被改了: %v", got)
	}
	hops, _ := got["hops"].(float64)
	if hops != 1 {
		t.Errorf("hops 应为 1（转发一次），实际 %v", got["hops"])
	}
	via, _ := got["via"].([]any)
	if len(via) != 1 || via[0] != "hub" {
		t.Errorf("via 应记录中转节点 [hub]，实际 %v", got["via"])
	}
}

// TestA2APluginRelayOff relay:false → 不转发（纯端到端）。
func TestA2APluginRelayOff(t *testing.T) {
	const port = 7896
	lc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: port + 1})
	if err != nil {
		t.Skipf("监听端口 %d 失败: %v", port+1, err)
	}
	defer lc.Close()

	startA2ARelayEngine(t, "hub2", port, false)

	pkt, _ := json.Marshal(map[string]any{
		"t": "msg", "id": "relay-off-1", "from": "carol",
		"instance": "other-instance-2", "to": "bob", "body": "不该被转发", "ts": time.Now().Unix(),
	})
	conn, err := net.Dial("udp", "127.0.0.1:"+itoaTest(port))
	if err != nil {
		t.Fatalf("dial udp: %v", err)
	}
	defer conn.Close()
	if _, err := conn.Write(pkt); err != nil {
		t.Fatalf("send udp: %v", err)
	}
	if got := readRelayed(t, lc, "relay-off-1", 1500*time.Millisecond); got != nil {
		t.Fatalf("relay:false 不该转发，却收到了: %v", got)
	}
}

// TestA2APluginRelaySkipsMsgForMe 精确发给我的消息不转发（我是唯一收件人）。
func TestA2APluginRelaySkipsMsgForMe(t *testing.T) {
	const port = 7898
	lc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: port + 1})
	if err != nil {
		t.Skipf("监听端口 %d 失败: %v", port+1, err)
	}
	defer lc.Close()

	startA2ARelayEngine(t, "hub3", port, true)

	pkt, _ := json.Marshal(map[string]any{
		"t": "msg", "id": "relay-mine-1", "from": "carol",
		"instance": "other-instance-3", "to": "hub3", "body": "只发给 hub3", "ts": time.Now().Unix(),
	})
	conn, err := net.Dial("udp", "127.0.0.1:"+itoaTest(port))
	if err != nil {
		t.Fatalf("dial udp: %v", err)
	}
	defer conn.Close()
	if _, err := conn.Write(pkt); err != nil {
		t.Fatalf("send udp: %v", err)
	}
	if got := readRelayed(t, lc, "relay-mine-1", 1500*time.Millisecond); got != nil {
		t.Fatalf("发给自己的消息不该被转发: %v", got)
	}
}

// TestA2APluginRelayCommand /a2a relay 能看状态、能开关，并落到 a2a.json。
func TestA2APluginRelayCommand(t *testing.T) {
	e := startA2ARelayEngine(t, "hub4", 7900, true)

	out, err := e.Call("command_a2a", "relay")
	if err != nil {
		t.Fatalf("command_a2a relay: %v", err)
	}
	if s, _ := out.(string); !strings.Contains(s, "中转: 开启") || !strings.Contains(s, "最多 2 跳") {
		t.Fatalf("默认应显示中转开启/2 跳，实际：%v", out)
	}
	if out, err = e.Call("command_a2a", "relay maxhops 4"); err != nil {
		t.Fatalf("relay maxhops: %v", err)
	}
	if s, _ := out.(string); !strings.Contains(s, "4") {
		t.Fatalf("设置跳数失败：%v", out)
	}
	if out, err = e.Call("command_a2a", "relay off"); err != nil {
		t.Fatalf("relay off: %v", err)
	}
	// 状态落盘
	raw, _ := os.ReadFile(filepath.Join(os.Getenv("MIZAR_HOME"), ".mizar", "a2a.json"))
	var st struct {
		Relay        *bool `json:"relay"`
		RelayMaxHops int   `json:"relay_maxhops"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("读 a2a.json 失败: %v", err)
	}
	if st.Relay == nil || *st.Relay {
		t.Errorf("/a2a relay off 后 a2a.json 的 relay 应为 false，实际 %v", st.Relay)
	}
	if st.RelayMaxHops != 4 {
		t.Errorf("relay_maxhops 应为 4，实际 %d", st.RelayMaxHops)
	}
	// 总览里也要看得到中转状态
	if s, _ := mustCall(t, e, "command_a2a", ""); !strings.Contains(s, "中转: ") {
		t.Errorf("/a2a 总览缺中转行：%s", s)
	}
}

func mustCall(t *testing.T, e *Engine, fn string, args ...any) (string, error) {
	t.Helper()
	out, err := e.Call(fn, args...)
	if err != nil {
		return "", err
	}
	s, _ := out.(string)
	return s, nil
}
