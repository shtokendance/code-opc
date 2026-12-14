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
	"time"

	"github.com/multica-ai/multica/server/internal/integrations/pm"
)

func TestProvider_TokenCachingAndPullIncremental(t *testing.T) {
	var tokenCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/open_api/authen/plugin_token":
			var reqBody map[string]any
			if err := json.NewDecoder(r.Body).Decode(&reqBody); err != nil {
				t.Fatalf("decode plugin_token request: %v", err)
			}
			if reqBody["type"] != float64(1) {
				t.Fatalf("plugin_token type = %v, want 1", reqBody["type"])
			}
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

	page, err := prov.PullWorkItems(context.Background(), conn, "7403191982325088259", "proj_a", pm.WorkItemFilter{}, "1")
	if err != nil {
		t.Fatalf("PullWorkItems error: %v", err)
	}
	if page.NextCursor != "" {
		t.Fatalf("expected empty nextCursor, got %q", page.NextCursor)
	}
	if len(page.Items) != 1 {
		t.Fatalf("expected 1 delta, got %d", len(page.Items))
	}
	d := page.Items[0]
	if d.ExternalIssueID != "1001" || d.Description != "第一行描述" || d.Priority != "high" {
		t.Fatalf("unexpected delta: %+v", d)
	}
	if len(d.Nodes) != 2 || d.Nodes[0].Status != "completed" || d.Nodes[1].Status != "in_progress" {
		t.Fatalf("unexpected nodes: %+v", d.Nodes)
	}

	// Second call should reuse cached token without hitting plugin_token endpoint again.
	if _, err := prov.PullWorkItems(context.Background(), conn, "7403191982325088259", "proj_a", pm.WorkItemFilter{}, "1"); err != nil {
		t.Fatalf("second PullWorkItems error: %v", err)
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

func TestProvider_ListSpacesResolvesProjectNamesWithUserKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/open_api/authen/plugin_token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"err_code": 0,
				"data":     map[string]any{"token": "p-tok", "expire_time": 7200},
			})
		case "/open_api/projects":
			if r.Header.Get("X-USER-KEY") != "7403191982325088259" {
				t.Fatalf("X-USER-KEY = %q, want 7403191982325088259", r.Header.Get("X-USER-KEY"))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"err_code": 0,
				"data":     []string{"proj_1", "proj_2"},
			})
		case "/open_api/projects/detail":
			if r.Header.Get("X-USER-KEY") != "7403191982325088259" {
				t.Fatalf("projects/detail X-USER-KEY = %q", r.Header.Get("X-USER-KEY"))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"err_code": 0,
				"data": map[string]any{
					"proj_1": map[string]any{"name": "核心交易项目"},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prov := NewProvider()
	projects, err := prov.ListSpaces(context.Background(), pm.ConnectionConfig{
		Provider:     ProviderName,
		BaseURL:      srv.URL,
		PluginID:     "pid",
		PluginSecret: "psec",
	}, "7403191982325088259")
	if err != nil {
		t.Fatalf("ListSpaces error: %v", err)
	}
	if len(projects) != 2 {
		t.Fatalf("projects len = %d, want 2", len(projects))
	}
	if projects[0].Key != "proj_1" || projects[0].Name != "核心交易项目" {
		t.Fatalf("project[0] = %+v, want proj_1/核心交易项目", projects[0])
	}
	if projects[1].Key != "proj_2" || projects[1].Name != "proj_2" {
		t.Fatalf("project[1] = %+v, want fallback proj_2/proj_2", projects[1])
	}
}

func TestProvider_PullWorkItemsIncludesWorkItemTypeKeys(t *testing.T) {
	var gotTypeKeys []any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/open_api/authen/plugin_token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"err_code": 0,
				"data":     map[string]any{"token": "p-tok", "expire_time": 7200},
			})
		case "/open_api/proj_a/work_item/all-types":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"err_code": 0,
				"data": []map[string]any{
					{"type_key": "story", "name": "需求"},
					{"type_key": "bug", "name": "缺陷"},
				},
			})
		case "/open_api/proj_a/work_item/filter":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			gotTypeKeys, _ = body["work_item_type_keys"].([]any)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"err_code": 0,
				"data":     []any{},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prov := NewProvider()
	_, err := prov.PullWorkItems(context.Background(), pm.ConnectionConfig{
		Provider:     ProviderName,
		BaseURL:      srv.URL,
		PluginID:     "pid",
		PluginSecret: "psec",
	}, "7403191982325088259", "proj_a", pm.WorkItemFilter{WorkItemTypes: []string{"story", "bug"}}, "1")
	if err != nil {
		t.Fatalf("PullWorkItems error: %v", err)
	}
	if len(gotTypeKeys) != 2 || gotTypeKeys[0] != "story" || gotTypeKeys[1] != "bug" {
		t.Fatalf("work_item_type_keys = %v, want [story bug]", gotTypeKeys)
	}
}

func TestProvider_ResolveUserIdentityFallsBackToEmail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/open_api/authen/plugin_token" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"err_code": 0,
				"data":     map[string]any{"token": "p-tok", "expire_time": 7200},
			})
			return
		}
		if r.URL.Path == "/open_api/user/query" {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if _, hasOutIDs := body["out_ids"]; hasOutIDs {
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []any{}})
				return
			}
			if emails, ok := body["emails"].([]any); ok && len(emails) == 1 && emails[0] == "alice@benlai.com" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"err_code": 0,
					"data": []map[string]any{
						{"user_key": "7403191982325088259", "name_cn": "Alice", "email": "alice@benlai.com"},
					},
				})
				return
			}
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	prov := NewProvider()
	uk, _, err := prov.ResolveUserIdentity(context.Background(), pm.ConnectionConfig{
		Provider:     ProviderName,
		BaseURL:      srv.URL,
		PluginID:     "pid",
		PluginSecret: "psec",
	}, "", "on_missing", "alice@benlai.com", "")
	if err != nil {
		t.Fatalf("ResolveUserIdentity error: %v", err)
	}
	if uk != "7403191982325088259" {
		t.Fatalf("user_key = %q, want 7403191982325088259", uk)
	}
}

