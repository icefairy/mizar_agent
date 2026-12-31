package gateway

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// 网关自带的轻量斜杠命令。
//
// 为什么不调用 agent.Commands 注册表：那套命令的语义是「TUI/Web 里的本地指令」，
// 输出去处是终端；而且其中不少（/reload、/permission、/model）在 IM 场景里
// 需要更高的信任级别。网关只暴露与「聊天里用 Agent」直接相关的几个，
// 行为可预测、也不依赖上游命令的措辞变化。

// reply 一条命令的执行结果。
type cmdReply struct {
	Text string
	// Abort 要求中止该会话正在跑的循环（/stop）。
	Abort bool
	// Reset 要求清空该会话的上下文（/new）。
	Reset bool
	// Handled 为 false 表示这不是命令，按普通消息走 Agent。
	Handled bool
}

// runCommand 解析并执行斜杠命令。非命令返回 Handled=false。
func (g *Gateway) runCommand(s *chatSession, text string) cmdReply {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return cmdReply{}
	}
	name := strings.ToLower(strings.TrimPrefix(fields[0], "/"))
	args := ""
	if len(fields) > 1 {
		args = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), fields[0]))
	}
	switch name {
	case "help", "h":
		return cmdReply{Handled: true, Text: g.helpText()}
	case "stop", "abort", "中断", "停止":
		return cmdReply{Handled: true, Abort: true, Text: "已请求停止本会话正在跑的任务。"}
	case "new", "reset", "新会话", "清空":
		// /new 与 /reset 在网关里同义：清上下文但保留会话 id（/id 打印的还能用）。
		return cmdReply{Handled: true, Reset: true, Text: "已清空本会话上下文，下一条消息重新开始。"}
	case "status", "state":
		return cmdReply{Handled: true, Text: g.statusText(s)}
	case "id", "chatid", "群":
		return cmdReply{Handled: true, Text: g.idText(s)}
	case "queue", "排队":
		return g.cmdQueue(s, args)
	case "cd", "切换目录", "工作目录":
		return g.cmdCd(s, args)
	case "compact", "压缩":
		return g.cmdCompact(s, args)
	case "reply", "stream", "mode", "回复模式":
		return g.cmdReplyMode(args)
	case "toolnotice", "工具摘要":
		return g.cmdToolNotice(args)
	case "send", "发文件", "发送文件":
		return g.cmdSendFile(s, args)
	case "restart", "重启":
		return g.cmdRestart(s, args)
	}
	// 其余命令转交 CLI 注册表（/model /think /permission /skills /tasks /memory …），
	// 未注册的返回 Handled=false → 当普通消息交给 Agent（保住 "/data/xxx 看一下"）。
	return g.runCLICommand(s, name, text)
}

func (g *Gateway) helpText() string {
	var b strings.Builder
	b.WriteString("可用指令：\n" +
		"/status — 看当前状态（平台、模型、是否在跑）\n" +
		"/stop — 停止正在跑的任务（丢弃排队）\n" +
		"/new — 清空本会话上下文，重新开始\n" +
		"/queue <消息> — 排队，不打断当前任务（直接发消息=实时纠正）\n" +
		"/cd <路径> — 切换工作目录（/cd 查看当前；同步状态栏、bash 与项目技能沉淀）\n" +
		"/compact — 手动压缩上下文（可带摘要指引）\n" +
		"/reply — 看/切换回复模式（stream 流式编辑实时看进展 / whole 整段一次发）\n" +
		"/toolnotice — 看/切换工具调用摘要（on 每次工具调用发一行 🔧 摘要 / off 不发）\n" +
		"/send <路径> — 把服务器上的文件/图片发到这个聊天\n" +
		"/restart — 重启网关（让原地更新过的二进制生效；/restart force 强制中断任务）\n" +
		"/id — 看会话 id（回 CLI 用 mizar -session <id> 续接）与 chat id\n" +
		"/help — 本帮助")
	if cmds := g.cliCommandList(); len(cmds) > 0 {
		b.WriteString("\n\n与 CLI 同名的命令（直接可用）：\n")
		for _, c := range cmds {
			desc := c.Description
			if i := strings.IndexByte(desc, '\n'); i > 0 {
				desc = desc[:i]
			}
			if len([]rune(desc)) > 60 {
				desc = string([]rune(desc)[:60]) + "…"
			}
			fmt.Fprintf(&b, "  /%-12s %s\n", c.Name, desc)
		}
	}
	b.WriteString("\n\n任务跑着的时候直接发新消息 = 实时纠正（steer），当前这一步做完就会生效。")
	return b.String()
}

