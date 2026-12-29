package engine

import (
	"encoding/json"
	"fmt"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/ipv4"
)

// UDPBridge 给插件提供 UDP 收发能力（局域网自发现用）：
//
//	udp_listen(addr, onPacket) -> sockID   // addr 为组播地址时自动 JoinGroup
//	udp_send(sockID, addr, data) -> void
//	udp_close(sockID) -> void
//
// 与 NetBridge（TCP）并列：TCP 做可靠的点对点投递，UDP 做广播/组播发现。
type UDPBridge struct {
	mu    sync.Mutex
	conns map[string]*udpConn
	next  int
}

type udpConn struct {
	conn *net.UDPConn
	mu   sync.Mutex
	done chan struct{}
}

// NewUDPBridge 创建 UDP 桥。
func NewUDPBridge() *UDPBridge {
	return &UDPBridge{conns: make(map[string]*udpConn)}
}

// Listen 在 addr 上监听 UDP 数据报。onPacket(data, remoteAddr) 每收到一包回调一次。
//
// addr 语义：
//   - ":7801"                → 绑定全部网卡的本机端口
//   - "0.0.0.0:7801"         → 同上
//   - "239.255.42.99:7801"   → 组播组：绑定端口后 JoinGroup（多进程可共享端口，靠 SO_REUSEADDR）
//
// 组播地址用 net.ListenMulticastUDP 会独占（且某些系统上多进程冲突），
// 这里统一走「ListenUDP + SO_REUSEADDR + JoinGroup」，行为可预期。
func (b *UDPBridge) Listen(addr string, onPacket func(data, remoteAddr string)) (string, error) {
	ua, err := net.ResolveUDPAddr("udp4", addr)
	if err != nil {
		return "", fmt.Errorf("udp_listen %s: %w", addr, err)
	}
	group := ua.IP
	if !group.IsMulticast() {
		group = nil
	}
	// 组播需要多进程共享端口 → 开 SO_REUSEADDR（非组播用默认行为即可）
	laddr := &net.UDPAddr{IP: net.IPv4zero, Port: ua.Port}
	if !ua.IP.IsUnspecified() && group == nil {
		laddr.IP = ua.IP
	}
	conn, err := listenUDPReuse(laddr, group != nil)
	if err != nil {
		return "", fmt.Errorf("udp_listen %s: %w", addr, err)
	}
	if group != nil {
		if err := ipv4.NewPacketConn(conn).JoinGroup(nil, &net.UDPAddr{IP: group}); err != nil {
			conn.Close()
			return "", fmt.Errorf("udp_listen 组播加入 %s: %w", group, err)
		}
	}
	uc := &udpConn{conn: conn, done: make(chan struct{})}
	b.mu.Lock()
	b.next++
	id := fmt.Sprintf("udp%d", b.next)
	b.conns[id] = uc
	b.mu.Unlock()

	go func() {
		buf := make([]byte, 65536)
		for {
			n, raddr, err := conn.ReadFromUDP(buf)
			if err != nil {
				return // 关闭或出错：退出循环
			}
			if onPacket != nil {
				onPacket(string(buf[:n]), raddr.String())
			}
		}
	}()
	return id, nil
}

// Send 向 addr 发送一个 UDP 数据报。
// addr 可为 "255.255.255.255:7801"（广播）、"239.255.42.99:7801"（组播）、"ip:port"。
// Go 的 UDP socket 默认已置 SO_BROADCAST，广播可直接用。
func (b *UDPBridge) Send(id, addr, data string) error {
	c, ok := b.get(id)
	if !ok {
		return fmt.Errorf("udp_send: sock %s not found", id)
	}
	ua, err := net.ResolveUDPAddr("udp4", addr)
	if err != nil {
		return fmt.Errorf("udp_send %s: %w", addr, err)
	}
	_, err = c.conn.WriteToUDP([]byte(data), ua)
	return err
}

// Close 关闭一个 UDP 套接字。
func (b *UDPBridge) Close(id string) error {
	b.mu.Lock()
	c, ok := b.conns[id]
	delete(b.conns, id)
	b.mu.Unlock()
	if !ok {
		return fmt.Errorf("udp_close: sock %s not found", id)
	}
	return c.conn.Close()
}