func TestProvider_CountWorkItemsReadsEnvelopePagination(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/open_api/authen/plugin_token":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{"token": "tok", "expire_time": 7200}})
		case "/open_api/proj_a/work_item/filter":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			types, _ := body["work_item_type_keys"].([]any)
			total := int64(38)
			if len(types) > 0 && types[0] == "issue" {
				total = 104
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"err_code":   0,
				"data":       []any{},
				"pagination": map[string]any{"total": total, "page_num": 1, "page_size": 1, "has_more": total > 0},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prov := NewProvider()
	total, byType, err := prov.CountWorkItems(context.Background(), pm.ConnectionConfig{
		Provider: ProviderName, BaseURL: srv.URL, PluginID: "pid", PluginSecret: "psec",
	}, "uk_1", "proj_a", pm.WorkItemFilter{WorkItemTypes: []string{"story", "issue"}})
	if err != nil {
		t.Fatalf("CountWorkItems error: %v", err)
	}
	if total != 142 || byType["story"] != 38 || byType["issue"] != 104 {
		t.Fatalf("total=%d byType=%v, want 142 story:38 issue:104", total, byType)
	}
}

func TestProvider_GetSpaceSchemaLoadsRolesStatusesAndSprints(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/open_api/authen/plugin_token":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{"token": "tok", "expire_time": 7200}})
		case "/open_api/proj_a/work_item/all-types":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []map[string]any{
				{"type_key": "story", "name": "需求", "is_disable": 2},
				{"type_key": "disabled_type", "name": "停用", "is_disable": 1},
			}})
		case "/open_api/proj_a/work_item/type/story":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{"flow_mode": "workflow"}})
		case "/open_api/proj_a/flow_roles/story":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []map[string]any{
				{"id": "role_owner", "name": "需求负责人", "is_owner": true, "is_required": 1, "is_member_multi": true},
			}})
		case "/open_api/proj_a/work_item/story/meta":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{
				"fields": []map[string]any{
					{"field_key": "work_item_status", "options": []map[string]any{{"label": "进行中", "value": "doing"}, {"label": "已结束", "value": "done"}}},
				},
			}})
		case "/open_api/proj_a/work_item/filter":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			types, _ := body["work_item_type_keys"].([]any)
			if len(types) > 0 && types[0] == "sprint" {
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []map[string]any{{"id": 72010001, "name": "2026-S12"}}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []map[string]any{{"id": 1001, "name": "样例需求"}}})
		case "/open_api/proj_a/work_item/story/1001/workflow/query":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{
				"workflow_nodes": []map[string]any{{"state_key": "dev", "name": "研发开发"}},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prov := NewProvider()
	schema, err := prov.GetSpaceSchema(context.Background(), pm.ConnectionConfig{
		Provider: ProviderName, BaseURL: srv.URL, PluginID: "pid", PluginSecret: "psec",
	}, "uk_1", "proj_a", []string{"story"})
	if err != nil {
		t.Fatalf("GetSpaceSchema error: %v", err)
	}
	if len(schema.WorkItemTypes) != 1 || schema.WorkItemTypes[0].WorkflowMode != "dag_nodes" {
		t.Fatalf("unexpected work item types: %+v", schema.WorkItemTypes)
	}
	if len(schema.RolesByType["story"]) != 1 || !schema.RolesByType["story"][0].IsOwner {
		t.Fatalf("unexpected roles: %+v", schema.RolesByType["story"])
	}
	if len(schema.StatusesByType["story"]) != 2 || schema.StatusesByType["story"][0].Key != "doing" {
		t.Fatalf("unexpected statuses: %+v", schema.StatusesByType["story"])
	}
	if len(schema.StagesByType["story"]) != 1 || schema.StagesByType["story"][0].Key != "dev" {
		t.Fatalf("unexpected stages: %+v", schema.StagesByType["story"])
	}
	if len(schema.Sprints) != 1 || schema.Sprints[0].Name != "2026-S12" {
		t.Fatalf("unexpected sprints: %+v", schema.Sprints)
	}
}

func TestProvider_ListSpaceMembersQueriesUserGroupPages(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/open_api/authen/plugin_token":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{"token": "tok", "expire_time": 7200}})
		case "/open_api/proj_a/user_groups/members/page":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			uk := "7403191982325088259"
			if body["user_group_type"] == "PROJECT_MEMBER" {
				uk = "7403191982325088260"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{
				"list":       []map[string]any{{"user_members": []string{uk}}},
				"pagination": map[string]any{"has_more": false},
			}})
		case "/open_api/user/query":
			if r.Header.Get("X-USER-KEY") != "uk_admin" {
				t.Fatalf("user/query X-USER-KEY = %q, want uk_admin", r.Header.Get("X-USER-KEY"))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []map[string]any{
				{"user_key": "7403191982325088259", "name_cn": "管理员", "email": "admin@benlai.com"},
				{"user_key": "7403191982325088260", "name_cn": "成员", "email": "dev@benlai.com"},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prov := NewProvider()
	users, err := prov.ListSpaceMembers(context.Background(), pm.ConnectionConfig{
		Provider: ProviderName, BaseURL: srv.URL, PluginID: "pid", PluginSecret: "psec",
	}, "uk_admin", "proj_a")
	if err != nil {
		t.Fatalf("ListSpaceMembers error: %v", err)
	}
	if len(users) != 2 {
		t.Fatalf("users len = %d, want 2", len(users))
	}
}

func TestProvider_ListSpaceMembersVirtualTokenFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/open_api/authen/plugin_token":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{"token": "tok", "expire_time": 7200}})
		case "/open_api/proj_a/user_groups/members/page":
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 10301, "err_msg": "Check Token Perm Failed"})
		case "/open_api/proj_a/teams/all":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"err_code": 0, "has_more": false,
				"data": []map[string]any{{"team_id": 1, "team_name": "研发", "members": []string{"uk_collab", "uk_member"}}},
			})
		case "/open_api/proj_a/work_item/filter":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			types, _ := body["work_item_type_keys"].([]any)
			if len(types) == 0 || types[0] != "story" {
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []any{}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"err_code": 0,
				"data": []map[string]any{{
					"id": 1001, "name": "需求1", "work_item_type_key": "story",
					"fields": []map[string]any{
						{"field_key": "role_owners", "field_value": []map[string]any{{"role": "owner", "owners": []string{"uk_member"}}}},
					},
				}},
			})
		case "/open_api/user/query":
			if r.Header.Get("X-USER-KEY") != "uk_collab" {
				t.Fatalf("X-USER-KEY = %q, want uk_collab", r.Header.Get("X-USER-KEY"))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []map[string]any{
				{"user_key": "uk_collab", "name_cn": "协作者"},
			}})
		case "/open_api/proj_a/work_item/story/query":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"err_code": 0,
				"data": []map[string]any{{
					"id": 1001,
					"user_details": []map[string]any{
						{"user_key": "uk_member", "name_cn": "张三", "email": "zhangsan@benlai.com"},
					},
				}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prov := NewProvider()
	users, err := prov.ListSpaceMembers(context.Background(), pm.ConnectionConfig{
		Provider: ProviderName, BaseURL: srv.URL, PluginID: "pid", PluginSecret: "psec",
	}, "uk_collab", "proj_a")
	if err != nil {
		t.Fatalf("ListSpaceMembers error: %v", err)
	}
	if len(users) != 2 {
		t.Fatalf("users len = %d, want 2 (%+v)", len(users), users)
	}
	byID := map[string]pm.ExternalUser{}
	for _, u := range users {
		byID[u.ExternalUserID] = u
	}
	if byID["uk_member"].Name != "张三" || byID["uk_member"].Email != "zhangsan@benlai.com" {
		t.Fatalf("uk_member not resolved from user_details: %+v", byID["uk_member"])
	}
	if byID["uk_collab"].Name != "协作者" {
		t.Fatalf("uk_collab not resolved from user/query: %+v", byID["uk_collab"])
	}
}

