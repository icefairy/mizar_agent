package systask

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mizar/internal/profile"
)

func TestParseTaskBook(t *testing.T) {
	body := "---\nname: daily-report\nschedule: daily 09:00\nworkdir: ~/work\nenabled: false\n---\n请生成日报。\n"
	tb, err := ParseTaskBook("/tmp/daily-report.md", []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if tb.Name != "daily-report" || tb.Workdir == "" || tb.Enabled || tb.Prompt != "请生成日报。" {
		t.Fatalf("unexpected: %+v", tb)
	}
	if tb.Spec.Kind != "daily" || tb.Spec.Hour != 9 || tb.Spec.Minute != 0 {
		t.Fatalf("spec: %+v", tb.Spec)
	}
}

func TestParseTaskBookDefaultsNameFromFile(t *testing.T) {
	tb, err := ParseTaskBook("/tmp/nightly.md", []byte("---\nschedule: every 10m\n---\ndo it\n"))
	if err != nil {
		t.Fatal(err)
	}
	if tb.Name != "nightly" || !tb.Enabled {
		t.Fatalf("unexpected: %+v", tb)
	}
}

func TestParseTaskBookErrors(t *testing.T) {
	cases := []string{
		"---\nschedule: daily 09:00\n---\n",
		"---\nname: x\n---\nbody",
		"---\nname: bad name\nschedule: daily 09:00\n---\nbody",
		"---\nname: x\nschedule: nonsense\n---\nbody",
		"---\nname: x\nschedule: daily 09:00\n",
	}
	for _, c := range cases {
		if _, err := ParseTaskBook("/tmp/x.md", []byte(c)); err == nil {
			t.Fatalf("expected error for %q", c)
		}
	}
}

func TestParseSpecAndCron(t *testing.T) {
	cases := []struct {
		in   string
		cron string
		kind string
	}{
		{"every 5m", "*/5 * * * *", "minute"},
		{"every 2h", "0 */2 * * *", "hourly"},
		{"daily 09:30", "30 9 * * *", "daily"},
		{"weekly mon,wed 08:05", "5 8 * * MON,WED", "weekly"},
		{"monthly 1 00:00", "0 0 1 * *", "monthly"},
		{"0 9 * * 1-5", "0 9 * * 1-5", "cron"},
		{"@daily", "0 0 * * *", "daily"},
	}
	for _, c := range cases {
		s, err := ParseSpec(c.in)
		if err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		if s.Kind != c.kind || s.CronExpr() != c.cron {
			t.Fatalf("%s => kind=%s cron=%q, want %s %q", c.in, s.Kind, s.CronExpr(), c.kind, c.cron)
		}
	}
	if _, err := ParseSpec("every 90m"); err == nil {
		t.Fatal("expected error for every 90m")
	}
	if _, err := ParseSpec("61 * * * *"); err == nil {
		t.Fatal("expected error for minute 61")
	}
}

func TestWindowsScheduleArgs(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"every 15m", "/SC MINUTE /MO 15"},
		{"daily 09:30", "/SC DAILY /ST 09:30"},
		{"weekly mon,wed 08:05", "/SC WEEKLY /D MON,WED /ST 08:05"},
		{"monthly 1 00:00", "/SC MONTHLY /D 1 /ST 00:00"},
		{"30 9 * * *", "/SC DAILY /ST 09:30"},
		{"0 9 * * 1-5", ""},
	}
	for _, c := range cases {
		s, err := ParseSpec(c.in)
		if err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		args, err := s.WindowsScheduleArgs()
		if c.want == "" {
			if err == nil {
				t.Fatalf("%s: expected unsupported error, got %v", c.in, args)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		if got := strings.Join(args, " "); got != c.want {
			t.Fatalf("%s => %q, want %q", c.in, got, c.want)
		}
	}
}

func TestCronBlockUpsertRemove(t *testing.T) {
	base := "MAILTO=root\n0 1 * * * /usr/bin/backup\n"
	got := upsertCronBlock(base, "daily-report", "0 9 * * *", "/bin/mizar -taskbook '/b.md'")
	if !strings.Contains(got, "MAILTO=root") || !strings.Contains(got, "0 9 * * *") {
		t.Fatalf("upsert lost content: %q", got)
	}
	entries := parseCronBlocks(got)
	if len(entries) != 1 || entries[0].Name != "daily-report" || entries[0].Schedule != "0 9 * * *" {
		t.Fatalf("parse blocks: %+v", entries)
	}
	// cron 中的 % 必须转义
	escaped := upsertCronBlock("", "pct", "0 1 * * *", "echo 100%")
	if !strings.Contains(escaped, "100\\%") {
		t.Fatalf("percent not escaped: %q", escaped)
	}
	// 重复注册应覆盖而不是追加
	got2 := upsertCronBlock(got, "daily-report", "30 8 * * *", "/bin/mizar -taskbook '/b.md'")
	if strings.Count(got2, "mizar-task:daily-report >>>") != 1 || !strings.Contains(got2, "30 8 * * *") {
		t.Fatalf("upsert duplicated: %q", got2)
	}
	removed, changed := removeCronBlock(got2, "daily-report")
	if !changed || strings.Contains(removed, "daily-report") || !strings.Contains(removed, "backup") {
		t.Fatalf("remove failed: %q", removed)
	}
	if _, changed := removeCronBlock(removed, "daily-report"); changed {
		t.Fatal("remove of absent block must not report change")
	}
}

func TestRunStore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	r, err := BeginRun("demo", "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != StatusRunning {
		t.Fatalf("status: %s", r.Status)
	}
	trace := []TraceItem{{Tool: "bash", Args: "ls", Result: "ok"}}
	if err := FinishRun(r, "done", trace, nil); err != nil {
		t.Fatal(err)
	}
	runs, err := ListRuns("demo", 10)
	if err != nil || len(runs) != 1 {
		t.Fatalf("list: %v %d", err, len(runs))
	}
	if runs[0].Status != StatusOK || runs[0].Reply != "done" || runs[0].SessionID != "sess-1" {
		t.Fatalf("run: %+v", runs[0])
	}
	if runs[0].FinishedAt.Before(runs[0].StartedAt) {
		t.Fatal("bad timestamps")
	}
	// 文件应当落盘
	files, _ := filepath.Glob(filepath.Join(home, ".mizar", "taskruns", "demo", "*.json"))
	if len(files) != 1 {
		t.Fatalf("files: %v", files)
	}
	if _, err := os.Stat(filepath.Join(home, ".mizar", "taskruns", "demo", "missing.json")); !os.IsNotExist(err) {
		t.Fatal("unexpected file")
	}
	_ = time.Now
}

