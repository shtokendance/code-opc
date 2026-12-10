package platformclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestListServices_Success(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("unexpected authorization header: %s", r.Header.Get("Authorization"))
		}
		if r.URL.Path != "/integration/v1/mcp/services" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if r.URL.Query().Get("tenant") != "20001" {
			t.Errorf("unexpected tenant: %s", r.URL.Query().Get("tenant"))
		}
		if r.URL.Query().Get("include_schema") != "true" {
			t.Errorf("expected include_schema=true")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{
			"services": [
				{
					"service_id": "weknora-kb",
					"tools": [
						{
							"name": "kb_search",
							"description": "搜索企业知识库",
							"input_schema": {"type": "object", "properties": {"query": {"type": "string"}}}
						}
					]
				}
			]
		}`))
	}))
	defer ts.Close()

	client := NewClient(ts.URL, "test-token", 5*time.Second)
	services, err := client.ListServices(context.Background(), "20001", true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(services) != 1 {
		t.Fatalf("expected 1 service, got %d", len(services))
	}
	if services[0].ServiceID != "weknora-kb" {
		t.Errorf("expected service_id=weknora-kb, got %s", services[0].ServiceID)
	}
	if len(services[0].Tools) != 1 || services[0].Tools[0].Name != "kb_search" {
		t.Errorf("expected tool kb_search, got %+v", services[0].Tools)
	}
}

func TestListServices_TimeoutOrError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error": "upstream unavailable"}`))
	}))
	defer ts.Close()

	client := NewClient(ts.URL, "test-token", 1*time.Second)
	_, err := client.ListServices(context.Background(), "20001", true)
	if err == nil {
		t.Fatal("expected error on 502, got nil")
	}
}

func TestInvokeTask_Success(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("unexpected authorization header: %s", r.Header.Get("Authorization"))
		}
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected content-type: %s", r.Header.Get("Content-Type"))
		}
		if r.URL.Path != "/integration/v1/mcp/invoke-task" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if r.Method != http.MethodPost {
			t.Errorf("unexpected method: %s", r.Method)
		}

		var req TaskInvocationRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode request body failed: %v", err)
		}
		if req.Subject != "user-1" || req.TenantID != "20001" || req.ServiceID != "weknora-kb" ||
			req.ToolName != "kb_search" || req.TaskID != "task-100" || req.Device != "dev-1" {
			t.Errorf("unexpected request content: %+v", req)
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{
			"success": true,
			"data": {
				"invocation_id": "inv-001",
				"status": "created"
			}
		}`))
	}))
	defer ts.Close()

	client := NewClient(ts.URL, "test-token", 5*time.Second)
	if client.BaseURL() != ts.URL {
		t.Errorf("expected BaseURL %s, got %s", ts.URL, client.BaseURL())
	}
	if client.ServiceToken() != "test-token" {
		t.Errorf("expected ServiceToken test-token, got %s", client.ServiceToken())
	}

	resp, err := client.InvokeTask(context.Background(), TaskInvocationRequest{
		Subject:   "user-1",
		TenantID:  "20001",
		ServiceID: "weknora-kb",
		ToolName:  "kb_search",
		Arguments: json.RawMessage(`{"query":"test"}`),
		TaskID:    "task-100",
		Device:    "dev-1",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !resp.Success {
		t.Errorf("expected success true, got false")
	}
	if resp.Data.InvocationID != "inv-001" || resp.Data.Status != "created" {
		t.Errorf("unexpected data: %+v", resp.Data)
	}
}

func TestInvokeTask_Error(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{
			"success": false,
			"error": {
				"code": "SPACE_FORBIDDEN",
				"message": "tenant not in active entitlement set"
			}
		}`))
	}))
	defer ts.Close()

	client := NewClient(ts.URL, "test-token", 5*time.Second)
	_, err := client.InvokeTask(context.Background(), TaskInvocationRequest{
		Subject:   "user-1",
		TenantID:  "20001",
		ServiceID: "weknora-kb",
		ToolName:  "kb_search",
		TaskID:    "task-100",
		Device:    "dev-1",
	})
	if err == nil {
		t.Fatal("expected error on 403, got nil")
	}
}

