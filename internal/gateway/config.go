// Package gateway IM 网关：把飞书等第三方 IM 接进 Mizar，让人能在聊天工具里驱动 Agent。
//
// 架构（参照 Hermes gateway 的「适配器 + 会话路由」形态，按 mizar 的零依赖约束精简）：
//
//	平台适配器（feishu 长连接）
//	  ↓ Inbound（平台无关入站消息）
//	Gateway.Handle：去重 → 准入 → 斜杠命令 → 会话路由
//	  ↓ 每个会话一个 worker（同会话串行，不同会话并发）
//	agent.Agent（每个会话一个 Clone，共享 LLM/插件/技能）
//	  ↓ 最终答复
//	Adapter.Send（markdown 分块后逐条投递）
//
// 会话历史落在与 CLI 同一个 session.Store 里，因此在飞书里聊的会话，
// 退出后用 `mizar -session <id>` 可以原样续接（见 /id 命令）。
package gateway

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"mizar/internal/profile"
)

// Config 网关配置，落盘在 ~/.mizar/gateway.json。
//
// 凭据的取值优先级：环境变量 > 配置文件（与 Hermes 的 env > yaml 一致），
// 这样既可以把密钥只留在环境变量里，也可以写进文件方便 systemd 直接起。
type Config struct {
	// Enabled 总开关。false 时 -gateway 启动即退出并说明原因（默认 false：
	// 显式 opt-in，避免误启动后突然对外发信）。
	Enabled bool `json:"enabled,omitempty"`
	// WorkDir 网关里 Agent 的工作目录（空=沿用启动时的 workdir）。
	WorkDir string `json:"workdir,omitempty"`
	// MaxConcurrent 同时运行的会话轮数上限（0=默认 4）。
	// Agent 实例按会话克隆，但上游 LLM 与本机资源是共享的，不设上限
	// 会在群里被几个人同时 @ 打爆。
	MaxConcurrent int `json:"max_concurrent,omitempty"`

	Access  AccessConfig  `json:"access,omitempty"`
	Session SessionConfig `json:"session,omitempty"`

	// Feishu 飞书/Lark 平台配置（nil=未配置）。
	Feishu *FeishuConfig `json:"feishu,omitempty"`
}

// AccessConfig 准入策略（谁能让机器人干活）。
type AccessConfig struct {
	// AllowAll 放行任意用户（默认 false）。为 false 且 AllowedUsers 为空时，
	// 机器人只回一句「未授权」，不跑 Agent——避免把内网 Agent 暴露给整个租户。
	AllowAll bool `json:"allow_all,omitempty"`
	// AllowedUsers 允许的用户 id 名单（飞书 open_id / user_id 任一命中即可）。
	AllowedUsers []string `json:"allowed_users,omitempty"`
	// GroupRequireMention 群聊里必须 @ 机器人才响应（默认 true）。
	GroupRequireMention *bool `json:"group_require_mention,omitempty"`
}

// SessionConfig 会话路由与体验参数。
type SessionConfig struct {
	// GroupPerUser 群聊按「群 + 用户」各自一条会话（默认 true）。
	// 关掉则整个群共享一条上下文——公开群里关掉会互相串上下文。
	GroupPerUser *bool `json:"group_per_user,omitempty"`
	// AckAfterSeconds 运行超过这么多秒还没结果时，先发一条进度提示（0=关闭）。
	AckAfterSeconds int `json:"ack_after_seconds,omitempty"`
	// ReplyMode 回复模式："stream"（默认，流式编辑同一条消息，实时看到进展）/
	// "whole"（攒完整段一次性发，不刷中间态）。
	// 运行时可用 /reply 命令切换（会写回本字段）。
	ReplyMode string `json:"reply_mode,omitempty"`
	// ToolNotice 是否把每次「工具调用摘要」（🔧 bash · 参数摘录，一行）发到聊天里。
	// nil=默认开；显式 false 关闭。运行时可用 /toolnotice on|off 切换（写回本字段）。
	ToolNotice *bool `json:"tool_notice,omitempty"`
}

// FeishuConfig 飞书/Lark 自建应用配置。
type FeishuConfig struct {
	Enabled   bool   `json:"enabled,omitempty"`
	AppID     string `json:"app_id,omitempty"`
	AppSecret string `json:"app_secret,omitempty"`
	// Domain "feishu"（国内，默认）或 "lark"（国际版）。
	Domain string `json:"domain,omitempty"`
	// HomeChannel 主动推送（通知/定时任务）的默认目标 chat_id，可空。
	HomeChannel string `json:"home_channel,omitempty"`
	// BaseURL 覆盖开放平台域名（飞书专有云/私有化部署用；空=按 domain 取公网地址）。
	BaseURL string `json:"base_url,omitempty"`
}

// Path 返回配置文件路径 ~/.mizar/gateway.json。
func Path() string {
	return filepath.Join(configDir(), "gateway.json")
}

// configDir 与 internal/config 生效的目录一致（~/.mizar 或 profile 目录）。
// 只 import 纯路径包 internal/profile，不 import internal/config——
// 免得网关被 config 的加载副作用（写回密码等）牵连。
func configDir() string {
	if d := os.Getenv("MIZAR_HOME"); d != "" {
		return d
	}
	return profile.Dir()
}

