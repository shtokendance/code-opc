package pm

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/pkg/dbid"
)

type oauthPendingState struct {
	wsID      string
	userID    string
	expiresAt time.Time
}

var (
	oauthStatesMu sync.Mutex
	oauthStates   = map[string]oauthPendingState{}
)

func envFirstNonEmpty(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func (s *Service) isUserOAuthConfigured(ctx context.Context, wsID, userID, providerID string) bool {
	if providerID != "feishu_project" {
		return false
	}
	appID, appSecret := s.resolveFeishuOAuthApp(ctx, wsID, userID)
	return appID != "" && appSecret != ""
}

func resolveOAuthCredentialsFromConnection(hasConnection bool, connAppID, connAppSecret string) (appID, appSecret string) {
	if hasConnection {
		id := strings.TrimSpace(connAppID)
		sec := strings.TrimSpace(connAppSecret)
		if id != "" && sec != "" {
			return id, sec
		}
		return "", ""
	}
	return envFirstNonEmpty("FEISHU_OAUTH_APP_ID", "FEISHU_APP_ID"),
		envFirstNonEmpty("FEISHU_OAUTH_APP_SECRET", "FEISHU_APP_SECRET")
}

func (s *Service) resolveFeishuOAuthApp(ctx context.Context, wsID, userID string) (appID, appSecret string) {
	// 1. Workspace/account-bound provider instance credentials are the source of truth
	// when a connection exists; do not fall back to server env vars if App ID/Secret
	// were intentionally omitted on the configured Feishu Project instance.
	if s.pool != nil && (wsID != "" || userID != "") {
		connID := s.firstConnectionIDForWorkspace(ctx, wsID, userID, "feishu_project")
		if connID != "" {
			var enc []byte
			if err := s.pool.QueryRow(ctx, `SELECT config_encrypted FROM pm_connection WHERE id = $1::uuid`, connID).Scan(&enc); err == nil {
				if cfg, openErr := s.openConfig(enc); openErr == nil {
					return resolveOAuthCredentialsFromConnection(true, cfg.AppID, cfg.AppSecret)
				}
			}
			return "", ""
		}
	}
	// 2. Legacy server-level environment fallback (only when no DB connection exists).
	return resolveOAuthCredentialsFromConnection(false, "", "")
}

func (s *Service) startFeishuOAuth(w http.ResponseWriter, r *http.Request) {
	userID := r.Header.Get("X-User-ID")
	if userID == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	wsID, err := s.resolveMemberWorkspaceID(r.Context(), s.requestWorkspaceID(r), userID)
	if err != nil {
		writeServiceErr(w, http.StatusForbidden, err)
		return
	}
	appID, appSecret := s.resolveFeishuOAuthApp(r.Context(), wsID, userID)
	if appID == "" || appSecret == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "未配置飞书应用凭证（App ID / App Secret），请先在飞书项目设置中配置飞书应用，或手动填写 user_key",
		})
		return
	}

	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	state := hex.EncodeToString(buf)

	oauthStatesMu.Lock()
	now := time.Now()
	for k, v := range oauthStates {
		if now.After(v.expiresAt) {
			delete(oauthStates, k)
		}
	}
	oauthStates[state] = oauthPendingState{
		wsID:      wsID,
		userID:    userID,
		expiresAt: now.Add(10 * time.Minute),
	}
	oauthStatesMu.Unlock()

	base := s.publicURL
	if base == "" {
		scheme := "http"
		if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			scheme = "https"
		}
		base = fmt.Sprintf("%s://%s", scheme, r.Host)
	}
	redirectURI := base + "/api/pm/feishu-oauth/callback"
	authURL := fmt.Sprintf(
		"https://accounts.feishu.cn/open-apis/authen/v1/authorize?app_id=%s&redirect_uri=%s&state=%s",
		url.QueryEscape(appID),
		url.QueryEscape(redirectURI),
		url.QueryEscape(state),
	)
	writeJSON(w, http.StatusOK, map[string]string{"auth_url": authURL})
}

func (s *Service) handleFeishuOAuthCallback(w http.ResponseWriter, r *http.Request) {
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	if code == "" || state == "" {
		writeOAuthHTML(w, http.StatusBadRequest, "授权失败", "缺少 code 或 state 参数。")
		return
	}

	oauthStatesMu.Lock()
	pending, ok := oauthStates[state]
	if ok {
		delete(oauthStates, state)
	}
	oauthStatesMu.Unlock()
	if !ok || time.Now().After(pending.expiresAt) {
		writeOAuthHTML(w, http.StatusBadRequest, "授权已过期", "请返回客户端重新发起飞书登录绑定。")
		return
	}

	appID, appSecret := s.resolveFeishuOAuthApp(r.Context(), pending.wsID, pending.userID)
	if appID == "" || appSecret == "" {
		writeOAuthHTML(w, http.StatusInternalServerError, "配置缺失", "服务端未配置飞书登录凭证。")
		return
	}

	userInfo, err := fetchFeishuOAuthUser(r.Context(), appID, appSecret, code)
	if err != nil {
		writeOAuthHTML(w, http.StatusBadRequest, "获取飞书用户信息失败", err.Error())
		return
	}

	if err := s.bindUserFromOAuth(r.Context(), pending.wsID, pending.userID, userInfo); err != nil {
		writeOAuthHTML(w, http.StatusBadRequest, "绑定飞书项目账号失败", err.Error())
		return
	}

	writeOAuthHTML(w, http.StatusOK, "飞书账号绑定成功", fmt.Sprintf("已成功关联飞书用户「%s」，请返回 CodeOPC 客户端。", userInfo.Name))
}

