package engine

import (
	"encoding/json"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestUDPBridgeLoopback 验证 udp_listen/udp_send 在回环上收发通。
func TestUDPBridgeLoopback(t *testing.T) {
	ub := NewUDPBridge()
	got := make(chan string, 1)
	var from string
	var mu sync.Mutex

	// 先抢一个空闲端口：Listen 传 ":0" 后从内部取实际端口不方便，
	// 这里直接用一个随机高位端口。
	port := freeUDPPort(t)
	id, err := ub.Listen(":"+port, func(data, remoteAddr string) {
		mu.Lock()
		from = remoteAddr
		mu.Unlock()
		select {
		case got <- data:
		default:
		}
	})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ub.Close(id)

	// 发送端：另开一个 socket 发到上面端口
	sid, err := ub.Listen(":0", nil)
	if err != nil {
		t.Fatalf("listen sender: %v", err)
	}
	defer ub.Close(sid)
	if err := ub.Send(sid, "127.0.0.1:"+port, "hello-udp"); err != nil {
		t.Fatalf("send: %v", err)
	}
	select {
	case s := <-got:
		if s != "hello-udp" {
			t.Fatalf("got %q", s)
		}
		mu.Lock()
		f := from
		mu.Unlock()
		if !strings.HasPrefix(f, "127.0.0.1:") {
			t.Fatalf("remoteAddr = %q", f)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("udp 收包超时")
	}
}

// TestUDPBridgeGojaVisible 验证 udp_*/lan_scan/lan_ips/every/clear_every/status_bar 在 goja 中可见。
func TestUDPBridgeGojaVisible(t *testing.T) {
	h := mockHostNet()
	h.UDPBridge = NewUDPBridge()
	h.LanScan = LanScan
	h.UISetStatus = func(key, text string) bool { return true }
	e, err := New(h)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	for _, fn := range []string{"udp_listen", "udp_send", "udp_close", "lan_scan", "lan_ips", "every", "clear_every", "status_bar"} {
		if !e.Has(fn) {
			t.Errorf("host func %q not visible", fn)
		}
	}
}

// TestUDPBridgeGojaRoundtrip 通过 JS 侧 udp_listen/udp_send 走一遍收发。
func TestUDPBridgeGojaRoundtrip(t *testing.T) {
	h := mockHostNet()
	h.UDPBridge = NewUDPBridge()
	e, err := New(h)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()

	port := freeUDPPort(t)
	if err := e.RunScript("udp.js", `
		var got = [];
		var srv = udp_listen(":`+port+`", function(data, from) { got.push(data); });
		function send() { udp_send(srv, "127.0.0.1:`+port+`", "ping"); }
		function gotN() { return got.length; }
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Call("send"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if n, err := e.Call("gotN"); err == nil {
			if v, _ := n.(int64); v > 0 {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("JS 侧 udp 回环未收到包")
}

// TestLanScanFindsListener 验证 lan_scan 能扫到本机开着的端口。
func TestLanScanFindsListener(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	out, err := LanScan("127.0.0.1/32", port, 500)
	if err != nil {
		t.Fatalf("lan_scan: %v", err)
	}
	var res struct {
		Scanned int `json:"scanned"`
		Alive   []struct {
			IP string `json:"ip"`
			Ms int    `json:"ms"`
		} `json:"alive"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("lan_scan json: %v (%s)", err, out)
	}
	if len(res.Alive) == 0 {
		t.Fatalf("应扫到本机监听的端口，got %s", out)
	}
}

// TestLanScanBadArgs 非法参数要报错。
func TestLanScanBadArgs(t *testing.T) {
	if _, err := LanScan("not-a-prefix", 80, 100); err == nil {
		t.Fatal("非法 prefix 应报错")
	}
	if _, err := LanScan("192.168.1", 0, 100); err == nil {
		t.Fatal("非法端口应报错")
	}
}

// TestLanIPs 至少返回一个合法 JSON 数组（可能为空，视机器网卡）。
func TestLanIPs(t *testing.T) {
	out, err := LanIPs()
	if err != nil {
		t.Fatal(err)
	}
	var ips []string
	if err := json.Unmarshal([]byte(out), &ips); err != nil {
		t.Fatalf("lan_ips 非法 JSON: %v (%s)", err, out)
	}
}

// freeUDPPort 找一个空闲 UDP 端口（Listen 后立即关闭）。
func freeUDPPort(t *testing.T) string {
	t.Helper()
	c, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := c.LocalAddr().(*net.UDPAddr).Port
	c.Close()
	return itoa(port)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