func TestProvider_ListSpaceMemberDirectoryAuthorityAndHistoricalExclusion(t *testing.T) {
	t.Run("authoritative user_groups excludes removed historical story owners", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/open_api/authen/plugin_token":
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{"token": "tok", "expire_time": 7200}})
			case "/open_api/proj_a/user_groups/members/page":
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				members := []string{"uk_active"}
				if body["user_group_type"] == "PROJECT_ADMIN" {
					members = []string{"uk_admin"}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{
					"list":       []map[string]any{{"user_members": members}},
					"pagination": map[string]any{"has_more": false},
				}})
			case "/open_api/proj_a/teams/all":
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []any{}})
			case "/open_api/user/query":
				// Omit uk_active here to exercise need_user_detail enrichment while verifying uk_departed stays excluded.
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []map[string]any{
					{"user_key": "uk_admin", "name_cn": "管理员"},
				}})
			case "/open_api/proj_a/work_item/filter":
				// Historical story contains uk_departed, which must NOT pollute authoritative directory.
				_ = json.NewEncoder(w).Encode(map[string]any{
					"err_code": 0,
					"data": []map[string]any{{
						"id": 1001, "name": "Old story", "work_item_type_key": "story",
						"fields": []map[string]any{
							{"field_key": "role_owners", "field_value": []map[string]any{{"role": "owner", "owners": []string{"uk_departed", "uk_active"}}}},
						},
					}},
				})
			case "/open_api/proj_a/work_item/story/query":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"err_code": 0,
					"data": []map[string]any{{
						"id": 1001,
						"user_details": []map[string]any{
							{"user_key": "uk_departed", "name_cn": "已离开", "email": "left@benlai.com"},
							{"user_key": "uk_active", "name_cn": "在职成员", "email": "active@benlai.com"},
							{"user_key": "uk_admin", "name_cn": "管理员", "email": "admin@benlai.com"},
						},
					}},
				})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		prov := NewProvider()
		dir, err := prov.ListSpaceMemberDirectory(context.Background(), pm.ConnectionConfig{
			Provider: ProviderName, BaseURL: srv.URL, PluginID: "pid", PluginSecret: "psec",
		}, "uk_admin", "proj_a")
		if err != nil {
			t.Fatalf("ListSpaceMemberDirectory error: %v", err)
		}
		if !dir.Authoritative {
			t.Fatal("expected Authoritative=true")
		}
		if len(dir.Members) != 2 {
			t.Fatalf("members len = %d, want 2 (%+v)", len(dir.Members), dir.Members)
		}
		for _, m := range dir.Members {
			if m.ExternalUserID == "uk_departed" {
				t.Fatalf("departed historical story owner must not be returned when authoritative: %+v", dir.Members)
			}
		}
	})

	t.Run("page 2 error in user_groups marks Authoritative=false", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/open_api/authen/plugin_token":
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{"token": "tok", "expire_time": 7200}})
			case "/open_api/proj_a/user_groups/members/page":
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				if body["user_group_type"] == "PROJECT_ADMIN" {
					_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{
						"list":       []map[string]any{{"user_members": []string{"uk_admin"}}},
						"pagination": map[string]any{"has_more": false},
					}})
					return
				}
				if body["page_num"] == float64(1) {
					_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{
						"list":       []map[string]any{{"user_members": []string{"uk_p1"}}},
						"pagination": map[string]any{"has_more": true},
					}})
					return
				}
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 500, "err_msg": "page 2 failed"})
			case "/open_api/proj_a/teams/all":
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 500, "err_msg": "teams unavailable"})
			case "/open_api/user/query":
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []map[string]any{
					{"user_key": "uk_admin", "name_cn": "管理员"},
					{"user_key": "uk_p1", "name_cn": "第一页成员"},
				}})
			case "/open_api/proj_a/work_item/filter":
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []any{}})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		prov := NewProvider()
		dir, err := prov.ListSpaceMemberDirectory(context.Background(), pm.ConnectionConfig{
			Provider: ProviderName, BaseURL: srv.URL, PluginID: "pid", PluginSecret: "psec",
		}, "uk_admin", "proj_a")
		if err != nil {
			t.Fatalf("ListSpaceMemberDirectory error: %v", err)
		}
		if dir.Authoritative {
			t.Fatal("expected Authoritative=false on page 2 failure")
		}
		if len(dir.Members) != 2 {
			t.Fatalf("members len = %d, want 2", len(dir.Members))
		}
	})

	t.Run("empty teams/all when user_groups 401 marks Authoritative=false", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/open_api/authen/plugin_token":
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{"token": "tok", "expire_time": 7200}})
			case "/open_api/proj_a/user_groups/members/page":
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 10301, "err_msg": "Check Token Perm Failed"})
			case "/open_api/proj_a/teams/all":
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []any{}})
			case "/open_api/proj_a/work_item/filter":
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []any{}})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		prov := NewProvider()
		dir, err := prov.ListSpaceMemberDirectory(context.Background(), pm.ConnectionConfig{
			Provider: ProviderName, BaseURL: srv.URL, PluginID: "pid", PluginSecret: "psec",
		}, "uk_collab", "proj_a")
		if err == nil && dir != nil && dir.Authoritative {
			t.Fatal("empty teams with 401 user_groups must never be authoritative")
		}
		if err == nil && (dir == nil || len(dir.Members) != 0) {
			t.Fatalf("unexpected non-empty members: %+v", dir)
		}
	})

	t.Run("non-empty teams/all when user_groups 401 marks Authoritative=true and enriches need_user_detail", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/open_api/authen/plugin_token":
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{"token": "tok", "expire_time": 7200}})
			case "/open_api/proj_a/user_groups/members/page":
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 10301, "err_msg": "Check Token Perm Failed"})
			case "/open_api/proj_a/teams/all":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"err_code": 0,
					"data":     []map[string]any{{"team_id": 1, "members": []string{"uk_collab", "uk_member"}}},
				})
			case "/open_api/user/query":
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []map[string]any{
					{"user_key": "uk_collab", "name_cn": "协作者"},
				}})
			case "/open_api/proj_a/work_item/filter":
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				types, _ := body["work_item_type_keys"].([]any)
				if len(types) == 0 || types[0] != "story" {
					_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []any{}})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"err_code": 0,
					"data":     []map[string]any{{"id": 1001, "name": "Story", "work_item_type_key": "story"}},
				})
			case "/open_api/proj_a/work_item/story/query":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"err_code": 0,
					"data": []map[string]any{{
						"id": 1001,
						"user_details": []map[string]any{
							{"user_key": "uk_member", "name_cn": "张三", "email": "zhangsan@benlai.com"},
							{"user_key": "uk_collab", "name_cn": "协作者", "email": "collab@benlai.com"},
						},
					}},
				})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		prov := NewProvider()
		dir, err := prov.ListSpaceMemberDirectory(context.Background(), pm.ConnectionConfig{
			Provider: ProviderName, BaseURL: srv.URL, PluginID: "pid", PluginSecret: "psec",
		}, "uk_collab", "proj_a")
		if err != nil {
			t.Fatalf("ListSpaceMemberDirectory error: %v", err)
		}
		if !dir.Authoritative {
			t.Fatal("expected Authoritative=true for complete non-empty teams/all")
		}
		if len(dir.Members) != 2 {
			t.Fatalf("members len = %d, want 2 (%+v)", len(dir.Members), dir.Members)
		}
		byID := map[string]pm.ExternalUser{}
		for _, u := range dir.Members {
			byID[u.ExternalUserID] = u
		}
		if byID["uk_member"].Name != "张三" || byID["uk_member"].Email != "zhangsan@benlai.com" {
			t.Fatalf("expected need_user_detail enrichment on uk_member, got %+v", byID["uk_member"])
		}
	})
}

