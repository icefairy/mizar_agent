package server

// webassets.go —— WebUI 的「资产」管理接口：技能 / 插件 / A2A / 技能市场。
//
// 背景（2026-12-30 审计）：这三类能力在 WebUI 里原本零界面 —— 全站 app.js/index.html
// 里 skill|plugin|a2a|market 出现次数为 0，/web/api/* 也没有对应端点，只能靠聊天框
// 敲斜杠命令看纯文本。这里补齐只读+少量写的 HTTP 接口，让前端能做面板。
//
//	GET    /web/api/skills[?q=]          技能清单（名/分类/描述/是否禁用/使用次数）
//	POST   /web/api/skills               {name, disabled} 启用/禁用
//	GET    /web/api/plugins              插件清单（文件/版本/已加载/禁用/工具数）
//	POST   /web/api/plugins              {name, disabled} 启停；{action:"reload"} 重载全部
//	GET    /web/api/a2a                  A2A 状态（本机名片 + peer + 未读收件箱 + 模式）
//	POST   /web/api/a2a                  {action:"mode"|"input", value:"auto"|"steer"} 切模式
//	GET    /web/api/market?q=            技能市场（SkillHub）搜索
//	POST   /web/api/market               {target:"1"|slug} 安装
//
// 数据来源都在 main 包（技能库 / 插件管理器 / 命令注册表），由 Config 注入回调；
// A2A 状态直接读 ~/.mizar/a2a.json（与 a2a.ts 插件同一个文件）。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"mizar/internal/config"
)

// SkillItem WebUI 技能列表项。
type SkillItem struct {
	Name        string `json:"name"`
	Category    string `json:"category,omitempty"`
	Description string `json:"description,omitempty"`
	Path        string `json:"path,omitempty"`
	Disabled    bool   `json:"disabled,omitempty"`
	Uses        int    `json:"uses,omitempty"`
}

// PluginItem WebUI 插件列表项。
type PluginItem struct {
	Name     string   `json:"name"`
	Version  string   `json:"version,omitempty"`
	Loaded   bool     `json:"loaded"`
	Disabled bool     `json:"disabled"`
	Tools    []string `json:"tools,omitempty"`
	Commands []string `json:"commands,omitempty"`
}