func (b *UDPBridge) get(id string) (*udpConn, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	c, ok := b.conns[id]
	return c, ok
}

// LanScan 并发探测一个网段里哪些主机的 port 开着（TCP 连接探测）。
// prefix 支持 "192.168.1"（末段 1..254）或 CIDR "192.168.1.0/24"。
// 返回 JSON: {"scanned":254,"alive":[{"ip":"192.168.1.10","ms":12}]}
func LanScan(prefix string, port int, timeoutMs int) (string, error) {
	if port <= 0 || port > 65535 {
		return "", fmt.Errorf("lan_scan: 端口非法 %d", port)
	}
	ips, err := expandPrefix(prefix)
	if err != nil {
		return "", err
	}
	if timeoutMs <= 0 {
		timeoutMs = 300
	}
	if timeoutMs > 5000 {
		timeoutMs = 5000
	}
	type hit struct {
		IP string `json:"ip"`
		Ms int    `json:"ms"`
	}
	var (
		mu    sync.Mutex
		alive []hit
		wg    sync.WaitGroup
		sem   = make(chan struct{}, 64)
	)
	start := time.Now()
	for _, ip := range ips {
		wg.Add(1)
		sem <- struct{}{}
		go func(ip string) {
			defer wg.Done()
			defer func() { <-sem }()
			t0 := time.Now()
			conn, err := net.DialTimeout("tcp", net.JoinHostPort(ip, fmt.Sprint(port)), time.Duration(timeoutMs)*time.Millisecond)
			if err != nil {
				return
			}
			conn.Close()
			mu.Lock()
			alive = append(alive, hit{IP: ip, Ms: int(time.Since(t0).Milliseconds())})
			mu.Unlock()
		}(ip)
	}
	wg.Wait()
	sort.Slice(alive, func(i, j int) bool { return alive[i].IP < alive[j].IP })
	out, _ := json.Marshal(map[string]any{
		"scanned": len(ips),
		"alive":   alive,
		"ms":      int(time.Since(start).Milliseconds()),
	})
	return string(out), nil
}

// LanIPs 返回本机非回环 IPv4 地址（JSON 数组）。
func LanIPs() (string, error) {
	ifas, err := net.Interfaces()
	if err != nil {
		return "", err
	}
	var out []string
	for _, ifa := range ifas {
		if ifa.Flags&net.FlagUp == 0 || ifa.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifa.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipnet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
				continue
			}
			out = append(out, ip4.String())
		}
	}
	b, _ := json.Marshal(out)
	return string(b), nil
}

// expandPrefix 把 "192.168.1" / "192.168.1.0/24" 展开为主机 IP 列表。
func expandPrefix(prefix string) ([]string, error) {
	if strings.Contains(prefix, "/") {
		_, ipnet, err := net.ParseCIDR(prefix)
		if err != nil {
			return nil, fmt.Errorf("lan_scan: CIDR 非法 %q: %w", prefix, err)
		}
		var out []string
		ip := make(net.IP, len(ipnet.IP))
		copy(ip, ipnet.IP.To4())
		for ipnet.Contains(ip) {
			out = append(out, ip.String())
			for i := len(ip) - 1; i >= 0; i-- {
				ip[i]++
				if ip[i] != 0 {
					break
				}
			}
		}
		// 去掉网络地址与广播地址（首尾各一个）
		if len(out) > 2 {
			out = out[1 : len(out)-1]
		}
		return out, nil
	}
	// "192.168.1" → 1..254
	var a, b, c int
	if _, err := fmt.Sscanf(prefix, "%d.%d.%d", &a, &b, &c); err != nil {
		return nil, fmt.Errorf("lan_scan: 网段前缀非法 %q（应为 192.168.1 或 192.168.1.0/24）", prefix)
	}
	out := make([]string, 0, 254)
	for i := 1; i <= 254; i++ {
		out = append(out, fmt.Sprintf("%d.%d.%d.%d", a, b, c, i))
	}
	return out, nil
}
