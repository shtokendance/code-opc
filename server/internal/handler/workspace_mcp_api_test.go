package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/platformclient"
)

const workspaceMcpTestSecret = "sk-live-workspace-should-never-be-echoed"

var workspaceMcpTestEntry = `{"url":"https://linear.example","headers":{"Authorization":"Bearer ` + workspaceMcpTestSecret + `"}}`

// createWorkspaceMcpServerForTest seeds one library entry and removes it (plus
// any bindings) afterwards, so these tests can share the fixture workspace.
func createWorkspaceMcpServerForTest(t *testing.T, name, config string) string {
	t.Helper()

	var id string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO workspace_mcp_server (workspace_id, name, config)
		VALUES ($1, $2, $3)
		RETURNING id
	`, testWorkspaceID, name, config).Scan(&id); err != nil {
		t.Fatalf("create workspace mcp server: %v", err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		testPool.Exec(ctx, `DELETE FROM agent_mcp_server WHERE server_id = $1`, id)
		testPool.Exec(ctx, `DELETE FROM workspace_mcp_server WHERE id = $1`, id)
	})
	return id
}

func listWorkspaceMcpServersForTest(t *testing.T, mutate func(*http.Request)) (int, []WorkspaceMcpServerResponse, string) {
	t.Helper()

	req := newRequest(http.MethodGet, "/api/workspaces/"+testWorkspaceID+"/mcp-servers", nil)
	req = withURLParam(req, "id", testWorkspaceID)
	if mutate != nil {
		mutate(req)
	}
	w := httptest.NewRecorder()
	testHandler.ListWorkspaceMcpServers(w, req)

	var resp []WorkspaceMcpServerResponse
	raw := w.Body.String()
	if w.Code == http.StatusOK {
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
	}
	return w.Code, resp, raw
}

// The stored entry is write-only (GH #6062): the read path returns the
// non-secret summary and nothing else, for EVERY role. Asserted on the raw
// body, not the decoded struct, so adding a secret-bearing field later fails
// here.
func TestListWorkspaceMcpServers_NeverEchoesSecrets(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	createWorkspaceMcpServerForTest(t, "linear", workspaceMcpTestEntry)

	code, resp, raw := listWorkspaceMcpServersForTest(t, nil)
	if code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", code, raw)
	}
	// The workspace owner is the most privileged caller there is; if anyone
	// could read the credential back it would be this request.
	if strings.Contains(raw, workspaceMcpTestSecret) {
		t.Fatalf("response echoed the shared credential: %s", raw)
	}
	if strings.Contains(raw, "linear.example") {
		t.Fatalf("response echoed the server URL, which is itself credential material: %s", raw)
	}
	var found *WorkspaceMcpServerResponse
	for i := range resp {
		if resp[i].Name == "linear" {
			found = &resp[i]
		}
	}
	if found == nil {
		t.Fatalf("expected the server in the library listing, got %+v", resp)
	}
	if found.Transport != "http" {
		t.Errorf("transport = %q, want http", found.Transport)
	}
	// The library listing has no binding, so no toggle state to report.
	if found.Enabled != nil {
		t.Errorf("library listing must not carry an enabled flag, got %v", *found.Enabled)
	}
}

// The library listing reports how many live agents use each entry, so the
// settings page can show whether removing one affects anybody. Archived
// agents never receive a server and must not inflate the count.
func TestListWorkspaceMcpServers_ReportsLiveAgentCount(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	usedID := createWorkspaceMcpServerForTest(t, "sentry", workspaceMcpTestEntry)
	unusedID := createWorkspaceMcpServerForTest(t, "figma", workspaceMcpTestEntry)
	for _, name := range []string{"ws-mcp-count-a", "ws-mcp-count-b"} {
		addAgentMcpServerForTest(t, createHandlerTestAgent(t, name, nil), usedID)
	}
	archivedID := createHandlerTestAgent(t, "ws-mcp-count-archived", nil)
	addAgentMcpServerForTest(t, archivedID, usedID)
	if _, err := testPool.Exec(context.Background(),
		`UPDATE agent SET archived_at = now() WHERE id = $1`, archivedID); err != nil {
		t.Fatalf("archive agent: %v", err)
	}

	code, resp, raw := listWorkspaceMcpServersForTest(t, nil)
	if code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", code, raw)
	}
	counts := map[string]int64{}
	for _, server := range resp {
		if server.AgentCount == nil {
			t.Fatalf("library listing must report agent_count for %q: %s", server.Name, raw)
		}
		counts[server.ID] = *server.AgentCount
	}
	if counts[usedID] != 2 {
		t.Errorf("agent_count for the assigned server = %d, want 2", counts[usedID])
	}
	if got, ok := counts[unusedID]; !ok || got != 0 {
		t.Errorf("agent_count for the unassigned server = %d (present=%v), want 0", got, ok)
	}
}

func createWorkspaceMcpServerViaAPI(t *testing.T, body any, mutate func(*http.Request)) (int, WorkspaceMcpServerResponse, string) {
	t.Helper()

	req := newRequest(http.MethodPost, "/api/workspaces/"+testWorkspaceID+"/mcp-servers", body)
	req = withURLParam(req, "id", testWorkspaceID)
	if mutate != nil {
		mutate(req)
	}
	w := httptest.NewRecorder()
	testHandler.CreateWorkspaceMcpServer(w, req)

	var resp WorkspaceMcpServerResponse
	raw := w.Body.String()
	if w.Code == http.StatusCreated {
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		t.Cleanup(func() {
			ctx := context.Background()
			testPool.Exec(ctx, `DELETE FROM agent_mcp_server WHERE server_id = $1`, resp.ID)
			testPool.Exec(ctx, `DELETE FROM workspace_mcp_server WHERE id = $1`, resp.ID)
		})
	}
	return w.Code, resp, raw
}

// The defining property of the redesign: creating a library entry gives it to
// nobody. Adding a server must not touch any agent.
func TestCreateWorkspaceMcpServer_BindsToNoAgent(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	agentID := createHandlerTestAgent(t, "ws-mcp-unbound-agent", nil)

	code, resp, raw := createWorkspaceMcpServerViaAPI(t, map[string]any{
		"name":   "linear",
		"config": json.RawMessage(workspaceMcpTestEntry),
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", code, raw)
	}
	if strings.Contains(raw, workspaceMcpTestSecret) {
		t.Fatalf("create response echoed the entry: %s", raw)
	}

	var bindings int
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM agent_mcp_server WHERE server_id = $1`, resp.ID).Scan(&bindings); err != nil {
		t.Fatalf("count bindings: %v", err)
	}
	if bindings != 0 {
		t.Fatalf("creating a library entry bound it to %d agent(s); it must bind to none", bindings)
	}
	// And the agent sees nothing until someone adds it.
	if servers := listAgentMcpServersForTest(t, agentID); len(servers) != 0 {
		t.Fatalf("agent already has %d MCP server(s) without being given any", len(servers))
	}
}

