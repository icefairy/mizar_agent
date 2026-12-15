package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeFeishu 一个最小可用的飞书开放平台替身：只实现自检用到的三个接口。
type fakeFeishu struct {
	tokenCalls atomic.Int32
	wsStatus   atomic.Int32 // /callback/ws/endpoint 的 code
	srv        *httptest.Server
}

func newFakeFeishu(t *testing.T, wsCode int) *fakeFeishu {
	t.Helper()
	f := &fakeFeishu{}
	f.wsStatus.Store(int32(wsCode))
	mux := http.NewServeMux()
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", func(w http.ResponseWriter, r *http.Request) {
		f.tokenCalls.Add(1)
		json.NewEncoder(w).Encode(map[string]any{
			"code": 0, "tenant_access_token": "t-fake", "expire": 7200,
		})
	})
	mux.HandleFunc("/open-apis/bot/v3/info", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			json.NewEncoder(w).Encode(map[string]any{"code": 99991663, "msg": "bad token"})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"code": 0, "bot": map[string]any{"open_id": "ou_bot", "app_name": "Mizar"},
		})
	})
	mux.HandleFunc("/callback/ws/endpoint", func(w http.ResponseWriter, r *http.Request) {
		code := int(f.wsStatus.Load())
		if code != 0 {
			json.NewEncoder(w).Encode(map[string]any{"code": code, "msg": "AuthFailed"})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{
				"URL":          "wss://msg.feishu.cn/ws?device_id=d1&service_id=100",
				"ClientConfig": map[string]any{"PingInterval": 120},
			},
		})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeFeishu) adapter(t *testing.T) *FeishuAdapter {
	t.Helper()
	cfg := &FeishuConfig{Enabled: true, AppID: "cli_x", AppSecret: "sec", BaseURL: f.srv.URL}
	return NewFeishu(cfg, "feishu", nil, func(string, ...any) {})
}

// 扫码创建的应用（飞书已代配权限/事件/长连接）跑自检应当三项全绿，
// 这样 -gw-scan 就能直接告诉用户「不用去后台了」。
func TestPreflightAllGreen(t *testing.T) {
	f := newFakeFeishu(t, 0)
	ad := f.adapter(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	pf := ad.Preflight(ctx)
	if !pf.TokenOK {
		t.Fatalf("凭据应可用: %v", pf.TokenErr)
	}
	if !pf.WSOK {
		t.Fatalf("长连接地址应能拿到: %v", pf.WSErr)
	}
	if !pf.Ready() {
		t.Fatal("三项全通应判为就绪")
	}
	if pf.BotName != "Mizar" || pf.BotOpenID != "ou_bot" {
		t.Fatalf("机器人身份错: %+v", pf)
	}
	// token 只该取一次（缓存生效），否则自检会给开放平台刷 3 次请求
	if n := f.tokenCalls.Load(); n != 1 {
		t.Fatalf("token 应缓存复用，实际取了 %d 次", n)
	}
}

// 手动建的老应用：凭据可用但订阅方式不是长连接 → 就绪=false，且能给出可执行提示。
func TestPreflightWSRejectedIsNotReady(t *testing.T) {
	f := newFakeFeishu(t, 514)
	ad := f.adapter(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	pf := ad.Preflight(ctx)
	if !pf.TokenOK {
		t.Fatalf("凭据本身是好的: %v", pf.TokenErr)
	}
	if pf.WSOK {
		t.Fatal("长连接失败时不该判为可用")
	}
	if pf.Ready() {
		t.Fatal("长连接不通就不能算就绪")
	}
	if hint := WSHint(pf.WSErr); !strings.Contains(hint, "使用长连接接收事件") {
		t.Fatalf("应给出改订阅方式的提示: %q", hint)
	}
}

// 凭据都不对时：只报凭据错，不去猜长连接（也不该多打两次无用请求）。
func TestPreflightBadCredentials(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"code": 10003, "msg": "invalid param"})
	}))
	defer srv.Close()
	cfg := &FeishuConfig{Enabled: true, AppID: "bad", AppSecret: "bad", BaseURL: srv.URL}
	ad := NewFeishu(cfg, "feishu", nil, func(string, ...any) {})

	pf := ad.Preflight(context.Background())
	if pf.TokenOK {
		t.Fatal("凭据错时不该判为可用")
	}
	if pf.TokenErr == nil || !strings.Contains(pf.TokenErr.Error(), "10003") {
		t.Fatalf("应带回飞书的错误码: %v", pf.TokenErr)
	}
	if pf.WSOK {
		t.Fatal("凭据没过就不该判长连接可用")
	}
	if pf.BotName != "" {
		t.Fatalf("凭据没过不该有机器人身份: %+v", pf)
	}
}
