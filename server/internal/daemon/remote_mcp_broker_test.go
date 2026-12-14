package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/pkg/approval"
	"github.com/multica-ai/multica/server/pkg/platformclient"
	"github.com/multica-ai/multica/server/pkg/remotemcp"
	"github.com/multica-ai/multica/server/pkg/remotemcp/remotemcptest"
)

func TestRemoteMCPServerNameUsesSafeDistinctContributionIdentities(t *testing.T) {
	connections := []remotemcp.Connection{
		{ContributionKey: "example__toolbox", ContributionID: "plugin:12345678-1234-4234-8234-1234567890ab:toolbox"},
		{ContributionKey: "example__toolbox", ContributionID: "plugin:12345678-1234-4234-8234-1234567890ac:toolbox"},
		{ContributionKey: "example__toolbox", ContributionID: "plugin:12345678-1234-4234-8234-1234567890ab:other_hook"},
		{ContributionKey: "Mixed Case/☃", ContributionID: "00000000-0000-0000-0000-000000000001"},
	}
	safeName := regexp.MustCompile(`^[a-z0-9_-]+$`)
	seen := map[string]bool{}
	for _, connection := range connections {
		name := remoteMCPServerName(connection)
		if !safeName.MatchString(name) {
			t.Errorf("Codex-incompatible server name %q for %q", name, connection.ContributionID)
		}
		if seen[name] {
			t.Errorf("distinct contribution identities alias to %q", name)
		}
		seen[name] = true
		if again := remoteMCPServerName(connection); again != name {
			t.Fatalf("server identity changed: %q != %q", again, name)
		}
	}
}

func TestRemoteMCPProxyFiltersToolsAndInjectsCredential(t *testing.T) {
	fixture := remotemcptest.NewServer()
	defer fixture.Close()
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	canonical, err := remotemcp.CanonicalInputSchema(schema)
	if err != nil {
		t.Fatal(err)
	}
	endpoint, _ := url.Parse(fixture.URL)
	proxy := &remoteMCPProxy{
		taskID: "task", endpoint: endpoint, client: fixture.Client(), path: "/capability",
		credentialHeaders: http.Header{"Authorization": []string{"Bearer " + remotemcptest.Credential}},
		semaphore:         make(chan struct{}, remoteMCPMaxConcurrency), logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		connection: remotemcp.Connection{
			InstallationID: "installation", ContributionKey: "fixture",
			ApprovedTools: []remotemcp.Tool{{
				Name: "fixture.read", Description: "pinned", InputSchema: canonical,
				SchemaDigest: remotemcp.DigestBytes(canonical), Risk: "read",
			}},
		},
	}

	request := httptest.NewRequest(http.MethodPost, "/capability", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
	response := httptest.NewRecorder()
	proxy.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", response.Code, response.Body.String())
	}
	if strings.Contains(response.Body.String(), "fixture.write") || !strings.Contains(response.Body.String(), "fixture.read") {
		t.Fatalf("filtered tools/list = %s", response.Body.String())
	}
	if !strings.Contains(response.Body.String(), "pinned") {
		t.Fatalf("tools/list did not preserve reviewed description: %s", response.Body.String())
	}

	writeSchema, err := remotemcp.CanonicalInputSchema(json.RawMessage(`{
		"type":"object",
		"required":["value"],
		"properties":{"value":{"type":"string"}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	proxy.connection.ApprovedTools = append(proxy.connection.ApprovedTools, remotemcp.Tool{
		Name: "fixture.write", InputSchema: writeSchema, SchemaDigest: remotemcp.DigestBytes(writeSchema), Risk: "write",
	})
	writeRequest := httptest.NewRequest(http.MethodPost, "/capability", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"fixture.write","arguments":{"value":"broker-write"}}}`))
	writeResponse := httptest.NewRecorder()
	proxy.ServeHTTP(writeResponse, writeRequest)
	if writes := fixture.Writes(); len(writes) != 1 || writes[0] != "broker-write" {
		t.Fatalf("fixture writes = %#v, response = %s", writes, writeResponse.Body.String())
	}
}

func TestRemoteMCPProxyRejectsUnapprovedToolWithoutCallingUpstream(t *testing.T) {
	called := false
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer upstream.Close()
	endpoint, _ := url.Parse(upstream.URL)
	proxy := &remoteMCPProxy{
		endpoint: endpoint, client: upstream.Client(), path: "/capability",
		semaphore:  make(chan struct{}, remoteMCPMaxConcurrency),
		connection: remotemcp.Connection{ApprovedTools: []remotemcp.Tool{{Name: "allowed"}}},
	}
	request := httptest.NewRequest(http.MethodPost, "/capability", bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"denied","arguments":{"secret":"not logged"}}}`))
	response := httptest.NewRecorder()
	proxy.ServeHTTP(response, request)
	if called || !strings.Contains(response.Body.String(), "not approved") {
		t.Fatalf("called=%v response=%s", called, response.Body.String())
	}
}

func TestRemoteMCPProxyPreservesAcceptedNotificationStatus(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost {
			t.Fatalf("upstream method = %s", request.Method)
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer upstream.Close()
	endpoint, _ := url.Parse(upstream.URL)
	proxy := &remoteMCPProxy{
		endpoint: endpoint, client: upstream.Client(), path: "/capability",
		semaphore: make(chan struct{}, remoteMCPMaxConcurrency),
	}

	request := httptest.NewRequest(http.MethodPost, "/capability", bytes.NewBufferString(
		`{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`,
	))
	response := httptest.NewRecorder()
	proxy.ServeHTTP(response, request)
	if response.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusAccepted)
	}
	if response.Body.Len() != 0 {
		t.Fatalf("notification response body = %q, want empty", response.Body.String())
	}
}

func TestRemoteMCPProxyRechecksCredentialBeforeUpstreamCall(t *testing.T) {
	const contributionID = "plugin:12345678-1234-4234-8234-1234567890ab:toolbox"
	called := false
	credentialChecked := false
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer upstream.Close()
	endpoint, _ := url.Parse(upstream.URL)
	proxy := &remoteMCPProxy{
		endpoint: endpoint, client: upstream.Client(), path: "/capability",
		semaphore: make(chan struct{}, remoteMCPMaxConcurrency),
		connection: remotemcp.Connection{
			ContributionID: contributionID, CredentialHeader: "Authorization",
			ApprovedTools: []remotemcp.Tool{{Name: "allowed"}},
		},
		resolveCredential: func(_ context.Context, id string) (http.Header, error) {
			credentialChecked = true
			if id != contributionID {
				t.Errorf("credential lookup identity = %q, want original %q", id, contributionID)
			}
			return nil, errors.New("revoked")
		},
	}
	request := httptest.NewRequest(http.MethodPost, "/capability", bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"allowed","arguments":{}}}`))
	response := httptest.NewRecorder()
	proxy.ServeHTTP(response, request)
	if !credentialChecked || called || !strings.Contains(response.Body.String(), "revoked or unavailable") {
		t.Fatalf("credentialChecked=%v called=%v response=%s", credentialChecked, called, response.Body.String())
	}
}