// LoadConfig 读取配置。文件不存在返回零值配置（不报错）；
// 解析失败返回错误 + 零值配置，由调用方决定是继续还是退出。
func LoadConfig(path string) (*Config, error) {
	if path == "" {
		path = Path()
	}
	cfg := &Config{}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, err
	}
	if err := json.Unmarshal(b, cfg); err != nil {
		return &Config{}, err
	}
	cfg.applyEnv()
	return cfg, nil
}

// SaveConfig 写盘（0600：里面有 app_secret）。
func SaveConfig(path string, cfg *Config) error {
	if path == "" {
		path = Path()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o600)
}

// applyEnv 用环境变量覆盖配置文件里的凭据与名单。
// 变量名沿用 Hermes 的 FEISHU_*，迁移过来不用改运维脚本。
func (c *Config) applyEnv() {
	if c.Feishu == nil {
		c.Feishu = &FeishuConfig{}
	}
	if v := os.Getenv("FEISHU_APP_ID"); v != "" {
		c.Feishu.AppID = v
	}
	if v := os.Getenv("FEISHU_APP_SECRET"); v != "" {
		c.Feishu.AppSecret = v
	}
	if v := os.Getenv("FEISHU_DOMAIN"); v != "" {
		c.Feishu.Domain = v
	}
	if v := os.Getenv("FEISHU_HOME_CHANNEL"); v != "" {
		c.Feishu.HomeChannel = v
	}
	if v := os.Getenv("FEISHU_ALLOW_ALL_USERS"); v != "" {
		c.Access.AllowAll = truthy(v)
	}
	if v := os.Getenv("FEISHU_ALLOWED_USERS"); v != "" {
		var list []string
		for _, s := range strings.Split(v, ",") {
			if s = strings.TrimSpace(s); s != "" {
				list = append(list, s)
			}
		}
		if len(list) > 0 {
			c.Access.AllowedUsers = list
		}
	}
	if os.Getenv("FEISHU_APP_ID") != "" || os.Getenv("FEISHU_APP_SECRET") != "" {
		c.Feishu.Enabled = true
	}
}

func truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on", "y":
		return true
	}
	return false
}

// ---- 生效值（把 nil 指针的默认语义收在一处，调用方不判断 nil）----

// groupRequireMention 群聊是否必须 @ 机器人。
func (c *Config) groupRequireMention() bool {
	if c.Access.GroupRequireMention == nil {
		return true
	}
	return *c.Access.GroupRequireMention
}

// groupPerUser 群聊是否按用户隔离会话。
func (c *Config) groupPerUser() bool {
	if c.Session.GroupPerUser == nil {
		return true
	}
	return *c.Session.GroupPerUser
}

// toolNotice 是否把每次工具调用摘要发到聊天里（默认开：用户看不IM 的过程面板，
// 需要一行摘要才知道 Agent 在干什么；/toolnotice off 可关）。
func (c *Config) toolNotice() bool {
	if c == nil || c.Session.ToolNotice == nil {
		return true
	}
	return *c.Session.ToolNotice
}

// maxConcurrent 并发上限（默认 4）。
func (c *Config) maxConcurrent() int {
	if c.MaxConcurrent <= 0 {
		return 4
	}
	return c.MaxConcurrent
}

// ackAfter 运行多久后发进度提示；<=0 表示关闭。
func (c *Config) ackAfter() int {
	if c.Session.AckAfterSeconds == 0 {
		return 25
	}
	return c.Session.AckAfterSeconds
}

// replyMode 回复模式：归一化为 "stream"（默认）或 "whole"。
func (c *Config) replyMode() string {
	switch strings.ToLower(strings.TrimSpace(c.Session.ReplyMode)) {
	case "whole", "off", "final", "整段":
		return "whole"
	default:
		return "stream"
	}
}

// Ready 是否至少有一个平台可用（供 -gateway 启动前自检）。
func (c *Config) Ready() bool {
	return c.Feishu != nil && c.Feishu.Enabled && c.Feishu.AppID != "" && c.Feishu.AppSecret != ""
}

// Summary 一行式配置摘要（启动横幅与 /status 用，不泄露 secret）。
func (c *Config) Summary() string {
	var parts []string
	if c.Feishu != nil && c.Feishu.Enabled {
		if c.Feishu.AppID == "" || c.Feishu.AppSecret == "" {
			parts = append(parts, "feishu(缺凭据)")
		} else {
			parts = append(parts, "feishu("+c.feishuDomain()+", "+c.Feishu.AppID+")")
		}
	}
	if len(parts) == 0 {
		return "无可用平台"
	}
	who := "白名单"
	if c.Access.AllowAll {
		who = "所有人"
	}
	return strings.Join(parts, ", ") + " · 响应" + who + " · 并发" + strconv.Itoa(c.maxConcurrent())
}

func (c *Config) feishuDomain() string {
	if c.Feishu == nil {
		return "feishu"
	}
	if strings.ToLower(strings.TrimSpace(c.Feishu.Domain)) == "lark" {
		return "lark"
	}
	return "feishu"
}