func TestCreateWorkspaceMcpServer_RejectsBadInput(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	for _, body := range []map[string]any{
		{"name": "", "config": map[string]any{"url": "https://mcp.example"}},
		{"name": "has space", "config": map[string]any{"url": "https://mcp.example"}},
		{"name": "ok", "config": map[string]any{}},
		{"name": "ok", "config": "not-an-object"},
		{"name": "ok"},
	} {
		code, _, raw := createWorkspaceMcpServerViaAPI(t, body, nil)
		if code != http.StatusBadRequest {
			t.Errorf("body %v: expected 400, got %d: %s", body, code, raw)
		}
	}
}

func TestCreateWorkspaceMcpServer_RejectsDuplicateName(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	createWorkspaceMcpServerForTest(t, "linear", workspaceMcpTestEntry)

	code, _, raw := createWorkspaceMcpServerViaAPI(t, map[string]any{
		"name":   "linear",
		"config": map[string]any{"url": "https://other.example"},
	}, nil)
	if code != http.StatusConflict {
		t.Fatalf("expected 409 for a duplicate name, got %d: %s", code, raw)
	}
}

// Curating the library stays a human admin action: a task token running under
// an owner's PAT must not be able to add a shared server.
func TestCreateWorkspaceMcpServer_DeniesAgentActor(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	caller := createHandlerTestAgent(t, "ws-mcp-lib-writer", nil)
	taskID := insertHandlerTestTask(t, caller)

	code, _, raw := createWorkspaceMcpServerViaAPI(t, map[string]any{
		"name":   "linear",
		"config": map[string]any{"url": "https://mcp.example"},
	}, func(req *http.Request) {
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Agent-ID", caller)
		req.Header.Set("X-Task-ID", taskID)
	})
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 for an agent actor, got %d: %s", code, raw)
	}
}

