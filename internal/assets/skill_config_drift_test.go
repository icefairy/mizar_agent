package assets

import (
	"encoding/json"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"mizar/internal/config"
	"mizar/internal/engine"
	"mizar/internal/gateway"
)

// 内置技能 mizar-config 是「agent 看不见源码时的配置真相」。
// 它一旦和结构体脱节（字段改名/删除），agent 会照着写错字段名——而写错的键
// 被 JSON 静默忽略，改完不生效还查不出原因。这个测试把技能里点名的字段
// 逐个对照结构体 json tag，脱节就红。
//
// ⚠ 项目规则：**功能有较大变动时必须同步更新这个技能**（新增/改名配置字段、
// 命令行开关、斜杠命令、环境变量、/config 设置项、配置生效方式）。
// 本测试红了说明技能和代码脱节了 —— 请更新 SKILL.md，不要改测试迁就。
// 技能：internal/assets/skills/mizar-config/SKILL.md（随 go:embed 打进二进制）
func TestMizarConfigSkillMatchesStructs(t *testing.T) {
	raw, err := FS.ReadFile("skills/mizar-config/SKILL.md")
	if err != nil {
		t.Fatalf("读内置技能 mizar-config 失败: %v", err)
	}
	skill := string(raw)

	// 技能里用反引号点名的字段，按「所属结构体」分组核对。
	// 只核对本测试列出的字段：技能里还有命令行开关/斜杠命令/文件路径，那些不属于 json tag。
	groups := []struct {
		name  string
		typ   reflect.Type
		names []string
	}{
		{"config.Config", reflect.TypeOf(config.Config{}), []string{
			"base_url", "api_key", "model", "context_window", "max_output", "api_mode",
			"thinking_level", "thinking_style", "user_agent", "providers", "active_provider",
			"max_steps", "retry_max_retries", "retry_base_delay_ms", "permission_mode",
			"security_redact", "diag_log", "cache_miss_notice", "shell", "mouse",
			"image_read", "user_color", "ai_color", "skill_inject_mode", "tool_inject_mode",
			"memory_enabled", "skill_evolution", "skill_stats_enabled", "skill_stats_top_n",
			"web", "hooks",
		}},
		{"gateway.Config", reflect.TypeOf(gateway.Config{}), []string{
			"enabled", "workdir", "max_concurrent", "access", "session", "feishu",
		}},
		{"gateway.FeishuConfig", reflect.TypeOf(gateway.FeishuConfig{}), []string{
			"app_id", "app_secret", "domain", "home_channel", "base_url",
		}},
		{"gateway.AccessConfig", reflect.TypeOf(gateway.AccessConfig{}), []string{
			"allow_all", "allowed_users", "group_require_mention",
		}},
		{"gateway.SessionConfig", reflect.TypeOf(gateway.SessionConfig{}), []string{
			"group_per_user", "ack_after_seconds",
		}},
		{"engine.MCPServerConf", reflect.TypeOf(engine.MCPServerConf{}), []string{
			"name", "url", "command", "args", "headers", "env", "timeout", "auth",
		}},
		{"config.WebConfig", reflect.TypeOf(config.WebConfig{}), []string{
			"enabled", "username", "password", "frontend_dir",
		}},
	}

	for _, g := range groups {
		tags := jsonTags(g.typ)
		for _, n := range g.names {
			if !tags[n] {
				t.Errorf("%s 已没有 json tag %q —— 技能 mizar-config 里的字段表要同步更新", g.name, n)
			}
			if !strings.Contains(skill, "`"+n+"`") && !strings.Contains(skill, "`"+g.name+"`") {
				continue // 技能用别的方式提到（表格里不带反引号），不强制
			}
		}
	}
}

// 技能里举的 gateway.json 例子必须是合法 JSON 且字段真实存在。
func TestMizarConfigSkillGatewayExample(t *testing.T) {
	raw, err := FS.ReadFile("skills/mizar-config/SKILL.md")
	if err != nil {
		t.Fatalf("读内置技能失败: %v", err)
	}
	// 取 §4 里的 ```json 代码块（含 "feishu" 的那个）
	re := regexp.MustCompile("(?s)```json\\s*(\\{.*?\"feishu\".*?\\})\\s*```")
	m := re.FindSubmatch(raw)
	if len(m) < 2 {
		t.Fatal("技能里找不到含 feishu 的 gateway.json 示例")
	}
	var cfg gateway.Config
	dec := json.NewDecoder(strings.NewReader(string(m[1])))
	dec.DisallowUnknownFields() // 写错字段名（会被静默忽略）在这里就会暴露
	if err := dec.Decode(&cfg); err != nil {
		t.Fatalf("gateway.json 示例含未知字段或非法 JSON: %v\n%s", err, m[1])
	}
	if cfg.Feishu == nil || cfg.Feishu.AppID == "" || cfg.Feishu.AppSecret == "" {
		t.Error("示例里 feishu.app_id / app_secret 应给示例值")
	}
	if len(cfg.Access.AllowedUsers) == 0 {
		t.Error("示例里 access.allowed_users 应给示例值")
	}
}

// 技能里举的 config.json 字段（§2 表格 + 配方里的 jq 表达式）必须是真字段。
func TestMizarConfigSkillConfigExample(t *testing.T) {
	raw, err := FS.ReadFile("skills/mizar-config/SKILL.md")
	if err != nil {
		t.Fatalf("读内置技能失败: %v", err)
	}
	// 只看「含 jq 的行」里的赋值字段名（`.field=`）——那才是写进 config.json 的键。
	// 别的行里出现 `.field=` 可能是文档叙述（如 access.group_require_mention=false），不校验。
	re := regexp.MustCompile(`\.([a-z_]+)=`)
	tags := jsonTags(reflect.TypeOf(config.Config{}))
	checked := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.Contains(line, "jq ") {
			continue
		}
		for _, m := range re.FindAllStringSubmatch(line, -1) {
			name := m[1]
			if !tags[name] {
				t.Errorf("配方里的 jq 字段 .%s 在 config.Config 里不存在", name)
			}
			checked++
		}
	}
	if checked == 0 {
		t.Error("没在 jq 配方里查到任何字段——测试可能失效了")
	}
}

// jsonTags 收集结构体的全部 json tag 名（不含 -）。
func jsonTags(t reflect.Type) map[string]bool {
	out := map[string]bool{}
	for i := 0; i < t.NumField(); i++ {
		tag := t.Field(i).Tag.Get("json")
		if tag == "" {
			continue
		}
		name := strings.Split(tag, ",")[0]
		if name == "" || name == "-" {
			continue
		}
		out[name] = true
	}
	return out
}

// 技能文件必须随二进制内嵌（否则运行时 ~/.mizar/skills 里没有它）。
func TestMizarConfigSkillEmbedded(t *testing.T) {
	if _, err := os.Stat("skills/mizar-config/SKILL.md"); err != nil {
		t.Fatalf("源码目录里没有 skills/mizar-config/SKILL.md: %v", err)
	}
	raw, err := FS.ReadFile("skills/mizar-config/SKILL.md")
	if err != nil {
		t.Fatalf("技能未内嵌: %v", err)
	}
	s := string(raw)
	if !strings.HasPrefix(s, "---") {
		t.Error("技能缺 frontmatter")
	}
	if !strings.Contains(s, "name: mizar-config") {
		t.Error("frontmatter 缺 name: mizar-config")
	}
	if !strings.Contains(s, "description:") {
		t.Error("frontmatter 缺 description（相关性打分靠它）")
	}
}
