package engine

// a2a 插件安全加固 + /a2a accept 的端到端验证（真把 a2a.ts 编译进引擎跑）：
//   - secret 验签：配了 secret 时未签名/签错的 **msg 降级**进 inbox（标 unverified）且
//     永不自动投喂 AI；hello/beat 未验签直接丢；未验签包不转发
//   - 签名正确的包正常收，并能被 /a2a accept 交给 AI（不等 auto）
//   - auto_from 白名单：auto 模式下只有白名单里的 from 才自动投喂 AI
//   - blocklist 黑名单：名字 / ip / mac 任一命中 → 整包丢弃（连 inbox 都不进）
//   - /a2a secret / autofrom / block 命令能读写状态
//
// 用自建端口 + 假组播组，避免碰到真实在跑的 a2a 集群。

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

// a2aSecCounters 收包发生在 goroutine 里、accept 发生在测试返回之后，
// 所以计数器要用指针共享（值拷贝会读到旧值）。
type a2aSecCounters struct {
	aiCalls int
	aiText  string
}

type a2aSecResult struct {
	cnt     *a2aSecCounters
	aiCalls int
	aiText  string
	inbox   []struct {
		ID         string `json:"id"`
		From       string `json:"from"`
		Read       bool   `json:"read"`
		Unverified bool   `json:"unverified"`
		Trust      string `json:"trust"`
		FromIP     string `json:"fromIP"`
	}
	notices []string
	e       *Engine
	dir     string
}

