package builtins

// im_send_file：让 Agent 在跑任务时把本机文件/图片发到飞书聊天
// （与 im_send 配对：一个发文本，一个发文件）。
//
// 和 im_send 一样直接读 gateway.json 的凭据调开放平台（内部走 gateway.Sender），
// 不依赖常驻的 mizar -gateway 进程：任务书/定时任务这类短命进程也能发。

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"mizar/internal/gateway"
	"mizar/internal/plugins"
)

// IMSendFileTool 返回 im_send_file 工具。
func IMSendFileTool(defaultConfigPath string) plugins.Tool {
	return plugins.Tool{
		Name: "im_send_file",
		Description: "Send a local file or image to an IM chat through the configured gateway credentials (Feishu). " +
			"Use it when the user asks you to send them a file (report, export, screenshot, image...). " +
			"Args: {path: string, chat_id?: string, config?: string}. " +
			"path 是本机文件的绝对路径（图片会内联展示，其它文件显示为文件卡片，单文件上限 30MB）；" +
			"chat_id 默认用 gateway.json 的 feishu.home_channel（在飞书里给机器人发 /id 可查 chat_id）；" +
			"config 可指定别的 gateway.json 路径换一个机器人。",
		Run: func(args string) (string, error) {
			var p struct {
				Path   string `json:"path"`
				ChatID string `json:"chat_id"`
				Config string `json:"config"`
			}
			if err := json.Unmarshal([]byte(args), &p); err != nil {
				return "", fmt.Errorf("参数解析失败: %w", err)
			}
			path := expandTilde(strings.TrimSpace(p.Path))
			if path == "" {
				return "", fmt.Errorf("path 不能为空")
			}
			if _, err := os.Stat(path); err != nil {
				return "", fmt.Errorf("文件不存在或读不到: %w", err)
			}
			cfgPath := resolveGatewayConfig(p.Config, defaultConfigPath)
			s, err := gateway.NewSender(cfgPath)
			if err != nil {
				return "", err
			}
			chat := strings.TrimSpace(p.ChatID)
			if chat == "" {
				chat = s.HomeChannel()
			}
			if chat == "" {
				return "", fmt.Errorf("没有目标会话：chat_id 与 gateway.json 的 feishu.home_channel 都没给" +
					"（在飞书里给机器人发 /id 可以查 chat_id）")
			}
			if err := s.SendFile(chat, path); err != nil {
				return "", err
			}
			return fmt.Sprintf("已发送文件 %s 到 %s", path, chat), nil
		},
	}
}
