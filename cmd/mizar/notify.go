package main

// 任务书跑完把结果推到飞书（任务书 frontmatter 的 notify）。
//
// 设计取舍（与 go 端其它模块一致，尽量少动）：
//   - 不依赖常驻的 `mizar -gateway`：任务书由 cron 拉起，是短命进程。
//     发消息只要 app_id/app_secret，直接调飞书开放平台（gateway.Sender）即可。
//   - 多实例定位：用哪份 gateway.json 就发哪个机器人的消息
//     （notify_config 可指定别的 HOME 下的 gateway.json），chat_id 决定会话。
//     在飞书里给机器人发 /id 能查到当前会话的 chat_id。
//   - 所有推送都带「任务 **<名称>**」抬头，且长文分块的每一块都带，
//     免得飞书里刷到一段回复却不知道是哪个定时任务发的。
//   - 推送失败不影响任务本身的退出码：只记日志，任务记录仍在 ~/.mizar/taskruns/。

import (
	"log"
	"strings"

	"mizar/internal/gateway"
	"mizar/internal/systask"
)

// taskTag 任务书通知的统一抬头（每块消息都带，一眼能认出是哪个任务）。
func taskTag(tb *systask.TaskBook) string {
	name := "未命名任务"
	if tb != nil && strings.TrimSpace(tb.Name) != "" {
		name = strings.TrimSpace(tb.Name)
	}
	return "任务 **" + name + "**"
}

// notifyTaskbook 按任务书的 notify 配置推送本轮结果。tb 为空或未配 notify 时什么都不做。
// gwCfgFlag 是命令行 -gw-config 的值（空=用任务书的 notify_config 或默认路径）。
func notifyTaskbook(tb *systask.TaskBook, reply string, runErr error, gwCfgFlag string) {
	s := newTaskSender(tb, gwCfgFlag)
	if s == nil {
		return
	}
	var text string
	switch {
	case runErr != nil:
		text = "⚠️ 执行失败\n\n" + runErr.Error()
	case strings.TrimSpace(reply) == "":
		text = "✅ 已跑完（无输出）"
	default:
		text = strings.TrimSpace(reply)
	}
	sendTaskNotice(s, tb, text)
}

// notifyTaskbookRaw 推送一段现成文本（脚本模式用）。
//
// 与 notifyTaskbook 的区别：空文本=静默（不推送），也不加「已跑完」之类的包装
// ——脚本的 stdout 就是要发给用户的消息原文；但仍会在每一块前加任务名抬头。
func notifyTaskbookRaw(tb *systask.TaskBook, text string, failed bool, gwCfgFlag string) {
	if strings.TrimSpace(text) == "" && !failed {
		return // 静默：脚本没话说
	}
	s := newTaskSender(tb, gwCfgFlag)
	if s == nil {
		return
	}
	body := strings.TrimSpace(text)
	if body == "" {
		body = "⚠️ 执行失败（无输出）"
	}
	sendTaskNotice(s, tb, body)
}

// newTaskSender 解析发送配置并定位会话；失败只记日志并返回 nil。
func newTaskSender(tb *systask.TaskBook, gwCfgFlag string) *gateway.Sender {
	if tb == nil || strings.TrimSpace(tb.Notify) == "" {
		return nil
	}
	cfgPath := strings.TrimSpace(tb.NotifyConfig)
	if cfgPath == "" {
		cfgPath = strings.TrimSpace(gwCfgFlag)
	}
	s, err := gateway.NewSender(cfgPath)
	if err != nil {
		log.Printf("⚠ 任务 %s 推送失败（配置问题）: %v", tb.Name, err)
		return nil
	}
	chat := strings.TrimSpace(tb.Notify)
	if isHomeAlias(chat) {
		chat = s.HomeChannel()
	}
	if chat == "" {
		log.Printf("⚠ 任务 %s 未推送：notify 没说发到哪，且 gateway.json 没配 feishu.home_channel", tb.Name)
		return nil
	}
	s.SetChat(chat)
	s.SetHeader(taskTag(tb)) // 每块（含长文分块）都带任务名抬头
	return s
}

func sendTaskNotice(s *gateway.Sender, tb *systask.TaskBook, text string) {
	if err := s.Send("", text); err != nil {
		log.Printf("⚠ 任务 %s 推送失败: %v", tb.Name, err)
		return
	}
	log.Printf("已推送到 %s（任务 %s）", s.Chat(), tb.Name)
}

// isHomeAlias 任务书里把「发到默认渠道」写成这几个词时，取 feishu.home_channel。
func isHomeAlias(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "home", "default", "home_channel", "home-channel":
		return true
	}
	return false
}