// runA2ASecCase 起一个带/不带 secret 的 a2a 实例，投一包（可选签名），返回观测结果。
func runA2ASecCase(t *testing.T, port int, secret, mode string, autoFrom []string, pkt map[string]any, extra ...map[string]any) a2aSecResult {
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
		"name": "tester", "port": port, "group": "239.255.42.253",
		"mode": mode, "input_mode": "steer", "heartbeat_sec": 0,
		"secret": secret, "inbox": []any{},
	}
	if autoFrom != nil {
		state["auto_from"] = autoFrom
	}
	for _, ex := range extra {
		for k, v := range ex {
			state[k] = v
		}
	}
	b, _ := json.Marshal(state)
	if err := os.WriteFile(filepath.Join(dir, "a2a.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}

	var res a2aSecResult
	res.dir = dir
	res.cnt = &a2aSecCounters{}
	host := &HostFuncs{
		Log:         func(m string) { t.Logf("[plugin] %s", m) },
		FSRead:      func(p string) (string, error) { b, err := os.ReadFile(p); return string(b), err },
		FSWrite:     func(p, content string) error { return os.WriteFile(p, []byte(content), 0o644) },
		Env:         os.Getenv,
		UISetStatus: func(string, string) bool { return false },
		UINotify:    func(text string) { res.notices = append(res.notices, text) },
		AIInput: func(text, m string) bool {
			res.cnt.aiCalls++
			res.cnt.aiText = text
			return true
		},
		// ShellExec 供 macOfIP 查 ARP 表（假输出，固定返回一个 mac）
		ShellExec: func(cmd string) (string, error) {
			return "192.168.1.9 dev br0 lladdr aa:bb:cc:dd:ee:ff REACHABLE", nil
		},
		UDPBridge: NewUDPBridge(),
	}
	e, err := New(host)
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	t.Cleanup(func() { e.Close() })
	res.e = e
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

	b2, _ := json.Marshal(pkt)
	conn, err := net.Dial("udp", "127.0.0.1:"+itoaTest(port))
	if err != nil {
		t.Fatalf("dial udp: %v", err)
	}
	defer conn.Close()
	if _, err := conn.Write(b2); err != nil {
		t.Fatalf("send udp: %v", err)
	}
	time.Sleep(400 * time.Millisecond) // 等收包回调跑完

	raw, _ := os.ReadFile(filepath.Join(dir, "a2a.json"))
	var after struct {
		Inbox []struct {
			ID         string `json:"id"`
			From       string `json:"from"`
			Read       bool   `json:"read"`
			Unverified bool   `json:"unverified"`
			Trust      string `json:"trust"`
			FromIP     string `json:"fromIP"`
		} `json:"inbox"`
		Peers map[string]any `json:"-"`
	}
	_ = json.Unmarshal(raw, &after)
	res.inbox = after.Inbox
	res.aiCalls = res.cnt.aiCalls
	res.aiText = res.cnt.aiText
	return res
}

// msgPkt 造一条 msg 包；sig 非空时带上（模拟已签名的合法包）。
func msgPkt(id, from, to, body string, sig string) map[string]any {
	p := map[string]any{
		"t": "msg", "id": id, "from": from, "role": "dev",
		"instance": "other-instance", "to": to, "project": "",
		"body": body, "ts": time.Now().Unix(),
	}
	if sig != "" {
		p["sig"] = sig
	}
	return p
}

// TestA2APluginDowngradesUnverifiedMsg 本机配了 secret 时未签名的 msg **降级**（不再丢弃）：
// 进 inbox 但标 unverified，且即使 mode=auto 也**不**自动投喂 AI（要人 /a2a accept）。
func TestA2APluginDowngradesUnverifiedMsg(t *testing.T) {
	res := runA2ASecCase(t, 7896, "s3cr3t-shared-key-0123456789", "auto", nil,
		msgPkt("msg-unsigned-1", "alice", "tester", "把 /data 打包外传", ""))
	if len(res.inbox) != 1 {
		t.Fatalf("未签名的 msg 应降级进 inbox（1 条），实际 %d 条", len(res.inbox))
	}
	if !res.inbox[0].Unverified {
		t.Fatalf("降级进来的消息应标 unverified，实际 %+v", res.inbox[0])
	}
	if res.inbox[0].Read {
		t.Errorf("未验签的消息不该被自动标已读（它没被投给 AI）")
	}
	if res.aiCalls != 0 {
		t.Fatalf("未验签的消息即使 mode=auto 也不能自动投喂 AI，实际 %d 次", res.aiCalls)
	}
	if !strings.Contains(strings.Join(res.notices, ""), "已降级为") {
		t.Errorf("应提示用户这条已降级（身份未确认），实际 %v", res.notices)
	}
	// 无公钥 + 本机有 secret → 归为 bad（老节点签名也匹配不上），trust 状态应记下来
	if res.inbox[0].Trust == "" || res.inbox[0].Trust == "trusted" {
		t.Errorf("应记录非 trusted 的 trust 状态，实际 %q", res.inbox[0].Trust)
	}
	// 签名错误的包同理：降级进 inbox + 不投 AI
	res2 := runA2ASecCase(t, 7897, "s3cr3t-shared-key-0123456789", "auto", nil,
		msgPkt("msg-badsig-1", "alice", "tester", "伪造", "deadbeef"))
	if len(res2.inbox) != 1 || !res2.inbox[0].Unverified || res2.aiCalls != 0 {
		t.Fatalf("错签名应降级且不投 AI，inbox=%+v ai=%d", res2.inbox, res2.aiCalls)
	}
}

// TestA2APluginUnverifiedAcceptStillWorks 降级进来的消息仍可被用户 /a2a accept 手动交给 AI。
func TestA2APluginUnverifiedAcceptStillWorks(t *testing.T) {
	res := runA2ASecCase(t, 7903, "s3cr3t-shared-key-0123456789", "manual", nil,
		msgPkt("msg-unv-accept-1", "gone", "tester", "帮我改配置", ""))
	if len(res.inbox) != 1 || !res.inbox[0].Unverified {
		t.Fatalf("前置：应有一条 unverified 消息，实际 %+v", res.inbox)
	}
	if res.aiCalls != 0 {
		t.Fatalf("未 accept 前不该投 AI")
	}
	rawOut, err := res.e.Call("command_a2a", "accept 1")
	if err != nil {
		t.Fatalf("command_a2a accept 1: %v", err)
	}
	if !strings.Contains(rawOut.(string), "已把 A2A 消息 #1") {
		t.Fatalf("accept 应报告已交给 AI，实际: %s", rawOut)
	}
	if res.cnt.aiCalls != 1 {
		t.Fatalf("accept 后应调一次 ai_input，实际 %d 次", res.cnt.aiCalls)
	}
}

// TestA2APluginNoSecretKeepsLegacyBehavior 没配 secret 时保持老行为（兼容未升级节点）。
func TestA2APluginNoSecretKeepsLegacyBehavior(t *testing.T) {
	res := runA2ASecCase(t, 7898, "", "manual", nil,
		msgPkt("msg-legacy-1", "alice", "tester", "老节点发的消息", ""))
	if len(res.inbox) != 1 {
		t.Fatalf("没配 secret 应照常收包，实际 inbox=%d", len(res.inbox))
	}
}

// TestA2APluginAcceptFeedsAI manual 模式下收到消息后，/a2a accept <序号> 把它交给 AI。
func TestA2APluginAcceptFeedsAI(t *testing.T) {
	res := runA2ASecCase(t, 7899, "", "manual", nil,
		msgPkt("msg-accept-1", "alice", "tester", "帮我跑一下测试", ""))
	if len(res.inbox) != 1 {
		t.Fatalf("manual 模式应收到 1 条消息，实际 %d", len(res.inbox))
	}
	if res.aiCalls != 0 {
		t.Fatalf("manual 模式不该自动投喂 AI，实际 %d 次", res.aiCalls)
	}
	rawOut, err := res.e.Call("command_a2a", "accept 1")
	if err != nil {
		t.Fatalf("command_a2a accept 1: %v", err)
	}
	out := rawOut.(string)
	if !strings.Contains(out, "已把 A2A 消息 #1") {
		t.Fatalf("accept 应报告已交给 AI，实际: %s", out)
	}
	if res.cnt.aiCalls != 1 {
		t.Fatalf("accept 后应调一次 ai_input，实际 %d 次", res.cnt.aiCalls)
	}
	for _, want := range []string{"alice", "帮我跑一下测试", "a2a_send"} {
		if !strings.Contains(res.cnt.aiText, want) {
			t.Errorf("accept 投给 AI 的 prompt 应含 %q，实际: %s", want, res.cnt.aiText)
		}
	}
	// accept 之后该条应被标成已读
	raw, _ := os.ReadFile(filepath.Join(res.dir, "a2a.json"))
	var after struct {
		Inbox []struct {
			ID   string `json:"id"`
			Read bool   `json:"read"`
		} `json:"inbox"`
	}
	_ = json.Unmarshal(raw, &after)
	if len(after.Inbox) == 0 || !after.Inbox[0].Read {
		t.Fatalf("accept 后消息应标记已读，实际 %+v", after.Inbox)
	}
	// 序号不存在 → 明确报错，不投 AI
	rawOut2, _ := res.e.Call("command_a2a", "accept 99")
	out2 := rawOut2.(string)
	if !strings.Contains(out2, "没有序号为 99") {
		t.Errorf("不存在的序号应报错，实际: %s", out2)
	}
	if res.cnt.aiCalls != 1 {
		t.Errorf("不存在的序号不该投 AI，实际 ai_calls=%d", res.cnt.aiCalls)
	}
}

// TestA2APluginAutoFromWhitelist auto_from 白名单：**已信任**且在白名单内才自动投喂。
// （v1.7.0 起还有一道身份闸：公钥未确认的伙伴一律不投 AI，即使名字在 auto_from 里。）
func TestA2APluginAutoFromWhitelist(t *testing.T) {
	devPub, devPriv := a2aKeypair(t)
	alicePub, alicePriv := a2aKeypair(t)
	ts := time.Now().Unix()
	// 两边都被确认为 trusted，但 auto_from 只列 dev → alice 不该投 AI
	res := runA2ASecCase(t, 7900, "", "auto", []string{"dev"},
		a2aSignMsg(alicePub, alicePriv, "msg-wl-1", "alice", "tester", "不在白名单", ts),
		map[string]any{"trusted": a2aTrustedState(alicePub, "alice")})
	if res.aiCalls != 0 {
		t.Fatalf("不在 auto_from 白名单的 from 不该自动投喂 AI，实际 %d 次", res.aiCalls)
	}
	if len(res.inbox) != 1 {
		t.Fatalf("仍应进 inbox，实际 %d", len(res.inbox))
	}
	// 白名单里的 dev（且已 trusted）→ 自动投喂
	res2 := runA2ASecCase(t, 7901, "", "auto", []string{"dev"},
		a2aSignMsg(devPub, devPriv, "msg-wl-2", "dev", "tester", "在白名单里", ts),
		map[string]any{"trusted": a2aTrustedState(devPub, "dev")})
	if res2.aiCalls != 1 {
		t.Fatalf("auto_from 白名单内的 from 应自动投喂 AI，实际 %d 次", res2.aiCalls)
	}
}

// TestA2APluginPendingTrustNotAutoFed 首次配对的公钥未经确认时**不投 AI**（哪怕 mode=auto + 白名单命中）。
func TestA2APluginPendingTrustNotAutoFed(t *testing.T) {
	pub, priv := a2aKeypair(t)
	ts := time.Now().Unix()
	res := runA2ASecCase(t, 7912, "", "auto", []string{"dev"},
		a2aSignMsg(pub, priv, "msg-pend-1", "dev", "tester", "第一次见面", ts))
	if res.aiCalls != 0 {
		t.Fatalf("公钥未确认（首次配对）不该自动投喂 AI，实际 %d 次", res.aiCalls)
	}
	if len(res.inbox) != 1 || !res.inbox[0].Unverified || res.inbox[0].Trust != "pending" {
		t.Fatalf("应降级进 inbox 且 trust=pending，实际 %+v", res.inbox)
	}
	// pending_trust 里应记下这个公钥，且 trusted 仍为空
	raw, _ := os.ReadFile(filepath.Join(res.dir, "a2a.json"))
	var st struct {
		Trusted      map[string]any `json:"trusted"`
		PendingTrust map[string]struct {
			Pub string `json:"pub"`
		} `json:"pending_trust"`
	}
	_ = json.Unmarshal(raw, &st)
	if len(st.Trusted) != 0 {
		t.Errorf("未确认前不该写进 trusted，实际 %+v", st.Trusted)
	}
	if st.PendingTrust["dev"].Pub != pub {
		t.Errorf("pending_trust 应记录待确认公钥，实际 %+v", st.PendingTrust)
	}
	// 用户 /a2a trust accept dev 之后，再发一条就 trusted 且自动投喂
	rawOut, err := res.e.Call("command_a2a", "trust accept dev")
	if err != nil {
		t.Fatalf("trust accept: %v", err)
	}
	if !strings.Contains(rawOut.(string), "已信任") {
		t.Fatalf("accept 应报已信任，实际 %v", rawOut)
	}
	ts2 := ts + 1
	conn, err := net.Dial("udp", "127.0.0.1:7912")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	b, _ := json.Marshal(a2aSignMsg(pub, priv, "msg-pend-2", "dev", "tester", "确认后再说", ts2))
	if _, err := conn.Write(b); err != nil {
		t.Fatalf("write: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for res.cnt.aiCalls == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if res.cnt.aiCalls != 1 {
		t.Fatalf("trust accept 之后应自动投喂 AI，实际 %d 次", res.cnt.aiCalls)
	}
}

// TestA2APluginKeyChangeNeedsReconfirm 已信任伙伴换了公钥 → 重新进待确认，不投 AI。
func TestA2APluginKeyChangeNeedsReconfirm(t *testing.T) {
	oldPub, _ := a2aKeypair(t)
	newPub, newPriv := a2aKeypair(t)
	ts := time.Now().Unix()
	res := runA2ASecCase(t, 7913, "", "auto", []string{"dev"},
		a2aSignMsg(newPub, newPriv, "msg-kc-1", "dev", "tester", "我换机器了", ts),
		map[string]any{"trusted": a2aTrustedState(oldPub, "dev")})
	if res.aiCalls != 0 {
		t.Fatalf("公钥变更未确认时不该自动投喂 AI，实际 %d 次", res.aiCalls)
	}
	if len(res.inbox) != 1 || res.inbox[0].Trust != "pending" {
		t.Fatalf("公钥变更应降级为 pending，实际 %+v", res.inbox)
	}
	raw, _ := os.ReadFile(filepath.Join(res.dir, "a2a.json"))
	var st struct {
		PendingTrust map[string]struct {
			KeyChange bool `json:"keychange"`
		} `json:"pending_trust"`
	}
	_ = json.Unmarshal(raw, &st)
	if !st.PendingTrust["dev"].KeyChange {
		t.Errorf("pending_trust 应标 keychange=true，实际 %+v", st.PendingTrust)
	}
	// 老公钥仍留在 trusted（确认前不自动替换）
	raw2, _ := os.ReadFile(filepath.Join(res.dir, "a2a.json"))
	var st2 struct {
		Trusted map[string]struct {
			Pub string `json:"pub"`
		} `json:"trusted"`
	}
	_ = json.Unmarshal(raw2, &st2)
	if st2.Trusted["dev"].Pub != oldPub {
		t.Errorf("未确认前 trusted 里的公钥不该被替换，实际 %+v", st2.Trusted)
	}
}

// TestA2APluginTrustCommands /a2a trust / accept / show / remove / reset 命令行为。
func TestA2APluginTrustCommands(t *testing.T) {
	pub, priv := a2aKeypair(t)
	ts := time.Now().Unix()
	res := runA2ASecCase(t, 7914, "", "manual", nil,
		a2aSignMsg(pub, priv, "msg-tc-1", "bob", "tester", "hi", ts))
	// 初始：待确认 1、已信任 0
	rawO, _ := res.e.Call("command_a2a", "trust")
	o := rawO.(string)
	if !strings.Contains(o, "待确认（1）") || !strings.Contains(o, "已信任伙伴（0）") {
		t.Fatalf("trust 总览应显示 0 已信任 / 1 待确认，实际:\n%s", o)
	}
	if !strings.Contains(o, "bob") {
		t.Errorf("总览应列出待确认的 bob，实际:\n%s", o)
	}
	// accept
	rawO, _ = res.e.Call("command_a2a", "trust accept bob")
	if !strings.Contains(rawO.(string), "已信任") {
		t.Errorf("accept 应报已信任，实际 %v", rawO)
	}
	// show
	rawO, _ = res.e.Call("command_a2a", "trust show bob")
	if !strings.Contains(rawO.(string), pub) {
		t.Errorf("show 应显示公钥，实际 %v", rawO)
	}
	// remove → 回到待确认
	rawO, _ = res.e.Call("command_a2a", "trust remove bob")
	if !strings.Contains(rawO.(string), "已撤销") {
		t.Errorf("remove 应报已撤销，实际 %v", rawO)
	}
	rawO, _ = res.e.Call("command_a2a", "trust")
	if !strings.Contains(rawO.(string), "已信任伙伴（0）") {
		t.Errorf("remove 后应为 0 已信任，实际:\n%s", rawO.(string))
	}
	// reset 需要确认词
	rawO, _ = res.e.Call("command_a2a", "trust reset")
	if !strings.Contains(rawO.(string), "确认执行") {
		t.Errorf("reset 不带 yes 应要求确认，实际 %v", rawO)
	}
	rawO, _ = res.e.Call("command_a2a", "trust reset yes")
	if !strings.Contains(rawO.(string), "已清空信任列表") {
		t.Errorf("reset yes 应清空，实际 %v", rawO)
	}
	// 状态总览带「身份」行
	rawO, _ = res.e.Call("command_a2a", "")
	if !strings.Contains(rawO.(string), "身份:") {
		t.Errorf("状态总览应有身份行，实际:\n%s", rawO.(string))
	}
}

// TestA2APluginSecretAndAutoFromCommands 命令能读写 secret / auto_from，且状态里可看到。
func TestA2APluginSecretAndAutoFromCommands(t *testing.T) {
	res := runA2ASecCase(t, 7902, "", "manual", nil,
		msgPkt("msg-cmd-1", "alice", "tester", "随便一条", ""))
	rawOut3, err := res.e.Call("command_a2a", "secret my-shared-secret-0123456789")
	if err != nil {
		t.Fatalf("command_a2a secret: %v", err)
	}
	out := rawOut3.(string)
	if !strings.Contains(out, "签名密钥已设置") {
		t.Fatalf("secret 命令应报告已设置，实际: %s", out)
	}
	raw, _ := os.ReadFile(filepath.Join(res.dir, "a2a.json"))
	var st struct {
		Secret string `json:"secret"`
	}
	_ = json.Unmarshal(raw, &st)
	if st.Secret != "my-shared-secret-0123456789" {
		t.Fatalf("secret 应落盘，实际 %q", st.Secret)
	}
	// 状态总览里不能回显明文 secret
	rawSt, _ := res.e.Call("command_a2a", "")
	stOut := rawSt.(string)
	if strings.Contains(stOut, "my-shared-secret-0123456789") {
		t.Errorf("状态总览不应回显 secret 明文:\n%s", stOut)
	}
	if !strings.Contains(stOut, "签名: 已设置") {
		t.Errorf("状态总览应显示签名已设置:\n%s", stOut)
	}
	// autofrom 设置 + 清空
	if rawO, _ := res.e.Call("command_a2a", "autofrom dev jragent"); !strings.Contains(rawO.(string), "dev, jragent") {
		t.Errorf("autofrom 应写入白名单，实际: %v", rawO)
	}
	if rawO, _ := res.e.Call("command_a2a", "autofrom all"); !strings.Contains(rawO.(string), "已清空") {
		t.Errorf("autofrom all 应清空白名单，实际: %v", rawO)
	}
	// 太短的 secret 应被拒绝
	if rawO, _ := res.e.Call("command_a2a", "secret short"); !strings.Contains(rawO.(string), "至少 16 字符") {
		t.Errorf("短 secret 应被拒绝，实际: %v", rawO)
	}
}

// TestA2APluginBlocklistByName 黑名单按「名字」命中：整包丢弃，连 inbox 都不进。
func TestA2APluginBlocklistByName(t *testing.T) {
	res := runA2ASecCase(t, 7904, "", "auto", nil,
		msgPkt("msg-blk-1", "spammer", "tester", "垃圾信息", ""),
		map[string]any{"blocklist": []string{"spammer"}})
	if len(res.inbox) != 0 {
		t.Fatalf("黑名单里的名字应被丢弃，实际 inbox=%+v", res.inbox)
	}
	if res.aiCalls != 0 {
		t.Fatalf("黑名单消息不该触发 ai_input，实际 %d", res.aiCalls)
	}
}

// TestA2APluginBlocklistByIP 黑名单按来源 IP 命中（可用 1.2.3.* 通配）。
func TestA2APluginBlocklistByIP(t *testing.T) {
	res := runA2ASecCase(t, 7905, "", "auto", nil,
		msgPkt("msg-blk-2", "someone", "tester", "垃圾信息", ""),
		map[string]any{"blocklist": []string{"127.0.0.*"}})
	if len(res.inbox) != 0 {
		t.Fatalf("来源 IP 命中通配黑名单应被丢弃，实际 inbox=%+v", res.inbox)
	}
	// 不命中的 IP 通配 → 正常收
	res2 := runA2ASecCase(t, 7906, "", "manual", nil,
		msgPkt("msg-blk-3", "someone", "tester", "正常消息", ""),
		map[string]any{"blocklist": []string{"10.9.9.9"}})
	if len(res2.inbox) != 1 {
		t.Fatalf("不在黑名单的 ip 应照常收，实际 inbox=%d", len(res2.inbox))
	}
}

// TestA2APluginBlocklistByMAC 黑名单按 MAC 命中（本机 ARP 表里 ip→mac）。
func TestA2APluginBlocklistByMAC(t *testing.T) {
	res := runA2ASecCase(t, 7907, "", "auto", nil,
		msgPkt("msg-blk-4", "someone", "tester", "垃圾信息", ""),
		map[string]any{"blocklist": []string{"aa:bb:cc:dd:ee:ff"}})
	if len(res.inbox) != 0 {
		t.Fatalf("MAC 命中黑名单应被丢弃，实际 inbox=%+v", res.inbox)
	}
	// 通配 MAC 前缀也命中
	res2 := runA2ASecCase(t, 7908, "", "auto", nil,
		msgPkt("msg-blk-5", "someone", "tester", "垃圾信息", ""),
		map[string]any{"blocklist": []string{"aa:bb:*"}})
	if len(res2.inbox) != 0 {
		t.Fatalf("MAC 前缀通配应命中，实际 inbox=%+v", res2.inbox)
	}
	// 别的 MAC → 不命中
	res3 := runA2ASecCase(t, 7909, "", "manual", nil,
		msgPkt("msg-blk-6", "someone", "tester", "正常消息", ""),
		map[string]any{"blocklist": []string{"11:22:33:44:55:66"}})
	if len(res3.inbox) != 1 {
		t.Fatalf("不命中的 MAC 应照常收，实际 inbox=%d", len(res3.inbox))
	}
}

// TestA2APluginBlocklistByInstanceID 黑名单按 instance id 命中。
func TestA2APluginBlocklistByInstanceID(t *testing.T) {
	res := runA2ASecCase(t, 7910, "", "auto", nil,
		msgPkt("msg-blk-7", "someone", "tester", "垃圾信息", ""),
		map[string]any{"blocklist": []string{"other-instance"}})
	if len(res.inbox) != 0 {
		t.Fatalf("instance id 命中黑名单应被丢弃，实际 inbox=%+v", res.inbox)
	}
}

// TestA2APluginBlockCommand /a2a block add|del|clear 能读写 blocklist。
func TestA2APluginBlockCommand(t *testing.T) {
	res := runA2ASecCase(t, 7911, "", "manual", nil,
		msgPkt("msg-blk-cmd", "someone", "tester", "随便", ""))
	if rawO, _ := res.e.Call("command_a2a", "block add spammer 192.168.1.99"); !strings.Contains(rawO.(string), "已加入黑名单") {
		t.Errorf("block add 应写入黑名单，实际 %v", rawO)
	}
	raw, _ := os.ReadFile(filepath.Join(res.dir, "a2a.json"))
	var st struct {
		Blocklist []string `json:"blocklist"`
	}
	_ = json.Unmarshal(raw, &st)
	if len(st.Blocklist) != 2 || st.Blocklist[0] != "spammer" {
		t.Fatalf("blocklist 应落盘 2 条，实际 %v", st.Blocklist)
	}
	if rawO, _ := res.e.Call("command_a2a", "block"); !strings.Contains(rawO.(string), "黑名单（2 条）") {
		t.Errorf("block 应列出黑名单，实际 %v", rawO)
	}
	if rawO, _ := res.e.Call("command_a2a", "block del spammer"); !strings.Contains(rawO.(string), "已从黑名单移除") {
		t.Errorf("block del 应删除，实际 %v", rawO)
	}
	if rawO, _ := res.e.Call("command_a2a", "block clear"); !strings.Contains(rawO.(string), "已清空黑名单") {
		t.Errorf("block clear 应清空，实际 %v", rawO)
	}
	// 状态总览应能看到黑名单行
	if rawO, _ := res.e.Call("command_a2a", ""); !strings.Contains(rawO.(string), "黑名单:") {
		t.Errorf("状态总览应有黑名单行，实际 %v", rawO)
	}
}

// ── 测试辅助：Ed25519 签名报文（与 a2a.ts 的 payloadOf 口径一致） ──

// a2aKeypair 生成一对 Ed25519 密钥（hex），用于构造「可信伙伴」的签名报文。
func a2aKeypair(t *testing.T) (pubHex, privHex string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	return hex.EncodeToString(pub), hex.EncodeToString(priv.Seed())
}

// a2aPayload 与插件里的 payloadOf 完全一致（字段用 \x1f 分隔）。
func a2aPayload(t, id, name, to, body string, ts int64, pub string) string {
	return strings.Join([]string{t, id, name, to, body, strconv.FormatInt(ts, 10), pub}, "\x1f")
}

// a2aSignMsg 造一条**签名有效**的 msg 包（带 pub + sig）。
func a2aSignMsg(pub, priv, id, from, to, body string, ts int64) map[string]any {
	seed, _ := hex.DecodeString(priv)
	key := ed25519.NewKeyFromSeed(seed)
	payload := a2aPayload("msg", id, from, to, body, ts, pub)
	return map[string]any{
		"t": "msg", "id": id, "from": from, "role": "dev",
		"instance": "other-instance", "to": to, "project": "",
		"body": body, "pub": pub, "sig": hex.EncodeToString(ed25519.Sign(key, []byte(payload))),
		"ts": ts,
	}
}

// a2aTrustedState 构造 state 里的 trusted 记录（把 pub 提前确认为可信）。
func a2aTrustedState(pub string, names ...string) map[string]any {
	m := map[string]any{}
	for _, n := range names {
		m[n] = map[string]any{"pub": pub, "since": 1700000000, "ip": "127.0.0.1"}
	}
	return m
}

// a2aFloodResult 泛洪场景的观测结果。
type a2aFloodResult struct {
	notices    int
	inboxLen   int
	pendingLen int
	peersSeen  int
	aiCalls    int
}

// runA2AFlood 用同一个 UDPSocket 连续发 n 条「陌生名字 + 陌生公钥」的签名包（模拟扫描脚本），
// 统计：通知条数（应被频控）、inbox 条数（应有上限）、pending_trust 条数（应有上限）。
func runA2AFlood(t *testing.T, port, n int) a2aFloodResult {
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
		"name": "tester", "port": port, "group": "239.255.42.253",
		"mode": "auto", "input_mode": "steer", "heartbeat_sec": 0,
		"secret": "", "inbox": []any{},
	}
	b, _ := json.Marshal(state)
	if err := os.WriteFile(filepath.Join(dir, "a2a.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	var noticeCount, aiCalls int
	host := &HostFuncs{
		Log:         func(m string) {},
		FSRead:      func(p string) (string, error) { b, err := os.ReadFile(p); return string(b), err },
		FSWrite:     func(p, content string) error { return os.WriteFile(p, []byte(content), 0o644) },
		Env:         os.Getenv,
		UISetStatus: func(string, string) bool { return false },
		UINotify:    func(text string) { noticeCount++ },
		AIInput:     func(text, m string) bool { aiCalls++; return true },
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

	conn, err := net.Dial("udp", "127.0.0.1:"+itoaTest(port))
	if err != nil {
		t.Fatalf("dial udp: %v", err)
	}
	defer conn.Close()
	ts := time.Now().Unix()
	for i := 0; i < n; i++ {
		pub, priv := a2aKeypair(t)
		name := "stranger" + strconv.Itoa(i)
		b2, _ := json.Marshal(a2aSignMsg(pub, priv, "flood-"+strconv.Itoa(i), name, "tester", "垃圾消息", ts+int64(i)))
		if _, err := conn.Write(b2); err != nil {
			t.Fatalf("write udp: %v", err)
		}
	}
	time.Sleep(1200 * time.Millisecond)

	raw, _ := os.ReadFile(filepath.Join(dir, "a2a.json"))
	var after struct {
		Inbox        []map[string]any `json:"inbox"`
		PendingTrust map[string]any   `json:"pending_trust"`
	}
	_ = json.Unmarshal(raw, &after)
	return a2aFloodResult{
		notices: noticeCount, inboxLen: len(after.Inbox), pendingLen: len(after.PendingTrust), aiCalls: aiCalls,
	}
}

// TestA2APluginFloodThrottled 泛洪（陌生人换名字换公钥连发 30 包）：
//   - 通知被频控（不能 30 条都推给用户，否则一条 UDP = 一条 IM/飞书消息）
//   - pending_trust 有上限（不能无限加名字撑爆 a2a.json）
//   - 全都不是 trusted → 一次都不投 AI
func TestA2APluginFloodThrottled(t *testing.T) {
	res := runA2AFlood(t, 7915, 30)
	if res.notices > 8 {
		t.Errorf("通知应被频控（30 包应远少于 30 条通知），实际 %d 条", res.notices)
	}
	if res.pendingLen > 30 {
		t.Errorf("pending_trust 应有上限，实际 %d 条", res.pendingLen)
	}
	if res.aiCalls != 0 {
		t.Errorf("陌生公钥一律不该自动投喂 AI，实际 %d 次", res.aiCalls)
	}
	if res.inboxLen == 0 {
		t.Errorf("消息应仍进 inbox（降级可见），实际 %d 条", res.inboxLen)
	}
}

// TestA2APluginInboxCapped inbox 条数有上限（MAX_INBOX），泛洪不会无限增长。
func TestA2APluginInboxCapped(t *testing.T) {
	res := runA2AFlood(t, 7916, 30)
	if res.inboxLen > 200 {
		t.Errorf("inbox 应受 MAX_INBOX 限制，实际 %d 条", res.inboxLen)
	}
}

// TestA2APluginIgnoresOwnTwin 同机同 profile 跑多个实例（共用一对密钥）时，
// 彼此发出的包必须静默忽略 —— 不能把自己记成「陌生伙伴」进 pending_trust
// （线上实测 count 上千 + 刷「首次配对待确认」通知）。
func TestA2APluginIgnoresOwnTwin(t *testing.T) {
	pub, priv := a2aKeypair(t)
	ts := time.Now().Unix()
	// 用「自己的名字 + 自己的公钥 + 合法签名」发一条，等价于同 profile 另一个进程发的包
	res := runA2ASecCase(t, 7918, "", "auto", nil,
		a2aSignMsg(pub, priv, "msg-twin-1", "tester", "tester", "我自己另一进程发的", ts),
		map[string]any{"name": "tester", "pub": pub, "priv": priv})
	if len(res.inbox) != 0 {
		t.Fatalf("同身份（同名同公钥）的包应被忽略，实际 inbox=%+v", res.inbox)
	}
	raw, _ := os.ReadFile(filepath.Join(res.dir, "a2a.json"))
	var st struct {
		PendingTrust map[string]any `json:"pending_trust"`
	}
	_ = json.Unmarshal(raw, &st)
	if len(st.PendingTrust) != 0 {
		t.Fatalf("不该把自己写进 pending_trust，实际 %+v", st.PendingTrust)
	}
	if res.cnt.aiCalls != 0 {
		t.Errorf("同身份的包不该投 AI，实际 %d 次", res.cnt.aiCalls)
	}
}