func TestRemoteMCPProviderMatrixAndConfigMerge(t *testing.T) {
	for _, provider := range []string{"codex", "claude", "hermes", "qoder", "mcode", "antigravity", "builtin"} {
		if !providerSupportsRemoteMCPBroker(provider) {
			t.Fatalf("provider %s must support Remote MCP", provider)
		}
	}
	if providerSupportsRemoteMCPBroker("deveco") {
		t.Fatal("unsupported provider was accepted")
	}
	merged, err := mergeTaskRemoteMCPConfig(
		json.RawMessage(`{"mcpServers":{"agent":{"command":"agent"}}}`),
		json.RawMessage(`{"mcpServers":{"plugin":{"type":"http","url":"http://127.0.0.1/mcp"}}}`),
	)
	if err != nil || !strings.Contains(string(merged), `"agent"`) || !strings.Contains(string(merged), `"plugin"`) {
		t.Fatalf("merge = %s, %v", merged, err)
	}
}

func TestRemoteMCPProxyFiltersMultiLineAndNotificationPrefixedSSEToolsList(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	canonical, err := remotemcp.CanonicalInputSchema(schema)
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		_, _ = io.WriteString(w,
			"event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"progress\":1}}\n\n"+
				"event: message\n"+
				"data: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"tools\":[\n"+
				"data: {\"name\":\"fixture.read\",\"description\":\"Read\",\"inputSchema\":{\"type\":\"object\",\"properties\":{}}},\n"+
				"data: {\"name\":\"fixture.write\",\"description\":\"Write\",\"inputSchema\":{\"type\":\"object\",\"properties\":{}}}\n"+
				"data: ]}}\n\n")
		w.(http.Flusher).Flush()
		// Keep the stream open, as Streamable HTTP servers may.
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer upstream.Close()
	defer close(release)
	endpoint, _ := url.Parse(upstream.URL)
	proxy := &remoteMCPProxy{
		taskID: "task", endpoint: endpoint, client: upstream.Client(), path: "/capability",
		semaphore: make(chan struct{}, remoteMCPMaxConcurrency),
		logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		connection: remotemcp.Connection{
			InstallationID: "installation", ContributionKey: "fixture",
			ApprovedTools: []remotemcp.Tool{{
				Name: "fixture.read", Description: "pinned", InputSchema: canonical,
				SchemaDigest: remotemcp.DigestBytes(canonical), Risk: "read",
			}},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/capability", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
	response := httptest.NewRecorder()
	proxy.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", response.Code, response.Body.String())
	}
	body := response.Body.String()
	if strings.Contains(body, `"error"`) || strings.Contains(body, "fixture.write") || !strings.Contains(body, "fixture.read") {
		t.Fatalf("filtered SSE tools/list = %s", body)
	}
}

func TestRemoteMCPServerName_EnterprisePrefix(t *testing.T) {
	conn := remotemcp.Connection{
		ContributionKey: "weknora-kb",
		ContributionID:  remotemcp.EnterpriseContributionPrefix + "weknora-kb",
	}
	name := remoteMCPServerName(conn)
	if !strings.HasPrefix(name, "enterprise-weknora-kb-") {
		t.Errorf("expected server name to start with enterprise-weknora-kb-, got %q", name)
	}
}

func TestEnterpriseRemoteMCPProxy_InitializeAndPing(t *testing.T) {
	proxy := &remoteMCPProxy{
		taskID: "task-1",
		path:   "/enterprise",
		connection: remotemcp.Connection{
			ContributionID:  remotemcp.EnterpriseContributionPrefix + "service-1",
			ContributionKey: "enterprise-service-1",
		},
		semaphore: make(chan struct{}, remoteMCPMaxConcurrency),
	}

	// initialize
	req := httptest.NewRequest(http.MethodPost, "/enterprise", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`))
	w := httptest.NewRecorder()
	proxy.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("initialize status = %d: %s", w.Code, w.Body.String())
	}
	var initResp struct {
		JSONRPC string `json:"jsonrpc"`
		ID      int    `json:"id"`
		Result  struct {
			ProtocolVersion string `json:"protocolVersion"`
		} `json:"result"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &initResp); err != nil {
		t.Fatalf("unmarshal init response: %v", err)
	}
	if initResp.Result.ProtocolVersion != "2024-11-05" {
		t.Errorf("unexpected protocolVersion: %s", initResp.Result.ProtocolVersion)
	}

	// notifications/initialized
	req = httptest.NewRequest(http.MethodPost, "/enterprise", strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`))
	w = httptest.NewRecorder()
	proxy.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("notifications/initialized status = %d", w.Code)
	}

	// notifications/cancelled
	req = httptest.NewRequest(http.MethodPost, "/enterprise", strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{}}`))
	w = httptest.NewRecorder()
	proxy.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("notifications/cancelled status = %d", w.Code)
	}

	// ping
	req = httptest.NewRequest(http.MethodPost, "/enterprise", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"ping","params":{}}`))
	w = httptest.NewRecorder()
	proxy.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("ping status = %d: %s", w.Code, w.Body.String())
	}
}

func TestEnterpriseRemoteMCPProxy_ToolsList(t *testing.T) {
	proxy := &remoteMCPProxy{
		taskID: "task-1",
		path:   "/enterprise",
		connection: remotemcp.Connection{
			ContributionID:  remotemcp.EnterpriseContributionPrefix + "service-1",
			ContributionKey: "enterprise-service-1",
			ApprovedTools: []remotemcp.Tool{
				{
					Name:        "kb_search",
					Description: "Search KB",
					InputSchema: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`),
				},
			},
		},
		semaphore: make(chan struct{}, remoteMCPMaxConcurrency),
	}

	req := httptest.NewRequest(http.MethodPost, "/enterprise", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
	w := httptest.NewRecorder()
	proxy.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("tools/list status = %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Result struct {
			Tools []struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal tools/list response: %v", err)
	}
	if len(resp.Result.Tools) != 1 || resp.Result.Tools[0].Name != "kb_search" {
		t.Fatalf("unexpected tools: %+v", resp.Result.Tools)
	}
}

