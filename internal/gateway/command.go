package gateway

import (
	"encoding/json"
	"fmt"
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
	case "compact", "压缩":
		return g.cmdCompact(s, args)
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
		"/compact — 手动压缩上下文（可带摘要指引）\n" +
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
	return fmt.Sprintf("Mizar %s · 渠道 %s · 模型 %s\n本会话：%s · 运行中会话 %d · 并发上限 %d",
		ver, s.in.Platform, model, state, g.busyCount(), g.cfg.maxConcurrent())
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

// formatAskJSON 把 ask_user_question 的 questions JSON 渲染成可读文本 + 编号选项。
// 解析失败时原样返回，至少不丢信息。
func formatAskJSON(raw string) string {
	qs, err := parseQuestionsForIM(raw)
	if err != nil || len(qs) == 0 {
		return "Agent 需要你补充信息：\n" + raw
	}
	var b strings.Builder
	b.WriteString("Agent 需要你补充信息：\n")
	for i, q := range qs {
		// 题号用【问题N】、选项号用「N.」——两套标记必须不同，否则用户分不清
		// 「1)」指的是题目还是选项。单题时题头仍可用【问题1】明确指代。
		fmt.Fprintf(&b, "\n【问题%d】%s\n", i+1, q.Question)
		for j, o := range q.Options {
			if o.Description != "" {
				fmt.Fprintf(&b, "  %d. %s — %s\n", j+1, o.Label, o.Description)
			} else {
				fmt.Fprintf(&b, "  %d. %s\n", j+1, o.Label)
			}
		}
	}
	b.WriteString("\n回复「问题号=选项号」即可（如 问题1=2, 问题2=1；单题可直接回选项号 1；也可直接输入文字答复）。")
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
// 兼容四种输入：显式「问题号=选项号」、「1,3」按题序、单题纯选项号、自由文本。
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
	// 显式题号答复："问题1=2, 问题2=1" —— 题号与选项号一一对应，不受输入顺序影响。
	// 渲染里题号是【问题N】、选项号是「N.」，用户照着写就落到这里。
	if pairs := reQuestionOption.FindAllStringSubmatch(answer, -1); len(pairs) > 0 {
		out := make([]map[string]any, 0, len(pairs))
		for _, p := range pairs {
			qi, e1 := strconv.Atoi(p[1])
			oi, e2 := strconv.Atoi(p[2])
			if e1 != nil || e2 != nil || qi < 1 || qi > len(qs) {
				continue
			}
			q := qs[qi-1]
			label := ""
			if oi >= 1 && oi <= len(q.Options) {
				label = q.Options[oi-1].Label
			}
			out = append(out, map[string]any{"id": q.ID, "value": label})
		}
		if len(out) > 0 {
			if b, err := json.Marshal(out); err == nil {
				return string(b)
			}
		}
	}
	// 数字答复：按题序取选项 label（单题直接回选项号，或 "1,2" 按位置对应）
	if nums, err := splitNums(answer); err == nil && len(nums) > 0 {
		out := make([]map[string]any, 0, len(nums))
		for i, n := range nums {
			if i >= len(qs) {
				break
			}
			q := qs[i]
			label := ""
			if n >= 1 && n <= len(q.Options) {
				label = q.Options[n-1].Label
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

// reQuestionOption 匹配「问题1=2」「问题2：1」这类显式题号=选项号答复。
// 渲染里题号用【问题N】、选项号用「N.」，用户照着写就是这种形式。
var reQuestionOption = regexp.MustCompile(`问题\s*(\d+)\s*[=＝:：]\s*(\d+)`)

// splitNums 尝试把 "1,2" / "1 2" 解析成题号序列；含非数字则返回 error。
func splitNums(s string) ([]int, error) {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == '，' || r == ' ' || r == '、' || r == '/'
	})
	if len(parts) == 0 {
		return nil, fmt.Errorf("empty")
	}
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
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
