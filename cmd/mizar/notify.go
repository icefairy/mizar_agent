package main

// 任务书跑完把结果推到飞书（任务书 frontmatter 的 notify）。
//
// 设计取舍（与 go 端其它模块一致，尽量少动）：
//   - 不依赖常驻的 `mizar -gateway`：任务书由 cron 拉起，是短命进程。
//     发消息只要 app_id/app_secret，直接调飞书开放平台（gateway.Sender）即可。
//   - 多实例定位：用哪份 gateway.json 就发哪个机器人的消息
//     （notify_config 可指定别的 HOME 下的 gateway.json），chat_id 决定会话。
//     在飞书里给机器人发 /id 能查到当前会话的 chat_id。
//   - 推送失败不影响任务本身的退出码：只记日志，任务记录仍在 ~/.mizar/taskruns/。

import (
	"fmt"
	"log"
	"strings"

	"mizar/internal/gateway"
	"mizar/internal/systask"
)

// notifyTaskbook 按任务书的 notify 配置推送本轮结果。tb 为空或未配 notify 时什么都不做。
// gwCfgFlag 是命令行 -gw-config 的值（空=用任务书的 notify_config 或默认路径）。
func notifyTaskbook(tb *systask.TaskBook, reply string, runErr error, gwCfgFlag string) {
	if tb == nil || strings.TrimSpace(tb.Notify) == "" {
		return
	}
	cfgPath := strings.TrimSpace(tb.NotifyConfig)
	if cfgPath == "" {
		cfgPath = strings.TrimSpace(gwCfgFlag)
	}
	s, err := gateway.NewSender(cfgPath)
	if err != nil {
		log.Printf("⚠ 任务 %s 推送失败（配置问题）: %v", tb.Name, err)
		return
	}
	chat := strings.TrimSpace(tb.Notify)
	if isHomeAlias(chat) {
		chat = s.HomeChannel()
	}
	if chat == "" {
		log.Printf("⚠ 任务 %s 未推送：notify 没说发到哪，且 gateway.json 没配 feishu.home_channel", tb.Name)
		return
	}
	var text string
	switch {
	case runErr != nil:
		text = "⚠️ 任务 **" + tb.Name + "** 执行失败\n\n" + runErr.Error()
	case strings.TrimSpace(reply) == "":
		text = "✅ 任务 **" + tb.Name + "** 已跑完（无输出）"
	default:
		text = reply
	}
	if err := s.Send(chat, text); err != nil {
		log.Printf("⚠ 任务 %s 推送失败: %v", tb.Name, err)
		return
	}
	log.Printf("已推送到 %s（任务 %s）", chat, tb.Name)
}

// notifyTaskbookRaw 推送一段现成文本（脚本模式用）。
//
// 与 notifyTaskbook 的区别：空文本=静默（不推送），也不加「已跑完」之类的包装
// ——脚本的 stdout 就是要发给用户的消息原文。
func notifyTaskbookRaw(tb *systask.TaskBook, text string, failed bool, gwCfgFlag string) {
	if tb == nil || strings.TrimSpace(tb.Notify) == "" {
		return
	}
	if strings.TrimSpace(text) == "" && !failed {
		return // 静默：脚本没话说
	}
	cfgPath := strings.TrimSpace(tb.NotifyConfig)
	if cfgPath == "" {
		cfgPath = strings.TrimSpace(gwCfgFlag)
	}
	s, err := gateway.NewSender(cfgPath)
	if err != nil {
		log.Printf("⚠ 任务 %s 推送失败（配置问题）: %v", tb.Name, err)
		return
	}
	chat := strings.TrimSpace(tb.Notify)
	if isHomeAlias(chat) {
		chat = s.HomeChannel()
	}
	if chat == "" {
		log.Printf("⚠ 任务 %s 未推送：notify 没说发到哪，且 gateway.json 没配 feishu.home_channel", tb.Name)
		return
	}
	body := strings.TrimSpace(text)
	if body == "" {
		body = fmt.Sprintf("⚠️ 任务 **%s** 执行失败（无输出）", tb.Name)
	}
	if err := s.Send(chat, body); err != nil {
		log.Printf("⚠ 任务 %s 推送失败: %v", tb.Name, err)
		return
	}
	log.Printf("已推送到 %s（任务 %s）", chat, tb.Name)
}

// isHomeAlias 任务书里把「发到默认渠道」写成这几个词时，取 feishu.home_channel。
func isHomeAlias(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "home", "default", "home_channel", "home-channel":
		return true
	}
	return false
}