func TestEnterpriseRemoteMCPProxy_ToolsCall_SuccessWithPolling(t *testing.T) {
	pollCount := 0
	platformServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && r.URL.Path == "/integration/v1/mcp/invoke-task" {
			var invokeReq platformclient.TaskInvocationRequest
			_ = json.NewDecoder(r.Body).Decode(&invokeReq)
			if invokeReq.ToolName != "kb_search" || invokeReq.Subject != "user-123" {
				t.Errorf("unexpected invokeReq: %+v", invokeReq)
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"success":true,"data":{"invocation_id":"inv-999","status":"executing"}}`))
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/integration/v1/mcp/invocations/inv-999" {
			pollCount++
			if pollCount == 1 {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"success":true,"data":{"invocation_id":"inv-999","status":"executing"}}`))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"success":true,"data":{"invocation_id":"inv-999","status":"completed","result_ref":"found 3 articles"}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer platformServer.Close()

	client := platformclient.NewClient(platformServer.URL, "test-token", 5*time.Second)

	publicConfig, _ := json.Marshal(map[string]string{
		"subject":    "user-123",
		"tenant_id":  "20001",
		"device_id":  "dev-123",
		"service_id": "service-1",
		"task_id":    "task-999",
	})

	proxy := &remoteMCPProxy{
		taskID: "task-999",
		path:   "/enterprise",
		connection: remotemcp.Connection{
			ContributionID:  remotemcp.EnterpriseContributionPrefix + "service-1",
			ContributionKey: "enterprise-service-1",
			Endpoint:        platformServer.URL,
			PublicConfig:    publicConfig,
			ApprovedTools: []remotemcp.Tool{
				{
					Name: "kb_search",
				},
			},
		},
		platformClient: client,
		pollInterval:   10 * time.Millisecond,
		semaphore:      make(chan struct{}, remoteMCPMaxConcurrency),
	}

	req := httptest.NewRequest(http.MethodPost, "/enterprise", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"kb_search","arguments":{"q":"docs"}}}`))
	w := httptest.NewRecorder()
	proxy.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("tools/call status = %d: %s", w.Code, w.Body.String())
	}

	var callResp struct {
		Result struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &callResp); err != nil {
		t.Fatalf("unmarshal tools/call response: %v", err)
	}
	if callResp.Result.IsError {
		t.Fatalf("expected isError=false, got true: %s", w.Body.String())
	}
	if len(callResp.Result.Content) != 1 || callResp.Result.Content[0].Text != "found 3 articles" {
		t.Fatalf("unexpected content: %+v", callResp.Result.Content)
	}
	if pollCount < 2 {
		t.Fatalf("expected at least 2 polls, got %d", pollCount)
	}
}

func TestEnterpriseRemoteMCPProxy_ToolsCall_Unapproved(t *testing.T) {
	proxy := &remoteMCPProxy{
		taskID: "task-1",
		path:   "/enterprise",
		connection: remotemcp.Connection{
			ContributionID:  remotemcp.EnterpriseContributionPrefix + "service-1",
			ContributionKey: "enterprise-service-1",
			ApprovedTools: []remotemcp.Tool{
				{Name: "allowed_tool"},
			},
		},
		semaphore: make(chan struct{}, remoteMCPMaxConcurrency),
	}

	req := httptest.NewRequest(http.MethodPost, "/enterprise", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"denied_tool","arguments":{}}}`))
	w := httptest.NewRecorder()
	proxy.ServeHTTP(w, req)
	if !strings.Contains(w.Body.String(), "not approved") {
		t.Fatalf("expected not approved error, got: %s", w.Body.String())
	}
}

func TestEnterpriseRemoteMCPProxy_ToolsCall_ExecutionFailure(t *testing.T) {
	platformServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && r.URL.Path == "/integration/v1/mcp/invoke-task" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"success":true,"data":{"invocation_id":"inv-fail","status":"executing"}}`))
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/integration/v1/mcp/invocations/inv-fail" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"success":true,"data":{"invocation_id":"inv-fail","status":"failed","error":"knowledge index offline"}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer platformServer.Close()

	client := platformclient.NewClient(platformServer.URL, "test-token", 5*time.Second)

	proxy := &remoteMCPProxy{
		taskID: "task-fail",
		path:   "/enterprise",
		connection: remotemcp.Connection{
			ContributionID:  remotemcp.EnterpriseContributionPrefix + "service-1",
			ContributionKey: "enterprise-service-1",
			ApprovedTools:   []remotemcp.Tool{{Name: "kb_search"}},
		},
		platformClient: client,
		pollInterval:   10 * time.Millisecond,
		semaphore:      make(chan struct{}, remoteMCPMaxConcurrency),
	}

	req := httptest.NewRequest(http.MethodPost, "/enterprise", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"kb_search","arguments":{}}}`))
	w := httptest.NewRecorder()
	proxy.ServeHTTP(w, req)

	var callResp struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &callResp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !callResp.Result.IsError {
		t.Fatalf("expected isError=true, got false")
	}
	if !strings.Contains(callResp.Result.Content[0].Text, "knowledge index offline") {
		t.Errorf("unexpected error text: %s", callResp.Result.Content[0].Text)
	}
}

func TestStartTaskRemoteMCPBrokers_EnterpriseBypassesDiscovery(t *testing.T) {
	connections := []remotemcp.Connection{
		{
			InstallationID:  "enterprise",
			ContributionID:  remotemcp.EnterpriseContributionPrefix + "service-1",
			ContributionKey: "enterprise-service-1",
			Endpoint:        "http://10.101.102.116:3002",
			Transport:       "remote_bridge",
			ApprovedTools:   []remotemcp.Tool{{Name: "kb_search"}},
		},
	}
	cfg, diags, set, err := startTaskRemoteMCPBrokers(context.Background(), context.Background(), "task-1", "claude", connections, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer set.Close()
	if len(diags) != 0 {
		t.Errorf("unexpected diagnostics: %v", diags)
	}
	if len(cfg) == 0 {
		t.Fatal("expected non-empty config")
	}
	if !strings.Contains(string(cfg), "enterprise-service-1") {
		t.Errorf("expected config to contain enterprise-service-1, got %s", string(cfg))
	}
}

func TestEnterpriseRemoteMCPProxy_ConcurrentGetPlatformClient_NoDataRace(t *testing.T) {
	proxy := &remoteMCPProxy{
		connection: remotemcp.Connection{
			Endpoint: "http://127.0.0.1:9999",
		},
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cli := proxy.getPlatformClient()
			if cli == nil {
				t.Error("expected non-nil platform client")
			}
		}()
	}
	wg.Wait()
}

