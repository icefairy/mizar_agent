package agent

import (
	"strings"
	"testing"
	"time"
)

// P2-1：验收通过时不触发补派，步数保持 1。
func TestSubagent_VerifyPass(t *testing.T) {
	llm := &scriptedLLM{script: []string{`{"action":"reply","text":"已交付"}`}}
	notes := &safeNotes{}
	sm := newTestManager(llm, notes)
	h, _ := sm.Launch(SubagentLaunchRequest{
		Goal:   "产出文件",
		Verify: "true",
	})
	if st := waitState(sm, h.ID, 3*time.Second); st != SubagentSucceeded {
		t.Fatalf("应成功，实际 %s", st)
	}
	got, _ := sm.Get(h.ID)
	if got.Continues != 0 || strings.Contains(got.Result, "验收未通过") {
		t.Fatalf("验收通过不应补派: %+v", got)
	}
}

// 验收失败时自动 continue 一轮（有上限），把失败输出带给子代理修正。
func TestSubagent_VerifyFailureAutoRetries(t *testing.T) {
	llm := &scriptedLLM{script: []string{
		`{"action":"reply","text":"第一次交付"}`,
		`{"action":"reply","text":"第二次交付"}`,
	}}
	notes := &safeNotes{}
	sm := newTestManager(llm, notes)
	h, _ := sm.Launch(SubagentLaunchRequest{
		Goal:          "产出合格文件",
		Verify:        "false # 永远失败以验证补派次数上限",
		VerifyRetries: 1,
	})
	if st := waitState(sm, h.ID, 4*time.Second); st != SubagentSucceeded {
		t.Fatalf("应正常终态（验收不达标仅标注），实际 %s", st)
	}
	got, _ := sm.Get(h.ID)
	if got.Continues != 1 {
		t.Fatalf("应自动补派 1 轮，实际 Continues=%d", got.Continues)
	}
	if !strings.Contains(got.Result, "验收未通过") {
		t.Errorf("应标注验收未通过: %q", got.Result)
	}
	// 第二轮 goal 应包含验收失败信息，便于子代理针对性修正
	found := false
	for _, snap := range llm.gotMsgs {
		for _, m := range snap {
			if strings.Contains(m.Content, "验收命令退出码非 0") {
				found = true
			}
		}
	}
	if !found {
		t.Error("补派轮应把验收失败输出带给子代理")
	}
}

// 验收命令带工作目录锚定（worktree 隔离场景下验收的是隔离目录的产物）。
func TestSubagent_VerifyUsesWorkingDir(t *testing.T) {
	dir := t.TempDir()
	llm := &scriptedLLM{script: []string{`{"action":"reply","text":"done"}`}}
	sm := newTestManager(llm, nil)
	h, _ := sm.Launch(SubagentLaunchRequest{
		Goal:       "锚定验收",
		WorkingDir: dir,
		Verify:     "test -d .",
	})
	if st := waitState(sm, h.ID, 3*time.Second); st != SubagentSucceeded {
		t.Fatalf("应成功，实际 %s", st)
	}
}
