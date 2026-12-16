package gateway

// 飞书应用「扫码创建」——对齐飞书官方 SDK 的 register_app 设备码流程。
//
// 官方 SDK（lark_oapi.scene.registration / oapi-sdk-go）走的是同一个 HTTP 协议：
//
//	POST {accounts}/oauth/v1/app/registration   （form-urlencoded，无鉴权头）
//	  action=init                                            → supported_auth_methods
//	  action=begin&archetype=PersonalAgent&auth_method=client_secret → device_code + verification_uri_complete
//	  action=poll&device_code=...                            → 未授权时 error=authorization_pending，
//	                                                          授权成功后返回 client_id / client_secret
//
// 扫码的人在飞书里确认后就等于「创建了一个自建应用」，我们把返回的
// client_id/client_secret 写进 gateway.json，省掉手动去开发者后台建应用、
// 复制凭据这一步。域名分租户：国内 accounts.feishu.cn，国际版 accounts.larksuite.com，
// 用户扫了国内域名但属于 Lark 租户时，响应里会带 user_info.tenant_brand=lark，
// 这时要切到国际版域名重新 poll（官方 SDK 就是这么做的）。

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// 扫码建应用的账号域名。
const (
	feishuAccounts = "https://accounts.feishu.cn"
	larkAccounts   = "https://accounts.larksuite.com"
)

// 在 IM 里驱动 Agent 所需的应用权限（发消息/收消息/看会话信息）。
// 扫码创建出来的应用未必全都自带，缺权限时发消息会报 99991672 之类的
// scope 错误——照着这个清单去开发者后台「权限管理」里补开、再发布一版即可。
var feishuScopes = []string{
	"im:message",
	"im:message:send_as_bot",
	"im:message.group_at_msg",
	"im:chat:readonly",
}

// Scopes 返回所需权限清单（文档与诊断输出用）。
func Scopes() []string { return append([]string{}, feishuScopes...) }

// AuthLink 生成「一键授权」链接：用户在浏览器点一次确认即可批量开通
// 权限 scope，**即时生效**，无需发版（自建应用场景下开发者和管理员是同一人，
// 没有额外审批节点）。
//
// 链接格式（飞书官方支持）：
//
//	https://open.feishu.cn/app/{appId}/auth?q=scope1,scope2,...&op_from=openapi&token_type=tenant
//
// 这是把「去开发者后台逐项勾选权限」压缩成「点一次链接」的关键一步——
// 手动勾选容易漏（漏一个 scope 发消息就报 99991672），链接一次全开。
func AuthLink(appID, domain string, scopes []string) string {
	if len(scopes) == 0 {
		scopes = feishuScopes
	}
	base := feishuBases["feishu"]
	if strings.ToLower(strings.TrimSpace(domain)) == "lark" {
		base = feishuBases["lark"]
	}
	return fmt.Sprintf("%s/app/%s/auth?q=%s&op_from=openapi&token_type=tenant",
		base, appID, strings.Join(scopes, ","))
}

// ScanResult 扫码建应用的产物。
type ScanResult struct {
	AppID     string
	AppSecret string
	Domain    string // feishu | lark
	OpenID    string // 扫码人 open_id（可直接填进白名单）
}

// ScanAppOptions 扫码流程参数。
type ScanAppOptions struct {
	// Domain 期望的域名（"feishu"/"lark"），空=feishu。用户扫错域名时会自动切换。
	Domain string
	// AppName 预填的应用名（飞书创建页里可改），空=默认。
	AppName string
	// OnQR 拿到扫码 URL 时回调（终端里打印给用户）。
	OnQR func(url string, expiresIn int)
	// OnStatus 状态变化回调（polling / slow_down / domain_switched）。
	OnStatus func(status string)
	// Timeout 整体等待上限，0=默认 10 分钟。
	Timeout time.Duration
}