func TestProvider_UpdateWorkItemUsesUpdateFieldsAndResolvesPriority(t *testing.T) {
	var gotBody map[string]any
	var gotMethod string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/open_api/authen/plugin_token":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{"token": "tok", "expire_time": 7200}})
		case "/open_api/proj_a/work_item/issue/meta":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"err_code": 0,
				"data": []map[string]any{
					{
						"field_key": "priority",
						"options": []map[string]any{
							{"label": "P0 紧急", "value": "opt_p0"},
							{"label": "P1 高", "value": "opt_p1"},
						},
					},
				},
			})
		case "/open_api/proj_a/flow_roles/issue":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []map[string]any{
				{"id": "role_dev", "name": "处理人", "is_owner": true},
			}})
		case "/open_api/proj_a/work_item/issue/9901":
			gotMethod = r.Method
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prov := NewProvider()
	conn := pm.ConnectionConfig{Provider: ProviderName, BaseURL: srv.URL, PluginID: "pid", PluginSecret: "psec"}
	name := "修复支付超时"
	prio := "high"
	err := prov.UpdateWorkItem(context.Background(), conn, "uk_alice", "proj_a", "issue", "9901", pm.UpdateWorkItemInput{
		Name:          &name,
		Priority:      &prio,
		UpdateOwners:  true,
		OwnerUserKeys: []string{"uk_bob"},
	})
	if err != nil {
		t.Fatalf("UpdateWorkItem error: %v", err)
	}
	if gotMethod != http.MethodPut {
		t.Fatalf("method = %s, want PUT", gotMethod)
	}
	if _, hasOldKey := gotBody["field_value_pairs"]; hasOldKey {
		t.Fatalf("must use update_fields instead of field_value_pairs: %+v", gotBody)
	}
	pairs, ok := gotBody["update_fields"].([]any)
	if !ok || len(pairs) != 3 {
		t.Fatalf("update_fields = %+v, want 3 entries", gotBody["update_fields"])
	}
	byKey := map[string]any{}
	for _, raw := range pairs {
		item := raw.(map[string]any)
		byKey[item["field_key"].(string)] = item["field_value"]
	}
	if byKey["name"] != "修复支付超时" {
		t.Fatalf("name = %v", byKey["name"])
	}
	prioMap, _ := byKey["priority"].(map[string]any)
	if prioMap["value"] != "opt_p1" {
		t.Fatalf("priority = %v, want opt_p1", byKey["priority"])
	}
	owners, _ := byKey["role_owners"].([]any)
	if len(owners) != 1 || owners[0].(map[string]any)["role"] != "role_dev" {
		t.Fatalf("role_owners = %v, want role_dev", byKey["role_owners"])
	}
}

func TestProvider_CreateWorkItemDecodesBareInt64AndArrayMeta(t *testing.T) {
	var createBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/open_api/authen/plugin_token":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{"token": "tok", "expire_time": 7200}})
		case "/open_api/proj_a/work_item/issue/meta":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"err_code": 0,
				"data": []map[string]any{
					{"field_key": "priority", "options": []map[string]any{{"label": "URGENT", "value": "0"}}},
					{"field_key": "sprint", "field_name": "迭代"},
					{"field_key": "_field_linked_story", "field_type_key": "work_item_related_select"},
				},
			})
		case "/open_api/proj_a/template_list/issue":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"err_code": 0,
				"data":     []map[string]any{{"template_id": "44590", "template_name": "标准缺陷", "is_disabled": 2}},
			})
		case "/open_api/proj_a/flow_roles/issue":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []map[string]any{{"id": "owner", "is_owner": true}}})
		case "/open_api/proj_a/work_item/create":
			_ = json.NewDecoder(r.Body).Decode(&createBody)
			// Real Feishu OpenAPI returns bare int64 in data.
			_, _ = w.Write([]byte(`{"err_code":0,"data":7204019999}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prov := NewProvider()
	res, err := prov.CreateWorkItem(context.Background(), pm.ConnectionConfig{
		Provider: ProviderName, BaseURL: srv.URL, PluginID: "pid", PluginSecret: "psec",
	}, "uk_alice", "proj_a", pm.CreateWorkItemInput{
		WorkItemTypeKey:       "issue",
		Name:                  "订单状态卡死",
		Description:           "详情",
		Priority:              "urgent",
		OwnerUserKeys:         []string{"uk_bob"},
		SprintExternalID:      "7001",
		ParentStoryExternalID: "6001",
	})
	if err != nil {
		t.Fatalf("CreateWorkItem error: %v", err)
	}
	if res.ExternalID != "7204019999" {
		t.Fatalf("ExternalID = %q, want 7204019999", res.ExternalID)
	}
	if createBody["template_id"] != float64(44590) {
		t.Fatalf("template_id = %v, want 44590", createBody["template_id"])
	}
	if len(createBody["field_value_pairs"].([]any)) < 5 {
		t.Fatalf("expected >=5 field_value_pairs, got %+v", createBody["field_value_pairs"])
	}
}

func TestProvider_PushStatusDynamicTransitionIDAndMultiHopBFS(t *testing.T) {
	var seenTransitions []int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/open_api/authen/plugin_token":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{"token": "tok", "expire_time": 7200}})
		case "/open_api/proj_a/work_item/issue/8801/workflow/query":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"err_code": 0,
				"data": map[string]any{
					"state_flow_nodes": []map[string]any{
						{"id": "open", "name": "待处理", "status": 2},
						{"id": "fixing", "name": "处理中", "status": 1},
						{"id": "resolved", "name": "已解决", "status": 1},
					},
					"connections": []map[string]any{
						{"source_state_key": "open", "target_state_key": "fixing", "transition_id": 101},
						{"source_state_key": "fixing", "target_state_key": "resolved", "transition_id": 202},
					},
				},
			})
		case "/open_api/proj_a/workflow/issue/8801/node/state_change":
			var body struct {
				TransitionID int64 `json:"transition_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			seenTransitions = append(seenTransitions, body.TransitionID)
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prov := NewProvider()
	res, err := prov.PushStatus(context.Background(), pm.ConnectionConfig{
		Provider: ProviderName, BaseURL: srv.URL, PluginID: "pid", PluginSecret: "psec",
	}, "uk_alice", pm.TransitionRequest{
		ExternalProjectKey: "proj_a",
		ExternalIssueType:  "issue",
		ExternalIssueID:    "8801",
		Action:             "transition_state",
		TargetState:        "resolved",
		IdempotencyKey:     "idem-bfs",
	})
	if err != nil {
		t.Fatalf("PushStatus error: %v", err)
	}
	if len(seenTransitions) != 2 || seenTransitions[0] != 101 || seenTransitions[1] != 202 {
		t.Fatalf("transitions = %v, want [101 202]", seenTransitions)
	}
	if res.RemoteStatus != "resolved" {
		t.Fatalf("RemoteStatus = %q, want resolved", res.RemoteStatus)
	}
}

func TestProvider_CommentCRUDReturnsAndUsesCommentID(t *testing.T) {
	var methods []string
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/open_api/authen/plugin_token" {
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{"token": "tok", "expire_time": 7200}})
			return
		}
		methods = append(methods, r.Method)
		paths = append(paths, r.URL.Path)
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/open_api/proj_a/work_item/issue/9901/comment/create":
			_, _ = w.Write([]byte(`{"err_code":0,"data":556677}`))
		case r.Method == http.MethodPut && r.URL.Path == "/open_api/proj_a/work_item/issue/9901/comment/556677":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": nil})
		case r.Method == http.MethodDelete && r.URL.Path == "/open_api/proj_a/work_item/issue/9901/comment/556677":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": nil})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prov := NewProvider()
	conn := pm.ConnectionConfig{Provider: ProviderName, BaseURL: srv.URL, PluginID: "pid", PluginSecret: "psec"}
	cid, err := prov.PushComment(context.Background(), conn, "uk_alice", "proj_a", "issue", "9901", "初始评论")
	if err != nil || cid != "556677" {
		t.Fatalf("PushComment cid=%q err=%v", cid, err)
	}
	if err := prov.UpdateComment(context.Background(), conn, "uk_alice", "proj_a", "issue", "9901", cid, "编辑评论"); err != nil {
		t.Fatalf("UpdateComment err=%v", err)
	}
	if err := prov.DeleteComment(context.Background(), conn, "uk_alice", "proj_a", "issue", "9901", cid); err != nil {
		t.Fatalf("DeleteComment err=%v", err)
	}
	if len(methods) != 3 || methods[0] != "POST" || methods[1] != "PUT" || methods[2] != "DELETE" {
		t.Fatalf("unexpected calls: %v %v", methods, paths)
	}
}