func TestGetInvocation_Success(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("unexpected authorization header: %s", r.Header.Get("Authorization"))
		}
		if r.URL.Path != "/integration/v1/mcp/invocations/inv-001" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if r.Method != http.MethodGet {
			t.Errorf("unexpected method: %s", r.Method)
		}
		q := r.URL.Query()
		if q.Get("subject") != "user-1" || q.Get("tenant") != "20001" ||
			q.Get("task_id") != "task-100" || q.Get("device") != "dev-1" {
			t.Errorf("unexpected query params: %s", r.URL.RawQuery)
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{
			"success": true,
			"data": {
				"invocation_id": "inv-001",
				"status": "completed",
				"result_ref": {"answer": "knowledge result"}
			}
		}`))
	}))
	defer ts.Close()

	client := NewClient(ts.URL, "test-token", 5*time.Second)
	resp, err := client.GetInvocation(context.Background(), "inv-001", "user-1", "20001", "task-100", "dev-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !resp.Success {
		t.Errorf("expected success true, got false")
	}
	if resp.Data.InvocationID != "inv-001" || resp.Data.Status != "completed" {
		t.Errorf("unexpected data: %+v", resp.Data)
	}
	if string(resp.Data.ResultRef) != `{"answer": "knowledge result"}` {
		t.Errorf("unexpected result_ref: %s", string(resp.Data.ResultRef))
	}
}

func TestGetInvocation_Error(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error": "invocation not found"}`))
	}))
	defer ts.Close()

	client := NewClient(ts.URL, "test-token", 5*time.Second)
	_, err := client.GetInvocation(context.Background(), "inv-missing", "user-1", "20001", "task-100", "dev-1")
	if err == nil {
		t.Fatal("expected error on 404, got nil")
	}
}

func TestListResourceSkills_Success(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer user-jwt-123" {
			t.Errorf("expected user bearer token, got %q", r.Header.Get("Authorization"))
		}
		if r.URL.Path != "/integration/v1/resources/skills" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{
			"items": [
				{
					"resource_kind": "skill_catalog",
					"tenant_id": "296492",
					"tenant_name": "技术交付中心",
					"catalog_id": "cat-1",
					"name": "delivery-helper",
					"description": "交付助手",
					"version": "1.0.0",
					"bundle_sha256": "abcd1234",
					"availability": "available"
				}
			],
			"total": 1,
			"offset": 0,
			"limit": 100,
			"complete": true,
			"failures": []
		}`))
	}))
	defer ts.Close()

	client := NewClient(ts.URL, "service-token", 5*time.Second)
	resp, err := client.ListResourceSkills(context.Background(), "user-jwt-123", "", "", 0, 100)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(resp.Items) != 1 || resp.Items[0].CatalogID != "cat-1" || resp.Items[0].TenantName != "技术交付中心" {
		t.Fatalf("unexpected items: %+v", resp.Items)
	}
}

func TestDownloadResourceSkillArchive_Success(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer user-jwt-123" {
			t.Errorf("expected user bearer token, got %q", r.Header.Get("Authorization"))
		}
		if r.URL.Path != "/integration/v1/resources/skills/cat-1/archive" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if r.URL.Query().Get("tenant_id") != "296492" || r.URL.Query().Get("expected_sha256") != "sha123" {
			t.Errorf("unexpected query: %s", r.URL.RawQuery)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("PK\x03\x04fakezip"))
	}))
	defer ts.Close()

	client := NewClient(ts.URL, "service-token", 5*time.Second)
	data, err := client.DownloadResourceSkillArchive(context.Background(), "user-jwt-123", "cat-1", "296492", "sha123", 1024)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(data) != "PK\x03\x04fakezip" {
		t.Fatalf("unexpected archive bytes: %q", string(data))
	}
}

func TestListKnowledgeBases_IncludesShared(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/integration/v1/resources/knowledge-bases" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if r.URL.Query().Get("include_shared") != "true" {
			t.Errorf("expected include_shared=true, got %q", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{
			"items": [
				{
					"resource_kind": "knowledge_base",
					"tenant_id": "296492",
					"tenant_name": "技术交付中心",
					"knowledge_base_id": "kb-1",
					"name": "共享知识库",
					"availability": "available"
				}
			],
			"total": 1,
			"offset": 0,
			"limit": 100,
			"complete": true,
			"failures": []
		}`))
	}))
	defer ts.Close()

	client := NewClient(ts.URL, "service-token", 5*time.Second)
	resp, err := client.ListKnowledgeBases(context.Background(), "user-jwt-123", "", "", 0, 100)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(resp.Items) != 1 || resp.Items[0].KnowledgeBaseID != "kb-1" {
		t.Fatalf("unexpected items: %+v", resp.Items)
	}
}