func TestEnterpriseRemoteMCPProxy_ToolsCall_TerminalStatuses(t *testing.T) {
	for _, terminalStatus := range []string{"cancelled", "rejected", "failed"} {
		t.Run(terminalStatus, func(t *testing.T) {
			pollCount := 0
			platformServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Method == http.MethodPost && r.URL.Path == "/integration/v1/mcp/invoke-task" {
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte(`{"success":true,"data":{"invocation_id":"inv-term","status":"executing"}}`))
					return
				}
				if r.Method == http.MethodGet && r.URL.Path == "/integration/v1/mcp/invocations/inv-term" {
					pollCount++
					w.WriteHeader(http.StatusOK)
					_, _ = fmt.Fprintf(w, `{"success":true,"data":{"invocation_id":"inv-term","status":%q}}`, terminalStatus)
					return
				}
				http.NotFound(w, r)
			}))
			defer platformServer.Close()

			client := platformclient.NewClient(platformServer.URL, "test-token", 5*time.Second)
			proxy := &remoteMCPProxy{
				taskID: "task-term",
				path:   "/enterprise",
				connection: remotemcp.Connection{
					ContributionID:  remotemcp.EnterpriseContributionPrefix + "service-1",
					ContributionKey: "enterprise-service-1",
					ApprovedTools:   []remotemcp.Tool{{Name: "kb_search"}},
				},
				platformClient: client,
				pollInterval:   10 * time.Millisecond,
				pollTimeout:    2 * time.Second,
				semaphore:      make(chan struct{}, remoteMCPMaxConcurrency),
			}

			req := httptest.NewRequest(http.MethodPost, "/enterprise", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"kb_search","arguments":{}}}`))
			w := httptest.NewRecorder()
			proxy.ServeHTTP(w, req)

			var callResp struct {
				Result struct {
					Content []struct {
						Text string `json:"text"`
					} `json:"content"`
					IsError bool `json:"isError"`
				} `json:"result"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &callResp); err != nil {
				t.Fatalf("unmarshal response: %v", err)
			}
			if !callResp.Result.IsError {
				t.Fatalf("expected isError=true for terminal status %s", terminalStatus)
			}
			expectedMsg := fmt.Sprintf("invocation ended with status %q", terminalStatus)
			if !strings.Contains(callResp.Result.Content[0].Text, expectedMsg) {
				t.Errorf("status=%s: expected error message %q, got: %s", terminalStatus, expectedMsg, callResp.Result.Content[0].Text)
			}
			if pollCount != 1 {
				t.Errorf("status=%s: expected exactly 1 poll, got %d (should stop polling immediately on terminal status)", terminalStatus, pollCount)
			}
		})
	}
}

func TestEnterpriseRemoteMCPProxy_ToolsCall_StatusRespError(t *testing.T) {
	platformServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && r.URL.Path == "/integration/v1/mcp/invoke-task" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"success":true,"data":{"invocation_id":"inv-err","status":"executing"}}`))
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/integration/v1/mcp/invocations/inv-err" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"success":false,"data":{"invocation_id":"inv-err","status":"error"},"error":{"code":"UPSTREAM_UNAVAILABLE","message":"upstream cluster unreachable"}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer platformServer.Close()

	client := platformclient.NewClient(platformServer.URL, "test-token", 5*time.Second)
	proxy := &remoteMCPProxy{
		taskID: "task-err",
		path:   "/enterprise",
		connection: remotemcp.Connection{
			ContributionID:  remotemcp.EnterpriseContributionPrefix + "service-1",
			ContributionKey: "enterprise-service-1",
			ApprovedTools:   []remotemcp.Tool{{Name: "kb_search"}},
		},
		platformClient: client,
		pollInterval:   10 * time.Millisecond,
		semaphore:      make(chan struct{}, remoteMCPMaxConcurrency),
	}

	req := httptest.NewRequest(http.MethodPost, "/enterprise", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"kb_search","arguments":{}}}`))
	w := httptest.NewRecorder()
	proxy.ServeHTTP(w, req)

	var callResp struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &callResp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !callResp.Result.IsError {
		t.Fatalf("expected isError=true")
	}
	if !strings.Contains(callResp.Result.Content[0].Text, "[UPSTREAM_UNAVAILABLE] upstream cluster unreachable") {
		t.Errorf("unexpected error text: %s", callResp.Result.Content[0].Text)
	}
}

func TestEnterpriseRemoteMCPProxy_ToolsCall_WithUserToken(t *testing.T) {
	platformServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer user-jwt-xyz" {
			t.Errorf("expected user bearer token, got %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/integration/v1/mcp/invoke":
			var req platformclient.UserInvocationRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("decode invoke request: %v", err)
			}
			if req.ServiceID != "service-1" || req.ToolName != "kb_search" || req.TenantID != "10001" {
				t.Errorf("unexpected invoke request: %+v", req)
			}
			_, _ = w.Write([]byte(`{"success":true,"data":{"invocation_id":"inv-user-1","status":"created"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/integration/v1/mcp/invocations/inv-user-1":
			if r.URL.Query().Get("tenant") != "10001" {
				t.Errorf("expected tenant=10001, got %q", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"success":true,"data":{"invocation_id":"inv-user-1","status":"completed","result_ref":{"answer":"ok"}}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer platformServer.Close()

	client := platformclient.NewClient(platformServer.URL, "test-service-token", 5*time.Second)
	proxy := &remoteMCPProxy{
		taskID: "task-user-1",
		path:   "/enterprise",
		connection: remotemcp.Connection{
			ContributionID:  remotemcp.EnterpriseContributionPrefix + "service-1",
			ContributionKey: "enterprise-service-1",
			ApprovedTools:   []remotemcp.Tool{{Name: "kb_search"}},
			PublicConfig:    json.RawMessage(`{"tenant_id":"10001","service_id":"service-1"}`),
		},
		platformClient: client,
		userToken:      "user-jwt-xyz",
		pollInterval:   10 * time.Millisecond,
		semaphore:      make(chan struct{}, remoteMCPMaxConcurrency),
	}

	req := httptest.NewRequest(http.MethodPost, "/enterprise", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"kb_search","arguments":{"q":"docs"}}}`))
	w := httptest.NewRecorder()
	proxy.ServeHTTP(w, req)

	var callResp struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &callResp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if callResp.Result.IsError {
		t.Fatalf("expected isError=false, got error: %+v", callResp.Result.Content)
	}
	if len(callResp.Result.Content) == 0 || !strings.Contains(callResp.Result.Content[0].Text, `"answer":"ok"`) {
		t.Errorf("unexpected tool output: %+v", callResp.Result.Content)
	}
}