func TestProvider_SubTaskCreateUpdateModifyDelete(t *testing.T) {
	var seenModify map[string]any
	var deletedPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/open_api/authen/plugin_token":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{"token": "tok", "expire_time": 7200}})
		case r.URL.Path == "/open_api/proj_a/work_item/story/3001/workflow/query":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"err_code": 0,
				"data":     map[string]any{"workflow_nodes": []map[string]any{{"id": "n_dev", "state_key": "dev", "status": 2}}},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/open_api/proj_a/work_item/story/3001/workflow/task":
			_, _ = w.Write([]byte(`{"err_code":0,"data":8899}`))
		case r.Method == http.MethodPost && r.URL.Path == "/open_api/proj_a/work_item/story/3001/workflow/dev/task/8899":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": nil})
		case r.Method == http.MethodPost && r.URL.Path == "/open_api/proj_a/work_item/story/3001/subtask/modify":
			_ = json.NewDecoder(r.Body).Decode(&seenModify)
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": nil})
		case r.Method == http.MethodDelete && r.URL.Path == "/open_api/proj_a/work_item/story/3001/task/8899":
			deletedPath = r.URL.Path
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": nil})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prov := NewProvider()
	conn := pm.ConnectionConfig{Provider: ProviderName, BaseURL: srv.URL, PluginID: "pid", PluginSecret: "psec"}
	taskID, nodeID, err := prov.CreateSubTask(context.Background(), conn, "uk_alice", "proj_a", "story", "3001", "写单测", "", []string{"uk_alice"}, 0, 0)
	if err != nil || taskID != "8899" || nodeID != "dev" {
		t.Fatalf("CreateSubTask taskID=%q nodeID=%q err=%v", taskID, nodeID, err)
	}
	newName := "补全单测"
	if err := prov.UpdateSubTask(context.Background(), conn, "uk_alice", "proj_a", "story", "3001", nodeID, taskID, pm.SubTaskUpdateInput{Name: &newName}); err != nil {
		t.Fatalf("UpdateSubTask err=%v", err)
	}
	if err := prov.ModifySubTask(context.Background(), conn, "uk_alice", "proj_a", "story", "3001", nodeID, taskID, "confirm"); err != nil {
		t.Fatalf("ModifySubTask err=%v", err)
	}
	if seenModify["task_id"] != float64(8899) || seenModify["action"] != "confirm" || seenModify["node_id"] != "dev" {
		t.Fatalf("seenModify = %+v", seenModify)
	}
	if err := prov.DeleteSubTask(context.Background(), conn, "uk_alice", "proj_a", "story", "3001", taskID); err != nil {
		t.Fatalf("DeleteSubTask err=%v", err)
	}
	if deletedPath != "/open_api/proj_a/work_item/story/3001/task/8899" {
		t.Fatalf("deletedPath = %q", deletedPath)
	}
}

func TestProvider_DeleteAndAbortWorkItem(t *testing.T) {
	var gotAbort map[string]any
	var gotDeleted bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/open_api/authen/plugin_token":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{"token": "tok", "expire_time": 7200}})
		case r.Method == http.MethodPut && r.URL.Path == "/open_api/proj_a/work_item/issue/7701/abort":
			_ = json.NewDecoder(r.Body).Decode(&gotAbort)
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": nil})
		case r.Method == http.MethodDelete && r.URL.Path == "/open_api/proj_a/work_item/issue/7701":
			gotDeleted = true
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": nil})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prov := NewProvider()
	conn := pm.ConnectionConfig{Provider: ProviderName, BaseURL: srv.URL, PluginID: "pid", PluginSecret: "psec"}
	if err := prov.AbortWorkItem(context.Background(), conn, "uk_alice", "proj_a", "issue", "7701", true, "Cancelled in CodeOPC"); err != nil {
		t.Fatalf("AbortWorkItem err=%v", err)
	}
	if gotAbort["is_aborted"] != true || gotAbort["reason"] != "Cancelled in CodeOPC" {
		t.Fatalf("gotAbort = %+v", gotAbort)
	}
	if err := prov.DeleteWorkItem(context.Background(), conn, "uk_alice", "proj_a", "issue", "7701"); err != nil {
		t.Fatalf("DeleteWorkItem err=%v", err)
	}
	if !gotDeleted {
		t.Fatalf("expected DELETE call")
	}
}