// cmdReplyMode 切换回复模式：stream（流式编辑同一条消息，实时看到进展）/
// whole（攒完整段一次性发）。立即对所有会话生效，并写回 gateway.json。
func (g *Gateway) cmdReplyMode(args string) cmdReply {
	arg := strings.ToLower(strings.TrimSpace(args))
	cur := g.replyMode()
	usage := "用法：/reply — 看当前模式；/reply stream（或 on）→ 流式编辑；/reply whole（或 off）→ 整段一次发"
	if arg == "" {
		return cmdReply{Handled: true, Text: "回复模式：" + replyModeLabel(cur) + "\n" + usage}
	}
	var mode string
	switch arg {
	case "stream", "on", "1", "true", "实时", "流式":
		mode = "stream"
	case "whole", "off", "0", "false", "final", "整段", "整段回复":
		mode = "whole"
	default:
		return cmdReply{Handled: true, Text: "不认识的参数「" + arg + "」。\n" + usage}
	}
	if mode == cur {
		return cmdReply{Handled: true, Text: "已经是" + replyModeLabel(mode) + "了。"}
	}
	if err := g.setReplyMode(mode); err != nil {
		return cmdReply{Handled: true, Text: "已切换为" + replyModeLabel(mode) + "（本次生效），但写回 gateway.json 失败：" +
			err.Error() + "\n重启网关后会回到原来的模式。"}
	}
	return cmdReply{Handled: true, Text: "已切换为" + replyModeLabel(mode) + "（下一轮起生效，已写入 gateway.json）。"}
}

// cmdToolNotice 开关「工具调用摘要」：每次工具调用发一条单行消息
// （🔧 bash · 参数摘录；失败时 ✗ 带错误摘要）。默认开。
func (g *Gateway) cmdToolNotice(args string) cmdReply {
	arg := strings.ToLower(strings.TrimSpace(args))
	cur := g.toolNotice()
	usage := "用法：/toolnotice — 看当前状态；/toolnotice on（发工具调用摘要）；/toolnotice off（不发）"
	if arg == "" {
		state := "开（每次工具调用发一行 🔧 摘要）"
		if !cur {
			state = "关"
		}
		return cmdReply{Handled: true, Text: "工具调用摘要：" + state + "\n" + usage}
	}
	var on bool
	switch arg {
	case "on", "1", "true", "yes", "开", "开启", "打开":
		on = true
	case "off", "0", "false", "no", "关", "关闭":
		on = false
	default:
		return cmdReply{Handled: true, Text: "不认识的参数「" + arg + "」。\n" + usage}
	}
	if on == cur {
		return cmdReply{Handled: true, Text: "工具调用摘要已经是" + map[bool]string{true: "开", false: "关"}[on] + "了。"}
	}
	if err := g.setToolNotice(on); err != nil {
		return cmdReply{Handled: true, Text: "已切换（本次生效），但写回 gateway.json 失败：" + err.Error() +
			"\n重启网关后会回到原来的设置。"}
	}
	return cmdReply{Handled: true, Text: "工具调用摘要已" + map[bool]string{true: "开启", false: "关闭"}[on] + "（下一轮起生效，已写入 gateway.json）。"}
}

