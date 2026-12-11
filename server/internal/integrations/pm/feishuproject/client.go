package feishuproject

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/multica-ai/multica/server/internal/integrations/pm"
)

const defaultBaseURL = "https://project.feishu.cn"

type cachedToken struct {
	token     string
	expiresAt time.Time
}

// Client is a concurrency-safe Feishu Project (project.feishu.cn) OpenAPI client.
type Client struct {
	httpClient *http.Client

	mu     sync.RWMutex
	tokens map[string]cachedToken
	sf     singleflight.Group
}

// NewClient constructs a Feishu Project OpenAPI client.
func NewClient() *Client {
	return &Client{
		httpClient: &http.Client{Timeout: 15 * time.Second},
		tokens:     make(map[string]cachedToken),
	}
}

func resolveBaseURL(raw string) string {
	base := strings.TrimRight(strings.TrimSpace(raw), "/")
	if base == "" {
		return defaultBaseURL
	}
	return base
}

type apiPagination struct {
	Total    int64 `json:"total"`
	PageNum  int64 `json:"page_num"`
	PageSize int64 `json:"page_size"`
	HasMore  bool  `json:"has_more"`
}

type apiEnvelope struct {
	ErrCode int    `json:"err_code"`
	ErrMsg  string `json:"err_msg"`
	Error   struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	} `json:"error"`
	Data       json.RawMessage `json:"data"`
	Pagination *apiPagination  `json:"pagination,omitempty"`
	Err        json.RawMessage `json:"err,omitempty"`
}

