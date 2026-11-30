package feishuproject

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/multica-ai/multica/server/internal/integrations/pm"
)

func TestProvider_TokenCachingAndPullIncremental(t *testing.T) {
	var tokenCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/open_api/authen/plugin_token":
			tokenCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"err_code": 0,
				"data": map[string]any{
					"token":       "p-token-123",
					"expire_time": 7200,
				},
			})
		case "/open_api/proj_a/work_item/filter":
			if r.Header.Get("X-PLUGIN-TOKEN") != "p-token-123" {
				http.Error(w, "missing token", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"err_code": 0,
				"data": []map[string]any{
					{
						"id":                 1001,
						"name":               "实现飞书项目同步",
						"work_item_type_key": "story",
						"project_key":        "proj_a",
						"updated_at":         1732944000000,
						"work_item_status":   map[string]any{"state_key": "in_progress"},
						"fields": []map[string]any{
							{"field_key": "description", "field_value": []any{map[string]any{"text": "第一行描述"}}},
							{"field_key": "priority", "field_value": "high"},
						},
						"workflow_nodes": []map[string]any{
							{"id": "n1", "state_key": "review", "name": "产品评审", "status": 3},
							{"id": "n2", "state_key": "dev", "name": "研发开发", "status": 2, "owners": []string{"uk_1"}},
						},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prov := NewProvider()
	conn := pm.ConnectionConfig{
		Provider:     ProviderName,
		BaseURL:      srv.URL,
		PluginID:     "pid",
		PluginSecret: "psec",
	}

	deltas, nextCursor, err := prov.PullIncremental(context.Background(), conn, "proj_a", nil, "1")
	if err != nil {
		t.Fatalf("PullIncremental error: %v", err)
	}
	if nextCursor != "" {
		t.Fatalf("expected empty nextCursor, got %q", nextCursor)
	}
	if len(deltas) != 1 {
		t.Fatalf("expected 1 delta, got %d", len(deltas))
	}
	d := deltas[0]
	if d.ExternalIssueID != "1001" || d.Description != "第一行描述" || d.Priority != "high" {
		t.Fatalf("unexpected delta: %+v", d)
	}
	if len(d.Nodes) != 2 || d.Nodes[0].Status != "completed" || d.Nodes[1].Status != "in_progress" {
		t.Fatalf("unexpected nodes: %+v", d.Nodes)
	}

	// Second call should reuse cached token without hitting plugin_token endpoint again.
	if _, _, err := prov.PullIncremental(context.Background(), conn, "proj_a", nil, "1"); err != nil {
		t.Fatalf("second PullIncremental error: %v", err)
	}
	if got := tokenCalls.Load(); got != 1 {
		t.Fatalf("expected 1 plugin_token request, got %d", got)
	}
}

func TestProvider_PushTransitionValidationError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/open_api/authen/plugin_token" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"err_code": 0,
				"data":     map[string]any{"token": "p-tok", "expire_time": 7200},
			})
			return
		}
		if r.Header.Get("X-USER-KEY") != "uk_alice" {
			t.Fatalf("expected X-USER-KEY uk_alice, got %q", r.Header.Get("X-USER-KEY"))
		}
		if r.Header.Get("X-IDEM-UUID") != "idem-1" {
			t.Fatalf("expected X-IDEM-UUID idem-1, got %q", r.Header.Get("X-IDEM-UUID"))
		}
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"err_code": 30005,
			"err_msg":  "缺少节点必填字段",
			"data": map[string]any{
				"missing_fields": []map[string]any{
					{"field_key": "pr_link", "field_name": "PR 链接", "field_type_key": "url"},
				},
			},
		})
	}))
	defer srv.Close()

	prov := NewProvider()
	conn := pm.ConnectionConfig{
		Provider:     ProviderName,
		BaseURL:      srv.URL,
		PluginID:     "pid",
		PluginSecret: "psec",
	}

	_, err := prov.PushTransition(context.Background(), conn, "uk_alice", pm.TransitionRequest{
		ExternalProjectKey: "proj_a",
		ExternalIssueType:  "story",
		ExternalIssueID:    "1001",
		Action:             "complete_node",
		NodeKey:            "dev",
		IdempotencyKey:     "idem-1",
	})
	var valErr *pm.TransitionValidationError
	if !errors.As(err, &valErr) {
		t.Fatalf("expected TransitionValidationError, got %T: %v", err, err)
	}
	if len(valErr.MissingFields) != 1 || valErr.MissingFields[0].Key != "pr_link" {
		t.Fatalf("unexpected missing fields: %+v", valErr.MissingFields)
	}
}

func TestProvider_ParseWebhookSignature(t *testing.T) {
	prov := NewProvider()
	secret := "wh-sec"
	body := []byte(`{"header":{"event_type":"work_item.update"},"payload":{"id":2002,"name":"Bug修复","work_item_type_key":"bug","project_key":"proj_b","updated_at":1732944000000,"work_item_status":{"state_key":"done"}}}`)

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	sig := hex.EncodeToString(mac.Sum(nil))

	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/pm/feishu_project/1", bytes.NewReader(body))
	req.Header.Set("X-Lark-Signature", sig)

	deltas, err := prov.ParseWebhook(context.Background(), pm.ConnectionConfig{WebhookSecret: secret}, req)
	if err != nil {
		t.Fatalf("ParseWebhook error: %v", err)
	}
	if len(deltas) != 1 || deltas[0].ExternalIssueID != "2002" || deltas[0].RemoteStatus != "done" {
		t.Fatalf("unexpected webhook deltas: %+v", deltas)
	}
}