// Renaming is safe in this model precisely because bindings key off the id.
func TestUpdateWorkspaceMcpServer_RenameKeepsBindings(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	serverID := createWorkspaceMcpServerForTest(t, "linear", workspaceMcpTestEntry)
	agentID := createHandlerTestAgent(t, "ws-mcp-rename-agent", nil)
	addAgentMcpServerForTest(t, agentID, serverID)

	req := newRequest(http.MethodPut, "/api/workspaces/"+testWorkspaceID+"/mcp-servers/"+serverID,
		map[string]any{"name": "linear-v2"})
	req = withURLParams(req, "id", testWorkspaceID, "serverId", serverID)
	w := httptest.NewRecorder()
	testHandler.UpdateWorkspaceMcpServer(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	servers := listAgentMcpServersForTest(t, agentID)
	if len(servers) != 1 || servers[0].Name != "linear-v2" {
		t.Fatalf("binding did not follow the rename: %+v", servers)
	}
}

// Deleting a library entry has to sweep its bindings: the junction carries no
// foreign key, so an orphan would keep pointing at a server that is gone.
func TestDeleteWorkspaceMcpServer_SweepsBindings(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	serverID := createWorkspaceMcpServerForTest(t, "linear", workspaceMcpTestEntry)
	agentID := createHandlerTestAgent(t, "ws-mcp-delete-agent", nil)
	addAgentMcpServerForTest(t, agentID, serverID)

	req := newRequest(http.MethodDelete, "/api/workspaces/"+testWorkspaceID+"/mcp-servers/"+serverID, nil)
	req = withURLParams(req, "id", testWorkspaceID, "serverId", serverID)
	w := httptest.NewRecorder()
	testHandler.DeleteWorkspaceMcpServer(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d: %s", w.Code, w.Body.String())
	}

	var bindings int
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM agent_mcp_server WHERE server_id = $1`, serverID).Scan(&bindings); err != nil {
		t.Fatalf("count bindings: %v", err)
	}
	if bindings != 0 {
		t.Fatalf("delete left %d orphaned binding(s)", bindings)
	}
}

func listAgentMcpServersForTest(t *testing.T, agentID string) []WorkspaceMcpServerResponse {
	t.Helper()

	req := newRequest(http.MethodGet, "/api/agents/"+agentID+"/mcp-servers", nil)
	req = withURLParam(req, "id", agentID)
	w := httptest.NewRecorder()
	testHandler.ListAgentMcpServers(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("ListAgentMcpServers: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp []WorkspaceMcpServerResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return resp
}

func addAgentMcpServerForTest(t *testing.T, agentID, serverID string) []WorkspaceMcpServerResponse {
	t.Helper()

	req := newRequest(http.MethodPost, "/api/agents/"+agentID+"/mcp-servers",
		map[string]any{"server_id": serverID})
	req = withURLParam(req, "id", agentID)
	w := httptest.NewRecorder()
	testHandler.AddAgentMcpServer(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("AddAgentMcpServer: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp []WorkspaceMcpServerResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return resp
}

func TestAgentMcpServerBinding_AddToggleRemove(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	serverID := createWorkspaceMcpServerForTest(t, "linear", workspaceMcpTestEntry)
	agentID := createHandlerTestAgent(t, "ws-mcp-binding-agent", nil)

	// Add — the response is the resulting binding list, so the client never
	// has to guess.
	servers := addAgentMcpServerForTest(t, agentID, serverID)
	if len(servers) != 1 || servers[0].ID != serverID {
		t.Fatalf("expected the server to be bound, got %+v", servers)
	}
	if servers[0].Enabled == nil || !*servers[0].Enabled {
		t.Fatalf("a freshly added server must be enabled, got %+v", servers[0])
	}
	// Adding twice is idempotent rather than an error.
	if servers = addAgentMcpServerForTest(t, agentID, serverID); len(servers) != 1 {
		t.Fatalf("re-adding duplicated the binding: %+v", servers)
	}

	// Toggle off — the binding survives so turning it back on is one click.
	req := newRequest(http.MethodPut, "/api/agents/"+agentID+"/mcp-servers/"+serverID+"/enabled",
		map[string]any{"enabled": false})
	req = withURLParams(req, "id", agentID, "serverId", serverID)
	w := httptest.NewRecorder()
	testHandler.SetAgentMcpServerEnabled(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("SetAgentMcpServerEnabled: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	servers = listAgentMcpServersForTest(t, agentID)
	if len(servers) != 1 || servers[0].Enabled == nil || *servers[0].Enabled {
		t.Fatalf("expected the binding to survive as disabled, got %+v", servers)
	}

	// Remove — the library entry itself is untouched.
	req = newRequest(http.MethodDelete, "/api/agents/"+agentID+"/mcp-servers/"+serverID, nil)
	req = withURLParams(req, "id", agentID, "serverId", serverID)
	w = httptest.NewRecorder()
	testHandler.RemoveAgentMcpServer(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("RemoveAgentMcpServer: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if servers = listAgentMcpServersForTest(t, agentID); len(servers) != 0 {
		t.Fatalf("expected no bindings after removal, got %+v", servers)
	}
	var libraryRows int
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM workspace_mcp_server WHERE id = $1`, serverID).Scan(&libraryRows); err != nil {
		t.Fatalf("count library rows: %v", err)
	}
	if libraryRows != 1 {
		t.Fatalf("removing a binding deleted the library entry")
	}
}