func (c *Client) getPluginToken(ctx context.Context, conn pm.ConnectionConfig) (string, error) {
	if strings.TrimSpace(conn.PluginID) == "" || strings.TrimSpace(conn.PluginSecret) == "" {
		return "", fmt.Errorf("feishu project plugin_id and plugin_secret are required")
	}
	base := resolveBaseURL(conn.BaseURL)
	cacheKey := base + "::" + conn.PluginID

	c.mu.RLock()
	cached, ok := c.tokens[cacheKey]
	c.mu.RUnlock()
	if ok && cached.token != "" && time.Until(cached.expiresAt) > 5*time.Minute {
		return cached.token, nil
	}

	val, err, _ := c.sf.Do(cacheKey, func() (any, error) {
		c.mu.RLock()
		again, hit := c.tokens[cacheKey]
		c.mu.RUnlock()
		if hit && again.token != "" && time.Until(again.expiresAt) > 5*time.Minute {
			return again.token, nil
		}

		payload := map[string]any{
			"plugin_id":     conn.PluginID,
			"plugin_secret": conn.PluginSecret,
			"type":          1,
		}
		body, _ := json.Marshal(payload)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/open_api/authen/plugin_token", bytes.NewReader(body))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")

		resp, err := c.httpClient.Do(req)
		if err != nil {
			return "", fmt.Errorf("request plugin_token: %w", err)
		}
		defer resp.Body.Close()

		raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			return "", fmt.Errorf("read plugin_token response: %w", err)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return "", fmt.Errorf("plugin_token HTTP %d: %s", resp.StatusCode, string(raw))
		}

		var env struct {
			ErrCode int    `json:"err_code"`
			ErrMsg  string `json:"err_msg"`
			Data    struct {
				Token      string `json:"token"`
				ExpireTime int    `json:"expire_time"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			return "", fmt.Errorf("decode plugin_token: %w", err)
		}
		if env.ErrCode != 0 || env.Data.Token == "" {
			return "", fmt.Errorf("plugin_token error %d: %s", env.ErrCode, env.ErrMsg)
		}
		ttl := time.Duration(env.Data.ExpireTime) * time.Second
		if ttl <= 0 {
			ttl = 2 * time.Hour
		}
		c.mu.Lock()
		c.tokens[cacheKey] = cachedToken{
			token:     env.Data.Token,
			expiresAt: time.Now().Add(ttl),
		}
		c.mu.Unlock()
		return env.Data.Token, nil
	})
	if err != nil {
		return "", err
	}
	return val.(string), nil
}

func (c *Client) doJSON(
	ctx context.Context,
	conn pm.ConnectionConfig,
	method string,
	path string,
	userKey string,
	idemKey string,
	reqBody any,
	out any,
) error {
	_, err := c.doJSONPage(ctx, conn, method, path, userKey, idemKey, reqBody, out)
	return err
}

func (c *Client) doJSONPage(
	ctx context.Context,
	conn pm.ConnectionConfig,
	method string,
	path string,
	userKey string,
	idemKey string,
	reqBody any,
	out any,
) (*apiPagination, error) {
	token, err := c.getPluginToken(ctx, conn)
	if err != nil {
		return nil, err
	}
	base := resolveBaseURL(conn.BaseURL)
	var bodyBytes []byte
	if reqBody != nil {
		bodyBytes, err = json.Marshal(reqBody)
		if err != nil {
			return nil, err
		}
	}

	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		var reader io.Reader
		if bodyBytes != nil {
			reader = bytes.NewReader(bodyBytes)
		}
		req, err := http.NewRequestWithContext(ctx, method, base+path, reader)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-PLUGIN-TOKEN", token)
		if strings.TrimSpace(userKey) != "" {
			req.Header.Set("X-USER-KEY", strings.TrimSpace(userKey))
		}
		if strings.TrimSpace(idemKey) != "" {
			req.Header.Set("X-IDEM-UUID", strings.TrimSpace(idemKey))
		}

		resp, err := c.httpClient.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}

		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			lastErr = fmt.Errorf("feishu project HTTP %d: %s", resp.StatusCode, string(raw))
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(1<<attempt) * 300 * time.Millisecond):
			}
			continue
		}

		var env apiEnvelope
		if jsonErr := json.Unmarshal(raw, &env); jsonErr == nil {
			code := env.ErrCode
			if code == 0 {
				code = env.Error.Code
			}
			msg := env.ErrMsg
			if msg == "" {
				msg = env.Error.Msg
			}
			if code != 0 || resp.StatusCode >= 400 {
				if valErr := parseTransitionValidationError(code, msg, env.Data, env.Err); valErr != nil {
					return nil, valErr
				}
				if msg == "" {
					msg = string(raw)
				}
				return nil, fmt.Errorf("feishu project API error (%d / HTTP %d): %s", code, resp.StatusCode, msg)
			}
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("feishu project HTTP %d: %s", resp.StatusCode, string(raw))
		}

		if out != nil && len(env.Data) > 0 {
			if err := json.Unmarshal(env.Data, out); err != nil {
				return nil, fmt.Errorf("decode feishu project data: %w", err)
			}
		}
		return env.Pagination, nil
	}
	return nil, lastErr
}

func parseTransitionValidationError(errCode int, errMsg string, dataRaw, errRaw json.RawMessage) *pm.TransitionValidationError {
	// Feishu Project returns required field definitions under err_code 30005 / 20069 or data.missing_fields.
	var payload struct {
		MissingFields []struct {
			FieldKey  string `json:"field_key"`
			FieldName string `json:"field_name"`
			FieldType string `json:"field_type_key"`
			Options   []struct {
				Value string `json:"value"`
				Label string `json:"label"`
			} `json:"options"`
		} `json:"missing_fields"`
	}
	for _, candidate := range []json.RawMessage{dataRaw, errRaw} {
		if len(candidate) > 0 {
			_ = json.Unmarshal(candidate, &payload)
			if len(payload.MissingFields) > 0 {
				fields := make([]pm.FieldSchema, 0, len(payload.MissingFields))
				for _, mf := range payload.MissingFields {
					opts := make([]pm.FieldOption, 0, len(mf.Options))
					for _, o := range mf.Options {
						opts = append(opts, pm.FieldOption{Value: o.Value, Label: o.Label})
					}
					ft := strings.TrimSpace(mf.FieldType)
					if ft == "" {
						ft = "text"
					}
					lbl := strings.TrimSpace(mf.FieldName)
					if lbl == "" {
						lbl = mf.FieldKey
					}
					fields = append(fields, pm.FieldSchema{
						Key:      mf.FieldKey,
						Label:    lbl,
						Type:     ft,
						Required: true,
						Options:  opts,
					})
				}
				return &pm.TransitionValidationError{
					Message:       errMsg,
					MissingFields: fields,
					Code:          strconv.Itoa(errCode),
				}
			}
		}
	}
	return nil
}