// ScanApp 走设备码流程创建一个飞书自建应用，阻塞直到用户扫码确认或超时。
func ScanApp(ctx context.Context, o ScanAppOptions) (*ScanResult, error) {
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Minute
	}
	base := feishuAccounts
	if strings.ToLower(o.Domain) == "lark" {
		base = larkAccounts
	}
	client := &http.Client{Timeout: 20 * time.Second}

	post := func(base string, form url.Values) (map[string]any, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/oauth/v1/app/registration",
			strings.NewReader(form.Encode()))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			// 飞书在「业务失败」时也用 HTTP 400（如 poll 阶段的 authorization_pending
			// 20094、begin 阶段参数不支持 20103）。body 仍是可解析的 JSON，交给上层按
			// error 字段分支处理；解析不出来才当传输层错误。
			var out map[string]any
			if json.Unmarshal(raw, &out) != nil || out["error"] == nil {
				return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncate(string(raw), 200))
			}
			return out, nil
		}
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, fmt.Errorf("响应解析失败: %v (%s)", err, truncate(string(raw), 200))
		}
		return out, nil
	}

	// 1) init：确认支持 client_secret 这种凭据形式
	initRes, err := post(base, url.Values{"action": {"init"}})
	if err != nil {
		return nil, fmt.Errorf("初始化扫码流程失败: %w", err)
	}
	if methods, ok := initRes["supported_auth_methods"].([]any); ok {
		supported := false
		for _, m := range methods {
			if m == "client_secret" {
				supported = true
			}
		}
		if !supported {
			return nil, fmt.Errorf("该域名不支持 client_secret 授权方式: %v", methods)
		}
	}

	// 2) begin：拿设备码与扫码 URL
	form := url.Values{
		"action":      {"begin"},
		"archetype":   {"PersonalAgent"},
		"auth_method": {"client_secret"},
		// 只能传单个值：飞书服务端对逗号分隔的多值直接报
		// error=invalid_request / code=20103（"request user info is unsupported"）。
		// 官方 SDK（lark-oapi python）同样是只传 open_id。
		"request_user_info": {"open_id"},
	}
	if o.AppName != "" {
		form.Set("name", o.AppName)
	}
	scopes := append([]string{}, feishuScopes...)
	form.Set("scopes", strings.Join(scopes, ","))
	beginRes, err := post(base, form)
	if err != nil {
		return nil, fmt.Errorf("发起扫码授权失败: %w", err)
	}
	deviceCode, _ := beginRes["device_code"].(string)
	if deviceCode == "" {
		if e := errStr(beginRes); e != "" {
			return nil, fmt.Errorf("发起扫码授权失败: %s %s", e, errDesc(beginRes))
		}
		return nil, fmt.Errorf("响应里没有 device_code: %v", beginRes)
	}
	interval := asInt(beginRes["interval"], 5)
	expiresIn := asInt(beginRes["expires_in"], 600)
	qrURL, _ := beginRes["verification_uri_complete"].(string)
	if qrURL == "" {
		qrURL, _ = beginRes["verification_uri"].(string)
	}
	// 与官方 SDK 一致地补上来源标记，飞书创建页据此区分入口。
	if u, err := url.Parse(qrURL); err == nil {
		q := u.Query()
		q.Set("from", "sdk")
		q.Set("tp", "sdk")
		q.Set("source", "mizar/"+versionTag())
		if o.AppName != "" {
			q.Set("name", o.AppName)
		}
		u.RawQuery = q.Encode()
		qrURL = u.String()
	}
	if o.OnQR != nil {
		o.OnQR(qrURL, expiresIn)
	}

	// 3) poll：等设备码换取凭据
	deadline := time.Now().Add(o.Timeout)
	if expiresIn > 0 {
		if d := time.Now().Add(time.Duration(expiresIn) * time.Second); d.Before(deadline) {
			deadline = d
		}
	}
	domainSwitched := false
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		res, err := post(base, url.Values{"action": {"poll"}, "device_code": {deviceCode}})
		if err != nil {
			return nil, err
		}
		// 成功：拿到 client_id/client_secret
		clientID, _ := res["client_id"].(string)
		clientSecret, _ := res["client_secret"].(string)
		if clientID != "" && clientSecret != "" {
			domain := "feishu"
			if base == larkAccounts {
				domain = "lark"
			}
			out := &ScanResult{AppID: clientID, AppSecret: clientSecret, Domain: domain}
			if ui, ok := res["user_info"].(map[string]any); ok {
				out.OpenID, _ = ui["open_id"].(string)
			}
			return out, nil
		}
		// 租户属于国际版但连了国内域名：切域名继续 poll
		if ui, ok := res["user_info"].(map[string]any); ok && ui["tenant_brand"] == "lark" && !domainSwitched {
			base = larkAccounts
			domainSwitched = true
			if o.OnStatus != nil {
				o.OnStatus("domain_switched")
			}
			continue
		}
		switch errStr(res) {
		case "authorization_pending":
			if o.OnStatus != nil {
				o.OnStatus("polling")
			}
		case "slow_down":
			interval += 5
			if o.OnStatus != nil {
				o.OnStatus("slow_down")
			}
		case "access_denied":
			return nil, fmt.Errorf("用户在飞书里拒绝了授权")
		case "expired_token":
			return nil, fmt.Errorf("二维码已过期，请重新执行")
		default:
			return nil, fmt.Errorf("扫码授权失败: %s %s", errStr(res), errDesc(res))
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(interval) * time.Second):
		}
	}
	return nil, fmt.Errorf("等待扫码超时（%s）", o.Timeout)
}

func errStr(m map[string]any) string {
	s, _ := m["error"].(string)
	return s
}

func errDesc(m map[string]any) string {
	s, _ := m["error_description"].(string)
	return s
}

func asInt(v any, def int) int {
	if f, ok := v.(float64); ok && f > 0 {
		return int(f)
	}
	return def
}

// versionTag 设备码 URL 里带来源版本。由 main 在启动时注入，避免
// gateway 包反向依赖 main。
var versionTagHolder string

// SetVersion 注入版本号（启动时调用一次）。
func SetVersion(v string) { versionTagHolder = v }

func versionTag() string {
	if versionTagHolder == "" {
		return "gateway"
	}
	return versionTagHolder
}

// randomToken 生成一个短随机串（任务 id / 临时 key 用）。
func randomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
