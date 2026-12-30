package server

import (
	"fmt"
	"testing"

	"mizar/internal/agent"
	"mizar/internal/plugins"
)

func TestAgentPoolDrop(t *testing.T) {
	pm := plugins.NewManager("", nil)
	base := agent.New(nil, pm)
	p := newAgentPool(base)

	a1 := p.forConv("conv-a")
	a2 := p.forConv("conv-b")
	if a1 == nil || a2 == nil {
		t.Fatal("forConv 应返回实例")
	}
	if a1 == a2 {
		t.Fatal("不同会话应拿到不同实例")
	}
	if got := p.count(); got != 2 {
		t.Errorf("count 应 2，got %d", got)
	}
	if p.peek("conv-a") != a1 {
		t.Error("peek 应返回同一实例")
	}

	// 审计修复回归：删除会话时必须释放实例（此前 drop 零调用 → 只增不减）
	p.drop("conv-a")
	if p.peek("conv-a") != nil {
		t.Error("drop 后不应再有该会话实例")
	}
	if got := p.count(); got != 1 {
		t.Errorf("drop 后 count 应 1，got %d", got)
	}
	// 再取会新建
	if p.forConv("conv-a") == a1 {
		t.Error("drop 后应新建实例，而非复用旧的")
	}
}

func TestAgentPoolEmptyConvUsesTemplate(t *testing.T) {
	pm := plugins.NewManager("", nil)
	base := agent.New(nil, pm)
	p := newAgentPool(base)
	if p.forConv("") != base {
		t.Error("空 convID 应返回模板实例")
	}
}

// 池子必须有上限：任意不存在的 convID 都会 Clone 出常驻实例，
// 只有 DELETE 会话才 drop —— 不设上限就是「随机构造 id 就能把内存堆满」。
func TestAgentPoolLRUCap(t *testing.T) {
	pm := plugins.NewManager("", nil)
	base := agent.New(nil, pm)
	p := newAgentPool(base)
	for i := 0; i < maxPoolConvs+10; i++ {
		p.forConv(fmt.Sprintf("conv-%d", i))
	}
	if got := p.count(); got > maxPoolConvs {
		t.Fatalf("池子上限 %d，实际 %d", maxPoolConvs, got)
	}
	if p.peek("conv-0") != nil {
		t.Error("最久未用的 conv-0 应被淘汰")
	}
	if p.peek(fmt.Sprintf("conv-%d", maxPoolConvs+9)) == nil {
		t.Error("最近使用的会话应保留")
	}
}

// 最近用过的会话不能被淘汰（LRU 而非 FIFO）。
func TestAgentPoolLRUKeepsRecentlyUsed(t *testing.T) {
	pm := plugins.NewManager("", nil)
	base := agent.New(nil, pm)
	p := newAgentPool(base)
	p.forConv("hot")
	for i := 0; i < maxPoolConvs-1; i++ {
		p.forConv(fmt.Sprintf("c%d", i))
	}
	p.forConv("hot")  // 再访问一次 → 成为最近使用
	p.forConv("new1") // 触发淘汰：应淘汰 c0，而不是 hot
	if p.peek("hot") == nil {
		t.Error("最近访问过的会话不应被淘汰")
	}
	if p.peek("c0") != nil {
		t.Error("最久未用的 c0 应被淘汰")
	}
}