func TestProvider_SubTaskExtractsLinkedWorkItemAndRelatedNode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/open_api/authen/plugin_token":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{"token": "tok", "expire_time": 7200}})
		case "/open_api/proj_a/work_item/all-types":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []map[string]any{{"type_key": "sub_task", "name": "任务"}}})
		case "/open_api/proj_a/work_item/sub_task/meta":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []any{}})
		case "/open_api/proj_a/work_item/filter":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"err_code": 0,
				"data": []map[string]any{
					{
						"id":                 7207685634,
						"name":               "节点子任务1",
						"work_item_type_key": "sub_task",
						"fields": []map[string]any{
							{"field_key": "linked_work_item", "field_value": 7167217400},
							{"field_key": "related_node", "field_value": "node_state_28_7167217400"},
						},
					},
					{
						"id":                 7207685635,
						"name":               "节点子任务2",
						"work_item_type_key": "sub_task",
						"fields": []map[string]any{
							{"field_key": "linked_work_item", "field_value": 7184053484},
							{"field_key": "related_node", "field_value": "node_end_7184053484"},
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
	conn := pm.ConnectionConfig{Provider: ProviderName, BaseURL: srv.URL, PluginID: "pid", PluginSecret: "psec"}
	page, err := prov.PullWorkItems(context.Background(), conn, "uk_1", "proj_a", pm.WorkItemFilter{WorkItemTypes: []string{"sub_task"}}, "1")
	if err != nil {
		t.Fatalf("PullWorkItems error: %v", err)
	}
	if len(page.Items) != 2 {
		t.Fatalf("len = %d, want 2", len(page.Items))
	}
	if page.Items[0].ParentExternalIssueID != "7167217400" || page.Items[0].ExternalNodeID != "state_28" || page.Items[0].ExternalParentType != "story" {
		t.Fatalf("unexpected item[0]: %+v", page.Items[0])
	}
	if page.Items[1].ParentExternalIssueID != "7184053484" || page.Items[1].ExternalNodeID != "end" || page.Items[1].ExternalParentType != "story" {
		t.Fatalf("unexpected item[1]: %+v", page.Items[1])
	}
}

func TestProvider_PullWorkItemsByIDs(t *testing.T) {
	var seenBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/open_api/authen/plugin_token":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{"token": "tok", "expire_time": 7200}})
		case r.URL.Path == "/open_api/proj_a/work_item/all-types":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []map[string]any{{"type_key": "story", "name": "需求"}}})
		case r.URL.Path == "/open_api/proj_a/work_item/story/meta":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []any{}})
		case r.Method == http.MethodPost && r.URL.Path == "/open_api/proj_a/work_item/story/query":
			_ = json.NewDecoder(r.Body).Decode(&seenBody)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"err_code": 0,
				"data": []map[string]any{
					{
						"id":                 7167217400,
						"name":               "补拉的父需求",
						"work_item_type_key": "story",
						"workflow_nodes": []map[string]any{
							{"id": "state_28", "state_key": "state_28", "name": "研发", "status": 2},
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
	conn := pm.ConnectionConfig{Provider: ProviderName, BaseURL: srv.URL, PluginID: "pid", PluginSecret: "psec"}
	items, err := prov.PullWorkItemsByIDs(context.Background(), conn, "uk_1", "proj_a", "story", []string{"7167217400", "7167217400", "invalid"})
	if err != nil {
		t.Fatalf("PullWorkItemsByIDs error: %v", err)
	}
	ids, _ := seenBody["work_item_ids"].([]any)
	expand, _ := seenBody["expand"].(map[string]any)
	if len(ids) != 1 || ids[0] != float64(7167217400) || expand["need_workflow"] != true {
		t.Fatalf("unexpected query body: %+v", seenBody)
	}
	if len(items) != 1 || items[0].ExternalIssueID != "7167217400" || items[0].Title != "补拉的父需求" || len(items[0].Nodes) != 1 {
		t.Fatalf("unexpected items: %+v", items)
	}
}

func TestProvider_GetSpaceSchemaPrefersFieldAllStatusesAndMergesWorkflowStates(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/open_api/authen/plugin_token":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{"token": "tok", "expire_time": 7200}})
		case "/open_api/proj_a/work_item/all-types":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []map[string]any{
				{"type_key": "story", "name": "需求", "is_disable": 2},
				{"type_key": "issue", "name": "缺陷", "is_disable": 2},
				{"type_key": "sub_task", "name": "子任务", "is_disable": 2},
			}})
		case "/open_api/proj_a/work_item/type/story":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{"flow_mode": "workflow"}})
		case "/open_api/proj_a/work_item/type/issue":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{"flow_mode": "stateflow"}})
		case "/open_api/proj_a/work_item/type/sub_task":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{"flow_mode": "workflow"}})
		case "/open_api/proj_a/flow_roles/story", "/open_api/proj_a/flow_roles/issue", "/open_api/proj_a/flow_roles/sub_task":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []any{}})
		case "/open_api/proj_a/field/all":
			var body struct {
				TypeKey string `json:"work_item_type_key"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			switch body.TypeKey {
			case "story":
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []map[string]any{
					{"field_key": "work_item_status", "options": []map[string]any{
						{"value": "started", "label": "新建", "color": "green-1", "is_disabled": 2},
						{"value": "eehg0xobv", "label": "开发", "color": "purple-1", "is_disabled": 2},
					}},
				}})
			case "issue":
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []map[string]any{
					{"field_key": "work_item_status", "options": []map[string]any{
						{"value": "OPEN", "label": "新建", "color": "grey-1", "is_disabled": 2},
						{"value": "systemEnded", "label": "已终止", "color": "light-blue-1", "is_disabled": 2},
						{"value": "to_be_started", "label": "未开始", "color": "light-blue-1", "is_disabled": 2},
						{"value": "ARCHIVED", "label": "已停用", "color": "grey-1", "is_disabled": 1},
					}},
				}})
			case "sub_task":
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []map[string]any{
					{"field_key": "work_item_status", "options": []map[string]any{
						{"value": "unfinished", "label": "未完成", "color": "grey-1", "is_disabled": 2},
						{"value": "done", "label": "已完成", "color": "green-1", "is_disabled": 2},
					}},
				}})
			}
		case "/open_api/proj_a/work_item/filter":
			var body struct {
				Types []string `json:"work_item_type_keys"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			wt := ""
			if len(body.Types) > 0 {
				wt = body.Types[0]
			}
			switch wt {
			case "story":
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []map[string]any{{"id": 1001, "name": "Story"}}})
			case "issue":
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []map[string]any{{"id": 2001, "name": "Issue"}}})
			case "sub_task":
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []map[string]any{{"id": 3001, "name": "SubTask"}}})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []any{}})
			}
		case "/open_api/proj_a/work_item/story/1001/workflow/query":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{
				"workflow_nodes": []map[string]any{{"state_key": "start", "name": "新建"}},
			}})
		case "/open_api/proj_a/work_item/issue/2001/workflow/query":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{
				"state_flow_nodes": []map[string]any{
					{"state_key": "OPEN", "name": "新建"},
					{"state_key": "IN PROGRESS", "name": "提测", "target_state": map[string]any{"state_key": "IN PROGRESS", "transition_id": 99}},
				},
			}})
		case "/open_api/proj_a/work_item/sub_task/3001/workflow/query":
			http.Error(w, "internal error", http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prov := NewProvider()
	schema, err := prov.GetSpaceSchema(context.Background(), pm.ConnectionConfig{
		Provider: ProviderName, BaseURL: srv.URL, PluginID: "pid", PluginSecret: "psec",
	}, "uk_1", "proj_a", []string{"story", "issue", "sub_task"})
	if err != nil {
		t.Fatalf("GetSpaceSchema error: %v", err)
	}

	storyStatuses := schema.StatusesByType["story"]
	if len(storyStatuses) != 2 || storyStatuses[0].Key != "started" || storyStatuses[1].Key != "eehg0xobv" {
		t.Fatalf("unexpected story statuses: %+v", storyStatuses)
	}
	if len(schema.StagesByType["story"]) != 1 || schema.StagesByType["story"][0].Key != "start" {
		t.Fatalf("unexpected story stages: %+v", schema.StagesByType["story"])
	}

	issueStatuses := schema.StatusesByType["issue"]
	gotIssueKeys := make([]string, 0, len(issueStatuses))
	for _, st := range issueStatuses {
		gotIssueKeys = append(gotIssueKeys, st.Key)
	}
	// Disabled option ARCHIVED must be excluded; field/all + workflow-only IN PROGRESS must all be present.
	if len(gotIssueKeys) != 4 || gotIssueKeys[0] != "OPEN" || gotIssueKeys[1] != "systemEnded" || gotIssueKeys[2] != "to_be_started" || gotIssueKeys[3] != "IN PROGRESS" {
		t.Fatalf("unexpected merged issue statuses: %+v", issueStatuses)
	}
	if issueStatuses[0].Color != "grey-1" {
		t.Fatalf("expected OPEN color grey-1, got %q", issueStatuses[0].Color)
	}

	subTaskStatuses := schema.StatusesByType["sub_task"]
	if len(subTaskStatuses) != 2 || subTaskStatuses[0].Key != "unfinished" || subTaskStatuses[1].Key != "done" {
		t.Fatalf("sub_task should load field/all statuses even when workflow/query fails: %+v", subTaskStatuses)
	}
}