func (s *Server) handleWebSkills(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if s.cfg.SkillsList == nil {
			errJSON(w, http.StatusServiceUnavailable, "技能清单不可用")
			return
		}
		list := s.cfg.SkillsList()
		if q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q"))); q != "" {
			out := make([]SkillItem, 0, len(list))
			for _, it := range list {
				if strings.Contains(strings.ToLower(it.Name), q) ||
					strings.Contains(strings.ToLower(it.Description), q) ||
					strings.Contains(strings.ToLower(it.Category), q) {
					out = append(out, it)
				}
			}
			list = out
		}
		writeJSON(w, http.StatusOK, map[string]any{"skills": list, "total": len(list)})
	case http.MethodPost:
		if s.cfg.SkillsSetDisabled == nil {
			errJSON(w, http.StatusServiceUnavailable, "技能启停不可用")
			return
		}
		var body struct {
			Name     string `json:"name"`
			Disabled bool   `json:"disabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Name) == "" {
			errJSON(w, http.StatusBadRequest, "name required")
			return
		}
		if err := s.cfg.SkillsSetDisabled(strings.TrimSpace(body.Name), body.Disabled); err != nil {
			errJSON(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		errJSON(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleWebPlugins(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if s.cfg.PluginsList == nil {
			errJSON(w, http.StatusServiceUnavailable, "插件清单不可用")
			return
		}
		list := s.cfg.PluginsList()
		writeJSON(w, http.StatusOK, map[string]any{"plugins": list, "total": len(list)})
	case http.MethodPost:
		var body struct {
			Action   string `json:"action"`
			Name     string `json:"name"`
			Disabled bool   `json:"disabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			errJSON(w, http.StatusBadRequest, "invalid json")
			return
		}
		if body.Action == "reload" {
			if s.cfg.PluginsReload == nil {
				errJSON(w, http.StatusServiceUnavailable, "插件重载不可用")
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": s.cfg.PluginsReload()})
			return
		}
		if s.cfg.PluginsSetDisabled == nil {
			errJSON(w, http.StatusServiceUnavailable, "插件启停不可用")
			return
		}
		if strings.TrimSpace(body.Name) == "" {
			errJSON(w, http.StatusBadRequest, "name required")
			return
		}
		if err := s.cfg.PluginsSetDisabled(strings.TrimSpace(body.Name), body.Disabled); err != nil {
			errJSON(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		errJSON(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// a2aStatePath A2A 插件状态文件（与 a2a.ts 的 mizarDir()+"/a2a.json" 对齐）。
func a2aStatePath() string { return filepath.Join(config.ConfigDir(), "a2a.json") }

func (s *Server) handleWebA2A(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		raw, err := os.ReadFile(a2aStatePath())
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"available": false,
				"error":     "未找到 a2a 状态文件（A2A 插件未启用或从未收到消息）",
			})
			return
		}
		var st struct {
			Name      string `json:"name"`
			Role      string `json:"role"`
			Port      int    `json:"port"`
			Group     string `json:"group"`
			Mode      string `json:"mode"`
			InputMode string `json:"input_mode"`
			Heartbeat int    `json:"heartbeat_sec"`
			Peers     []any  `json:"peers"`
			Projects  []any  `json:"projects"`
			Inbox     []struct {
				ID      string `json:"id"`
				From    string `json:"from"`
				To      string `json:"to"`
				Body    string `json:"body"`
				TS      int64  `json:"ts"`
				Read    bool   `json:"read"`
				Project string `json:"project"`
			} `json:"inbox"`
		}
		if jerr := json.Unmarshal(raw, &st); jerr != nil {
			writeJSON(w, http.StatusOK, map[string]any{"available": false, "error": "a2a.json 解析失败: " + jerr.Error()})
			return
		}
		unread := 0
		var inbox []map[string]any
		for _, m := range st.Inbox {
			if !m.Read {
				unread++
			}
			inbox = append(inbox, map[string]any{
				"id": m.ID, "from": m.From, "to": m.To, "body": m.Body,
				"ts": m.TS, "read": m.Read, "project": m.Project,
			})
		}
		if inbox == nil {
			inbox = []map[string]any{}
		}
		mode := st.Mode
		if mode == "" {
			mode = "manual"
		}
		input := st.InputMode
		if input == "" {
			input = "steer"
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"available":  true,
			"name":       st.Name,
			"role":       st.Role,
			"port":       st.Port,
			"group":      st.Group,
			"mode":       mode,
			"input_mode": input,
			"heartbeat":  st.Heartbeat,
			"peers":      st.Peers,
			"projects":   st.Projects,
			"inbox":      inbox,
			"unread":     unread,
		})
	case http.MethodPost:
		// 切模式走既有命令（a2a.ts 自己会写状态文件，避免两处写同一份 JSON）
		var body struct {
			Action string `json:"action"`
			Value  string `json:"value"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			errJSON(w, http.StatusBadRequest, "invalid json")
			return
		}
		var cmd string
		switch body.Action {
		case "mode":
			cmd = "/a2a mode " + strings.TrimSpace(body.Value)
		case "input":
			cmd = "/a2a input " + strings.TrimSpace(body.Value)
		default:
			errJSON(w, http.StatusBadRequest, "action 只支持 mode / input")
			return
		}
		if s.agent == nil || s.agent.Commands == nil {
			errJSON(w, http.StatusServiceUnavailable, "命令注册表不可用")
			return
		}
		_, out, err := s.agent.Commands.Dispatch(cmd)
		if err != nil {
			errJSON(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": out})
	default:
		errJSON(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// marketRow 技能市场搜索结果行（字段与 skill_market.ts 的 rowSlug/显示对齐）。
type marketRow struct {
	Slug        string `json:"slug"`
	Namespace   string `json:"namespace,omitempty"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Category    string `json:"category,omitempty"`
	Downloads   int    `json:"downloads,omitempty"`
}

var marketHTTP = &http.Client{Timeout: 20 * time.Second}

func (s *Server) handleWebMarket(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		var url string
		if q == "" {
			url = "https://api.skillhub.cn/api/skills?page=1&pageSize=20&sortBy=downloads&order=desc"
		} else {
			url = "https://api.skillhub.cn/api/v1/search?q=" + urlQueryEscape(q) + "&limit=20"
		}
		resp, err := marketHTTP.Get(url)
		if err != nil {
			errJSON(w, http.StatusBadGateway, "拉取技能市场失败: "+err.Error())
			return
		}
		defer resp.Body.Close()
		var payload struct {
			Results []map[string]any `json:"results"`
			Data    struct {
				Skills []map[string]any `json:"skills"`
			} `json:"data"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
			errJSON(w, http.StatusBadGateway, "技能市场返回解析失败: "+err.Error())
			return
		}
		raw := payload.Results
		if raw == nil {
			raw = payload.Data.Skills
		}
		rows := make([]marketRow, 0, len(raw))
		for _, m := range raw {
			slug := str(m["slug"])
			ns := ""
			if n, ok := m["namespace"].(map[string]any); ok {
				if slug == "" {
					slug = str(n["publicSlug"])
				}
				ns = str(n["canonicalName"])
			}
			name := str(m["displayName"])
			if name == "" {
				name = str(m["name"])
			}
			if name == "" {
				name = slug
			}
			rows = append(rows, marketRow{
				Slug: slug, Namespace: ns, Name: name,
				Description: truncateStr(str(m["description"]), 160),
				Category:    str(m["category"]),
				Downloads:   intOf(m["downloads"]),
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"rows": rows, "q": q})
	case http.MethodPost:
		var body struct {
			Target string `json:"target"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Target) == "" {
			errJSON(w, http.StatusBadRequest, "target required（编号或 slug）")
			return
		}
		if s.agent == nil || s.agent.Commands == nil {
			errJSON(w, http.StatusServiceUnavailable, "命令注册表不可用")
			return
		}
		_, out, err := s.agent.Commands.Dispatch("/market install " + strings.TrimSpace(body.Target))
		if err != nil {
			errJSON(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": out})
	default:
		errJSON(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func intOf(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	}
	return 0
}

func urlQueryEscape(s string) string {
	var sb strings.Builder
	for _, b := range []byte(s) {
		if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '-' || b == '_' || b == '.' {
			sb.WriteByte(b)
		} else {
			sb.WriteString(fmt.Sprintf("%%%02X", b))
		}
	}
	return sb.String()
}

// 供测试/将来使用：清空市场 HTTP 客户端缓存（当前无缓存，仅占位避免无用告警）。
var _ = sync.Mutex{}

// CommandItem WebUI 命令补全候选（/ 提示与 Tab 补全用）。
type CommandItem struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Plugin      string `json:"plugin,omitempty"`
}

// handleWebCommands GET /web/api/commands → 命令清单（前端 `/` 候选与 Tab 补全）。
// 此前 WebUI 输入框毫无提示：用户不知道有 50+ 条斜杠命令，也敲不对参数（2026-12-30 审计）。
// TUI 有 cmdcomplete（Tab 补全 + ArgComplete），WebUI 完全没有 —— 这里先给清单，
// 前端据此做 / 候选与 Tab 补全。
func (s *Server) handleWebCommands(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		errJSON(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.agent == nil || s.agent.Commands == nil {
		errJSON(w, http.StatusServiceUnavailable, "命令注册表不可用")
		return
	}
	list := s.agent.Commands.List()
	out := make([]CommandItem, 0, len(list))
	for _, c := range list {
		desc := c.Description
		if i := strings.IndexByte(desc, '\n'); i > 0 {
			desc = desc[:i]
		}
		out = append(out, CommandItem{Name: c.Name, Description: desc, Plugin: c.PluginFile})
	}
	writeJSON(w, http.StatusOK, map[string]any{"commands": out, "total": len(out)})
}