// cmdSendFile /send <本地路径>：把服务器上的文件/图片发到当前聊天。
//
// 发送走 goroutine：事件处理要 3 秒内 ACK，上传/发送是阻塞网络 IO。
func (g *Gateway) cmdSendFile(s *chatSession, args string) cmdReply {
	path := strings.TrimSpace(args)
	if path == "" {
		return cmdReply{Handled: true, Text: "用法：/send <本地文件路径>（把服务器上的文件/图片发到这个聊天，支持 ~/ 开头）"}
	}
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, path[2:])
		}
	}
	ad := g.adapterFor(s.platform())
	fs, ok := ad.(FileSender)
	if ad == nil || !ok {
		return cmdReply{Handled: true, Text: "当前平台不支持发文件。"}
	}
	chat, platform := s.chatID, s.platform()
	go func() {
		if err := fs.SendFile(chat, path); err != nil {
			g.logf("/send 失败（%s）: %v", path, err)
			g.sendText(platform, chat, "", "发文件失败："+err.Error())
		}
	}()
	return cmdReply{Handled: true, Text: "正在发送文件：" + path}
}

func replyModeLabel(mode string) string {
	if mode == "whole" {
		return "整段回复（跑完一次性发，不刷中间态）"
	}
	return "流式编辑（边生成边编辑同一条消息，实时看到进展）"
}

func (g *Gateway) statusText(s *chatSession) string {
	busy := g.busyCount() > 0
	_ = busy
	ver := g.version
	if ver == "" {
		ver = "(开发版)"
	}
	state := "空闲"
	if busy {
		state = "正在跑任务（直接发消息即可纠正，/stop 停止）"
	}
	model := "未知"
	if g.template != nil {
		model = g.template.Model()
	}
	return fmt.Sprintf("Mizar %s · 渠道 %s · 模型 %s\n本会话：%s · 运行中会话 %d · 并发上限 %d\n回复模式：%s（/reply 切换）",
		ver, s.in.Platform, model, state, g.busyCount(), g.cfg.maxConcurrent(), g.replyMode())
}

// idText 打印会话 id 与 chat id：前者用于回 CLI 续接，后者用于配置
// 主动推送目标（FEISHU_HOME_CHANNEL）。这是「在 IM 里配好、回服务器用」的桥。
func (g *Gateway) idText(s *chatSession) string {
	var b strings.Builder
	fmt.Fprintf(&b, "会话 id：%s\n（服务器上续接：mizar -session %s）", s.convID, s.convID)
	fmt.Fprintf(&b, "\nchat id：%s（主动推送用，填到 gateway.json 的 feishu.home_channel 或 FEISHU_HOME_CHANNEL）", s.chatID)
	if s.in.ChatName != "" {
		fmt.Fprintf(&b, "\n会话名：%s", s.in.ChatName)
	}
	fmt.Fprintf(&b, "\n你的 user id：%s（填 access.allowed_users）", s.in.UserID)
	return b.String()
}

// ============================================================================
// ask_user_question 的 IM 通路
// ============================================================================

// formatAskJSON 把 ask_user_question 的 questions JSON 渲染成可读文本：题号数字、选项字母。
// 解析失败时原样返回，至少不丢信息。
func formatAskJSON(raw string) string {
	qs, err := parseQuestionsForIM(raw)
	if err != nil || len(qs) == 0 {
		return "Agent 需要你补充信息：\n" + raw
	}
	var b strings.Builder
	b.WriteString("Agent 需要你补充信息：\n")
	for i, q := range qs {
		// 题号用数字【问题N】，选项用字母 A./B.——两套体系天然不同，
		// 用户一眼就能分清「问题2」是第二题、「B」是某题的第二个选项。
		fmt.Fprintf(&b, "\n【问题%d】%s\n", i+1, q.Question)
		for j, o := range q.Options {
			mark := optionMark(j)
			if o.Description != "" {
				fmt.Fprintf(&b, "  %s. %s — %s\n", mark, o.Label, o.Description)
			} else {
				fmt.Fprintf(&b, "  %s. %s\n", mark, o.Label)
			}
		}
	}
	b.WriteString("\n回复「问题号=选项字母」即可（如 问题1=B, 问题2=A；单题可直接回选项字母 B；也可直接输入文字答复）。")
	return b.String()
}

