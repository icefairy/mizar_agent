package builtins

// im_send：让 Agent 在跑任务（尤其是任务书这类无人值守场景）时主动往飞书发消息。
//
// 为什么不做成「调 gateway 的 HTTP 接口」：任务书由 cron 拉起，是短命进程，
// 要求常驻的 `mizar -gateway` 恰好在线上会把通知绑死在它身上。发消息只需要
// app_id/app_secret，直接调飞书开放平台即可（internal/gateway.Sender）。
//
// 多实例怎么选机器人：sender 读的是 gateway.json（默认 ~/.mizar/gateway.json，
// 环境变量 MIZAR_GW_CONFIG 或参数 config 可指定别的文件）。所以「哪个 HOME 的
// gateway.json」= 哪个机器人；chat_id 决定发到哪个会话。

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"mizar/internal/gateway"
	"mizar/internal/plugins"
)

// IMSendTool 返回 im_send 工具。
func IMSendTool(defaultConfigPath string) plugins.Tool {
	return plugins.Tool{
		Name: "im_send",
		Description: "Send a message to an IM chat through the configured gateway credentials (Feishu). " +
			"Use it when a scheduled task or long run should notify a person proactively. " +
			"Args: {text: string, chat_id?: string, config?: string}. " +
			"chat_id 默认用 gateway.json 的 feishu.home_channel（在飞书里给机器人发 /id 可查自己的 chat_id）；" +
			"config 指定别的 gateway.json 路径即可换另一个机器人（多实例场景）。",
		Run: func(args string) (string, error) {
			var p struct {
				Text   string `json:"text"`
				ChatID string `json:"chat_id"`
				Config string `json:"config"`
			}
			if err := json.Unmarshal([]byte(args), &p); err != nil {
				return "", fmt.Errorf("参数解析失败: %w", err)
			}
			if strings.TrimSpace(p.Text) == "" {
				return "", fmt.Errorf("text 不能为空")
			}
			cfgPath := resolveGatewayConfig(p.Config, defaultConfigPath)
			s, err := gateway.NewSender(cfgPath)
			if err != nil {
				return "", err
			}
			chat := p.ChatID
			if chat == "" {
				chat = s.HomeChannel()
			}
			if chat == "" {
				return "", fmt.Errorf("没有目标会话：chat_id 与 gateway.json 的 feishu.home_channel 都没给" +
					"（在飞书里给机器人发 /id 可以查 chat_id）")
			}
			if err := s.Send(chat, p.Text); err != nil {
				return "", err
			}
			return fmt.Sprintf("已发送到 %s（%d 字）", chat, len([]rune(p.Text))), nil
		},
	}
}

// resolveGatewayConfig 决定用哪份 gateway.json：
// 显式参数 > 环境变量 MIZAR_GW_CONFIG > 网关默认路径（~/.mizar/gateway.json）。
func resolveGatewayConfig(arg, def string) string {
	if strings.TrimSpace(arg) != "" {
		return expandTilde(strings.TrimSpace(arg))
	}
	if v := strings.TrimSpace(os.Getenv("MIZAR_GW_CONFIG")); v != "" {
		return expandTilde(v)
	}
	if def != "" {
		return def
	}
	return gateway.Path()
}

// expandTilde 展开 ~/ 前缀（配置路径常写成 ~/xxx）。
func expandTilde(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			if p == "~" {
				return home
			}
			return home + p[1:]
		}
	}
	return p
}