func TestRenderOverview(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	tb := &TaskBook{Name: "x", Spec: Spec{Kind: "daily", Hour: 9}, Enabled: true}
	out := RenderOverview([]*TaskBook{tb}, map[string]bool{"x": true})
	if !strings.Contains(out, "已注册") || !strings.Contains(out, "每天 09:00") {
		t.Fatalf("overview: %s", out)
	}
}

// notify / notify_config 是任务书「跑完推飞书」的两个字段。
func TestParseTaskBookNotify(t *testing.T) {
	body := "---\nschedule: daily 09:00\nnotify: oc_abc123\nnotify_config: ~/other/.mizar/gateway.json\n---\n做点事\n"
	tb, err := ParseTaskBook("/tmp/n.md", []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if tb.Notify != "oc_abc123" {
		t.Fatalf("notify 应解析出来: %q", tb.Notify)
	}
	if tb.NotifyConfig == "" || strings.HasPrefix(tb.NotifyConfig, "~") {
		t.Fatalf("notify_config 应展开 ~: %q", tb.NotifyConfig)
	}
}

func TestParseTaskBookNotifyOptional(t *testing.T) {
	tb, err := ParseTaskBook("/tmp/n.md", []byte("---\nschedule: daily 09:00\n---\nx\n"))
	if err != nil {
		t.Fatal(err)
	}
	if tb.Notify != "" || tb.NotifyConfig != "" {
		t.Fatalf("不写 notify 时应为空: %+v", tb)
	}
}

// 脚本模式：script: 字段解析 + prompt 可省略（对齐 Hermes cron 的 no_agent）。
func TestParseTaskBookScriptMode(t *testing.T) {
	body := "---\nschedule: daily 03:00\nscript: hardware_check.sh\ntimeout: 120\nnotify: oc_x\n---\n"
	tb, err := ParseTaskBook("/tmp/hw.md", []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if tb.Script != "hardware_check.sh" {
		t.Fatalf("script 应解析出来: %q", tb.Script)
	}
	if tb.Timeout != 120 {
		t.Fatalf("timeout 应解析出来: %d", tb.Timeout)
	}
	if tb.Prompt != "" {
		t.Fatalf("脚本模式正文可以为空: %q", tb.Prompt)
	}
}

func TestParseTaskBookScriptAndPromptBothAllowed(t *testing.T) {
	// 同时写 script 与正文：脚本模式优先（有 script 就跑脚本）
	body := "---\nschedule: daily 03:00\nscript: x.sh\n---\n正文\n"
	tb, err := ParseTaskBook("/tmp/x.md", []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if tb.Script != "x.sh" || tb.Prompt != "正文" {
		t.Fatalf("两者都应保留: %+v", tb)
	}
}

func TestParseTaskBookNeedsPromptOrScript(t *testing.T) {
	_, err := ParseTaskBook("/tmp/y.md", []byte("---\nschedule: daily 03:00\n---\n"))
	if err == nil {
		t.Fatal("既没正文也没 script 应报错")
	}
}

// 脚本模式的执行语义：stdout 非空=要推的消息；空 stdout=静默；非 0 退出=报错文案。
func TestRunScriptOutputSemantics(t *testing.T) {
	dir := t.TempDir()
	mk := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// 1) 成功且有输出
	okPath := mk("ok.sh", "#!/bin/bash\necho 一切正常\n")
	tb := &TaskBook{Name: "t1", Script: okPath, Path: filepath.Join(dir, "t1.md")}
	res := RunScript(tb)
	if !res.OK() {
		t.Fatalf("应成功: %+v", res)
	}
	if got := res.Output(); got != "一切正常" {
		t.Fatalf("Output 应为 stdout: %q", got)
	}
	// 2) 成功但静默
	quiet := mk("quiet.sh", "#!/bin/bash\nexit 0\n")
	tb2 := &TaskBook{Name: "t2", Script: quiet, Path: filepath.Join(dir, "t2.md")}
	if got := RunScript(tb2).Output(); got != "" {
		t.Fatalf("空 stdout 应静默: %q", got)
	}
	// 3) 失败
	bad := mk("bad.sh", "#!/bin/bash\necho oops >&2\nexit 3\n")
	tb3 := &TaskBook{Name: "t3", Script: bad, Path: filepath.Join(dir, "t3.md")}
	r3 := RunScript(tb3)
	if r3.OK() {
		t.Fatal("非 0 退出应判失败")
	}
	out := r3.Output()
	if !strings.Contains(out, "code 3") || !strings.Contains(out, "oops") {
		t.Fatalf("失败输出应含退出码与 stderr: %q", out)
	}
}

// 裸文件名会先在 <配置根>/scripts/ 下找（mizar 侧惯例）。
func TestResolveScriptPathByBareName(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MIZAR_PROFILE", "")
	scriptsDir := filepath.Join(home, ".mizar", "scripts")
	if err := os.MkdirAll(scriptsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scriptsDir, "hello.sh"), []byte("#!/bin/bash\necho hi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := ResolveScriptPath(&TaskBook{Name: "t", Script: "hello.sh", Path: "/tmp/t.md"})
	if err != nil {
		t.Fatalf("应能在 scripts/ 下找到: %v", err)
	}
	if filepath.Base(p) != "hello.sh" {
		t.Fatalf("解析结果不对: %q", p)
	}
}

// profile 下注册的任务书：cron 行必须带 MIZAR_PROFILE=<name>，否则 cron 拉起的
// mizar 会用默认 ~/.mizar 的凭据/模型。
func TestCommandForCarriesProfile(t *testing.T) {
	t.Setenv("MIZAR_PROFILE", "")
	profile.SetName("dev")
	defer profile.SetName("")
	tb := &TaskBook{Name: "t", Path: "/tmp/t.md"}
	cmd := CommandPreview(tb, "/usr/local/bin/mizar")
	if !strings.Contains(cmd, "MIZAR_PROFILE='dev'") {
		t.Fatalf("cron 行应带 MIZAR_PROFILE: %s", cmd)
	}
	if !strings.Contains(cmd, "-taskbook") {
		t.Fatalf("cron 行应含 -taskbook: %s", cmd)
	}
	// 默认 profile 下不该出现 MIZAR_PROFILE
	profile.SetName("")
	if cmd2 := CommandPreview(tb, "/usr/local/bin/mizar"); strings.Contains(cmd2, "MIZAR_PROFILE") {
		t.Fatalf("默认 profile 不该带 MIZAR_PROFILE: %s", cmd2)
	}
}

// 启用/禁用：改 frontmatter 的 enabled 行（已有则替换、没有则插入），且不破坏正文。
func TestSetEnabledWritesFrontmatter(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "t1.md")
	body := "---\nname: t1\nschedule: daily 09:00\n---\n正文内容\n"
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	tb, err := LoadTaskBook(p)
	if err != nil {
		t.Fatal(err)
	}
	if !tb.Enabled {
		t.Fatal("默认应启用")
	}
	// 禁用：应插入 enabled: false，且正文不变
	if err := SetEnabled(tb, false, ""); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(p)
	if !strings.Contains(string(raw), "enabled: false") || !strings.Contains(string(raw), "正文内容") {
		t.Fatalf("禁用后文件不对: %s", raw)
	}
	if tb.Enabled {
		t.Fatal("内存态应同步为禁用")
	}
	// 再启用：应替换那一行而不是再插一行
	if err := SetEnabled(tb, true, ""); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(p)
	if strings.Count(string(raw), "enabled:") != 1 {
		t.Fatalf("enabled 行应只有一条: %s", raw)
	}
	if !strings.Contains(string(raw), "enabled: true") {
		t.Fatalf("应写成 enabled: true: %s", raw)
	}
}

// 没有 frontmatter 的任务书不能被「设 enabled」静默改坏。
func TestSetEnabledNeedsFrontmatter(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bad.md")
	if err := os.WriteFile(p, []byte("没有 frontmatter\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeEnabled(p, false); err == nil {
		t.Fatal("没有 frontmatter 应报错")
	}
}

// fallback_script：AI 模式任务书的兜底脚本字段（AI 挂了时改跑它）。
func TestParseTaskBookFallbackScript(t *testing.T) {
	body := "---\nschedule: daily 09:00\nfallback_script: fb.sh\n---\n让 AI 干活\n"
	tb, err := ParseTaskBook("/tmp/f.md", []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if tb.FallbackScript != "fb.sh" {
		t.Fatalf("fallback_script 应解析出来: %q", tb.FallbackScript)
	}
	if tb.Prompt != "让 AI 干活" {
		t.Fatalf("正文应保留: %q", tb.Prompt)
	}
	// 别名也认
	for _, k := range []string{"fallback-script", "script_fallback", "script-fallback"} {
		body := "---\nschedule: daily 09:00\n" + k + ": x.sh\n---\np\n"
		tb, err := ParseTaskBook("/tmp/f2.md", []byte(body))
		if err != nil {
			t.Fatal(err)
		}
		if tb.FallbackScript != "x.sh" {
			t.Errorf("别名 %s 未生效: %q", k, tb.FallbackScript)
		}
	}
}