// A server id from another workspace must not bind across the tenant boundary.
func TestAddAgentMcpServer_RejectsServerFromAnotherWorkspace(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	var otherWorkspaceID, otherServerID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO workspace (name, slug, description, issue_prefix)
		VALUES ('Other WS', 'ws-mcp-other', '', 'OTH')
		RETURNING id
	`).Scan(&otherWorkspaceID); err != nil {
		t.Fatalf("create other workspace: %v", err)
	}
	t.Cleanup(func() { testPool.Exec(context.Background(), `DELETE FROM workspace WHERE id = $1`, otherWorkspaceID) })
	if err := testPool.QueryRow(ctx, `
		INSERT INTO workspace_mcp_server (workspace_id, name, config)
		VALUES ($1, 'foreign', '{"url":"https://foreign.example"}')
		RETURNING id
	`, otherWorkspaceID).Scan(&otherServerID); err != nil {
		t.Fatalf("create foreign server: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM workspace_mcp_server WHERE id = $1`, otherServerID)
	})

	agentID := createHandlerTestAgent(t, "ws-mcp-tenant-agent", nil)
	req := newRequest(http.MethodPost, "/api/agents/"+agentID+"/mcp-servers",
		map[string]any{"server_id": otherServerID})
	req = withURLParam(req, "id", agentID)
	w := httptest.NewRecorder()
	testHandler.AddAgentMcpServer(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for a server from another workspace, got %d: %s", w.Code, w.Body.String())
	}
}

// The agent's binding list is secret-free too, and an agent actor may not
// change its own assignments.
func TestAgentMcpServerBinding_ResponseIsSecretFreeAndAgentActorsCannotWrite(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	serverID := createWorkspaceMcpServerForTest(t, "linear", workspaceMcpTestEntry)
	agentID := createHandlerTestAgent(t, "ws-mcp-actor-agent", nil)

	req := newRequest(http.MethodGet, "/api/agents/"+agentID+"/mcp-servers", nil)
	req = withURLParam(req, "id", agentID)
	w := httptest.NewRecorder()
	testHandler.ListAgentMcpServers(w, req)
	if strings.Contains(w.Body.String(), workspaceMcpTestSecret) {
		t.Fatalf("agent binding list echoed the entry: %s", w.Body.String())
	}

	taskID := insertHandlerTestTask(t, agentID)
	req = newRequest(http.MethodPost, "/api/agents/"+agentID+"/mcp-servers",
		map[string]any{"server_id": serverID})
	req = withURLParam(req, "id", agentID)
	req.Header.Set("X-Actor-Source", "task_token")
	req.Header.Set("X-Agent-ID", agentID)
	req.Header.Set("X-Task-ID", taskID)
	w = httptest.NewRecorder()
	testHandler.AddAgentMcpServer(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for an agent actor, got %d: %s", w.Code, w.Body.String())
	}
}

func TestResolveTenantFromDeptCode(t *testing.T) {
	if got := ResolveTenantFromDeptCode("12503"); got != "32503" {
		t.Errorf("expected 32503, got %s", got)
	}
	if got := ResolveTenantFromDeptCode("hr-custom"); got != "hr-custom" {
		t.Errorf("expected hr-custom, got %s", got)
	}
}