// askQuestion 一个待答问题（与 builtins.Question 同形，不能 import 那个包：
// gateway 只依赖 agent/session，避免把 builtins 的工具注册表拖进来）。
type askQuestion struct {
	ID       string `json:"id"`
	Question string `json:"question"`
	Header   string `json:"header"`
	Options  []struct {
		Label       string `json:"label"`
		Description string `json:"description"`
	} `json:"options"`
}

// parseQuestionsForIM 解析 AskUser 回调的入参。
//
// 真实形状是**顶层数组**（agent/builtins/permission 三处都是 marshal 一个切片）；
// 这里同时容忍 {"questions":[...]} 包装，免得上游哪天改了形状就渲染不出问题。
func parseQuestionsForIM(raw string) ([]askQuestion, error) {
	var arr []askQuestion
	if err := json.Unmarshal([]byte(raw), &arr); err == nil && len(arr) > 0 {
		return arr, nil
	}
	var wrap struct {
		Questions []askQuestion `json:"questions"`
	}
	if err := json.Unmarshal([]byte(raw), &wrap); err == nil && len(wrap.Questions) > 0 {
		return wrap.Questions, nil
	}
	return nil, fmt.Errorf("无法解析问题 JSON")
}

// parseAnswer 把用户在 IM 里的答复还原成 answers JSON。
//
// 形状必须是 builtins.Answer（{"id","value"}）——ask_user_question 与权限门禁
// 的确认解析器都按 value 取值，写成别的字段名会被当成「没答」而 fail-safe 拒绝。
//
// 兼容四种输入：显式「问题号=选项字母或数字」、位置选项号（字母/数字）、单题纯选项号、自由文本。
// 解析不出序号时按自由文本答复——工具本身能处理非结构化答案。
func parseAnswer(questionsJSON, answer string) string {
	answer = strings.TrimSpace(answer)
	if answer == "" {
		return "[]"
	}
	qs, err := parseQuestionsForIM(questionsJSON)
	if err != nil || len(qs) == 0 {
		return answer
	}
	// 显式题号答复："问题1=B, 问题2=2" —— 题号与选项一一对应，不受输入顺序影响。
	// 渲染里题号是【问题N】、选项是 A./B.，用户照着写就落到这里；旧数字选项也认。
	if pairs := reQuestionOption.FindAllStringSubmatch(answer, -1); len(pairs) > 0 {
		out := make([]map[string]any, 0, len(pairs))
		for _, p := range pairs {
			qi, e1 := strconv.Atoi(p[1])
			oi, ok := parseOptionIndex(p[2])
			if e1 != nil || !ok || qi < 1 || qi > len(qs) {
				continue
			}
			q := qs[qi-1]
			label := ""
			if oi >= 0 && oi < len(q.Options) {
				label = q.Options[oi].Label
			}
			out = append(out, map[string]any{"id": q.ID, "value": label})
		}
		if len(out) > 0 {
			if b, err := json.Marshal(out); err == nil {
				return string(b)
			}
		}
	}
	// 按位置答复：字母或数字选项号（"B,A" / "1,2" / 单题 "B"）按题序对应
	if refs, err := splitOptionRefs(answer); err == nil && len(refs) > 0 {
		out := make([]map[string]any, 0, len(refs))
		for i, idx := range refs {
			if i >= len(qs) {
				break
			}
			q := qs[i]
			label := ""
			if idx >= 0 && idx < len(q.Options) {
				label = q.Options[idx].Label
			}
			out = append(out, map[string]any{"id": q.ID, "value": label})
		}
		if len(out) > 0 {
			b, err := json.Marshal(out)
			if err == nil {
				return string(b)
			}
		}
	}
	// 自由文本：整体作为每题的答复
	out := make([]map[string]any, 0, len(qs))
	for _, q := range qs {
		out = append(out, map[string]any{"id": q.ID, "value": answer})
	}
	b, err := json.Marshal(out)
	if err != nil {
		return answer
	}
	return string(b)
}