func TestListUserServices_Success(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer user-jwt-123" {
			t.Errorf("expected user bearer token, got %q", r.Header.Get("Authorization"))
		}
		if r.URL.Path != "/integration/v1/mcp/services" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if r.URL.Query().Get("all_spaces") != "true" {
			t.Errorf("expected all_spaces=true, got %q", r.URL.RawQuery)
		}
		if r.URL.Query().Get("include_schema") != "true" {
			t.Errorf("expected include_schema=true, got %q", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{
			"success": true,
			"data": {
				"services": [
					{
						"service_id": "svc-erp",
						"name": "ERP Service",
						"description": "ERP tools",
						"tenant_id": "10001",
						"tenant_name": "本来生活",
						"tools": [
							{
								"name": "get_price",
								"description": "Get price",
								"input_schema": {"type": "object"}
							}
						]
					}
				]
			}
		}`))
	}))
	defer ts.Close()

	client := NewClient(ts.URL, "service-token", 5*time.Second)
	services, err := client.ListUserServices(context.Background(), " user-jwt-123 ", true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(services) != 1 {
		t.Fatalf("expected 1 service, got %d", len(services))
	}
	if services[0].ServiceID != "svc-erp" || services[0].TenantID != "10001" || services[0].TenantName != "本来生活" {
		t.Fatalf("unexpected service: %+v", services[0])
	}
}

func TestInvokeUser_And_GetUserInvocation(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer user-jwt-123" {
			t.Errorf("expected user bearer token, got %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/integration/v1/mcp/invoke":
			var req UserInvocationRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("decode request: %v", err)
			}
			if req.ServiceID != "svc-erp" || req.ToolName != "get_price" || req.TenantID != "10001" {
				t.Errorf("unexpected invoke request: %+v", req)
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"success":true,"data":{"invocation_id":"inv-u-1","status":"created"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/integration/v1/mcp/invocations/inv-u-1":
			if r.URL.Query().Get("tenant") != "10001" {
				t.Errorf("expected tenant=10001, got %q", r.URL.RawQuery)
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"success":true,"data":{"invocation_id":"inv-u-1","status":"completed","result_ref":{"ok":true}}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	client := NewClient(ts.URL, "service-token", 5*time.Second)
	inv, err := client.InvokeUser(context.Background(), "user-jwt-123", UserInvocationRequest{
		ServiceID: "svc-erp",
		ToolName:  "get_price",
		Arguments: json.RawMessage(`{"id":1}`),
		TenantID:  "10001",
	})
	if err != nil {
		t.Fatalf("InvokeUser failed: %v", err)
	}
	if inv.Data.InvocationID != "inv-u-1" {
		t.Fatalf("unexpected invocation_id: %q", inv.Data.InvocationID)
	}

	status, err := client.GetUserInvocation(context.Background(), "user-jwt-123", "inv-u-1", "10001")
	if err != nil {
		t.Fatalf("GetUserInvocation failed: %v", err)
	}
	if status.Data.Status != "completed" {
		t.Fatalf("unexpected status: %q", status.Data.Status)
	}
}

func TestClient_DecideUserInvocation(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/integration/v1/mcp/invocations/inv-u-9/decision" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if r.URL.Query().Get("tenant") != "10001" {
			t.Fatalf("expected tenant=10001, got %q", r.URL.RawQuery)
		}
		if r.Header.Get("Authorization") != "Bearer user-jwt-123" {
			t.Fatalf("expected user bearer token, got %q", r.Header.Get("Authorization"))
		}
		var body DecideInvocationRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if body.Decision != "approve" || body.ArgsDigest != "digest-1" || body.PolicyVersion != "pol-v2" {
			t.Fatalf("unexpected decision body: %+v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"success":true,"data":{"invocation":{"invocation_id":"inv-u-9","status":"succeeded","result_ref":{"items":[1,2]}}}}`))
	}))
	defer ts.Close()

	client := NewClient(ts.URL, "service-token", 5*time.Second)
	resp, err := client.DecideUserInvocation(context.Background(), "user-jwt-123", "inv-u-9", "10001", DecideInvocationRequest{
		Decision:      "approve",
		ArgsDigest:    "digest-1",
		PolicyVersion: "pol-v2",
	})
	if err != nil {
		t.Fatalf("DecideUserInvocation failed: %v", err)
	}
	if resp.Data.Invocation.Status != "succeeded" || string(resp.Data.Invocation.ResultRef) != `{"items":[1,2]}` {
		t.Fatalf("unexpected response: %+v", resp)
	}
}
