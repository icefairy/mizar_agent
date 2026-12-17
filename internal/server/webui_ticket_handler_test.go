package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func newTicketTestServer(t *testing.T) *Server {
	cfg := NewConfig(":0", "")
	cfg.Web.Enabled = true
	cfg.Web.Username = "admin"
	cfg.Web.Password = "secret"
	return &Server{
		cfg: cfg,
		web: newWebUI(filepath.Join(t.TempDir(), "webui.json")),
		mux: http.NewServeMux(),
	}
}

func TestHandleWebLoginTicket(t *testing.T) {
	s := newTicketTestServer(t)
	ticket := s.web.newOneTimeToken()

	// 首次：302 跳到干净地址 + 写入 session cookie
	r := httptest.NewRequest(http.MethodGet, "/web/login-ticket?ticket="+ticket, nil)
	w := httptest.NewRecorder()
	s.handleWebLoginTicket(w, r)
	if w.Code != http.StatusFound {
		t.Fatalf("first use status = %d, want 302", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != "/web/" {
		t.Fatalf("Location = %q, want /web/ (no ticket in URL)", loc)
	}
	cookies := w.Result().Cookies()
	var sess string
	for _, c := range cookies {
		if c.Name == webCookieName {
			sess = c.Value
		}
	}
	if sess == "" {
		t.Fatal("first use must set session cookie")
	}
	if _, ok := s.web.validSession(sess); !ok {
		t.Fatal("issued cookie token must be a valid session")
	}

	// 二次：同一 ticket 不得再建会话（用后即焚，防重放）
	r2 := httptest.NewRequest(http.MethodGet, "/web/login-ticket?ticket="+ticket, nil)
	w2 := httptest.NewRecorder()
	s.handleWebLoginTicket(w2, r2)
	for _, c := range w2.Result().Cookies() {
		if c.Name == webCookieName {
			t.Fatal("replayed ticket must not set a session cookie")
		}
	}

	// 无效 ticket：不写 cookie
	r3 := httptest.NewRequest(http.MethodGet, "/web/login-ticket?ticket=bogus", nil)
	w3 := httptest.NewRecorder()
	s.handleWebLoginTicket(w3, r3)
	for _, c := range w3.Result().Cookies() {
		if c.Name == webCookieName {
			t.Fatal("invalid ticket must not set a session cookie")
		}
	}
}