type feishuOAuthUserInfo struct {
	UnionID   string `json:"union_id"`
	OpenID    string `json:"open_id"`
	Name      string `json:"name"`
	Email     string `json:"email"`
	AvatarURL string `json:"avatar_url"`
}

func fetchFeishuOAuthUser(ctx context.Context, appID, appSecret, code string) (feishuOAuthUserInfo, error) {
	httpClient := &http.Client{Timeout: 12 * time.Second}

	// 1. Get app_access_token
	appBody, _ := json.Marshal(map[string]string{
		"app_id":     appID,
		"app_secret": appSecret,
	})
	req1, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://open.feishu.cn/open-apis/auth/v3/app_access_token/internal", bytes.NewReader(appBody))
	req1.Header.Set("Content-Type", "application/json")
	resp1, err := httpClient.Do(req1)
	if err != nil {
		return feishuOAuthUserInfo{}, err
	}
	raw1, _ := io.ReadAll(io.LimitReader(resp1.Body, 1<<20))
	resp1.Body.Close()
	var appTokenResp struct {
		Code           int    `json:"code"`
		Msg            string `json:"msg"`
		AppAccessToken string `json:"app_access_token"`
	}
	if err := json.Unmarshal(raw1, &appTokenResp); err != nil || appTokenResp.Code != 0 || appTokenResp.AppAccessToken == "" {
		return feishuOAuthUserInfo{}, fmt.Errorf("app_access_token failed: %s", string(raw1))
	}

	// 2. Exchange authorization code for user_access_token
	codeBody, _ := json.Marshal(map[string]string{
		"grant_type": "authorization_code",
		"code":       code,
	})
	req2, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://open.feishu.cn/open-apis/authen/v1/oidc/access_token", bytes.NewReader(codeBody))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Authorization", "Bearer "+appTokenResp.AppAccessToken)
	resp2, err := httpClient.Do(req2)
	if err != nil {
		return feishuOAuthUserInfo{}, err
	}
	raw2, _ := io.ReadAll(io.LimitReader(resp2.Body, 1<<20))
	resp2.Body.Close()
	var tokenResp struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			AccessToken string `json:"access_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw2, &tokenResp); err != nil || tokenResp.Code != 0 || tokenResp.Data.AccessToken == "" {
		return feishuOAuthUserInfo{}, fmt.Errorf("oidc access_token failed: %s", string(raw2))
	}

	// 3. Fetch user info
	req3, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://open.feishu.cn/open-apis/authen/v1/user_info", nil)
	req3.Header.Set("Authorization", "Bearer "+tokenResp.Data.AccessToken)
	resp3, err := httpClient.Do(req3)
	if err != nil {
		return feishuOAuthUserInfo{}, err
	}
	raw3, _ := io.ReadAll(io.LimitReader(resp3.Body, 1<<20))
	resp3.Body.Close()
	var infoResp struct {
		Code int                 `json:"code"`
		Msg  string              `json:"msg"`
		Data feishuOAuthUserInfo `json:"data"`
	}
	if err := json.Unmarshal(raw3, &infoResp); err != nil || infoResp.Code != 0 {
		return feishuOAuthUserInfo{}, fmt.Errorf("user_info failed: %s", string(raw3))
	}
	return infoResp.Data, nil
}

func (s *Service) bindUserFromOAuth(ctx context.Context, wsID, userID string, info feishuOAuthUserInfo) error {
	prov, err := s.provider("feishu_project")
	if err != nil {
		return err
	}
	connID := s.firstConnectionIDForWorkspace(ctx, wsID, userID, "feishu_project")

	var extID string
	meta := map[string]any{
		"name":       info.Name,
		"email":      info.Email,
		"avatar_url": info.AvatarURL,
		"union_id":   info.UnionID,
	}

	if connID == "" {
		return fmt.Errorf("请先在「外部应用集成」中绑定飞书项目实例")
	}
	cfg, _, loadErr := s.loadConnectionAndProviderForMember(ctx, wsID, userID, connID)
	if loadErr != nil {
		return loadErr
	}
	if uk, resolvedMeta, resErr := prov.ResolveUserIdentity(ctx, cfg, "", info.UnionID, info.Email, ""); resErr == nil && uk != "" {
		extID = uk
		for k, v := range resolvedMeta {
			meta[k] = v
		}
	}

	if extID == "" {
		return fmt.Errorf("未能从飞书项目查询到当前账号的 user_key，请确认飞书项目实例凭证有效，或手动填写 user_key")
	}

	now := time.Now().UTC()
	_, err = s.pool.Exec(ctx, `
		INSERT INTO pm_user_binding (id, workspace_id, user_id, provider, external_user_id, external_meta, bind_source, updated_at)
		VALUES ($1, NULL, $2::uuid, 'feishu_project', $3, $4::jsonb, 'oauth', $5)
		ON CONFLICT (user_id, provider) WHERE workspace_id IS NULL
		DO UPDATE SET external_user_id = EXCLUDED.external_user_id, external_meta = EXCLUDED.external_meta, bind_source = 'oauth', updated_at = EXCLUDED.updated_at
	`, dbid.NewV7(), userID, extID, marshalJSONString(meta, "{}"), now)
	return err
}

func writeOAuthHTML(w http.ResponseWriter, status int, title, desc string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>%s</title></head><body style="font-family:sans-serif;display:flex;align-items:center;justify-content:center;height:100vh;margin:0;background:#f8fafc;"><div style="text-align:center;padding:32px;background:#fff;border-radius:12px;box-shadow:0 4px 20px rgba(0,0,0,.06);max-width:420px;"><h2>%s</h2><p style="color:#475569;">%s</p></div></body></html>`,
		html.EscapeString(title), html.EscapeString(title), html.EscapeString(desc))
}