func TestStartTaskRemoteMCPBrokers_PrefersPlatformURLAndSupportsAntigravityAndBuiltin(t *testing.T) {
	platformServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer user-jwt-platform" {
			t.Errorf("expected user bearer token, got %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/integration/v1/mcp/invoke":
			_, _ = w.Write([]byte(`{"success":true,"data":{"invocation_id":"inv-plat-1","status":"completed"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/integration/v1/mcp/invocations/inv-plat-1":
			_, _ = w.Write([]byte(`{"success":true,"data":{"invocation_id":"inv-plat-1","status":"completed","result_ref":{"sent":true}}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer platformServer.Close()

	connections := []remotemcp.Connection{
		{
			InstallationID:  "enterprise",
			ContributionID:  remotemcp.EnterpriseContributionPrefix + "wecom-msg",
			ContributionKey: "enterprise-wecom-msg",
			Endpoint:        "http://platform-opc-gateway:3002",
			Transport:       "remote_bridge",
			FailurePolicy:   "optional",
			PublicConfig:    json.RawMessage(`{"tenant_id":"296492","service_id":"wecom-msg"}`),
			ApprovedTools:   []remotemcp.Tool{{Name: "send_text"}},
		},
	}

	for _, provider := range []string{"antigravity", "builtin"} {
		cfg, diags, set, err := startTaskRemoteMCPBrokersWithUserToken(
			context.Background(),
			context.Background(),
			"task-"+provider,
			provider,
			connections,
			nil,
			"user-jwt-platform",
			platformServer.URL,
			nil,
		)
		if err != nil {
			t.Fatalf("provider %s: startTaskRemoteMCPBrokersWithUserToken failed: %v", provider, err)
		}
		defer set.Close()
		if len(diags) != 0 {
			t.Fatalf("provider %s: unexpected diagnostics: %v", provider, diags)
		}

		var parsed struct {
			MCPServers map[string]struct {
				URL string `json:"url"`
			} `json:"mcpServers"`
		}
		if err := json.Unmarshal(cfg, &parsed); err != nil {
			t.Fatalf("provider %s: unmarshal cfg: %v", provider, err)
		}
		var brokerURL string
		for _, srv := range parsed.MCPServers {
			brokerURL = srv.URL
			break
		}
		if brokerURL == "" {
			t.Fatalf("provider %s: missing broker URL in %s", provider, string(cfg))
		}

		resp, err := http.Post(brokerURL, "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"send_text","arguments":{"user_id":"39327","content":"hi"}}}`))
		if err != nil {
			t.Fatalf("provider %s: POST broker failed: %v", provider, err)
		}
		defer resp.Body.Close()
		var callResp struct {
			Result struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
				IsError bool `json:"isError"`
			} `json:"result"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&callResp); err != nil {
			t.Fatalf("provider %s: decode broker response: %v", provider, err)
		}
		if callResp.Result.IsError || len(callResp.Result.Content) == 0 || !strings.Contains(callResp.Result.Content[0].Text, `"sent":true`) {
			t.Fatalf("provider %s: unexpected tool call result: %+v", provider, callResp)
		}
	}
}

func TestRemoteMCPServerName_DeduplicatesEnterprisePrefix(t *testing.T) {
	id := "2f6ceee0-7699-4c99-8449-7f917117b6ce"
	withLegacyKey := remoteMCPServerName(remotemcp.Connection{
		ContributionKey: "enterprise-" + id,
		ContributionID:  remotemcp.EnterpriseContributionPrefix + id,
	})
	withCleanKey := remoteMCPServerName(remotemcp.Connection{
		ContributionKey: id,
		ContributionID:  remotemcp.EnterpriseContributionPrefix + id,
	})
	if strings.HasPrefix(withLegacyKey, "enterprise-enterprise-") {
		t.Fatalf("double enterprise- prefix remained: %q", withLegacyKey)
	}
	if withLegacyKey != withCleanKey {
		t.Fatalf("legacy vs clean server name mismatch: %q != %q", withLegacyKey, withCleanKey)
	}
}

func TestEnterpriseRemoteMCPProxy_EnrichesServiceMetadataAndJWTHeader(t *testing.T) {
	pubCfg, _ := json.Marshal(map[string]string{
		"service_id":          "svc-wecom",
		"service_name":        "企业微信消息",
		"service_description": "发送企业微信文本或卡片消息",
		"tenant_id":           "tenant-1",
	})
	var gotAuthHeader string
	platformServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/integration/v1/mcp/invoke":
			gotAuthHeader = r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":{"invocation_id":"inv-jwt-1","status":"succeeded"}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/integration/v1/mcp/invocations/inv-jwt-1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":{"invocation_id":"inv-jwt-1","status":"succeeded","result":{"ok":true}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer platformServer.Close()

	connections := []remotemcp.Connection{
		{
			InstallationID:  "enterprise",
			ContributionID:  remotemcp.EnterpriseContributionPrefix + "svc-wecom",
			ContributionKey: "svc-wecom",
			Endpoint:        platformServer.URL,
			PublicConfig:    pubCfg,
			ApprovedTools: []remotemcp.Tool{
				{Name: "send_text", Description: "发送文本消息"},
				{Name: "send_card", Description: "[企业微信消息] 发送卡片消息"},
			},
		},
	}

	cfg, diags, set, err := startTaskRemoteMCPBrokersWithUserToken(
		context.Background(),
		context.Background(),
		"task-jwt",
		"builtin",
		connections,
		nil,
		"jwt-token-xyz",
		platformServer.URL,
		nil,
	)
	if err != nil {
		t.Fatalf("startTaskRemoteMCPBrokersWithUserToken failed: %v", err)
	}
	defer set.Close()
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}

	var parsed struct {
		MCPServers map[string]struct {
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(cfg, &parsed); err != nil {
		t.Fatalf("unmarshal cfg: %v", err)
	}
	var brokerURL string
	var authHeader string
	for _, srv := range parsed.MCPServers {
		brokerURL = srv.URL
		authHeader = srv.Headers["Authorization"]
		break
	}
	if authHeader != "Bearer jwt-token-xyz" {
		t.Fatalf("expected Authorization header in broker config, got %q", authHeader)
	}

	// Check initialize serverInfo.name
	initResp, err := http.Post(brokerURL, "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`))
	if err != nil {
		t.Fatalf("initialize failed: %v", err)
	}
	defer initResp.Body.Close()
	var initBody struct {
		Result struct {
			ServerInfo struct {
				Name string `json:"name"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.NewDecoder(initResp.Body).Decode(&initBody); err != nil {
		t.Fatalf("decode initialize: %v", err)
	}
	if initBody.Result.ServerInfo.Name != "企业微信消息" {
		t.Fatalf("serverInfo.name = %q, want 企业微信消息", initBody.Result.ServerInfo.Name)
	}

	// Check tools/list description prefixing (and no double-prefix)
	listResp, err := http.Post(brokerURL, "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`))
	if err != nil {
		t.Fatalf("tools/list failed: %v", err)
	}
	defer listResp.Body.Close()
	var listBody struct {
		Result struct {
			Tools []struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.NewDecoder(listResp.Body).Decode(&listBody); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	if len(listBody.Result.Tools) != 2 {
		t.Fatalf("tools len = %d, want 2", len(listBody.Result.Tools))
	}
	if listBody.Result.Tools[0].Description != "[企业微信消息] 发送文本消息" {
		t.Fatalf("tool[0].Description = %q", listBody.Result.Tools[0].Description)
	}
	if listBody.Result.Tools[1].Description != "[企业微信消息] 发送卡片消息" {
		t.Fatalf("tool[1].Description = %q (double prefixed?)", listBody.Result.Tools[1].Description)
	}

	// Check fallback: proxy without static userToken extracts Bearer token from incoming request header.
	proxy := &remoteMCPProxy{
		taskID:         "task-header-fallback",
		connection:     connections[0],
		platformClient: platformclient.NewClient(platformServer.URL, "", 5*time.Second),
		semaphore:      make(chan struct{}, 2),
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"send_text","arguments":{}}}`))
	req.Header.Set("Authorization", "Bearer header-jwt-999")
	rec := httptest.NewRecorder()
	proxy.serveEnterpriseHTTP(rec, req, remoteMCPRequest{JSONRPC: "2.0", ID: json.RawMessage("3"), Method: "tools/call", Params: json.RawMessage(`{"name":"send_text","arguments":{}}`)}, nil, new(string), new(string))
	if gotAuthHeader != "Bearer header-jwt-999" {
		t.Fatalf("upstream Authorization = %q, want Bearer header-jwt-999", gotAuthHeader)
	}
}

func TestExtractEnterpriseMCPServicesForEnv_AndInjectRuntimeConfig(t *testing.T) {
	pubCfg, _ := json.Marshal(map[string]string{
		"service_id":          "svc-wecom",
		"service_name":        "企业微信消息",
		"service_description": "发送企业微信消息",
	})
	conns := []remotemcp.Connection{
		{
			InstallationID:  "enterprise",
			ContributionID:  remotemcp.EnterpriseContributionPrefix + "svc-wecom",
			ContributionKey: "svc-wecom",
			PublicConfig:    pubCfg,
			ApprovedTools: []remotemcp.Tool{
				{Name: "send_text"},
				{Name: "send_markdown"},
			},
		},
		{
			InstallationID:  "plugin-1",
			ContributionID:  "plugin:123:toolbox",
			ContributionKey: "toolbox",
			ApprovedTools:   []remotemcp.Tool{{Name: "ignored_plugin_tool"}},
		},
	}

	svcs := extractEnterpriseMCPServicesForEnv(conns)
	if len(svcs) != 1 {
		t.Fatalf("expected 1 enterprise service, got %d", len(svcs))
	}
	if svcs[0].ServiceName != "企业微信消息" || svcs[0].Description != "发送企业微信消息" {
		t.Fatalf("unexpected service metadata: %+v", svcs[0])
	}

	brief, err := execenv.InjectRuntimeConfig(t.TempDir(), "claude", execenv.TaskContextForEnv{
		ChatSessionID:         "chat-1",
		EnterpriseMCPServices: svcs,
	})
	if err != nil {
		t.Fatalf("InjectRuntimeConfig failed: %v", err)
	}
	for _, want := range []string{
		"## Enterprise MCP Capabilities",
		"**企业微信消息**",
		"发送企业微信消息",
		"`send_text`, `send_markdown`",
	} {
		if !strings.Contains(brief, want) {
			t.Fatalf("brief missing %q\n---\n%s", want, brief)
		}
	}
}

func TestEnterpriseRemoteMCPProxy_SurfacesUpstreamResultError(t *testing.T) {
	pubCfg, _ := json.Marshal(map[string]string{
		"service_id":   "svc-feishu",
		"service_name": "飞书项目MCP",
	})
	platformServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/integration/v1/mcp/invoke":
			_, _ = io.WriteString(w, `{"success":true,"data":{"invocation_id":"inv-err-1","status":"created"}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/integration/v1/mcp/invocations/inv-err-1":
			_, _ = io.WriteString(w, `{"success":true,"data":{"invocation_id":"inv-err-1","status":"failed","error":"upstream_error","result":{"content":[{"type":"text","text":"error=ProjectNotFound,message=project: x not found,retriable=false"}],"isError":true}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer platformServer.Close()

	proxy := &remoteMCPProxy{
		taskID:         "task-err-1",
		path:           "/mcp",
		pollInterval:   5 * time.Millisecond,
		pollTimeout:    time.Second,
		platformClient: platformclient.NewClient(platformServer.URL, "", 5*time.Second),
		userToken:      "jwt-user-1",
		semaphore:      make(chan struct{}, 2),
		connection: remotemcp.Connection{
			ContributionID: remotemcp.EnterpriseContributionPrefix + "svc-feishu",
			PublicConfig:   pubCfg,
			ApprovedTools:  []remotemcp.Tool{{Name: "add_comment"}},
		},
	}

	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"add_comment","arguments":{"project_key":"x"}}}`))
	rec := httptest.NewRecorder()
	proxy.ServeHTTP(rec, req)
	body := rec.Body.String()
	if !strings.Contains(body, `"isError":true`) {
		t.Fatalf("expected isError:true, got %s", body)
	}
	if !strings.Contains(body, "ProjectNotFound") || !strings.Contains(body, "project: x not found") {
		t.Fatalf("expected upstream result error detail surfaced, got %s", body)
	}
}

func TestEnterpriseRemoteMCPProxy_WaitingApproval_ApproveAndRemember(t *testing.T) {
	pubCfg, _ := json.Marshal(map[string]string{
		"service_id":   "svc-feishu",
		"service_name": "飞书项目MCP",
		"tenant_id":    "tenant-1",
	})

	var decisions []string
	platformServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/integration/v1/mcp/invoke":
			_, _ = io.WriteString(w, `{"success":true,"data":{"invocation_id":"inv-wait-1","status":"waiting_approval","args_digest":"dig-1","policy_version":"v1"}}`)
		case r.Method == http.MethodPost && r.URL.Path == "/integration/v1/mcp/invocations/inv-wait-1/decision":
			var body platformclient.DecideInvocationRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode decision: %v", err)
			}
			decisions = append(decisions, body.Decision)
			if body.ArgsDigest != "dig-1" || body.PolicyVersion != "v1" {
				t.Fatalf("unexpected decision metadata: %+v", body)
			}
			_, _ = io.WriteString(w, `{"success":true,"data":{"invocation":{"invocation_id":"inv-wait-1","status":"succeeded","result_ref":{"items":[1,2]}}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer platformServer.Close()

	var promptCalls int
	broker := approval.NewBroker()
	broker.SetPrompter(approval.PrompterFunc(func(_ context.Context, req approval.Request) (approval.Decision, error) {
		promptCalls++
		if req.Tool != "mcp:svc-feishu" || !strings.Contains(req.Summary, "飞书项目MCP") {
			t.Fatalf("unexpected approval request: %+v", req)
		}
		return approval.Decision{Allowed: true, RememberForTask: true}, nil
	}))

	proxy := &remoteMCPProxy{
		taskID:         "task-feishu-1",
		path:           "/mcp",
		platformClient: platformclient.NewClient(platformServer.URL, "", 5*time.Second),
		userToken:      "jwt-user-1",
		approvalBroker: broker,
		semaphore:      make(chan struct{}, 2),
		connection: remotemcp.Connection{
			ContributionID: remotemcp.EnterpriseContributionPrefix + "svc-feishu",
			PublicConfig:   pubCfg,
			ApprovedTools: []remotemcp.Tool{
				{Name: "search_project_info"},
				{Name: "get_work_items"},
			},
		},
	}

	callTool := func(toolName string) string {
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":{"space":"benlai-dev"}}}`, toolName)))
		rec := httptest.NewRecorder()
		proxy.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}

	first := callTool("search_project_info")
	if !strings.Contains(first, `"isError":false`) || !strings.Contains(first, `[1,2]`) {
		t.Fatalf("first call unexpected result: %s", first)
	}
	second := callTool("get_work_items")
	if !strings.Contains(second, `"isError":false`) || !strings.Contains(second, `[1,2]`) {
		t.Fatalf("second call unexpected result: %s", second)
	}
	if promptCalls != 1 {
		t.Fatalf("expected prompter called once due to RememberForTask, got %d", promptCalls)
	}
	if len(decisions) != 2 || decisions[0] != "approve" || decisions[1] != "approve" {
		t.Fatalf("expected 2 approve decisions, got %v", decisions)
	}
}

func TestEnterpriseRemoteMCPProxy_WaitingApproval_Deny(t *testing.T) {
	pubCfg, _ := json.Marshal(map[string]string{
		"service_id":   "svc-feishu",
		"service_name": "飞书项目MCP",
	})

	var gotDecision string
	platformServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/integration/v1/mcp/invoke":
			_, _ = io.WriteString(w, `{"success":true,"data":{"invocation_id":"inv-wait-2","status":"waiting_approval","args_digest":"dig-2","policy_version":"v1"}}`)
		case r.Method == http.MethodPost && r.URL.Path == "/integration/v1/mcp/invocations/inv-wait-2/decision":
			var body platformclient.DecideInvocationRequest
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotDecision = body.Decision
			_, _ = io.WriteString(w, `{"success":true,"data":{"invocation":{"invocation_id":"inv-wait-2","status":"cancelled"}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer platformServer.Close()

	broker := approval.NewBroker()
	broker.SetPrompter(approval.PrompterFunc(func(_ context.Context, _ approval.Request) (approval.Decision, error) {
		return approval.Decision{Allowed: false}, nil
	}))

	proxy := &remoteMCPProxy{
		taskID:         "task-feishu-2",
		path:           "/mcp",
		platformClient: platformclient.NewClient(platformServer.URL, "", 5*time.Second),
		userToken:      "jwt-user-1",
		approvalBroker: broker,
		semaphore:      make(chan struct{}, 2),
		connection: remotemcp.Connection{
			ContributionID: remotemcp.EnterpriseContributionPrefix + "svc-feishu",
			PublicConfig:   pubCfg,
			ApprovedTools:  []remotemcp.Tool{{Name: "search_project_info"}},
		},
	}

	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_project_info","arguments":{}}}`))
	rec := httptest.NewRecorder()
	proxy.ServeHTTP(rec, req)
	if gotDecision != "deny" {
		t.Fatalf("expected decision=deny, got %q", gotDecision)
	}
	if !strings.Contains(rec.Body.String(), `"isError":true`) || !strings.Contains(rec.Body.String(), "denied by user") {
		t.Fatalf("expected denied error response, got %s", rec.Body.String())
	}
}

func TestEnterpriseRemoteMCPProxy_RejectsPlaceholderRequiredArgs(t *testing.T) {
	pubCfg, _ := json.Marshal(map[string]string{
		"service_id":   "svc-feishu",
		"service_name": "飞书项目MCP",
	})

	upstreamCalls := 0
	platformServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/integration/v1/mcp/invoke" {
			upstreamCalls++
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"success":true,"data":{"invocation_id":"inv-ok","status":"succeeded","result":{"content":[{"type":"text","text":"ok"}],"isError":false}}}`)
	}))
	defer platformServer.Close()

	addCommentSchema := json.RawMessage(`{
		"type": "object",
		"required": ["project_key", "work_item_id", "content"],
		"properties": {
			"project_key": {"type": "string"},
			"work_item_id": {"type": "string"},
			"content": {"type": "string"}
		}
	}`)
	searchSchema := json.RawMessage(`{
		"type": "object",
		"properties": {
			"keyword": {"type": "string"}
		}
	}`)

	proxy := &remoteMCPProxy{
		taskID:         "task-feishu-placeholder",
		path:           "/mcp",
		platformClient: platformclient.NewClient(platformServer.URL, "", 5*time.Second),
		userToken:      "jwt-user-1",
		semaphore:      make(chan struct{}, 2),
		connection: remotemcp.Connection{
			ContributionID: remotemcp.EnterpriseContributionPrefix + "svc-feishu",
			PublicConfig:   pubCfg,
			ApprovedTools: []remotemcp.Tool{
				{Name: "add_comment", InputSchema: addCommentSchema},
				{Name: "search_project_info", InputSchema: searchSchema},
			},
		},
	}

	call := func(name string, argsJSON string) string {
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, name, argsJSON)
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
		rec := httptest.NewRecorder()
		proxy.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}

	for _, badArgs := range []string{
		`{"project_key":"x","work_item_id":"x","content":"hello"}`,
		`{"project_key":"","work_item_id":"123","content":"hello"}`,
		`{"project_key":"unknown","work_item_id":"<id>","content":"hello"}`,
		`{"project_key":"benlai-dev"}`,
	} {
		resp := call("add_comment", badArgs)
		if !strings.Contains(resp, `"isError":true`) || !strings.Contains(resp, "placeholder") {
			t.Fatalf("expected placeholder rejection for %s, got %s", badArgs, resp)
		}
		if upstreamCalls != 0 {
			t.Fatalf("expected 0 upstream calls for placeholder args %s, got %d", badArgs, upstreamCalls)
		}
	}

	// Valid arguments and optional-only discovery tools should pass through to upstream.
	resp := call("search_project_info", `{}`)
	if !strings.Contains(resp, `"isError":false`) {
		t.Fatalf("expected discovery tool to succeed, got %s", resp)
	}
	resp = call("add_comment", `{"project_key":"benlai-dev","work_item_id":"7235354848","content":"done"}`)
	if !strings.Contains(resp, `"isError":false`) {
		t.Fatalf("expected valid add_comment to succeed, got %s", resp)
	}
	if upstreamCalls != 2 {
		t.Fatalf("expected 2 upstream calls for valid requests, got %d", upstreamCalls)
	}
}

func TestRemoteMCPProxy_ForwardsLocalUserTokenHeader(t *testing.T) {
	var gotAuthHeaders []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuthHeaders = append(gotAuthHeaders, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"tools":[]}}`)
	}))
	defer upstream.Close()

	endpoint, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}

	// Case 1: no credentialHeaders -> uses proxy.userToken.
	proxyWithUserToken := &remoteMCPProxy{
		taskID:     "task-non-ent-1",
		path:       "/mcp",
		endpoint:   endpoint,
		client:     upstream.Client(),
		userToken:  "local-user-jwt-1",
		semaphore:  make(chan struct{}, 2),
		connection: remotemcp.Connection{ContributionKey: "custom-http"},
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	rec := httptest.NewRecorder()
	proxyWithUserToken.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("case 1 status = %d: %s", rec.Code, rec.Body.String())
	}

	// Case 2: empty proxy.userToken -> falls back to incoming request Authorization header.
	proxyFromReqHeader := &remoteMCPProxy{
		taskID:     "task-non-ent-2",
		path:       "/mcp",
		endpoint:   endpoint,
		client:     upstream.Client(),
		semaphore:  make(chan struct{}, 2),
		connection: remotemcp.Connection{ContributionKey: "custom-http"},
	}
	req2 := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req2.Header.Set("Authorization", "Bearer incoming-user-jwt-2")
	rec2 := httptest.NewRecorder()
	proxyFromReqHeader.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("case 2 status = %d: %s", rec2.Code, rec2.Body.String())
	}

	// Case 3: explicit credentialHeaders Authorization -> preserved without overwriting.
	proxyExplicitCred := &remoteMCPProxy{
		taskID:            "task-non-ent-3",
		path:              "/mcp",
		endpoint:          endpoint,
		client:            upstream.Client(),
		userToken:         "local-user-jwt-1",
		credentialHeaders: http.Header{"Authorization": []string{"Bearer explicit-cred-3"}},
		semaphore:         make(chan struct{}, 2),
		connection:        remotemcp.Connection{ContributionKey: "custom-http"},
	}
	req3 := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	rec3 := httptest.NewRecorder()
	proxyExplicitCred.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("case 3 status = %d: %s", rec3.Code, rec3.Body.String())
	}

	want := []string{
		"Bearer local-user-jwt-1",
		"Bearer incoming-user-jwt-2",
		"Bearer explicit-cred-3",
	}
	if len(gotAuthHeaders) != len(want) {
		t.Fatalf("got %d upstream calls (%v), want %d", len(gotAuthHeaders), gotAuthHeaders, len(want))
	}
	for i := range want {
		if gotAuthHeaders[i] != want[i] {
			t.Fatalf("call %d Authorization = %q, want %q", i, gotAuthHeaders[i], want[i])
		}
	}
}

