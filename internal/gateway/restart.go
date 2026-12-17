package gateway

// /restart —— 重启网关进程本身。
//
// 场景：二进制被「原地更新」（覆盖或 mv 新版本到同一路径）后想让新版本生效。
// 网关是常驻进程，改完二进制不重启就还是旧代码。在 IM 里远程一条 /restart
// 就能换版本，不必 SSH 上去敲 supervisorctl / systemctl。
//
// 不固定实现方式：**第一次执行时探测当前进程是谁拉起的**，按结果决定重启手法，
// 并把探测结论写成技能（~/.mizar/skills/gateway-restart/SKILL.md），下次照做：
//
//	SUPERVISOR_ENABLED=1 / SUPERVISOR_PROCESS_NAME → supervisorctl restart <name>
//	INVOCATION_ID 或 cgroup 含 .service      → systemctl restart <unit>
//	都没有（裸进程 / 手动启动）               → syscall.Exec 原地换映像
//
// 为什么「先发消息再重启」：进程一重启，还没投递的消息就随内存消失了。
// 所以这里走同步投递（g.deliver），不用 sendText 的异步队列。

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// restartPlan 重启方案（探测结果）。
type restartPlan struct {
	Kind string // supervisor | systemd | exec
	Name string // supervisor 程序名 / systemd unit 名
	Cmd  string // 给人看的等价命令
}

// detectRestartPlan 探测「当前进程是谁拉起的」。
//
// env 与 cgroup 都作为参数传入，便于单测（不依赖真实进程环境）。
//
// **顺序很重要：先 supervisor 再 systemd。** 本机实测 dev 网关进程同时有
// `SUPERVISOR_ENABLED=1` 和 `INVOCATION_ID=...`（supervisor 自己是被 systemd
// 拉起的，环境变量一路继承下来），先判 systemd 会把它误认成 systemd 服务、
// 去 `systemctl restart supervisor.service` —— 那就把整台机器的 supervisor
// 和它下面所有程序一起重启了。
func detectRestartPlan(env func(string) string, cgroup string) restartPlan {
	// 1) supervisor：它会给子进程打 SUPERVISOR_* 环境变量
	if env("SUPERVISOR_ENABLED") == "1" || env("SUPERVISOR_PROCESS_NAME") != "" {
		name := strings.TrimSpace(env("SUPERVISOR_PROCESS_NAME"))
		if name == "" {
			name = "mizar"
		}
		return restartPlan{Kind: "supervisor", Name: name, Cmd: "supervisorctl restart " + name}
	}
	// 2) systemd：INVOCATION_ID 是 systemd 注入的；cgroup 里也能看出 unit
	if env("INVOCATION_ID") != "" || strings.Contains(cgroup, ".service") {
		unit := systemdUnitFromCgroup(cgroup)
		if unit == "" {
			unit = "mizar-gateway.service"
		}
		return restartPlan{Kind: "systemd", Name: unit, Cmd: "systemctl restart " + unit}
	}
	// 3) 裸进程：没有守护者，只能自己原地换映像（磁盘上的新二进制即生效）
	exe := ""
	if p, err := os.Executable(); err == nil {
		exe = filepath.Base(p)
	}
	if exe == "" {
		exe = "mizar"
	}
	return restartPlan{Kind: "exec", Name: exe, Cmd: "原地 re-exec（" + exe + "，用磁盘上的新二进制）"}
}

// systemdUnitFromCgroup 从 /proc/self/cgroup 里取 unit 名。
// 形如 "0::/system.slice/mizar-gateway.service" → "mizar-gateway.service"。
func systemdUnitFromCgroup(cgroup string) string {
	for _, line := range strings.Split(cgroup, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// cgroup v2: 0::/path ；v1: N:controller:/path
		i := strings.LastIndex(line, ":/")
		if i < 0 {
			continue
		}
		path := line[i+2:]
		seg := path
		if j := strings.LastIndex(seg, "/"); j >= 0 {
			seg = seg[j+1:]
		}
		if strings.HasSuffix(seg, ".service") {
			return seg
		}
	}
	return ""
}

// readSelfCgroup 读 /proc/self/cgroup（非 Linux 或读不到时返回空串）。
func readSelfCgroup() string {
	b, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return ""
	}
	return string(b)
}

