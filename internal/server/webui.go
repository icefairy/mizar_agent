package server

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"mizar/internal/agent"
	"mizar/internal/config"
	"mizar/internal/llm"
	"mizar/internal/profile"
)

//go:embed webui
var webuiFS embed.FS

// webSession 一次 Web 登录会话。
type webSession struct {
	username string
	expires  time.Time
}

// webUI Web UI 运行时状态：登录会话表 + 会话存储。
type webUI struct {
	mu       sync.Mutex
	sessions map[string]webSession // token -> session
	oneTime  map[string]time.Time  // 一次性免登 token -> 过期时间（用后即焚）
	sessTTL  time.Duration
	store    *webStore
}

// frontendSource 前端资源的运行时来源（/web/api/frontend 探测端点用）。
type frontendSource struct {
	fs   fs.FS
	kind string // "embed" | "dir"
	dir  string // kind="dir" 时的目录，embed 时为空
}

// resolveFrontend 解析前端资源来源（P0 外部化）：
// 显式 FrontendDir > ~/.mizar/webui/ > 内嵌 embed（fallback）。
// 外部目录必须存在且含 index.html 才被采纳——否则回退 embed，行为与旧版一致。
func (s *Server) resolveFrontend() frontendSource {
	var candidates []string
	if d := strings.TrimSpace(s.cfg.Web.FrontendDir); d != "" {
		candidates = append(candidates, d)
	}
	candidates = append(candidates, filepath.Join(profile.Dir(), "webui"))
	for _, d := range candidates {
		abs, err := filepath.Abs(d)
		if err != nil {
			continue
		}
		entries, err := os.ReadDir(abs)
		if err != nil || len(entries) == 0 {
			continue
		}
		if _, err := os.Stat(filepath.Join(abs, "index.html")); err != nil {
			// 不是合法前端目录（缺 index.html）→ 跳过，不拿错目录去服务。
			continue
		}
		s.logf("webui: 使用外部前端目录 %s（改动文件即时生效，无需重编译）", abs)
		return frontendSource{fs: os.DirFS(abs), kind: "dir", dir: abs}
	}
	sub, err := fs.Sub(webuiFS, "webui")
	if err != nil {
		s.logf("webui embed 失败: %v", err)
		return frontendSource{}
	}
	return frontendSource{fs: sub, kind: "embed"}
}

// handleWebFrontend GET /web/api/frontend → 前端资源来源探测。
// 自定义前端时独立恢复 URL 用的判断点：source=dir 时改动落盘即生效。
func (s *Server) handleWebFrontend(w http.ResponseWriter, r *http.Request) {
	src := s.frontend
	writeJSON(w, http.StatusOK, map[string]any{
		"source":  src.kind,
		"dir":     src.dir,
		"version": s.cfg.Version,
	})
}

// ReleaseFrontend 把内嵌前端（webui/）释放到目标目录，返回写出的文件数。
// 供 `mizar -webui-out <dir>` 使用：用户拿到 index.html/app.js/style.css 后
// 就地修改，-serve 启动时 FrontendDir/`~/.mizar/webui/` 命中即外部目录生效，
// 不必为改一行前端重编译二进制。目标目录已存在的同名文件会被覆盖（幂等）。
func ReleaseFrontend(dir string) (int, error) {
	sub, err := fs.Sub(webuiFS, "webui")
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}
	n := 0
	err = fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == "." {
			return err
		}
		if d.IsDir() {
			return nil
		}
		data, err := fs.ReadFile(sub, p)
		if err != nil {
			return err
		}
		rel := filepath.FromSlash(p)
		dest := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dest, data, 0o644); err != nil {
			return err
		}
		n++
		return nil
	})
	return n, err
}

func newWebUI(storePath string) *webUI {
	return &webUI{
		sessions: map[string]webSession{},
		oneTime:  map[string]time.Time{},
		sessTTL:  24 * time.Hour,
		store:    newWebStore(storePath),
	}
}

// cookieName 会话 cookie 名。
const webCookieName = "mizar_web_session"

// newToken 生成随机会话 token。
func newToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// randHex 生成 n 字节随机十六进制串（会话 id 用）。
func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// createSession 创建会话并返回 token。
func (u *webUI) createSession(username string) string {
	u.mu.Lock()
	defer u.mu.Unlock()
	tok := newToken()
	u.sessions[tok] = webSession{username: username, expires: time.Now().Add(u.sessTTL)}
	return tok
}

