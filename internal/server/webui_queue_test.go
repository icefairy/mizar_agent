package server

// 排队/补发链路的回归测试（2026-12-19 用户实测「刷新页面后排队消息被重发一遍」）。
//
// 钉住的根因：busyRun 是全局单值，多会话并发时 A 会话结束
// （releaseRunFor → busyRun.Store(false)）会把「B 还在跑」误判成空闲
// → runLive()/anyRunLive() 返回 false → /web/api/steer 报告 running=false
// → 前端把打断消息降级成排队 → 排队消息又在刷新/补发时被重发一遍。
// 修法：runLive()/anyRunLive() 把按会话的窗口期集合（busyConvs）计入。

import (
	"testing"
)

// TestRunLiveNotClearedByOtherConvRelease A 会话 release 后，
// 仍在跑（窗口期）的 B 会话必须让 runLive()/anyRunLive() 判「在跑」。
func TestRunLiveNotClearedByOtherConvRelease(t *testing.T) {
	s := &Server{}
	// 两个会话各占一轮窗口期（acquire → Run 置 runActive 之间）
	if !s.acquireRunFor("convA") {
		t.Fatal("acquireRunFor(convA) 应成功")
	}
	if !s.acquireRunFor("convB") {
		t.Fatal("acquireRunFor(convB) 应成功")
	}
	// A 结束、释放（全局 busyRun 会被清回 false —— 单值的先天缺陷）
	s.releaseRunFor("convA")
	// B 还在窗口期：runLive() 必须仍判「在跑」
	if !s.runLive() {
		t.Fatal("B 会话仍在窗口期，A 的 release 不能把 runLive() 判成空闲")
	}
	if !s.anyRunLive() {
		t.Fatal("B 会话仍在窗口期，anyRunLive() 不能为 false")
	}
	// 按会话判断不受 A 影响：convA 已释放、pool 为 nil 时 runLiveFor 退回
	// 全局 runLive()——B 还在窗口期所以全局为 true，这是非 Web 入口的已知
	// 兜底语义。关键是 convB 自身必须判「在跑」。
	if !s.runLiveFor("convB") {
		t.Fatal("runLiveFor(convB) 应为 true")
	}
	s.releaseRunFor("convB")
	if s.runLive() {
		t.Fatal("全部释放后 runLive() 应为 false")
	}
	if s.anyRunLive() {
		t.Fatal("全部释放后 anyRunLive() 应为 false")
	}
}

// TestAcquireRunForIndependentConvs 不同会话并发 acquire 互不影响；
// 同一会话第二个 acquire 必须失败（409 语义）。
func TestAcquireRunForIndependentConvs(t *testing.T) {
	s := &Server{}
	if !s.acquireRunFor("A") || !s.acquireRunFor("B") {
		t.Fatal("不同会话应能并发 acquire")
	}
	if s.acquireRunFor("A") {
		t.Fatal("同一会话第二个 acquire 必须失败")
	}
	s.releaseRunFor("A")
	if !s.acquireRunFor("A") {
		t.Fatal("A 释放后应能重新 acquire")
	}
	s.releaseRunFor("A")
	s.releaseRunFor("B")
}