func TestProvider_PullWorkItemsResolvesSprintFieldPerType(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/open_api/authen/plugin_token":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{"token": "tok", "expire_time": 7200}})
		case "/open_api/proj_a/work_item/all-types":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []map[string]any{
				{"type_key": "story", "name": "需求"},
				{"type_key": "issue", "name": "缺陷"},
			}})
		case "/open_api/proj_a/work_item/story/meta":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{
				"fields": []map[string]any{
					{"field_key": "field_d9de1b", "field_name": "迭代", "field_type_key": "work_item_related_select"},
				},
			}})
		case "/open_api/proj_a/work_item/issue/meta":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{"fields": []any{}}})
		case "/open_api/proj_a/field/all":
			var body struct {
				TypeKey string `json:"work_item_type_key"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.TypeKey == "issue" {
				_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []map[string]any{
					{"field_key": "field_issue_sprint", "field_name": "所属迭代", "field_type_key": "work_item_related_select"},
				}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []any{}})
		case "/open_api/proj_a/work_item/filter":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"err_code": 0,
				"data": []map[string]any{
					{
						"id":                 7180393362,
						"name":               "报表导出",
						"work_item_type_key": "story",
						"fields": []map[string]any{
							{"field_key": "field_d9de1b", "field_value": 7130607415},
						},
					},
					{
						"id":                 7200001234,
						"name":               "导出报错",
						"work_item_type_key": "issue",
						"fields": []map[string]any{
							{"field_key": "field_issue_sprint", "field_value": "7130607415"},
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
	conn := pm.ConnectionConfig{Provider: ProviderName, BaseURL: srv.URL, PluginID: "pid", PluginSecret: "psec"}
	page, err := prov.PullWorkItems(context.Background(), conn, "uk_1", "proj_a", pm.WorkItemFilter{WorkItemTypes: []string{"story", "issue"}}, "1")
	if err != nil {
		t.Fatalf("PullWorkItems error: %v", err)
	}
	if len(page.Items) != 2 {
		t.Fatalf("got %d items, want 2", len(page.Items))
	}
	if page.Items[0].SprintExternalID != "7130607415" {
		t.Fatalf("story SprintExternalID = %q, want 7130607415", page.Items[0].SprintExternalID)
	}
	if page.Items[1].SprintExternalID != "7130607415" {
		t.Fatalf("issue SprintExternalID via field/all fallback = %q, want 7130607415", page.Items[1].SprintExternalID)
	}
}

func TestProvider_PullSprintsParsesCustomDateFieldsAndStatus(t *testing.T) {
	now := time.Now().UTC()
	pastStart := now.Add(-20 * 24 * time.Hour).UnixMilli()
	pastEnd := now.Add(-6 * 24 * time.Hour).UnixMilli()
	curStart := now.Add(-3 * 24 * time.Hour).UnixMilli()
	curEnd := now.Add(7 * 24 * time.Hour).UnixMilli()
	futureStart := now.Add(14 * 24 * time.Hour).UnixMilli()
	futureEnd := now.Add(28 * 24 * time.Hour).UnixMilli()
	sysCreateMs := now.Add(-90 * 24 * time.Hour).UnixMilli()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/open_api/authen/plugin_token":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{"token": "tok", "expire_time": 7200}})
		case "/open_api/proj_a/work_item/sprint/meta":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{
				"fields": []map[string]any{
					{"field_key": "field_d8c964", "field_name": "开始日期", "field_type_key": "date", "is_required": 1},
					{"field_key": "field_9e966a", "field_name": "结束日期", "field_type_key": "date", "is_required": 1},
				},
			}})
		case "/open_api/proj_a/work_item/filter":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"err_code": 0,
				"data": []map[string]any{
					{
						"id":               501,
						"name":             "已归档迭代",
						"work_item_status": map[string]any{"state_key": "started"},
						"fields": []map[string]any{
							{"field_key": "start_time", "field_value": sysCreateMs},
							{"field_key": "field_d8c964", "field_value": pastStart},
							{"field_key": "field_9e966a", "field_value": pastEnd},
							{"field_key": "archiving_status", "field_value": true},
						},
					},
					{
						"id":               502,
						"name":             "当前迭代",
						"work_item_status": map[string]any{"state_key": ""},
						"fields": []map[string]any{
							{"field_key": "start_time", "field_value": sysCreateMs},
							{"field_key": "field_d8c964", "field_value": curStart},
							{"field_key": "field_9e966a", "field_value": curEnd},
							{"field_key": "archiving_status", "field_value": false},
						},
					},
					{
						"id":               503,
						"name":             "未来迭代",
						"work_item_status": map[string]any{"state_key": "started"},
						"fields": []map[string]any{
							{"field_key": "start_time", "field_value": sysCreateMs},
							{"field_key": "field_d8c964", "field_value": futureStart},
							{"field_key": "field_9e966a", "field_value": futureEnd},
							{"field_key": "archiving_status", "field_value": false},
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
	conn := pm.ConnectionConfig{Provider: ProviderName, BaseURL: srv.URL, PluginID: "pid", PluginSecret: "psec"}
	sprints, err := prov.PullSprints(context.Background(), conn, "uk_1", "proj_a")
	if err != nil {
		t.Fatalf("PullSprints error: %v", err)
	}
	if len(sprints) != 3 {
		t.Fatalf("sprints len = %d, want 3", len(sprints))
	}
	if sprints[0].Status != "completed" || sprints[0].StartAt == nil || sprints[0].StartAt.UnixMilli() != pastStart || sprints[0].EndAt == nil || sprints[0].EndAt.UnixMilli() != pastEnd {
		t.Fatalf("sprint[0] unexpected: %+v", sprints[0])
	}
	if sprints[1].Status != "active" || sprints[1].StartAt == nil || sprints[1].StartAt.UnixMilli() != curStart || sprints[1].EndAt == nil || sprints[1].EndAt.UnixMilli() != curEnd {
		t.Fatalf("sprint[1] unexpected: %+v", sprints[1])
	}
	if sprints[2].Status != "planned" || sprints[2].StartAt == nil || sprints[2].StartAt.UnixMilli() != futureStart || sprints[2].EndAt == nil || sprints[2].EndAt.UnixMilli() != futureEnd {
		t.Fatalf("sprint[2] unexpected: %+v", sprints[2])
	}
}

func TestProvider_PullSubTasksForStories(t *testing.T) {
	var seenSubTaskQueryReqs []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/open_api/authen/plugin_token":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": map[string]any{"token": "tok", "expire_time": 7200}})
		case "/open_api/proj_a/work_item/all-types":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []map[string]any{{"type_key": "sub_task", "name": "任务"}}})
		case "/open_api/proj_a/work_item/sub_task/meta":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []any{}})
		case "/open_api/proj_a/field/all":
			_ = json.NewEncoder(w).Encode(map[string]any{"err_code": 0, "data": []any{}})
		case "/open_api/proj_a/work_item/story/7114030152/workflow/query":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"err_code": 0,
				"data": map[string]any{
					"workflow_nodes": []map[string]any{
						{
							"state_key":          "dev",
							"actual_finish_time": "2026-09-16T07:53:26.665Z",
							"node_schedule": map[string]any{
								"estimate_start_date": 1789315200000,
								"estimate_end_date":   1789574399999,
							},
							"sub_tasks": []map[string]any{{"id": "9001"}},
						},
						{
							"state_key":          "qa",
							"actual_finish_time": "",
							"sub_tasks":          []map[string]any{{"id": "9001"}, {"id": "9002"}},
						},
					},
				},
			})
		case "/open_api/proj_a/work_item/story/7114030153/workflow/query":
			http.Error(w, "upstream workflow error", http.StatusInternalServerError)
		case "/open_api/proj_a/work_item/sub_task/query":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			seenSubTaskQueryReqs = append(seenSubTaskQueryReqs, body)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"err_code": 0,
				"data": []map[string]any{
					{
						"id":                 9001,
						"name":               "老子任务1",
						"work_item_type_key": "sub_task",
						"work_item_status":   map[string]any{"state_key": "done"},
						"fields": []map[string]any{
							{"field_key": "linked_work_item", "field_value": 7114030152},
							{"field_key": "related_node", "field_value": "node_dev_7114030152"},
						},
					},
					{
						"id":               9002,
						"name":             "老子任务2",
						"work_item_status": map[string]any{"state_key": "unfinished"},
						"fields":           []map[string]any{},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prov := NewProvider()
	conn := pm.ConnectionConfig{Provider: ProviderName, BaseURL: srv.URL, PluginID: "pid", PluginSecret: "psec"}
	items, err := prov.PullSubTasksForStories(context.Background(), conn, "uk_1", "proj_a", []string{"7114030152", "7114030152", "7114030153", "invalid"})
	if err != nil {
		t.Fatalf("PullSubTasksForStories error: %v", err)
	}
	if len(seenSubTaskQueryReqs) != 1 {
		t.Fatalf("sub_task/query calls = %d, want 1", len(seenSubTaskQueryReqs))
	}
	if _, hasExpand := seenSubTaskQueryReqs[0]["expand"]; hasExpand {
		t.Fatalf("sub_task/query must not send expand key, got %+v", seenSubTaskQueryReqs[0])
	}
	vals := seenSubTaskQueryReqs[0]["work_item_ids"].([]any)
	if len(vals) != 2 || vals[0] != float64(9001) || vals[1] != float64(9002) {
		t.Fatalf("expected [9001 9002] deduped work_item_ids, got %+v", vals)
	}
	if len(items) != 2 {
		t.Fatalf("items len = %d, want 2 subtasks", len(items))
	}
	if items[0].ParentExternalIssueID != "7114030152" || items[0].ExternalNodeID != "dev" || items[0].RemoteFields["work_item_type_name"] != "任务" {
		t.Fatalf("unexpected item[0]: %+v", items[0])
	}
	if items[1].ExternalIssueType != "sub_task" || items[1].ParentExternalIssueID != "7114030152" || items[1].ExternalNodeID != "qa" || items[1].ExternalParentType != "story" {
		t.Fatalf("expected item[1] fallback parent/node from workflow/query, got %+v", items[1])
	}

	snap, qErr := prov.QueryWorkflow(context.Background(), conn, "uk_1", "proj_a", "story", "7114030152", "dag_nodes")
	if qErr != nil {
		t.Fatalf("QueryWorkflow error: %v", qErr)
	}
	if len(snap.Nodes) != 2 {
		t.Fatalf("QueryWorkflow nodes len = %d, want 2", len(snap.Nodes))
	}
	if snap.Nodes[0].ActualFinishedAt == nil || snap.Nodes[0].ActualFinishedAt.UTC().Format(time.RFC3339Nano) != "2026-09-16T07:53:26.665Z" {
		t.Fatalf("unexpected node[0] ActualFinishedAt: %v", snap.Nodes[0].ActualFinishedAt)
	}
	if snap.Nodes[0].EstimateStartAt == nil || snap.Nodes[0].EstimateStartAt.UnixMilli() != 1789315200000 {
		t.Fatalf("unexpected node[0] EstimateStartAt: %v", snap.Nodes[0].EstimateStartAt)
	}
	if snap.Nodes[0].EstimateEndAt == nil || snap.Nodes[0].EstimateEndAt.UnixMilli() != 1789574399999 {
		t.Fatalf("unexpected node[0] EstimateEndAt: %v", snap.Nodes[0].EstimateEndAt)
	}
	if snap.Nodes[1].ActualFinishedAt != nil {
		t.Fatalf("expected nil node[1] ActualFinishedAt for empty string, got %v", snap.Nodes[1].ActualFinishedAt)
	}

	if _, allFailErr := prov.PullSubTasksForStories(context.Background(), conn, "uk_1", "proj_a", []string{"7114030153"}); allFailErr == nil {
		t.Fatalf("expected error when all workflow/query calls fail")
	}
}

func TestMatchSprintFieldKeyAndDeriveSprintStatus(t *testing.T) {
	if got := matchSprintFieldKey([]fieldConf{
		{FieldKey: "field_a", FieldName: "迭代结束日期", FieldTypeKey: "date"},
		{FieldKey: "field_b", FieldName: "所属迭代", FieldTypeKey: "work_item_related_select"},
	}); got != "field_b" {
		t.Fatalf("matchSprintFieldKey = %q, want field_b", got)
	}

	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	endSameDay := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	startPast := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if got := deriveSprintStatus("", false, &startPast, &endSameDay, now); got != "active" {
		t.Fatalf("inclusive end day should be active, got %q", got)
	}
	endTwoDaysAgo := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	if got := deriveSprintStatus("started", false, &startPast, &endTwoDaysAgo, now); got != "completed" {
		t.Fatalf("past end date should override generic started to completed, got %q", got)
	}
	if got := deriveSprintStatus("started", false, nil, nil, now); got != "active" {
		t.Fatalf("started without dates should be active, got %q", got)
	}
}