// cmdRestart /restart [force] —— 重启网关。
//
// 同步投递回复（异步队列会随进程退出丢消息），然后延迟执行重启。
func (g *Gateway) cmdRestart(s *chatSession, args string) cmdReply {
	force := strings.Contains(args, "force") || strings.Contains(args, "强制")
	if s.isBusy() && !force {
		return cmdReply{Handled: true, Text: "本会话正在跑任务，等这一轮结束再 /restart（或 /restart force 立即重启，会中断当前任务）"}
	}
	if g.busyCount() > 0 && !force {
		return cmdReply{Handled: true, Text: fmt.Sprintf("还有 %d 个会话在跑任务，等它们结束再 /restart（或 /restart force 强制）", g.busyCount())}
	}
	plan := detectRestartPlan(os.Getenv, readSelfCgroup())
	// 形成技能：把这次探测到的重启方式写下来，下次（以及别的会话/模型）照做即可
	skillPath := g.writeRestartSkill(plan)
	msg := fmt.Sprintf("♻️ 即将重启网关\n探测到启动方式: %s\n将执行: %s\n重启方式已记入技能: %s\n（重启后本会话历史仍在，直接发消息继续）",
		plan.Kind, plan.Cmd, skillPath)
	// 同步投递：sendText 走异步队列，进程退出时那条消息会丢
	g.deliver(s.in.Platform, s.chatID, s.in.ReplyToMessageID, msg)
	go func() {
		// 给投递留一点时间（deliver 是同步 HTTP，正常已发完；这里再兜一下）
		time.Sleep(700 * time.Millisecond)
		fn := g.restartFn
		if fn == nil {
			fn = doRestart
		}
		if err := fn(plan); err != nil {
			g.logf("重启失败（%s）: %v", plan.Kind, err)
			// 重启失败也要让人知道——此时进程还活着，用异步通道发
			g.sendText(s.in.Platform, s.chatID, s.in.ReplyToMessageID,
				fmt.Sprintf("✗ 重启失败: %v\n可手动执行: %s", err, plan.Cmd))
		}
	}()
	return cmdReply{Handled: true}
}

// doRestart 执行重启（按探测到的方案）。
func doRestart(plan restartPlan) error {
	switch plan.Kind {
	case "supervisor":
		return runRestartCommand("supervisorctl", "restart", plan.Name)
	case "systemd":
		return runRestartCommand("systemctl", "restart", plan.Name)
	default:
		// 裸进程：原地换映像；磁盘上的二进制若已被替换，这里立刻生效
		return execSelf()
	}
}

// writeRestartSkill 把「本机网关的重启方式」写成技能文件，返回路径。
//
// 为什么写文件而不是只记在对话里：技能是按目录自动发现的，写下来之后
// 换模型/换会话也读得到；用户要手工重跑也有据可查（命令就写在正文里）。
func (g *Gateway) writeRestartSkill(plan restartPlan) string {
	dir := filepath.Join(configDir(), "skills", "gateway-restart")
	path := filepath.Join(dir, "SKILL.md")
	content := restartSkillText(plan)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		g.logf("写重启技能失败（建目录）: %v", err)
		return path
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		g.logf("写重启技能失败: %v", err)
	}
	return path
}

// restartSkillText 生成技能正文（探测结果固化进去）。
//
// 用占位符 + strings.ReplaceAll 而不是 %s：正文里有 Markdown 代码块（反引号），
// 拼进 raw string 会让 Go 源码里的反引号提前结束字符串（踩过）。
func restartSkillText(plan restartPlan) string {
	tpl := "---\n" +
		"name: gateway-restart\n" +
		"description: Use when 网关（mizar -gateway）需要重启以让新二进制生效、或 /restart 命令执行前需要确认重启方式——记录本机网关的启动方式与重启命令（supervisor / systemd / 裸进程 re-exec）。\n" +
		"---\n\n" +
		"# 网关重启（本机实测结论）\n\n" +
		"**启动方式：@KIND@**\n\n" +
		"重启命令：\n\n" +
		"```bash\n@CMD@\n```\n\n" +
		"- 网关进程是常驻的：**替换二进制后不重启还是旧代码**（Linux 上直接 cp 覆盖会报\n" +
		"  \"Text file busy\"，正确姿势是 `mv` 旧文件走再放新的，或先 stop 再 cp）。\n" +
		"- 在 IM 里也可以直接发 `/restart`（网关自带命令）：它会重新探测启动方式、\n" +
		"  更新本技能、然后执行重启。`/restart force` 可强制中断在跑的任务立即重启。\n" +
		"- 重启后会话历史仍在（按 chat 存 jsonl），直接发消息就能接着聊。\n\n" +
		"> 本文件由 mizar 的 /restart 命令自动写入；启动方式若变了（例如从 supervisor 换成\n" +
		"> systemd），再执行一次 /restart 会刷新它。\n"
	return strings.NewReplacer("@KIND@", plan.Kind, "@CMD@", plan.Cmd).Replace(tpl)
}