// degradeAnswers 生成「无法提问 / 超时」时的 answers JSON。
//
// 为什么不能直接返回一段说明文本：builtins 会把本回调的结果按 []Answer 解析，
// 解析失败就变成工具错误（模型只看到 ask_user_question: invalid answer format，
// 不知道该改做什么）。把提示写进 value 字段，模型就能在工具结果里读到指令；
// 权限门禁那边按 value 匹配「允许」关键字，这段文本自然落到 fail-safe 拒绝。
func degradeAnswers(questionsJSON, note string) string {
	qs, err := parseQuestionsForIM(questionsJSON)
	if err != nil {
		return "[]"
	}
	out := make([]map[string]any, 0, len(qs))
	for _, q := range qs {
		out = append(out, map[string]any{"id": q.ID, "value": "⚠️ " + note})
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "[]"
	}
	return string(b)
}

// reQuestionOption 匹配「问题1=B」「问题2：1」这类显式题号=选项答复。
// 题号是数字，选项既可是字母（新格式）也可是数字（旧格式兼容）。
var reQuestionOption = regexp.MustCompile(`问题\s*(\d+)\s*[=＝:：]\s*([A-Za-z]|\d+)`)

// optionMark 把 0-based 选项序号转成字母标记：0→A, 1→B, … 25→Z, 26→AA。
func optionMark(j int) string {
	n := j
	s := ""
	for {
		s = string(rune('A'+n%26)) + s
		n = n/26 - 1
		if n < 0 {
			break
		}
	}
	return s
}

// parseOptionIndex 把选项标记解析成 0-based 序号。
// 字母大小写不敏感（A/a→0），数字按 1-based（1→0）以兼容旧格式。
func parseOptionIndex(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	r := []rune(strings.ToUpper(s))
	if len(r) == 1 && r[0] >= 'A' && r[0] <= 'Z' {
		return int(r[0] - 'A'), true
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0, false
	}
	return n - 1, true
}

// splitOptionRefs 把 "B,A" / "1,2" / "B 2" 解析成 0-based 选项序号序列；
// 任一项认不出就返回 error，调用方据此落到自由文本分支。
func splitOptionRefs(s string) ([]int, error) {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == '，' || r == ' ' || r == '、' || r == '/' || r == ';' || r == '；'
	})
	if len(parts) == 0 {
		return nil, fmt.Errorf("empty")
	}
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		idx, ok := parseOptionIndex(p)
		if !ok {
			return nil, fmt.Errorf("invalid option ref: %q", p)
		}
		out = append(out, idx)
	}
	return out, nil
}

// ============================================================================
// 会话状态持久化（session id ←→ 会话 key 的映射）
// ============================================================================

// sessionIndex 会话索引：把「平台会话 key」映射到「mizar 会话 id」。
//
// 为什么需要：会话 id 必须对每个「聊天里的连续对话」稳定，否则每轮都换个
// id，历史就散了；而 key 里含平台 id，直接当文件名既不美观也可能超长。
// 索引落盘 ~/.mizar/gateway-sessions.json，重启后沿用同一 id，
// CLI 侧也能用同一 id 续接。
type sessionIndex struct {
	ByKey  map[string]string `json:"by_key"`
	ByName map[string]string `json:"by_name,omitempty"` // 显示名 → 会话 id（/id 反查用）
}

func newSessionIndex() *sessionIndex {
	return &sessionIndex{ByKey: map[string]string{}, ByName: map[string]string{}}
}

// idFor 取（或生成）该 key 的会话 id。gen 用于生成新 id（注入以便测试）。
func (ix *sessionIndex) idFor(key string, gen func() string) string {
	if id, ok := ix.ByKey[key]; ok && id != "" {
		return id
	}
	id := gen()
	ix.ByKey[key] = id
	return id
}

// sortedKeys 按会话 id 排序输出 key（诊断/测试断言用，保证输出稳定）。
func (ix *sessionIndex) sortedKeys() []string {
	out := make([]string, 0, len(ix.ByKey))
	for k := range ix.ByKey {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