// validSession 校验 token 是否有效（顺带清理过期）。
func (u *webUI) validSession(tok string) (string, bool) {
	if tok == "" {
		return "", false
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	s, ok := u.sessions[tok]
	if !ok {
		return "", false
	}
	if time.Now().After(s.expires) {
		delete(u.sessions, tok)
		return "", false
	}
	return s.username, true
}

// dropSession 注销 token。
func (u *webUI) dropSession(tok string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	delete(u.sessions, tok)
}

// newOneTimeToken 生成一次性免登 token（URL 直达用）：30 秒有效、用后即焚。
// 只放在启动 URL 里，不写日志、不进配置文件——避免密码泄露到浏览器历史/访问日志。
func (u *webUI) newOneTimeToken() string {
	tok := newToken()
	u.mu.Lock()
	u.oneTime[tok] = time.Now().Add(30 * time.Second)
	u.mu.Unlock()
	return tok
}

// consumeOneTimeToken 校验并消费一次性 token：存在且未过期则删除并返回 true。
// 无论成功失败都删除（防重放）；过期项顺带清理。
func (u *webUI) consumeOneTimeToken(tok string) bool {
	if tok == "" {
		return false
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	exp, ok := u.oneTime[tok]
	if !ok {
		return false
	}
	delete(u.oneTime, tok)
	return time.Now().Before(exp)
}

// webStorePath Web UI 数据文件路径（<配置根>/webui.json）。
func webStorePath() string { return filepath.Join(profile.Dir(), "webui.json") }

// isEntryAsset 哪些静态资源是「入口文件」：改了就要立刻生效、必须回源校验（no-cache + ETag）。
// 其余（vendor/vue.global.prod.js 这类）可以长缓存。
func isEntryAsset(name string) bool {
	switch name {
	case "index.html", "app.js", "style.css", "tailwind.css":
		return true
	}
	return false
}

// cachedFileServer 给前端静态资源补 ETag + Cache-Control。
// embed.FS 的 ModTime 为零值，http.FileServer 不会生成 Last-Modified/ETag，
// 浏览器只能每次全量下载；这里按内容 hash 生成稳定 ETag，命中 If-None-Match 返回 304。
func cachedFileServer(next http.Handler, fsys http.FileSystem, maxAge int) http.Handler {
	var mu sync.RWMutex
	etags := make(map[string]string) // 懒加载缓存，避免每次读大文件算 hash
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := path.Clean(strings.TrimPrefix(r.URL.Path, "/"))
		if name == "." || name == "/" {
			// 目录索引：内容就是 index.html，按它算 ETag / 定缓存策略（同样 no-cache）。
			name = "index.html"
		}
		mu.RLock()
		etag := etags[name]
		mu.RUnlock()
		if etag == "" {
			if f, err := fsys.Open(name); err == nil {
				if data, err := io.ReadAll(f); err == nil {
					sum := sha256.Sum256(data)
					etag = `"` + hex.EncodeToString(sum[:8]) + `"`
					mu.Lock()
					etags[name] = etag
					mu.Unlock()
				}
				_ = f.Close()
			}
		}
		if etag != "" {
			w.Header().Set("ETag", etag)
			// 入口资源（html/js/css）走 no-cache：每次回源核对 ETag（命中即 304，很小），
			// 避免升级后浏览器拿着旧 html + 新 css 的组合渲染出「半截样式」的破页面。
			// vue 之类的第三方大文件仍走长缓存。
			if isEntryAsset(name) {
				w.Header().Set("Cache-Control", "no-cache")
			} else {
				w.Header().Set("Cache-Control", "public, max-age="+strconv.Itoa(maxAge))
			}
			if r.Header.Get("If-None-Match") == etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// routes 注册 Web UI 端点（在 Server.routes 中调用）。
func (s *Server) webRoutes() {
	if !s.cfg.Web.Enabled {
		return
	}
	// 静态资源（登录页本身不需要鉴权；数据接口才需要）。
	// 前端来源在 New() 已解析：显式 FrontendDir > ~/.mizar/webui/ > 内嵌 embed。
	if s.frontend.fs == nil {
		s.logf("webui 前端资源不可用（embed 与外部目录均失败）")
		return
	}
	fsys := http.FS(s.frontend.fs)
	fileServer := cachedFileServer(http.FileServer(fsys), fsys, 3600)
	s.mux.HandleFunc("/web/", func(w http.ResponseWriter, r *http.Request) {
		// 去掉 "/web" 前缀（保留前导 /），让 FileServer 自己处理目录索引。
		// 不能改写成 /index.html——那会触发 FileServer 的 canonical redirect 循环。
		p := strings.TrimPrefix(r.URL.Path, "/web")
		if p == "" {
			p = "/"
		}
		r2 := r.Clone(r.Context())
		r2.URL.Path = p
		fileServer.ServeHTTP(w, r2)
	})
	// 根路径重定向到 Web UI
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/web/", http.StatusFound)
			return
		}
		http.NotFound(w, r)
	})
	// 一次性免登：启动 URL 带 ticket，校验后写 cookie 并 302 到干净地址。
	s.mux.HandleFunc("/web/login-ticket", s.handleWebLoginTicket)
	// 登录 / 登出 / 当前身份
	s.mux.HandleFunc("/web/api/login", s.handleWebLogin)
	s.mux.HandleFunc("/web/api/logout", s.handleWebLogout)
	s.mux.HandleFunc("/web/api/version", s.handleWebVersion)
	s.mux.HandleFunc("/web/api/me", s.webAuth(s.handleWebMe))
	// 会话 CRUD
	s.mux.HandleFunc("/web/api/conversations", s.webAuth(s.handleConversations))
	s.mux.HandleFunc("/web/api/conversation", s.webAuth(s.handleConversation))
	// 对话 / Agent 运行 / 中止 / 纠正
	s.mux.HandleFunc("/web/api/chat", s.webAuth(s.handleWebChat))
	s.mux.HandleFunc("/web/api/run", s.webAuth(s.handleWebRun))
	s.mux.HandleFunc("/web/api/abort", s.webAuth(s.handleWebAbort))
	s.mux.HandleFunc("/web/api/steer", s.webAuth(s.handleWebSteer))
	// 事件回放：断线/切后台期间缺失的流式事件（前端带 after=seq 补齐）
	s.mux.HandleFunc("/web/api/events", s.webAuth(s.handleWebEvents))
	// 运行中草稿：页面刷新/被杀后重开时先显示已有进度
	s.mux.HandleFunc("/web/api/draft", s.webAuth(s.handleWebDraft))
	// ask_user_question 问答通道：作答 + 恢复未答问题（刷新页面后重弹）
	s.mux.HandleFunc("/web/api/answer", s.webAuth(s.handleWebAnswer))
	s.mux.HandleFunc("/web/api/ask", s.webAuth(s.handleWebAskPending))
	// 设置（模型 + 对话参数）
	s.mux.HandleFunc("/web/api/settings", s.webAuth(s.handleSettings))
	// 工作空间（上传文件按会话落盘，Agent 文件工具以该目录为 cwd）
	s.mux.HandleFunc("/web/api/workspace/root", s.webAuth(s.handleWorkspaceRoot))
	s.mux.HandleFunc("/web/api/workspace/files", s.webAuth(s.handleWorkspaceFiles))
	s.mux.HandleFunc("/web/api/workspace/upload", s.webAuth(s.handleWorkspaceUpload))
	s.mux.HandleFunc("/web/api/workspace/download", s.webAuth(s.handleWorkspaceDownload))
	s.mux.HandleFunc("/web/api/workspace/file", s.webAuth(s.handleWorkspaceDelete))
	// 占用统计 + 按天清理（清理不可恢复，前端先用 dry_run 预览让用户确认）
	s.mux.HandleFunc("/web/api/workspace/usage", s.webAuth(s.handleWorkspaceUsage))
	s.mux.HandleFunc("/web/api/workspace/cleanup", s.webAuth(s.handleWorkspaceCleanup))
	s.mux.HandleFunc("/web/api/models", s.webAuth(s.handleModelsList))
	// 供应商收藏夹（多 provider 管理）
	s.mux.HandleFunc("/web/api/providers", s.webAuth(s.handleWebProviders))
	// 资产管理：技能 / 插件 / A2A / 技能市场（2026-12-30 审计补齐，此前 WebUI 零界面）
	s.mux.HandleFunc("/web/api/skills", s.webAuth(s.handleWebSkills))
	s.mux.HandleFunc("/web/api/plugins", s.webAuth(s.handleWebPlugins))
	s.mux.HandleFunc("/web/api/a2a", s.webAuth(s.handleWebA2A))
	s.mux.HandleFunc("/web/api/market", s.webAuth(s.handleWebMarket))
	// 命令清单（前端 `/` 候选 + Tab 补全）
	s.mux.HandleFunc("/web/api/commands", s.webAuth(s.handleWebCommands))
	// 状态栏统计（对齐 TUI 状态栏：tokens/上下文/缓存/速度）
	s.mux.HandleFunc("/web/api/status", s.webAuth(s.handleWebStatus))
	// 前端资源来源探测（embed / 外部目录）
	s.mux.HandleFunc("/web/api/frontend", s.webAuth(s.handleWebFrontend))
	// WebSocket（cookie 鉴权，复用广播 hub）
	s.mux.HandleFunc("/web/ws", s.webAuth(s.handleWS))
}

// webAuth Web UI 鉴权中间件（cookie 会话）。
func (s *Server) webAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.web == nil {
			errJSON(w, http.StatusServiceUnavailable, "web ui disabled")
			return
		}
		c, err := r.Cookie(webCookieName)
		if err != nil {
			errJSON(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		if _, ok := s.web.validSession(c.Value); !ok {
			errJSON(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next(w, r)
	}
}

// handleWebLoginTicket GET /web/login-ticket?ticket=<one-time>
// 自动打开浏览器时用的免登入口：一次性 token 校验通过即建会话、写 cookie、
// 302 到 /web/（干净地址，URL 里不留任何凭据）。token 用后即焚，无法重放。
func (s *Server) handleWebLoginTicket(w http.ResponseWriter, r *http.Request) {
	if s.web == nil {
		errJSON(w, http.StatusServiceUnavailable, "web ui disabled")
		return
	}
	if !s.web.consumeOneTimeToken(r.URL.Query().Get("ticket")) {
		// 无效/过期/已用：不泄露原因，直接打回登录页。
		http.Redirect(w, r, "/web/", http.StatusFound)
		return
	}
	user := s.cfg.Web.Username
	if user == "" {
		user = "admin"
	}
	tok := s.web.createSession(user)
	http.SetCookie(w, &http.Cookie{
		Name:     webCookieName,
		Value:    tok,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(s.web.sessTTL / time.Second),
	})
	s.logf("web login via one-time ticket: user=%q from %s", user, r.RemoteAddr)
	http.Redirect(w, r, "/web/", http.StatusFound)
}

// handleWebLogin POST /web/api/login {username,password}
func (s *Server) handleWebLogin(w http.ResponseWriter, r *http.Request) {
	if s.web == nil {
		errJSON(w, http.StatusServiceUnavailable, "web ui disabled")
		return
	}
	if r.Method != http.MethodPost {
		errJSON(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		errJSON(w, http.StatusBadRequest, "invalid json")
		return
	}
	wantUser := s.cfg.Web.Username
	if wantUser == "" {
		wantUser = "admin"
	}
	// 常量时间比较，避免时序侧信道
	userOK := subtle.ConstantTimeCompare([]byte(body.Username), []byte(wantUser)) == 1
	passOK := subtle.ConstantTimeCompare([]byte(body.Password), []byte(s.cfg.Web.Password)) == 1
	if !userOK || !passOK {
		s.logf("web login failed: user=%q from %s", body.Username, r.RemoteAddr)
		errJSON(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	tok := s.web.createSession(body.Username)
	http.SetCookie(w, &http.Cookie{
		Name:     webCookieName,
		Value:    tok,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(s.web.sessTTL / time.Second),
	})
	s.logf("web login ok: user=%q from %s", body.Username, r.RemoteAddr)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "username": body.Username})
}

// handleWebLogout POST /web/api/logout
func (s *Server) handleWebLogout(w http.ResponseWriter, r *http.Request) {
	if s.web == nil {
		errJSON(w, http.StatusServiceUnavailable, "web ui disabled")
		return
	}
	if c, err := r.Cookie(webCookieName); err == nil {
		s.web.dropSession(c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: webCookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleWebVersion GET /web/api/version → 版本号（登录页展示用，无需鉴权）。
func (s *Server) handleWebVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"version": s.cfg.Version})
}

// handleWebMe GET /web/api/me → 当前登录用户 + 模型 + 设置
// settingsView 返回「当前生效」的设置视图：webstore 的持久化值 + 运行时真值覆盖。
//
// 为什么要有它（2026-12-30 审计）：模型与思考等级的真源是 config.json 与 LLM 客户端，
// 不在 webstore。此前 /web/api/me 直接返 store 里那份（可能是旧 model/thinking，
// 与同响应里的 "model": s.agent.Model() 都能矛盾），而 /web/api/settings、
// /web/api/status 返运行时值 —— 三个接口各说各话。统一走这里。
func (s *Server) settingsView() webSettings {
	set := s.web.store.getSettings()
	set.Model = s.agent.Model()
	if t, ok := s.agent.LLM.(interface{ ThinkingEnabled() string }); ok {
		if v := t.ThinkingEnabled(); v != "" {
			set.Thinking = v
		}
	}
	return set
}

func (s *Server) handleWebMe(w http.ResponseWriter, r *http.Request) {
	c, _ := r.Cookie(webCookieName)
	user := ""
	if c != nil {
		user, _ = s.web.validSession(c.Value)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"username": user,
		"model":    s.agent.Model(),
		"settings": s.settingsView(),
		"version":  s.cfg.Version,
	})
}

// handleConversations GET(列表) / POST(新建) / DELETE(删除)
func (s *Server) handleConversations(w http.ResponseWriter, r *http.Request) {
	st := s.web.store
	switch r.Method {
	case http.MethodGet:
		list := st.list()
		// 只返回摘要（不含完整消息），减小响应体
		out := make([]map[string]any, 0, len(list))
		for _, c := range list {
			out = append(out, map[string]any{
				"id": c.ID, "title": c.Title, "mode": c.Mode,
				"updated_at": c.UpdatedAt, "count": len(c.Messages),
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"conversations": out})
	case http.MethodPost:
		var body struct {
			Mode string `json:"mode"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Mode == "" {
			body.Mode = "chat"
		}
		c := st.create(body.Mode)
		writeJSON(w, http.StatusOK, map[string]any{"conversation": c})
	case http.MethodDelete:
		id := r.URL.Query().Get("id")
		if id == "" {
			errJSON(w, http.StatusBadRequest, "id required")
			return
		}
		// 正在跑的会话不许删：删除会 drop 掉它的 Agent 实例 + RemoveAll 工作空间目录，
		// 本轮结果静默丢失、工作目录被删（2026-12-30 审计）。
		if s.runLiveFor(id) {
			errJSON(w, http.StatusConflict, "该会话正在运行，请先停止再删除")
			return
		}
		if !st.delete(id) {
			errJSON(w, http.StatusNotFound, "conversation not found")
			return
		}
		// 联动清理该会话的工作空间目录（只删 <root>/<convID> 单层，删除前校验边界）。
		s.removeConvWorkspace(id)
		// 释放该会话的 Agent 实例（2026-11-15 审计修复：agentPool.drop 此前
		// 零调用 → byConv 只增不减，每个实例都持有 Initial 历史，长期跑内存只涨不落）。
		if s.pool != nil {
			s.pool.drop(id)
		}
		// 事件回放缓冲也要清（此前只清 store/pool/工作空间，evtLog 的 buf/seq
		// 只增不减 → 长跑进程删掉的会话一直占内存）。
		if s.evt != nil {
			s.evt.drop(id)
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		errJSON(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleConversation GET(单会话) / PATCH(重命名)
func (s *Server) handleConversation(w http.ResponseWriter, r *http.Request) {
	st := s.web.store
	id := r.URL.Query().Get("id")
	if id == "" {
		errJSON(w, http.StatusBadRequest, "id required")
		return
	}
	switch r.Method {
	case http.MethodGet:
		c := st.get(id)
		if c == nil {
			errJSON(w, http.StatusNotFound, "conversation not found")
			return
		}
		// 历史分页：前端默认只拉最近 limit 条，向上滚动再按 offset 拉取更早批次。
		// 不带 limit 参数时保持原行为（全量返回）——兼容旧前端与既有测试。
		limitRaw := r.URL.Query().Get("limit")
		if limitRaw == "" {
			writeJSON(w, http.StatusOK, map[string]any{"conversation": c})
			return
		}
		limit, err := strconv.Atoi(limitRaw)
		if err != nil || limit <= 0 || limit > 1000 {
			errJSON(w, http.StatusBadRequest, "invalid limit (1..1000)")
			return
		}
		offset := 0
		if oRaw := r.URL.Query().Get("offset"); oRaw != "" {
			offset, err = strconv.Atoi(oRaw)
			if err != nil || offset < 0 {
				errJSON(w, http.StatusBadRequest, "invalid offset")
				return
			}
		}
		total := len(c.Messages)
		// before=绝对索引锚点（前端翻页用，新增消息不影响锚点）；offset=尾部偏移（兼容旧调用）。
		// 两者都不传时取最后 limit 条（首屏）。
		before := total
		if bRaw := r.URL.Query().Get("before"); bRaw != "" {
			before, err = strconv.Atoi(bRaw)
			if err != nil || before < 0 {
				errJSON(w, http.StatusBadRequest, "invalid before")
				return
			}
			if before > total {
				before = total
			}
		} else if oRaw := r.URL.Query().Get("offset"); oRaw != "" {
			offset, err := strconv.Atoi(oRaw)
			if err != nil || offset < 0 {
				errJSON(w, http.StatusBadRequest, "invalid offset")
				return
			}
			before = total - offset
			if before < 0 {
				before = 0
			}
		}
		end := before
		start := end - limit
		if start < 0 {
			start = 0
		}
		page := c.Messages[start:end]
		writeJSON(w, http.StatusOK, map[string]any{
			"conversation": map[string]any{
				"id": c.ID, "title": c.Title, "mode": c.Mode,
				"created_at": c.CreatedAt, "updated_at": c.UpdatedAt,
				"title_gen_at": c.TitleGenAt, "title_manual": c.TitleManual,
				"messages": page,
			},
			"total":       total,
			"has_more":    start > 0,
			"next_before": start,
		})
	case http.MethodPatch:
		var body struct {
			Title string `json:"title"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Title) == "" {
			errJSON(w, http.StatusBadRequest, "title required")
			return
		}
		if !st.rename(id, strings.TrimSpace(body.Title)) {
			errJSON(w, http.StatusNotFound, "conversation not found")
			return
		}
		// 用户手动改名：之后不再自动覆盖
		st.markTitleManual(id, true)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		errJSON(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleWebChat POST /web/api/chat {conversation_id,message} → 普通对话（不调用工具）
// fileRefPrefix 是 WebUI 附加附件的引用标记：@file:<绝对路径>。
// 不用正则 `@file:(\S+)` 匹配路径：上传的附件保留原始文件名，常带空格
// （如 "640 (1).jpg"），\S+ 会在空格处截断成半截路径 —— 缩略图 404、
// 正文残留半句路径。路径边界改由 scanFileRefs 按「磁盘上是否真实存在」判定。
const fileRefPrefix = "@file:"

// imageExtRe 图片扩展名（与 image_vision/read 工具识别的格式一致）。
var imageExtRe = regexp.MustCompile(`(?i)\.(png|jpe?g|gif|webp|bmp|svg)$`)

// expandFileRefs 把 @file:<路径> 展开成自然语言指令，与 TUI 的 resolveAtRef 行为对齐。
//
// 为什么需要：WebUI 的附件上传只把文件落到会话工作空间，模型并不知道用户"贴了张图"；
// 用户消息末尾带上 @file:<abs> 后再转成指令，模型才会去读它。
// 图片单独用「读取图片」措辞：模型据此优先走视觉通道（read 的视觉附件 P-7，
// 或 image_describe 工具），而不是把二进制当文本读出一堆乱码。
func expandFileRefs(s string) string {
	refs := scanFileRefs(s)
	if len(refs) == 0 {
		return s
	}
	var b strings.Builder
	last := 0
	for _, r := range refs {
		b.WriteString(s[last:r.start])
		if imageExtRe.MatchString(r.path) {
			b.WriteString("读取图片 " + r.path)
		} else {
			b.WriteString("读取文件 " + r.path)
		}
		last = r.end
	}
	b.WriteString(s[last:])
	return b.String()
}

// fileRef 一处 @file:<path> 引用：s[start:end] 即 "@file:<path>" 原文片段。
type fileRef struct {
	start, end int
	path       string
}

// scanFileRefs 扫描文本中的 @file:<path> 引用，支持含空格的文件名。
//
// 判定方式：从 "@file:" 起先贪心取到行尾（或下一个 @file: 之前，去掉尾部空白），
// 再按空格由长到短回退，取第一个在磁盘上真实存在的路径；都不存在时退回第一段，
// 保持对「正文里写了个不存在的路径」的宽松行为（仍按 \S+ 的老语义展开）。
func scanFileRefs(s string) []fileRef {
	var out []fileRef
	i := 0
	for i < len(s) {
		j := strings.Index(s[i:], fileRefPrefix)
		if j < 0 {
			break
		}
		start := i + j
		p := start + len(fileRefPrefix)
		end := len(s)
		if k := strings.IndexByte(s[p:], '\n'); k >= 0 {
			end = p + k
		}
		if k := strings.Index(s[p:end], fileRefPrefix); k >= 0 {
			end = p + k
		}
		line := strings.TrimRight(s[p:end], " \t\r")
		ref := pickExistingPath(line)
		if ref == "" {
			i = p
			continue
		}
		out = append(out, fileRef{start: start, end: p + len(ref), path: ref})
		i = p + len(ref)
	}
	return out
}

// pickExistingPath 在一行候选文本里选出最可能是完整路径的前缀。
// 从整行开始，按空格逐个回退，返回第一个 os.Stat 成功的候选；
// 都不存在时返回第一段（与旧的 \S+ 行为一致）。
func pickExistingPath(line string) string {
	if line == "" {
		return ""
	}
	cands := make([]string, 0, 8)
	cands = append(cands, line)
	for i := len(line) - 1; i > 0; i-- {
		if line[i] == ' ' || line[i] == '\t' {
			cands = append(cands, line[:i])
		}
	}
	for _, c := range cands {
		if c == "" {
			continue
		}
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	if f := strings.Fields(line); len(f) > 0 {
		return f[0]
	}
	return line
}

// attachmentsFromRefs 从一段含 @file:<abs> 引用的文本里提取附件清单。
// 与 expandFileRefs 对应：expand 负责把引用转成模型能读的自然语言指令，
// 这里负责把引用解析成前端能渲染缩略图的附件元数据，一并落盘到用户消息。
// 返回 nil 表示无附件。文件名取自路径最后一段，size 未知时填 0。
func attachmentsFromRefs(s string) []messageAttachment {
	if !strings.Contains(s, "@file:") {
		return nil
	}
	var out []messageAttachment
	seen := map[string]bool{}
	for _, r := range scanFileRefs(s) {
		p := r.path
		// 必须是绝对路径（/tmp/a.png 或 C:\x\y.png），否则视为误匹配跳过
		// （例：正文里写"@file:你的引用"不是附件）。Windows 盘符以字母冒号开头也放行。
		if p == "" || seen[p] || !(p[0] == '/' || (len(p) >= 2 && p[1] == ':')) {
			continue
		}
		seen[p] = true
		name := path.Base(p)
		if name == "" || name == "." {
			name = p
		}
		out = append(out, messageAttachment{Name: name, Path: p})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (s *Server) handleWebChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		errJSON(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var body struct {
		ConversationID string `json:"conversation_id"`
		Message        string `json:"message"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Message) == "" {
		errJSON(w, http.StatusBadRequest, "message required")
		return
	}
	// 斜杠命令拦截：/compact、/list_plugins 等由命令注册表处理，不发给 LLM。
	// 附件必须在展开前解析：@file: 引用一旦被 expandFileRefs 替换成自然语言指令，
	// 原始的 @file:<abs> 标记就没了，画不了缩略图。
	atts := attachmentsFromRefs(body.Message)
	// @file: 引用展开（附件随消息一起发送 → 模型据此读文件/图片）
	body.Message = expandFileRefs(body.Message)
	if out, ok := s.dispatchWebCommand(body.Message, body.ConversationID); ok {
		// /grill、/plan 这类「进入模式即应开跑」的命令会请求一轮自动对话
		// （见 RequestKickoff）：命令输出照常落盘/回显，再以 kickoff 作为本轮
		// 用户消息继续往下跑，用户不必再补一句「开始」。
		kick := s.agent.Commands.TakeKickoff()
		s.appendCmdTimeline(body.ConversationID, body.Message, out)
		if body.ConversationID != "" {
			s.web.store.setMode(body.ConversationID, "chat")
		}
		if kick == "" {
			writeJSON(w, http.StatusOK, map[string]any{"reply": out, "command": true, "command_display": true})
			return
		}
		// 命令输出用 notice 推送（本轮答复会被 kickoff 那一轮覆盖，不推就看不见模式提示）
		if body.ConversationID != "" {
			s.emit(map[string]any{"type": "event", "event": "notice",
				"conversation_id": body.ConversationID, "text": out})
		}
		body.Message = kick
		atts = nil
	}
	// 普通对话也记录归属会话，使流式事件带上 conversation_id（前端按会话过滤）
	s.setRunConv(body.ConversationID)
	defer s.setRunConv("")
	// 纳入「正在运行的会话」集合：普通对话不开 Agent 循环，但同样有流式输出，
	// 前端的会话切换/断线补齐判断依赖 runningConvs。不登记的话，A 会话跑普通对话、
	// 用户切到 B 再切回 A 时会被判成「没在跑」，既不重放缓存也不补齐事件。
	if body.ConversationID != "" {
		s.markRunning(body.ConversationID, true)
		defer s.markRunning(body.ConversationID, false)
	}
	// 同会话串行 + 置 busyRun：普通对话也要占这把按会话的锁，否则
	// runLiveFor() 读不到「正在跑」，导致打断模式下发来的纠正被判成
	// running=false → 前端显示排队（实际这一轮明明还在跑）。
	// 同时防止同一会话并发两次 /web/api/chat 把历史写乱。
	if !s.acquireRunFor(body.ConversationID) {
		errJSON(w, http.StatusConflict, "该会话正在处理上一条消息，请稍候或发送纠正消息")
		return
	}
	defer s.releaseRunFor(body.ConversationID)
	if body.ConversationID != "" {
		s.evt.reset(body.ConversationID)
	}
	s.runStartAt = time.Now()
	reply, err := s.chatOnce(body.ConversationID, body.Message, atts)
	s.recordLLMUsage()
	if body.ConversationID != "" {
		s.draft.finish(body.ConversationID)
		s.emit(map[string]any{
			"type": "event", "event": "run_done", "conversation_id": body.ConversationID,
			"ok": err == nil,
		})
	}
	if err != nil {
		errJSON(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"reply": reply})
}

// appendCmdTimeline 把一次斜杠命令的「命令 + 输出」记进会话时间线，但**不进 LLM 上下文**。
//
// 为什么不再存成 user/assistant 正文：/repomap、/help、/model 这类内部命令的输出是给
// 人看的，不是给模型看的。存成正文后，下一轮 conversationInitial 会把它们当普通对话
// 喂给模型——白烧 token，还会让模型误以为「用户说过这些」。
// 这里改用 Kind=cmd（Role=system）：conversationInitial 只取 text/tool，cmd 被跳过；
// 前端按 role=system 渲染成系统行，刷新/切会话仍能回看。
func (s *Server) appendCmdTimeline(convID, cmd, out string) {
	if convID == "" || s.web == nil || s.web.store == nil {
		return
	}
	if strings.TrimSpace(cmd) != "" {
		s.web.store.appendMsg(convID, convMessage{Role: "system", Kind: "cmd", Content: cmd})
	}
	if strings.TrimSpace(out) != "" {
		s.web.store.appendMsg(convID, convMessage{Role: "system", Kind: "cmd", Content: out})
	}
}

// webUnsupportedCommands 在 WebUI 里语义错位/无意义、必须显式拒绝的斜杠命令。
// 键为命令名（不带斜杠），值为指路文案。
//
// 背景（2026-12-30 审计）：这些命令的实现闭包捕获的是 TUI 的 *sessionID 与基座
// agent 的 a.Initial，而 WebUI 的会话历史在 webStore、每会话跑的是克隆实例
// （agentPool.forConv）。放它们执行的结果是「假成功」——回一句 ✓，实际什么都没变。
var webUnsupportedCommands = map[string]string{
	"reset":    "在 WebUI 里请用侧栏「+ 新建会话」开新会话（/reset 清的是 TUI 的会话内存，Web 历史不动）。",
	"new":      "在 WebUI 里请用侧栏「+ 新建会话」（/new 换的是 TUI 的 session id）。",
	"session":  "WebUI 的会话在左侧列表里，没有 TUI 那套 session id。",
	"sessions": "WebUI 的会话在左侧列表里，没有 TUI 那套 session id。",
	"fork":     "WebUI 暂无分叉会话；可让模型总结当前会话后新建会话继续。",
	"export":   "WebUI 暂无导出会话文件（/export 导的是 TUI 的会话 JSONL）。",
	"handoff":  "WebUI 暂无交接文档（/handoff 取的是 TUI 会话的当前任务与历史，会得到空上下文）。",
	"quit":     "WebUI 请直接关闭页面或点左下角「退出」。",
	"mouse":    "WebUI 没有鼠标上报开关（那是 TUI 终端选项）。",
	"color":    "WebUI 配色用右上角 🌙/☀️ 切换（/color 只作用于 TUI）。",
}

// dispatchWebCommand 尝试把消息当作斜杠命令执行。
// 命中返回（输出文本, true）；非命令返回 ("", false)。
// 未知命令也返回 true（提示「未知命令」），避免把 /xxx 当普通消息误发 LLM；
// 但 "/data/xxx/xxx 看看…" 这类以路径开头的消息不算命令（见 CommandRegistry.parseCommandLine）。
// convID 用于需要操作当前会话历史的命令（如 /compact）。
func (s *Server) dispatchWebCommand(msg, convID string) (string, bool) {
	trimmed := strings.TrimSpace(msg)
	if !strings.HasPrefix(trimmed, "/") {
		return "", false
	}
	if s.agent == nil || s.agent.Commands == nil {
		return "", false
	}
	// 慢命令先推一条即时提示（前端把 notice 渲染成系统行），避免界面长时间无反馈。
	if ack := s.agent.Commands.Ack(trimmed); ack != "" && convID != "" {
		s.emit(map[string]any{"type": "event", "event": "notice", "conversation_id": convID, "text": ack})
	}
	// 以下命令在 WebUI 语义错位/无意义（它们操作 TUI 的 *sessionID 与基座 agent 的
	// a.Initial，而 Web 会话历史在 webStore）——此前会**假成功**：回「✓ 会话已重置
	// （历史已清空）」，实际下一轮仍整段发给 LLM。这里明确拒绝并指路（2026-12-30 审计）。
	if name, _ := splitCommand(trimmed); name != "" {
		if hint, bad := webUnsupportedCommands[name]; bad {
			return fmt.Sprintf("✗ /%s 在 WebUI 不可用：%s", name, hint), true
		}
	}
	// /stop | /abort：按会话中止。必须打到本会话的克隆实例上 —— 基座 a 的
	// Running()/Abort() 判定不到克隆里正在跑的那一轮（此前回「当前没有正在运行的任务」）。
	if name, _ := splitCommand(trimmed); name == "stop" || name == "abort" {
		ag := s.agentFor(convID)
		if ag != nil && ag.Running() {
			ag.Abort()
			ag.ClearSteer()
			return "⏹ 已请求停止当前任务（当前步骤结束后退出）", true
		}
		return "当前没有正在运行的任务", true
	}
	// /queue：WebUI 有「打断 / 排队」开关（输入区底部），运行中直接发消息即可；
	// 走基座的 RequestKickoff 会在忙时撞 409 并给出两条相反反馈，故直接指路。
	if name, _ := splitCommand(trimmed); name == "queue" {
		return "WebUI 不需要 /queue：输入区底部有「打断 / 排队」开关，运行中直接发消息即可" +
			"（打断=注入当前循环，排队=本轮结束后自动发送）。", true
	}
	// /apikey <key>：Web 的斜杠命令原文会落进会话历史（webui.json）并随历史发给模型，
	// 明文密钥不该出现在这两处。只允许查看，改密钥请用设置面板/配置文件。
	if name, args := splitCommand(trimmed); name == "apikey" && strings.TrimSpace(args) != "" {
		return "✗ WebUI 不接受 /apikey <密钥>（会明文落进会话历史并随上下文发给模型）。" +
			"请用设置面板的供应商表单，或 /provider <baseURL> <key>。", true
	}
	// /compact 特判：Web 的会话历史在 webStore，需压缩当前会话并回写，
	// 而不是操作 agent 内存里的 a.Initial（那是 TUI/单会话语义）。
	if name, args := splitCommand(trimmed); name == "compact" {
		return s.compactWebConversation(convID, args), true
	}
	handled, out, err := s.agent.Commands.Dispatch(trimmed)
	if !handled {
		return "", false
	}
	if err != nil {
		return "✗ " + err.Error(), true
	}
	if strings.TrimSpace(out) == "" {
		return "✓ 命令已执行", true
	}
	return out, true
}

// splitCommand 拆出命令名与参数（"/compact 指引" → "compact", "指引"）。
func splitCommand(line string) (string, string) {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return "", ""
	}
	name := strings.TrimPrefix(fields[0], "/")
	args := ""
	if len(fields) > 1 {
		args = strings.TrimSpace(strings.TrimPrefix(line, fields[0]))
	}
	return name, args
}

// compactWebConversation 压缩指定 Web 会话的历史并回写。
// 会话历史不足或未启用压缩器时给出明确提示（不再「无反应」）。
func (s *Server) compactWebConversation(convID, customPrompt string) string {
	if s.agent == nil || s.agent.Compactor == nil {
		return "✗ 会话压缩未启用（启动时使用了 --no-compact）"
	}
	if convID == "" {
		return "✗ 无活动会话，无法压缩"
	}
	c := s.web.store.get(convID)
	if c == nil {
		return "✗ 会话不存在"
	}
	if len(c.Messages) <= 1 {
		return "✗ 消息不足，无需压缩"
	}
	// convMessage → agent.Message：与 agent 运行时同口径（conversationInitial，
	// 正文 + 工具交换成对消息）。只取 Content 会漏掉工具输出、估算严重偏低，
	// 会出现「状态栏早已超限、/compact 却说无需压缩」的矛盾。
	msgs := conversationInitial(c)
	est := agent.EstimateMessages(msgs)

	// 自定义摘要指引：临时包裹 Summarize
	comp := s.agent.Compactor
	origSummarize := comp.Summarize
	if strings.TrimSpace(customPrompt) != "" {
		cp := strings.TrimSpace(customPrompt)
		comp.Summarize = func(ms []agent.Message) (string, error) {
			base, err := origSummarize(ms)
			if err != nil {
				return "", err
			}
			return base + "\n\n额外要求：" + cp, nil
		}
		defer func() { comp.Summarize = origSummarize }()
	}

	newMsgs, err := comp.CompactForce(msgs, comp.KeepRecentTokens)
	if err != nil {
		return "✗ 压缩失败: " + err.Error()
	}
	cutOccurred := false
	for _, m := range newMsgs {
		if m.Kind == agent.KindSummary {
			cutOccurred = true
			break
		}
	}
	if !cutOccurred {
		return fmt.Sprintf("当前估算: %d tokens（%d 条消息）\n  无需压缩（消息结构不允许切分）", est, len(msgs))
	}
	// 回写会话历史
	out := make([]convMessage, 0, len(newMsgs))
	for _, m := range newMsgs {
		role := m.Role
		if role != "user" && role != "assistant" {
			role = "user" // 摘要等内部消息对前端按 user 呈现
		}
		out = append(out, convMessage{Role: role, Content: m.Content})
	}
	// 保留 appendNotice / appendCmdTimeline 写入的系统行（压缩提示、内部命令输出）：
	// 这些 Kind=notice|cmd 消息不在 newMsgs 里，重建历史时不能一并冲掉。
	if conv := s.web.store.get(convID); conv != nil {
		for _, m := range conv.Messages {
			if m.Role == "system" && (m.Kind == "notice" || m.Kind == "cmd") {
				out = append(out, m)
			}
		}
	}
	s.web.store.setMessages(convID, out)

	newEst := agent.EstimateMessages(newMsgs)
	reduced := est - newEst
	pct := 0.0
	if est > 0 {
		pct = float64(reduced) / float64(est) * 100
	}
	return fmt.Sprintf("当前估算: %d tokens（%d 条消息）\n✓ 已压缩: %d → %d tokens（节省 %d tokens, %.1f%%）",
		est, len(msgs), est, newEst, reduced, pct)
}

// chatOnce 普通对话：按会话维护历史，直接调 LLM（无工具循环）。
// 支持流式：底层 LLM 若实现 ChatStream，则逐分片通过 WS 广播。
func (s *Server) chatOnce(convID, msg string, atts []messageAttachment) (string, error) {
	client := s.agent.LLM
	if client == nil {
		return "", errString("LLM 未初始化")
	}
	// settingsView：模型/思考等级取运行时真值（set.Thinking 若用 store 里那份，
	// 从 TUI 改过 thinking 之后 chat 模式会按旧值发请求 —— 2026-12-30 审计）。
	set := s.settingsView()
	sys := set.System
	if strings.TrimSpace(sys) == "" {
		sys = "你是开阳（Mizar）的对话助手。直接、简洁地回答用户问题，用中文。"
	}
	// 组装历史：口径必须与 Agent 模式、状态栏估算一致（conversationInitial：
	// 正文 + 工具交换成对消息）。此前用老写法只取 m.Content——Kind=tool 的
	// 工具消息 Content 只是一行展示摘要（"✓ bash — …"），真实体积在
	// Args/Result/Reply 里，一旦会话从 Agent 模式切回 chat 模式，历史里
	// 的工具过程要么被当普通消息、要么体积严重缩水（与状态栏估算对不上）。
	// conversationInitial 会把工具交换还原成 assistant tool_call + user
	// tool_result 成对消息，与运行时真正发给 LLM 的字节同构。
	//
	// 截断放在 convMessage 层面（在展开之前）：一条工具消息此时还是单条，
	// 按 maxHist 取最近 N 条不会切断 tool_call/tool_result 配对；若等展开成
	// 成对 agent.Message 后再按条数截，可能留下孤立的 tool_call/result，
	// 走 client.Chat 路径时上游 OpenAI 协议会因配对断裂返回 400。
	maxHist := set.MaxHistory
	if maxHist <= 0 {
		maxHist = 50
	}
	msgs := []agent.Message{{Role: agent.RoleSystem, Content: sys}}
	if convID != "" {
		if c := s.web.store.get(convID); c != nil {
			hist := c.Messages
			if len(hist) > maxHist {
				hist = hist[len(hist)-maxHist:]
			}
			msgs = append(msgs, conversationInitial(&conversation{Messages: hist})...)
		}
	}
	msgs = append(msgs, agent.Message{Role: agent.RoleUser, Content: msg})

	var reply string
	var err error
	// 优先走 AIChatStream：wrapReply=false，返回纯文本（不包 agent 控制 JSON），
	// 且支持 system/参数覆盖；逐分片通过 WS 广播。
	if sl, ok := client.(interface {
		AIChatStream(llm.AIChatRequest, func(agent.StreamDelta)) (string, error)
	}); ok {
		// TopP 现在走 AIChatRequest（AIChatStream 原本连 applyParams 都不调，
		// 于是「改 top_p 在普通对话里毫无反应」—— 2026-12-30 审计）。
		req := llm.AIChatRequest{System: sys, Thinking: set.Thinking,
			Temperature: set.Temperature, TopP: set.TopP, MaxTokens: set.MaxTokens}
		for _, m := range msgs[1:] { // 跳过我们组装的 system，system 用 req.System 传
			req.Messages = append(req.Messages, llm.AIChatMsg{Role: m.Role, Content: m.Content})
		}
		reply, err = sl.AIChatStream(req, func(d agent.StreamDelta) {
			if d.Thinking != "" {
				s.broadcastStreamFor(convID, 0, d.Thinking, "thinking")
			}
			if d.Content != "" {
				s.broadcastStreamFor(convID, 0, d.Content, "reply")
			}
		})
	} else {
		reply, err = client.Chat(msgs)
	}
	if err != nil {
		return "", err
	}
	// 记录到会话
	if convID != "" {
		s.web.store.appendMsg(convID, convMessage{Role: "user", Content: msg, Attachments: atts})
		s.web.store.appendMsg(convID, convMessage{Role: "assistant", Content: reply})
		s.web.store.setMode(convID, "chat")
		s.maybeAutoTitle(convID)
	}
	return reply, nil
}

// handleWebRun POST /web/api/run {conversation_id,message} → Agent 模式（完整工具循环）
func (s *Server) handleWebRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		errJSON(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var body struct {
		ConversationID string `json:"conversation_id"`
		Message        string `json:"message"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Message) == "" {
		errJSON(w, http.StatusBadRequest, "message required")
		return
	}
	// 附件必须在展开前解析（见 handleWebChat 注释）
	atts := attachmentsFromRefs(body.Message)
	// @file: 引用展开（粘贴/拖入的附件随消息一起发送 → 模型据此读文件/图片）
	body.Message = expandFileRefs(body.Message)
	// 斜杠命令拦截：/compact、/list_plugins 等由命令注册表处理，不进入 Agent 循环。
	if out, ok := s.dispatchWebCommand(body.Message, body.ConversationID); ok {
		s.logf("web command: %s", truncateStr(body.Message, 80))
		// 自动开跑（见 RequestKickoff）：命令输出先用 notice 推出（本轮答复会被
		// kickoff 那一轮覆盖），再以 kickoff 作为输入继续走下面的 Agent 循环。
		kick := s.agent.Commands.TakeKickoff()
		s.appendCmdTimeline(body.ConversationID, body.Message, out)
		if kick == "" {
			writeJSON(w, http.StatusOK, map[string]any{"reply": out, "command": true, "command_display": true})
			return
		}
		if body.ConversationID != "" {
			s.emit(map[string]any{"type": "event", "event": "notice",
				"conversation_id": body.ConversationID, "text": out})
		}
		body.Message = kick
		atts = nil
	}
	s.logf("web agent.run (conv=%s): %s", body.ConversationID, truncateStr(body.Message, 80))

	// 同一会话串行、不同会话并发：每个会话用自己的 Agent 实例与独占锁。
	// 忙时返回 409（同一会话重复发才会命中），steer/abort 仍可实时生效。
	if !s.acquireRunFor(body.ConversationID) {
		errJSON(w, http.StatusConflict, "该会话正在处理上一条消息，请稍候或发送纠正消息")
		return
	}
	// 该会话专属的 Agent 实例（首次使用自动克隆，共享 LLM/插件/Jobs 等进程级服务）
	ag := s.agentFor(body.ConversationID)
	if ag == nil {
		s.releaseRunFor(body.ConversationID)
		errJSON(w, http.StatusInternalServerError, "agent 未初始化")
		return
	}
	// 记录本次运行的归属会话：WS 事件带 conversation_id，前端据此过滤避免串台。
	s.setRunConv(body.ConversationID)
	// 新一轮开始：清空该会话的事件回放缓冲（上一轮的增量已并入落盘历史）。
	// seq 不清零，保持单调，避免前端游标回退导致重复重放。
	if body.ConversationID != "" {
		s.evt.reset(body.ConversationID)
	}
	convID := body.ConversationID
	defer func() { s.setRunConv(""); s.releaseRunFor(convID) }()

	// Agent 模式复用会话历史：把该会话的正文 + 工具交换注入 a.Initial，
	// 使切换模式时上下文连续（修复"切 Agent 模式后列表无变化"的割裂感）。
	// 工具过程（Kind=tool）同样回灌——否则跨轮请求的历史里没有工具交换，前缀缓存
	// 每轮都在「上轮工具段」处断裂。见下方循环内的配对还原说明。
	if body.ConversationID != "" {
		if c := s.web.store.get(body.ConversationID); c != nil {
			ag.Initial = conversationInitial(c)
		}
	}

	// 工具调用过程落盘：模型说的一句说明（reason）+ 调用参数 + 真实输出。
	// 页面刷新后 /web/api/conversation 能读回这些过程，不再只剩一问一答。
	// 注意：回调在工具执行线程同步调用，webStore 内部只 append + 落盘，量小可接受。
	// callID/reply 一并落盘：跨轮恢复时用它们重建消息，才能与上轮真正发出的字节
	// 一致（否则 tool_calls[].id 与 assistant content 变化，前缀缓存从工具段起失效）。
	ag.OnToolExchange = func(tool, args, callID, reply, reason, out string, execErr error) {
		s.web.store.appendToolMsg(convID, tool, args, callID, reply, reason, out, execErr)
	}
	defer func() { ag.OnToolExchange = nil }()

	// 自动压缩/应急裁剪的可见提示：Web 路径用的是 agentPool 克隆实例，其
	// OnCompact/OnEmergencyTrim 默认 nil（Clone 显式清空），压缩只在后台静默
	// 落盘——于是状态栏显示 127%，会话里却没有任何提示。这里补齐：时间线留痕
	// （notice）+ 底部 toast（ui_notice），与 TUI/CLI 的可见反馈保持一致。
	if convID != "" {
		// 压缩全过程（开始/成功/退避/应急裁剪）都作为**系统消息落进会话历史**
		// （appendNotice：Kind=notice，进 /web/api/conversation 的持久化消息流，
		// 不进 LLM 上下文），同时广播 notice 事件让在线客户端即时渲染成一条
		// 「系统」气泡——不再走 toast（容易被划走/错过，用户反馈"没看到"）。
		// 切会话/刷新/翻页都能从历史里看到这些事件，压缩不再"静默发生"。
		ag.OnCompactStart = func(tokensBefore int) {
			s.appendNotice(convID, fmt.Sprintf("✂ 上下文达压缩阈值（约 %d tokens），正在压缩…", tokensBefore))
		}
		ag.OnCompact = func(summary string, dropped, tokensBefore int) {
			s.appendNotice(convID, fmt.Sprintf("✂ 上下文已自动压缩：摘要掉 %d 条历史消息（压缩前约 %d tokens）", dropped, tokensBefore))
		}
		// 压缩连续失败进入退避：提示用户自动压缩已停止、可手动 /compact。
		ag.OnCompactBackoff = func(fails, est int) {
			s.appendNotice(convID, fmt.Sprintf("⚠ 自动压缩连续 %d 次失败，本轮已暂停（当前约 %d tokens）。可发送 /compact 手动压缩，或由上下文溢出时自动兜底裁剪", fails, est))
		}
		ag.OnEmergencyTrim = func(pct, keptMsgs int) {
			s.appendNotice(convID, fmt.Sprintf("⚠ 上下文超限：已临时裁剪 %d%% 历史消息（保留 %d 条），原始记录仍完整保存在会话文件中", pct, keptMsgs))
		}
		defer func() {
			ag.OnCompactStart = nil
			ag.OnCompact = nil
			ag.OnCompactBackoff = nil
			ag.OnEmergencyTrim = nil
		}()
	}

	// 流式输出：把每步 LLM 的 reply 文本增量 + 思考过程通过 WS 广播给前端。
	// 用 StreamTextExtractor 提取可显示文本（剥掉控制 JSON / 工具调用 JSON）。
	// 每个会话的 Agent 实例各有自己的 OnLLMStream，闭包独占 extr/curStep，
	// 并发跑多个会话时互不干扰（共享一个实例才会串台）。
	var extr agent.StreamTextExtractor
	var curStep = -1
	ag.OnLLMStream = func(step int, d agent.StreamDelta) {
		if step != curStep {
			// 步骤切换：新的一步开始，重置提取器（工具调用后模型会重新输出）
			extr.Reset()
			curStep = step
		}
		// 显式传本会话 id：不能用 s.RunConv()（多会话并发时会被别的会话覆盖）。
		if d.Thinking != "" {
			s.broadcastStreamFor(convID, step, d.Thinking, "thinking")
		}
		if d.Content == "" {
			return
		}
		if inc := extr.Feed(d.Content); inc != "" {
			s.broadcastStreamFor(convID, step, inc, "reply")
		}
	}
	defer func() { ag.OnLLMStream = nil }()

	// 会话级运行归属：多会话并发时分不清「谁在跑」，用集合维护。
	s.markRunning(body.ConversationID, true)
	defer s.markRunning(body.ConversationID, false)

	s.runStartAt = time.Now()
	// 用户消息先落盘：这样本轮运行期间新增的 steer/排队消息能按正确顺序
	// 追加在它之后（此前是 Run 结束后才写 user+assistant，导致 steer 消息
	// 排在用户原始提问之前，历史顺序错乱）。
	if body.ConversationID != "" {
		s.web.store.appendMsg(body.ConversationID, convMessage{Role: "user", Content: body.Message,
			Attachments: atts})
		s.web.store.setMode(body.ConversationID, "agent")
	}
	reply, err := ag.Run(body.Message)
	s.recordLLMUsage()
	// 本轮里 Agent 若压缩/裁剪过历史（上下文溢出兜底），把新历史回写给 Web 存储。
	// 不回写的后果：下一轮又按原样历史重建请求 → 每发一条都白撞一次 400，
	// 用户看到的是「发消息没反应」（线上 400 就是这么一条条攒出来的）。
	if body.ConversationID != "" && ag.HistoryTrimmed() {
		s.persistTrimmedHistory(body.ConversationID, ag.Initial)
	}
	// 本轮结束：草稿已并入正式答复（落盘历史），清掉临时文件。
	// ⚠ 成功路径的 assistant 消息必须**先落盘再广播 run_done**：
	// 前端收到 run_done 会立刻补发排队消息并刷新历史，若答复还没写进
	// webstore，用户会看到「上一条的最终答复迟迟不出/刷新后消失，
	// 下一条排队消息先跑了出去」。
	if err == nil && body.ConversationID != "" {
		s.web.store.appendMsg(body.ConversationID, convMessage{Role: "assistant", Content: reply})
		s.maybeAutoTitle(body.ConversationID)
	}
	if body.ConversationID != "" {
		s.draft.finish(body.ConversationID)
		// 广播「本轮结束」：页面在后台被系统杀掉/刷新时，发起请求的那个标签页
		// 已经收不到 HTTP 响应，只能靠这条事件知道「跑完了，该刷新历史了」。
		s.emit(map[string]any{
			"type": "event", "event": "run_done", "conversation_id": body.ConversationID,
			"aborted": errors.Is(err, agent.ErrAborted), "ok": err == nil,
		})
	}
	if err != nil {
		// 用户主动停止（/stop、中止按钮）不是错误：返回 200 + aborted 标记，
		// 前端据此显示「已停止」而不是一条刺眼的报错。
		if errors.Is(err, agent.ErrAborted) {
			writeJSON(w, http.StatusOK, map[string]any{"reply": "", "aborted": true})
			return
		}
		errJSON(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"reply": reply})
}

// persistTrimmedHistory 把 Agent 自己在溢出兜底时改写过的会话历史写回 webStore。
//
// 与 /compact 命令的区别：那条路是用户显式要求；这里处理的是 Agent 内部裁剪
// （摘要 + 丢弃前半段）后的结果。不回写的后果很实在：下一轮又从原样历史重建
// 请求 → 每发一条都白撞一次 400（线上那一串 400 就是这么攒出来的）。
//
// 转换方向与 conversationInitial 互逆：工具交换那一对（assistant tool_call +
// user tool_result）合并回一条 Kind=tool，其余正文原样落盘。
func (s *Server) persistTrimmedHistory(convID string, msgs []agent.Message) {
	out := make([]convMessage, 0, len(msgs))
	for i := 0; i < len(msgs); i++ {
		m := msgs[i]
		if m.Kind == agent.KindToolCall && len(m.ToolCalls) > 0 {
			tc := m.ToolCalls[0]
			cm := convMessage{Role: "assistant", Kind: "tool", Tool: tc.Name, Args: tc.Args,
				CallID: tc.ID, Reply: m.Content}
			// 紧随其后的 tool_result 才是「结果」，配不成对就只留调用侧。
			if i+1 < len(msgs) && msgs[i+1].Kind == agent.KindToolResult {
				raw, errOut := splitToolResultContent(msgs[i+1].Content)
				cm.Result, cm.Err = raw, errOut
				i++
			}
			cm.Content = toolSummary(cm)
			out = append(out, cm)
			continue
		}
		if m.Kind == agent.KindToolResult {
			continue // 孤儿 tool_result（前缀被裁掉）：丢掉，否则重建时配对不上
		}
		if m.Role != agent.RoleUser && m.Role != agent.RoleAssistant {
			continue // system 由 server 自己拼，不落进会话正文
		}
		out = append(out, convMessage{Role: m.Role, Content: m.Content})
	}
	// 保留本轮运行中 appendNotice / appendCmdTimeline 写入的系统行（Kind=notice|cmd
	// 不在 ag.Initial 里，改写历史时不能一并冲掉——它们要留在时间线上供用户回看）。
	if conv := s.web.store.get(convID); conv != nil {
		for _, m := range conv.Messages {
			if m.Role == "system" && (m.Kind == "notice" || m.Kind == "cmd") {
				out = append(out, m)
			}
		}
	}
	if len(out) == 0 {
		return
	}
	s.web.store.setMessages(convID, out)
}

// splitToolResultContent 从 "工具结果: {json}" 里取回 Output / Error。
// 解析不出来就原样当 Output（宁可内容重复一层，也不要丢信息）。
func splitToolResultContent(content string) (output, errMsg string) {
	body := strings.TrimPrefix(content, "工具结果: ")
	var tr struct {
		Output string `json:"output"`
		Error  string `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &tr); err != nil {
		return body, ""
	}
	return tr.Output, tr.Error
}

// handleWebAbort POST /web/api/abort// handleWebAbort POST /web/api/abort
// 中止当前运行，并丢弃尚未被消费的 steer——否则停止后残留的纠正消息会被
// 下一次 Run 当作待注入消息消费（表现为「停止后新任务莫名其妙换了方向」）。
func (s *Server) handleWebAbort(w http.ResponseWriter, r *http.Request) {
	// 按会话中止：多会话并发时不能把别人的循环一起停掉
	var body struct {
		ConversationID string `json:"conversation_id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	ag := s.agentFor(body.ConversationID)
	if ag != nil {
		ag.Abort()
		ag.ClearSteer()
	} else {
		s.agent.Abort()
		s.agent.ClearSteer()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleWebSteer POST /web/api/steer  { "content": "纠正消息", "conversation_id": "<必填>" }
// 响应 { ok, running }：running=false 表示当前没有活跃循环（或活跃循环属于别的会话），
// 该消息不会被消费，前端应改作新任务补发（避免用户刚发的纠正被静默丢弃/串到别的会话）。
func (s *Server) handleWebSteer(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Content        string `json:"content"`
		ConversationID string `json:"conversation_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Content) == "" {
		errJSON(w, http.StatusBadRequest, "content required")
		return
	}
	// 纠正消息必须指定会话，且该会话自己真有活跃循环：
	// 绝不能用全局 runLive() 兜底——A 在跑、用户切到 B 发消息时，若前端误走
	// /web/api/steer（例如服务端 runningConvs 轮询有延迟），全局判断会让
	// B 的消息被当成「用户快速纠正」注入 A 的循环，造成跨会话串台。
	// 注意：非 Web 入口（/v1、/rpc）直接跑模板实例，不存在多会话归属，仍允许空 id。
	if body.ConversationID != "" && !s.runLiveFor(body.ConversationID) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "running": false})
		return
	}
	ag := s.agentFor(body.ConversationID)
	if ag == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "running": false})
		return
	}
	running := ag.Running()
	if running {
		ag.Steer(body.Content)
		// 落盘到会话历史：否则刷新页面后这条纠正消息就不见了（只有内存里被循环消费）。
		s.web.store.appendMsg(body.ConversationID, convMessage{Role: "user", Content: body.Content,
			Attachments: attachmentsFromRefs(body.Content)})
		s.logf("web agent.steer (conv=%s): %s", body.ConversationID, truncateStr(body.Content, 80))
	} else {
		s.logf("web agent.steer (conv=%s, no active run, deferred): %s", body.ConversationID, truncateStr(body.Content, 80))
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "running": running})
}

// handleSettings GET/POST /web/api/settings → 模型 + 对话参数
func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	st := s.web.store
	switch r.Method {
	case http.MethodGet:
		// settingsView：模型与思考等级以运行时为准（真源是 config.json 与 LLM 客户端），
		// 与 /web/api/me、/web/api/status 共用同一份视图，避免三个接口各说各话。
		writeJSON(w, http.StatusOK, map[string]any{
			"settings": s.settingsView(),
			"model":    s.agent.Model(),
		})
	case http.MethodPost:
		// 局部合并：请求体里只出现的字段才覆盖，其余保持原值。
		// 顶部快捷选模型/思考等级只 POST 一个字段，若直接整体替换，
		// 温度、历史条数、系统提示等会被悄悄清空。
		var patch map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
			errJSON(w, http.StatusBadRequest, "invalid json")
			return
		}
		v, merr := mergeSettings(st.getSettings(), patch)
		if merr != nil {
			errJSON(w, http.StatusBadRequest, merr.Error())
			return
		}
		// 空模型 = 保持当前
		if strings.TrimSpace(v.Model) == "" {
			v.Model = s.agent.Model()
		}
		// 工作空间根目录：空=默认；非空必须是可创建/可写的绝对路径。
		root, rerr := validateWorkspaceRoot(v.WorkspaceRoot)
		if rerr != nil {
			errJSON(w, http.StatusBadRequest, rerr.Error())
			return
		}
		v.WorkspaceRoot = root
		st.saveSettings(v)
		// 应用到 LLM 客户端
		s.applySettings(v)
		// 模型与思考等级持久化到 config.json（TUI 与 WebUI 共用的唯一真源），
		// 否则 WebUI 设置只在内存/webui.json 生效，重启或切到 TUI 就丢失。
		if v.Thinking != "" || v.Model != "" {
			if cfg, err := config.LoadForWrite(config.DefaultPath()); err == nil {
				changed := false
				if v.Thinking != "" && cfg.ThinkingLevel != v.Thinking {
					cfg.ThinkingLevel = v.Thinking
					changed = true
				}
				if v.Model != "" && cfg.Model != v.Model {
					cfg.Model = v.Model
					changed = true
				}
				if changed {
					if err := config.Save(config.DefaultPath(), cfg); err != nil {
						s.logf("WebUI 设置持久化失败: %v", err)
					}
				}
			}
		}
		// 应用缓存命中率提示开关（进程级）
		s.setCacheMissEnabled(v.ShowCacheMiss)
		// 回吐「合并后」的完整设置（含未提交的字段），否则前端 curSettings 会被
		// 这次局部提交覆盖成只剩 model，下次保存就把温度/托底等参数悄悄清空。
		resp := map[string]any{"ok": true, "settings": s.settingsView(), "model": s.agent.Model()}
		// 窗口配置冲突提示（供应商覆盖 vs 全局）：保存设置时顺带给前端一条 warning。
		if ws := s.contextWindowWarnings(); len(ws) > 0 {
			resp["warnings"] = ws
		}
		writeJSON(w, http.StatusOK, resp)
	default:
		errJSON(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// mergeSettings 把局部补丁合并到已有设置上（未出现的字段保持原值）。
func mergeSettings(cur webSettings, patch map[string]json.RawMessage) (webSettings, error) {
	base, err := json.Marshal(cur)
	if err != nil {
		return cur, err
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(base, &m); err != nil {
		return cur, err
	}
	if m == nil {
		m = make(map[string]json.RawMessage, len(patch))
	}
	for k, v := range patch {
		m[k] = v
	}
	merged, err := json.Marshal(m)
	if err != nil {
		return cur, err
	}
	var out webSettings
	if err := json.Unmarshal(merged, &out); err != nil {
		return cur, err
	}
	return out, nil
}

// applySettings 把设置应用到 LLM 客户端（模型 + 参数 + 思考等级）。
// 空字段跳过（不覆盖启动时来自 config.json 的默认值）。
func (s *Server) applySettings(v webSettings) {
	type modelSwitcher interface{ SetModel(string) }
	type paramSetter interface{ SetParams(*llm.ChatParams) }
	type thinkingSetter interface{ SetThinking(string) }
	// 模型切换
	if v.Model != "" {
		if ms, ok := s.agent.LLM.(modelSwitcher); ok {
			ms.SetModel(v.Model)
		}
	}
	// 参数设置：无条件写入（nil 即「清除该覆盖」，回到服务器默认）。
	// 此前是「三参数全 nil 就整段跳过」→ 用户清空温度/max_tokens 后旧值仍在下发，
	// Agent 模式与 chat 模式行为还不一致（2026-12-30 审计）。
	if ps, ok := s.agent.LLM.(paramSetter); ok {
		ps.SetParams(&llm.ChatParams{
			Temperature: v.Temperature,
			TopP:        v.TopP,
			MaxTokens:   v.MaxTokens,
		})
	}
	// 思考等级（空串跳过，不覆盖 config.json 的 thinking_level）
	if v.Thinking != "" {
		if ts, ok := s.agent.LLM.(thinkingSetter); ok {
			ts.SetThinking(v.Thinking)
		}
	}
	// 换模型后必须重算上下文窗口（模型专属 → provider 覆盖 → 全局 → 默认）。
	// 否则 WebUI 选了个 32K 的模型，压缩触发线仍按上一个模型的 1M 算 → 撞 400。
	if s.agent.Compactor != nil {
		if cfg, err := config.Load(config.DefaultPath()); err == nil && cfg != nil {
			s.agent.Compactor.TuneForWindow(cfg.EffectiveContextWindow(s.agent.Model(), cfg.ActiveProviderWindow()))
		}
	}
}

// handleModelsList GET /web/api/models → 从供应商拉取可用模型清单
func (s *Server) handleModelsList(w http.ResponseWriter, r *http.Request) {
	baseURL, apiKey := s.agent.LLMInfo()
	models, err := config.ListModels(baseURL, apiKey, s.agent.LLMUserAgent())
	if err != nil {
		// 拉取失败不阻断：返回当前模型 + 错误提示
		writeJSON(w, http.StatusOK, map[string]any{
			"models":  []string{s.agent.Model()},
			"current": s.agent.Model(),
			"error":   err.Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"models":  models,
		"current": s.agent.Model(),
	})
}

// ApplyStoredSettings 启动时应用持久化的 Web UI 设置（模型/参数/思考等级）。
func (s *Server) ApplyStoredSettings() {
	if s.web == nil {
		return
	}
	v := s.web.store.getSettings()
	// 模型与思考等级以 config.json 为唯一真源（agent 启动时已把 cfg.Model /
	// cfg.ThinkingLevel 应用到 LLM 客户端）。这里不再用 webstore 里的旧值覆盖，
	// 否则 WebUI 存过的旧模型/旧等级会在每次启动时把 config.json 的设置打回去。
	v.Model = ""
	v.Thinking = ""
	s.applySettings(v)
	// 缓存命中率提示开关也在 webstore 里：此前只在 POST 设置时生效，
	// 重启后静默失效（2026-12-30 审计）。
	s.setCacheMissEnabled(v.ShowCacheMiss)
}

// setCacheMissEnabled 设置缓存命中率下跌提示开关（进程级）。
//
// 2026-11-15 审计修复：此前是空操作（`_ = v`），WebUI 又没有对应开关 →
// show_cache_miss 字段形同虚设。现在真正落到 agent 包的进程级开关上。
func (s *Server) setCacheMissEnabled(v bool) {
	agent.SetCacheMissNoticeEnabled(v)
}

// errString 简单 error 包装。
type errString string

func (e errString) Error() string { return string(e) }