func TestListAgentMcpServers_EnterpriseAggregation(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	// Create a department workspace with slug 'dept-12345'
	var deptWorkspaceID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO workspace (name, slug, description, issue_prefix)
		VALUES ('Dept 12345', 'dept-12345', '', 'DPT')
		RETURNING id
	`).Scan(&deptWorkspaceID); err != nil {
		t.Fatalf("create dept workspace: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM workspace WHERE id = $1`, deptWorkspaceID)
	})

	// Add member
	if _, err := testPool.Exec(ctx, `
		INSERT INTO member (workspace_id, user_id, role)
		VALUES ($1, $2, 'owner')
		ON CONFLICT DO NOTHING
	`, deptWorkspaceID, testUserID); err != nil {
		t.Fatalf("create dept member: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM member WHERE workspace_id = $1`, deptWorkspaceID)
	})

	// Create an agent in this department workspace
	var agentID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent (
			workspace_id, name, description, runtime_mode, runtime_config,
			runtime_id, visibility, max_concurrent_tasks, owner_id,
			instructions, custom_env, custom_args
		)
		VALUES ($1, 'dept-test-agent', '', 'cloud', '{}'::jsonb,
		        $2, 'workspace', 1, $3, '', '{}'::jsonb, '[]'::jsonb)
		RETURNING id
	`, deptWorkspaceID, handlerTestRuntimeID(t), testUserID).Scan(&agentID); err != nil {
		t.Fatalf("create dept agent: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent WHERE id = $1`, agentID)
	})

	// Mock server
	var return502 bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if return502 {
			w.WriteHeader(http.StatusBadGateway)
			w.Write([]byte("502 Bad Gateway"))
			return
		}
		tenant := r.URL.Query().Get("tenant")
		if tenant != "32345" {
			t.Errorf("expected tenant 32345 (20000+12345), got %q", tenant)
		}
		includeSchema := r.URL.Query().Get("include_schema")
		if includeSchema != "true" {
			t.Errorf("expected include_schema=true, got %q", includeSchema)
		}

		resp := platformclient.ListServicesResponse{
			Services: []platformclient.EnterpriseMcpService{
				{
					ServiceID: "kb-search",
					Tools: []platformclient.ToolDefinition{
						{
							Name:        "query_kb",
							Description: "Search enterprise knowledge base",
							InputSchema: json.RawMessage(`{"type":"object"}`),
						},
					},
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer ts.Close()

	origClient := testHandler.PlatformClient
	testHandler.PlatformClient = platformclient.NewClient(ts.URL, "test", time.Second)
	t.Cleanup(func() {
		testHandler.PlatformClient = origClient
	})

	// 1. Verify successful enterprise services aggregation
	req := newRequest(http.MethodGet, "/api/agents/"+agentID+"/mcp-servers", nil)
	req = withURLParam(req, "id", agentID)
	req.Header.Set("X-Workspace-ID", deptWorkspaceID)
	w := httptest.NewRecorder()
	testHandler.ListAgentMcpServers(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var resp []WorkspaceMcpServerResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	var foundEnterprise bool
	for _, s := range resp {
		if s.Source == "enterprise" {
			foundEnterprise = true
			if s.ID != "enterprise-kb-search" {
				t.Errorf("expected ID enterprise-kb-search, got %q", s.ID)
			}
			if s.WorkspaceID != deptWorkspaceID {
				t.Errorf("expected WorkspaceID %q, got %q", deptWorkspaceID, s.WorkspaceID)
			}
			if s.Name != "kb-search" {
				t.Errorf("expected Name kb-search, got %q", s.Name)
			}
			if s.Transport != "remote_bridge" {
				t.Errorf("expected Transport remote_bridge, got %q", s.Transport)
			}
			if s.Enabled == nil || !*s.Enabled {
				t.Errorf("expected Enabled to be true, got %v", s.Enabled)
			}
			if len(s.Tools) != 1 || s.Tools[0].Name != "query_kb" {
				t.Errorf("expected Tools to contain query_kb, got %+v", s.Tools)
			}
			if s.Tools[0].Description != "Search enterprise knowledge base" {
				t.Errorf("expected Tool description, got %q", s.Tools[0].Description)
			}
		}
	}
	if !foundEnterprise {
		t.Fatalf("expected enterprise service in response, got %+v", resp)
	}

	// 2. Verify graceful degradation when mock server returns 502
	return502 = true
	w = httptest.NewRecorder()
	req = newRequest(http.MethodGet, "/api/agents/"+agentID+"/mcp-servers", nil)
	req = withURLParam(req, "id", agentID)
	req.Header.Set("X-Workspace-ID", deptWorkspaceID)
	testHandler.ListAgentMcpServers(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on 502 error, got %d: %s", w.Code, w.Body.String())
	}
	var respAfterError []WorkspaceMcpServerResponse
	if err := json.Unmarshal(w.Body.Bytes(), &respAfterError); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	for _, s := range respAfterError {
		if s.Source == "enterprise" {
			t.Errorf("did not expect enterprise service when gateway is 502, got %+v", s)
		}
	}
}

func TestListWorkspaceMcpServers_EnterpriseAggregation(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	// Create a department workspace with slug 'dept-23456'
	var deptWorkspaceID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO workspace (name, slug, description, issue_prefix)
		VALUES ('Dept 23456', 'dept-23456', '', 'DPT')
		RETURNING id
	`).Scan(&deptWorkspaceID); err != nil {
		t.Fatalf("create dept workspace: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM workspace WHERE id = $1`, deptWorkspaceID)
	})

	// Add member
	if _, err := testPool.Exec(ctx, `
		INSERT INTO member (workspace_id, user_id, role)
		VALUES ($1, $2, 'owner')
		ON CONFLICT DO NOTHING
	`, deptWorkspaceID, testUserID); err != nil {
		t.Fatalf("create dept member: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM member WHERE workspace_id = $1`, deptWorkspaceID)
	})

	// Mock server
	var return502 bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if return502 {
			w.WriteHeader(http.StatusBadGateway)
			w.Write([]byte("502 Bad Gateway"))
			return
		}
		tenant := r.URL.Query().Get("tenant")
		if tenant != "43456" {
			t.Errorf("expected tenant 43456 (20000+23456), got %q", tenant)
		}
		resp := platformclient.ListServicesResponse{
			Services: []platformclient.EnterpriseMcpService{
				{
					ServiceID: "corp-hr",
					Tools: []platformclient.ToolDefinition{
						{
							Name:        "get_employee_info",
							Description: "Query employee information",
							InputSchema: json.RawMessage(`{"type":"object"}`),
						},
					},
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer ts.Close()

	origClient := testHandler.PlatformClient
	testHandler.PlatformClient = platformclient.NewClient(ts.URL, "test", time.Second)
	t.Cleanup(func() {
		testHandler.PlatformClient = origClient
	})

	// 1. Verify successful enterprise services aggregation on ListWorkspaceMcpServers
	req := newRequest(http.MethodGet, "/api/workspaces/"+deptWorkspaceID+"/mcp-servers", nil)
	req = withURLParam(req, "id", deptWorkspaceID)
	w := httptest.NewRecorder()
	testHandler.ListWorkspaceMcpServers(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var resp []WorkspaceMcpServerResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	var foundEnterprise bool
	for _, s := range resp {
		if s.Source == "enterprise" {
			foundEnterprise = true
			if s.ID != "enterprise-corp-hr" {
				t.Errorf("expected ID enterprise-corp-hr, got %q", s.ID)
			}
			if s.WorkspaceID != deptWorkspaceID {
				t.Errorf("expected WorkspaceID %q, got %q", deptWorkspaceID, s.WorkspaceID)
			}
			if s.Name != "corp-hr" {
				t.Errorf("expected Name corp-hr, got %q", s.Name)
			}
			if s.Transport != "remote_bridge" {
				t.Errorf("expected Transport remote_bridge, got %q", s.Transport)
			}
			if len(s.Tools) != 1 || s.Tools[0].Name != "get_employee_info" {
				t.Errorf("expected Tools to contain get_employee_info, got %+v", s.Tools)
			}
		}
	}
	if !foundEnterprise {
		t.Fatalf("expected enterprise service in response, got %+v", resp)
	}

	// 2. Verify graceful degradation when mock server returns 502
	return502 = true
	w = httptest.NewRecorder()
	req = newRequest(http.MethodGet, "/api/workspaces/"+deptWorkspaceID+"/mcp-servers", nil)
	req = withURLParam(req, "id", deptWorkspaceID)
	testHandler.ListWorkspaceMcpServers(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on 502 error, got %d: %s", w.Code, w.Body.String())
	}
}

func TestListWorkspaceMcpServers_EnterpriseWorkspace(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	// Create an enterprise workspace with slug 'ent-296492'
	var entWorkspaceID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO workspace (name, slug, description, issue_prefix)
		VALUES ('Tech Center', 'ent-296492', '', 'TC')
		RETURNING id
	`).Scan(&entWorkspaceID); err != nil {
		t.Fatalf("create ent workspace: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM workspace WHERE id = $1`, entWorkspaceID)
	})

	if _, err := testPool.Exec(ctx, `
		INSERT INTO member (workspace_id, user_id, role)
		VALUES ($1, $2, 'owner')
		ON CONFLICT DO NOTHING
	`, entWorkspaceID, testUserID); err != nil {
		t.Fatalf("create ent member: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM member WHERE workspace_id = $1`, entWorkspaceID)
	})

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tenant := r.URL.Query().Get("tenant")
		if tenant != "296492" {
			t.Errorf("expected tenant 296492, got %q", tenant)
		}
		resp := platformclient.ListServicesResponse{
			Services: []platformclient.EnterpriseMcpService{
				{
					ServiceID:   "svc-laifu-base",
					Name:        "来福基础服务",
					Description: "基础检索服务",
					Tools: []platformclient.ToolDefinition{
						{
							Name:        "user_search",
							Description: "用户检索",
							InputSchema: json.RawMessage(`{"type":"object"}`),
						},
					},
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer ts.Close()

	origClient := testHandler.PlatformClient
	testHandler.PlatformClient = platformclient.NewClient(ts.URL, "test", time.Second)
	t.Cleanup(func() {
		testHandler.PlatformClient = origClient
	})

	req := newRequest(http.MethodGet, "/api/workspaces/"+entWorkspaceID+"/mcp-servers", nil)
	req = withURLParam(req, "id", entWorkspaceID)
	w := httptest.NewRecorder()
	testHandler.ListWorkspaceMcpServers(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var resp []WorkspaceMcpServerResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	var foundEnterprise bool
	for _, s := range resp {
		if s.Source == "enterprise" {
			foundEnterprise = true
			if s.ID != "enterprise-svc-laifu-base" {
				t.Errorf("expected ID enterprise-svc-laifu-base, got %q", s.ID)
			}
			if s.Name != "来福基础服务" {
				t.Errorf("expected Name 来福基础服务, got %q", s.Name)
			}
			if len(s.Tools) != 1 || s.Tools[0].Name != "user_search" {
				t.Errorf("expected 1 tool 'user_search', got %v", s.Tools)
			}
		}
	}
	if !foundEnterprise {
		t.Fatal("enterprise mcp services not found in response for ent-* workspace")
	}
}

func TestListWorkspaceMcpServers_UserToken_CustomWorkspace(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer user-token-abc" {
			t.Errorf("expected user bearer token, got %q", r.Header.Get("Authorization"))
		}
		if r.URL.Query().Get("all_spaces") != "true" {
			t.Errorf("expected all_spaces=true, got %q", r.URL.RawQuery)
		}
		if r.URL.Query().Get("include_schema") != "true" {
			t.Errorf("expected include_schema=true, got %q", r.URL.RawQuery)
		}
		resp := platformclient.ListServicesResponse{}
		resp.Data.Services = []platformclient.EnterpriseMcpService{
			{
				ServiceID:   "svc-user-erp",
				Name:        "ERP服务",
				Description: "用户有权限的ERP服务",
				TenantID:    "10001",
				Tools: []platformclient.ToolDefinition{
					{Name: "query_price", Description: "查询价格"},
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer ts.Close()

	origClient := testHandler.PlatformClient
	testHandler.PlatformClient = platformclient.NewClient(ts.URL, "service-token", time.Second)
	t.Cleanup(func() {
		testHandler.PlatformClient = origClient
	})

	code, resp, raw := listWorkspaceMcpServersForTest(t, func(req *http.Request) {
		req.Header.Set("Authorization", "Bearer user-token-abc")
	})
	if code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", code, raw)
	}
	var found bool
	for _, s := range resp {
		if s.Source == "enterprise" && s.ID == "enterprise-svc-user-erp" {
			found = true
			if s.Name != "ERP服务" || s.Description != "用户有权限的ERP服务" {
				t.Errorf("unexpected server metadata: %+v", s)
			}
			if len(s.Tools) != 1 || s.Tools[0].Name != "query_price" {
				t.Errorf("unexpected tools: %+v", s.Tools)
			}
		}
	}
	if !found {
		t.Fatalf("expected enterprise service for user-token request on custom workspace, got %+v", resp)
	}
}