func TestRemoteMCPProxyAllowsToolsWithOmittedInputSchema(t *testing.T) {
	defaultSchema := json.RawMessage(`{"type":"object"}`)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"fixture.ping","description":"Ping"},{"name":"fixture.extra","description":"Extra"}]}}`)
	}))
	defer upstream.Close()
	endpoint, _ := url.Parse(upstream.URL)
	proxy := &remoteMCPProxy{
		taskID: "task", endpoint: endpoint, client: upstream.Client(), path: "/capability",
		semaphore: make(chan struct{}, remoteMCPMaxConcurrency),
		logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		connection: remotemcp.Connection{
			InstallationID: "installation", ContributionKey: "fixture",
			ApprovedTools: []remotemcp.Tool{{
				Name: "fixture.ping", Description: "pinned ping", InputSchema: defaultSchema,
				SchemaDigest: remotemcp.DigestBytes(defaultSchema), Risk: "read",
			}},
		},
	}

	request := httptest.NewRequest(http.MethodPost, "/capability", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
	response := httptest.NewRecorder()
	proxy.ServeHTTP(response, request)
	body := response.Body.String()
	if response.Code != http.StatusOK || strings.Contains(body, `"error"`) {
		t.Fatalf("status=%d body=%s", response.Code, body)
	}
	if !strings.Contains(body, "fixture.ping") || strings.Contains(body, "fixture.extra") {
		t.Fatalf("filtered tools/list = %s", body)
	}
	if !strings.Contains(body, `"inputSchema":{"type":"object"}`) {
		t.Fatalf("expected default inputSchema in response, got %s", body)
	}
}

func TestRemoteMCPProxyDecodesKeepOpenSSEResponsesForInitializeAndToolCalls(t *testing.T) {
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req remoteMCPRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		if req.Method == "initialize" {
			_, _ = io.WriteString(w,
				"event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"protocolVersion\":\"2025-03-26\"}}\n\n")
		} else {
			_, _ = io.WriteString(w,
				"event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"progress\":1}}\n\n"+
					"event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"ok\"}]}}\n\n")
		}
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer upstream.Close()
	defer close(release)
	endpoint, _ := url.Parse(upstream.URL)
	proxy := &remoteMCPProxy{
		taskID: "task", endpoint: endpoint, client: upstream.Client(), path: "/capability",
		semaphore: make(chan struct{}, remoteMCPMaxConcurrency),
		logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		connection: remotemcp.Connection{
			InstallationID: "installation", ContributionKey: "fixture",
			ApprovedTools: []remotemcp.Tool{{Name: "fixture.read"}},
		},
	}

	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{
			name: "initialize",
			body: `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
			want: `"protocolVersion":"2025-03-26"`,
		},
		{
			name: "tools/call",
			body: `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"fixture.read","arguments":{}}}`,
			want: `"text":"ok"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/capability", strings.NewReader(tc.body))
			response := httptest.NewRecorder()
			proxy.ServeHTTP(response, request)
			body := response.Body.String()
			if response.Code != http.StatusOK || strings.Contains(body, `"error"`) || !strings.Contains(body, tc.want) {
				t.Fatalf("status=%d body=%s", response.Code, body)
			}
			if got := response.Header().Get("Content-Type"); got != "application/json" {
				t.Fatalf("Content-Type = %q, want application/json", got)
			}
		})
	}
}

func TestRemoteMCPProxyRejectsNullRequestID(t *testing.T) {
	called := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	defer upstream.Close()
	endpoint, _ := url.Parse(upstream.URL)
	proxy := &remoteMCPProxy{
		taskID: "task", endpoint: endpoint, client: upstream.Client(), path: "/capability",
		semaphore: make(chan struct{}, remoteMCPMaxConcurrency),
		logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	}

	request := httptest.NewRequest(http.MethodPost, "/capability", strings.NewReader(`{"jsonrpc":"2.0","id":null,"method":"ping"}`))
	response := httptest.NewRecorder()
	proxy.ServeHTTP(response, request)
	if called || !strings.Contains(response.Body.String(), `"code":-32600`) {
		t.Fatalf("called=%v body=%s", called, response.Body.String())
	}
}

func TestRemoteMCPProxyRejectsInvalidJSONRPCSSEResponse(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: [true]\n\n")
	}))
	defer upstream.Close()
	endpoint, _ := url.Parse(upstream.URL)
	proxy := &remoteMCPProxy{
		taskID: "task", endpoint: endpoint, client: upstream.Client(), path: "/capability",
		semaphore: make(chan struct{}, remoteMCPMaxConcurrency),
		logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	}

	request := httptest.NewRequest(http.MethodPost, "/capability", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	response := httptest.NewRecorder()
	proxy.ServeHTTP(response, request)
	body := response.Body.String()
	if !strings.Contains(body, `"code":-32000`) || strings.Contains(body, "[true]") {
		t.Fatalf("body=%s", body)
	}
}
