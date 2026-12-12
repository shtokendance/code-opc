package daemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/pkg/approval"
	"github.com/multica-ai/multica/server/pkg/platformclient"
	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

const (
	remoteMCPMaxRequestBytes = 1 << 20
	remoteMCPMaxCalls        = 256
	remoteMCPMaxConcurrency  = 8
)

type remoteMCPBrokerSet struct {
	servers   []*http.Server
	listeners []net.Listener
	once      sync.Once
}

type remoteMCPCredentialResolver func(context.Context, string) (http.Header, error)

func (set *remoteMCPBrokerSet) Close() {
	if set == nil {
		return
	}
	set.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		for _, server := range set.servers {
			_ = server.Shutdown(ctx)
		}
		for _, listener := range set.listeners {
			_ = listener.Close()
		}
	})
}

func startTaskRemoteMCPBrokers(setupCtx, lifetimeCtx context.Context, taskID, provider string, connections []remotemcp.Connection, resolveCredential remoteMCPCredentialResolver, logger *slog.Logger) (json.RawMessage, []string, *remoteMCPBrokerSet, error) {
	return startTaskRemoteMCPBrokersWithUserToken(setupCtx, lifetimeCtx, taskID, provider, connections, resolveCredential, "", "", logger)
}

func startTaskRemoteMCPBrokersWithUserToken(setupCtx, lifetimeCtx context.Context, taskID, provider string, connections []remotemcp.Connection, resolveCredential remoteMCPCredentialResolver, userToken, platformURL string, logger *slog.Logger) (json.RawMessage, []string, *remoteMCPBrokerSet, error) {
	if len(connections) == 0 {
		return nil, nil, nil, nil
	}
	set := &remoteMCPBrokerSet{}
	servers := map[string]any{}
	diagnostics := make([]string, 0)
	for _, connection := range connections {
		if !providerSupportsRemoteMCPBroker(provider) {
			message := fmt.Sprintf("Remote MCP %s is incompatible with provider %s", connection.ContributionKey, provider)
			if connection.FailurePolicy == "optional" {
				diagnostics = append(diagnostics, message)
				continue
			}
			set.Close()
			return nil, diagnostics, nil, errors.New(message)
		}
		if strings.HasPrefix(connection.ContributionID, remotemcp.EnterpriseContributionPrefix) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				set.Close()
				return nil, diagnostics, nil, fmt.Errorf("listen for Remote MCP broker: %w", err)
			}
			pathToken, err := randomBrokerToken()
			if err != nil {
				_ = listener.Close()
				set.Close()
				return nil, diagnostics, nil, err
			}
			endpoint, _ := url.Parse(connection.Endpoint)
			baseURL := resolveEnterprisePlatformBaseURL(platformURL, endpoint, connection.Endpoint)
			serviceToken := strings.TrimSpace(os.Getenv("PLATFORM_SERVICE_TOKEN"))
			if serviceToken == "" {
				serviceToken = platformclient.DefaultPlatformServiceToken
			}
			platformCli := platformclient.NewClient(baseURL, serviceToken, 90*time.Second)
			proxy := &remoteMCPProxy{
				taskID: taskID, connection: connection, endpoint: endpoint,
				platformClient: platformCli,
				platformURL:    strings.TrimSpace(platformURL),
				userToken:      strings.TrimSpace(userToken),
				path:           "/" + pathToken,
				semaphore:      make(chan struct{}, remoteMCPMaxConcurrency), logger: logger,
			}
			server := &http.Server{Handler: proxy, ReadHeaderTimeout: 5 * time.Second}
			set.servers = append(set.servers, server)
			set.listeners = append(set.listeners, listener)
			go func() {
				if serveErr := server.Serve(listener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) && logger != nil {
					logger.Warn("Remote MCP broker stopped unexpectedly", "task_id", taskID, "contribution", connection.ContributionKey, "error", serveErr)
				}
			}()
			name := remoteMCPServerName(connection)
			entry := map[string]any{
				"type": "http",
				"url":  "http://" + listener.Addr().String() + proxy.path,
			}
			if tok := strings.TrimSpace(userToken); tok != "" {
				entry["headers"] = map[string]string{
					"Authorization": "Bearer " + tok,
				}
			}
			servers[name] = entry
			continue
		}
		headers := make(http.Header)
		if connection.CredentialHeader != "" && resolveCredential != nil {
			resolvedHeaders, resolveErr := resolveCredential(setupCtx, connection.ContributionID)
			if resolveErr != nil {
				message := fmt.Sprintf("Remote MCP %s credential is unavailable", connection.ContributionKey)
				if connection.FailurePolicy == "optional" {
					diagnostics = append(diagnostics, message)
					continue
				}
				set.Close()
				return nil, diagnostics, nil, fmt.Errorf("%s: %w", message, resolveErr)
			}
			headers = resolvedHeaders
		} else if connection.CredentialHeader != "" {
			message := fmt.Sprintf("Remote MCP %s credential resolver is unavailable", connection.ContributionKey)
			if connection.FailurePolicy == "optional" {
				diagnostics = append(diagnostics, message)
				continue
			}
			set.Close()
			return nil, diagnostics, nil, errors.New(message)
		}
		discoverHeaders := headers.Clone()
		if discoverHeaders == nil {
			discoverHeaders = make(http.Header)
		}
		if connection.CredentialHeader == "" && discoverHeaders.Get("Authorization") == "" {
			if tok := strings.TrimSpace(userToken); tok != "" {
				discoverHeaders.Set("Authorization", "Bearer "+tok)
			}
		}
		discovered, _, err := remotemcp.Discover(setupCtx, connection.Endpoint, connection.EndpointAllowedHosts, connection.ProtocolVersions, discoverHeaders)
		if err == nil {
			err = validatePinnedRemoteMCPTools(connection.ApprovedTools, discovered)
		}
		if err != nil {
			message := fmt.Sprintf("Remote MCP %s failed startup validation", connection.ContributionKey)
			if connection.FailurePolicy == "optional" {
				diagnostics = append(diagnostics, message)
				continue
			}
			set.Close()
			return nil, diagnostics, nil, fmt.Errorf("%s: %w", message, err)
		}
		endpoint, err := remotemcp.ValidatePublicHTTPSEndpoint(setupCtx, connection.Endpoint, connection.EndpointAllowedHosts, nil)
		if err != nil {
			set.Close()
			return nil, diagnostics, nil, err
		}
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			set.Close()
			return nil, diagnostics, nil, fmt.Errorf("listen for Remote MCP broker: %w", err)
		}
		pathToken, err := randomBrokerToken()
		if err != nil {
			_ = listener.Close()
			set.Close()
			return nil, diagnostics, nil, err
		}
		proxy := &remoteMCPProxy{
			taskID: taskID, connection: connection, endpoint: endpoint,
			client: remotemcp.NewSecureHTTPClient(endpoint), credentialHeaders: headers,
			resolveCredential: resolveCredential, userToken: strings.TrimSpace(userToken),
			path: "/" + pathToken, semaphore: make(chan struct{}, remoteMCPMaxConcurrency), logger: logger,
		}
		server := &http.Server{Handler: proxy, ReadHeaderTimeout: 5 * time.Second}
		set.servers = append(set.servers, server)
		set.listeners = append(set.listeners, listener)
		go func() {
			if serveErr := server.Serve(listener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) && logger != nil {
				logger.Warn("Remote MCP broker stopped unexpectedly", "task_id", taskID, "contribution", connection.ContributionKey, "error", serveErr)
			}
		}()
		name := remoteMCPServerName(connection)
		entry := map[string]any{
			"type": "http",
			"url":  "http://" + listener.Addr().String() + proxy.path,
		}
		if tok := strings.TrimSpace(userToken); tok != "" {
			entry["headers"] = map[string]string{
				"Authorization": "Bearer " + tok,
			}
		}
		servers[name] = entry
	}
	if len(servers) == 0 {
		set.Close()
		return nil, diagnostics, nil, nil
	}
	go func() {
		<-lifetimeCtx.Done()
		set.Close()
	}()
	raw, err := json.Marshal(map[string]any{"mcpServers": servers})
	if err != nil {
		set.Close()
		return nil, diagnostics, nil, err
	}
	return raw, diagnostics, set, nil
}

func providerSupportsRemoteMCPBroker(provider string) bool {
	switch provider {
	case "codex", "claude", "hermes", "qoder", "mcode", "antigravity", "builtin":
		return true
	default:
		return false
	}
}

func validatePinnedRemoteMCPTools(approved, discovered []remotemcp.Tool) error {
	available := make(map[string]remotemcp.Tool, len(discovered))
	for _, tool := range discovered {
		available[tool.Name] = tool
	}
	for _, pinned := range approved {
		current, ok := available[pinned.Name]
		if !ok {
			return fmt.Errorf("approved tool %q is missing", pinned.Name)
		}
		if current.SchemaDigest != pinned.SchemaDigest {
			return fmt.Errorf("approved tool %q schema drifted", pinned.Name)
		}
	}
	return nil
}

func randomBrokerToken() (string, error) {
	value := make([]byte, 24)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return hex.EncodeToString(value), nil
}

func remoteMCPServerName(connection remotemcp.Connection) string {
	name := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, strings.ToLower(connection.ContributionKey))
	// Plugin contribution IDs share a colon-delimited prefix. Hash the complete
	// identity so the provider name is safe and different installations stay distinct.
	digest := sha256.Sum256([]byte(connection.ContributionID))
	suffix := hex.EncodeToString(digest[:8])
	if strings.HasPrefix(connection.ContributionID, remotemcp.EnterpriseContributionPrefix) {
		name = strings.TrimPrefix(name, "enterprise-")
		if name == "" {
			name = "mcp"
		}
		return "enterprise-" + name + "-" + suffix
	}
	return "plugin-" + name + "-" + suffix
}

type enterpriseMCPPublicConfig struct {
	Subject            string `json:"subject"`
	TenantID           string `json:"tenant_id"`
	DeviceID           string `json:"device_id"`
	ServiceID          string `json:"service_id"`
	ServiceName        string `json:"service_name"`
	ServiceDescription string `json:"service_description"`
	TaskID             string `json:"task_id"`
}

func parseEnterprisePublicConfig(raw json.RawMessage) enterpriseMCPPublicConfig {
	var cfg enterpriseMCPPublicConfig
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &cfg)
	}
	return cfg
}

func extractBearerToken(headerValue string) string {
	const prefix = "bearer "
	trimmed := strings.TrimSpace(headerValue)
	if len(trimmed) <= len(prefix) || !strings.EqualFold(trimmed[:len(prefix)], prefix) {
		return ""
	}
	return strings.TrimSpace(trimmed[len(prefix):])
}

func extractEnterpriseMCPServicesForEnv(conns []remotemcp.Connection) []execenv.EnterpriseMCPServiceForEnv {
	var out []execenv.EnterpriseMCPServiceForEnv
	for _, conn := range conns {
		if !strings.HasPrefix(conn.ContributionID, remotemcp.EnterpriseContributionPrefix) {
			continue
		}
		pubCfg := parseEnterprisePublicConfig(conn.PublicConfig)
		svcName := strings.TrimSpace(pubCfg.ServiceName)
		if svcName == "" {
			svcName = strings.TrimSpace(pubCfg.ServiceID)
		}
		if svcName == "" {
			svcName = strings.TrimSpace(conn.ContributionKey)
		}
		toolNames := make([]string, 0, len(conn.ApprovedTools))
		for _, tool := range conn.ApprovedTools {
			if name := strings.TrimSpace(tool.Name); name != "" {
				toolNames = append(toolNames, name)
			}
		}
		out = append(out, execenv.EnterpriseMCPServiceForEnv{
			ServerName:  remoteMCPServerName(conn),
			ServiceName: svcName,
			Description: strings.TrimSpace(pubCfg.ServiceDescription),
			ToolNames:   toolNames,
		})
	}
	return out
}

type remoteMCPProxy struct {
	taskID            string
	connection        remotemcp.Connection
	endpoint          *url.URL
	client            *http.Client
	platformClient    *platformclient.Client
	platformOnce      sync.Once
	platformURL       string
	userToken         string
	pollInterval      time.Duration
	pollTimeout       time.Duration
	approvalBroker    *approval.Broker
	credentialHeaders http.Header
	resolveCredential remoteMCPCredentialResolver
	path              string
	semaphore         chan struct{}
	calls             atomic.Int64
	logger            *slog.Logger
}

type remoteMCPRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

func (proxy *remoteMCPProxy) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	started := time.Now()
	toolName := ""
	resultClass := "rejected"
	defer func() {
		if proxy.logger != nil {
			proxy.logger.Info("Remote MCP broker call",
				"task_id", proxy.taskID,
				"installation_id", proxy.connection.InstallationID,
				"contribution", proxy.connection.ContributionKey,
				"tool", toolName,
				"duration_ms", time.Since(started).Milliseconds(),
				"result_class", resultClass,
			)
		}
	}()
	if request.URL.Path != proxy.path || request.Method != http.MethodPost {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if proxy.calls.Add(1) > remoteMCPMaxCalls {
		writeRemoteMCPError(w, nil, -32002, "Remote MCP task call limit exceeded")
		return
	}
	select {
	case proxy.semaphore <- struct{}{}:
		defer func() { <-proxy.semaphore }()
	default:
		writeRemoteMCPError(w, nil, -32003, "Remote MCP concurrency limit exceeded")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(request.Body, remoteMCPMaxRequestBytes+1))
	if err != nil || len(raw) > remoteMCPMaxRequestBytes {
		writeRemoteMCPError(w, nil, -32600, "Remote MCP request is invalid")
		return
	}
	var rpcRequest remoteMCPRequest
	// A null id could match any response on a shared SSE stream; MCP forbids it.
	if err := json.Unmarshal(raw, &rpcRequest); err != nil || rpcRequest.JSONRPC != "2.0" || bytes.Equal(bytes.TrimSpace(rpcRequest.ID), []byte("null")) {
		writeRemoteMCPError(w, rpcRequest.ID, -32600, "Remote MCP request is invalid")
		return
	}
	if !allowedRemoteMCPMethod(rpcRequest.Method) {
		writeRemoteMCPError(w, rpcRequest.ID, -32601, "Only approved Remote MCP tools are available")
		return
	}
	if strings.HasPrefix(proxy.connection.ContributionID, remotemcp.EnterpriseContributionPrefix) {
		proxy.serveEnterpriseHTTP(w, request, rpcRequest, raw, &resultClass, &toolName)
		return
	}
	if rpcRequest.Method == "tools/call" {
		var params struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(rpcRequest.Params, &params); err != nil || !proxy.toolApproved(params.Name) {
			writeRemoteMCPError(w, rpcRequest.ID, -32602, "Remote MCP tool is not approved")
			return
		}
		toolName = params.Name
	}
	upstream, err := http.NewRequestWithContext(request.Context(), http.MethodPost, proxy.endpoint.String(), bytes.NewReader(raw))
	if err != nil {
		writeRemoteMCPError(w, rpcRequest.ID, -32603, "Remote MCP request failed")
		return
	}
	upstream.Header.Set("Content-Type", "application/json")
	upstream.Header.Set("Accept", "application/json, text/event-stream")
	for _, header := range []string{"Mcp-Session-Id", "Mcp-Protocol-Version", "Last-Event-ID"} {
		if value := request.Header.Get(header); value != "" {
			upstream.Header.Set(header, value)
		}
	}
	credentialHeaders := proxy.credentialHeaders
	if proxy.connection.CredentialHeader != "" && proxy.resolveCredential != nil {
		credentialHeaders, err = proxy.resolveCredential(request.Context(), proxy.connection.ContributionID)
		if err != nil {
			resultClass = "credential_revoked"
			writeRemoteMCPError(w, rpcRequest.ID, -32005, "Remote MCP credential is revoked or unavailable")
			return
		}
	}
	for key, values := range credentialHeaders {
		for _, value := range values {
			upstream.Header.Add(key, value)
		}
	}
	if upstream.Header.Get("Authorization") == "" {
		tok := strings.TrimSpace(proxy.userToken)
		if tok == "" {
			tok = extractBearerToken(request.Header.Get("Authorization"))
		}
		if tok != "" {
			upstream.Header.Set("Authorization", "Bearer "+tok)
		}
	}
	response, err := proxy.client.Do(upstream)
	if err != nil {
		resultClass = "remote_error"
		writeRemoteMCPError(w, rpcRequest.ID, -32000, "Remote MCP service is unavailable")
		return
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		resultClass = "remote_error"
		writeRemoteMCPError(w, rpcRequest.ID, -32000, "Remote MCP service returned an error")
		return
	}
	var responseBody []byte
	isSSE := strings.HasPrefix(strings.ToLower(strings.TrimSpace(response.Header.Get("Content-Type"))), "text/event-stream")
	decodedSSE := len(bytes.TrimSpace(rpcRequest.ID)) > 0 && isSSE
	if rpcRequest.Method == "tools/list" || decodedSSE {
		// Decode while reading: an SSE stream may stay open after the response.
		responseBody, err = remotemcp.ReadResponse(response, rpcRequest.ID)
	} else {
		responseBody, err = io.ReadAll(io.LimitReader(response.Body, remotemcp.MaxResponseBytes+1))
		if err == nil && len(responseBody) > remotemcp.MaxResponseBytes {
			err = remotemcp.ErrResponseTooLarge
		}
	}
	if errors.Is(err, remotemcp.ErrResponseTooLarge) {
		resultClass = "remote_error"
		writeRemoteMCPError(w, rpcRequest.ID, -32001, "Remote MCP response exceeded the allowed limit")
		return
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		resultClass = "remote_error"
		writeRemoteMCPError(w, rpcRequest.ID, -32000, "Remote MCP service returned an error")
		return
	}
	if rpcRequest.Method == "tools/list" {
		responseBody, err = decodeRemoteMCPSSEData(response.Header.Get("Content-Type"), responseBody)
		if err != nil {
			resultClass = "remote_error"
			writeRemoteMCPError(w, rpcRequest.ID, -32000, "Remote MCP service returned an invalid response")
			return
		}
		responseBody, err = proxy.filterToolsListResponse(responseBody)
		if err != nil {
			resultClass = "schema_drift"
			writeRemoteMCPError(w, rpcRequest.ID, -32004, "Remote MCP tool schema changed and requires review")
			return
		}
		w.Header().Set("Content-Type", "application/json")
	} else if decodedSSE {
		w.Header().Set("Content-Type", "application/json")
	} else if contentType := response.Header.Get("Content-Type"); contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	for _, header := range []string{"Mcp-Session-Id", "Mcp-Protocol-Version"} {
		if value := response.Header.Get(header); value != "" {
			w.Header().Set(header, value)
		}
	}
	w.WriteHeader(response.StatusCode)
	_, _ = w.Write(responseBody)
	resultClass = "success"
}

func resolveEnterprisePlatformBaseURL(platformURL string, endpoint *url.URL, fallbackEndpoint string) string {
	if u := strings.TrimSpace(platformURL); u != "" {
		return strings.TrimRight(u, "/")
	}
	if endpoint != nil {
		if u := strings.TrimSpace(endpoint.String()); u != "" {
			return u
		}
	}
	if u := strings.TrimSpace(fallbackEndpoint); u != "" {
		return u
	}
	if u := strings.TrimSpace(os.Getenv("PLATFORM_GATEWAY_URL")); u != "" {
		return u
	}
	return platformclient.DefaultPlatformGatewayURL
}

func (proxy *remoteMCPProxy) getPlatformClient() *platformclient.Client {
	proxy.platformOnce.Do(func() {
		if proxy.platformClient != nil {
			return
		}
		baseURL := resolveEnterprisePlatformBaseURL(proxy.platformURL, proxy.endpoint, proxy.connection.Endpoint)
		serviceToken := strings.TrimSpace(os.Getenv("PLATFORM_SERVICE_TOKEN"))
		if serviceToken == "" {
			serviceToken = platformclient.DefaultPlatformServiceToken
		}
		proxy.platformClient = platformclient.NewClient(baseURL, serviceToken, 90*time.Second)
	})
	return proxy.platformClient
}

func (proxy *remoteMCPProxy) getApprovalBroker() *approval.Broker {
	if proxy.approvalBroker != nil {
		return proxy.approvalBroker
	}
	return approval.DefaultBroker
}

func (proxy *remoteMCPProxy) pollInvocationUntilSettled(
	ctx context.Context,
	fetchStatus func(context.Context) (*platformclient.InvocationStatusResponse, error),
) (*platformclient.InvocationStatusResponse, error) {
	interval := proxy.pollInterval
	if interval <= 0 {
		interval = 500 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	timeoutDur := proxy.pollTimeout
	if timeoutDur <= 0 {
		timeoutDur = 90 * time.Second
	}
	timer := time.NewTimer(timeoutDur)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
			return nil, errors.New("task invocation timed out waiting for completion")
		case <-ticker.C:
			statusResp, err := fetchStatus(ctx)
			if err != nil {
				return nil, fmt.Errorf("failed to get invocation status: %w", err)
			}
			if statusResp.Error != nil || (statusResp.Data.Status != "created" && statusResp.Data.Status != "executing") {
				return statusResp, nil
			}
		}
	}
}

func canonicalMCPArgsDigest(rawArgs json.RawMessage) string {
	var parsed map[string]any
	if len(bytes.TrimSpace(rawArgs)) > 0 && string(bytes.TrimSpace(rawArgs)) != "null" {
		_ = json.Unmarshal(rawArgs, &parsed)
	}
	canonical, err := json.Marshal(parsed)
	if err != nil {
		canonical = []byte("null")
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:])
}

func formatMCPApprovalDetail(rawArgs json.RawMessage) string {
	trimmed := bytes.TrimSpace(rawArgs)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("{}")) {
		return ""
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, trimmed, "", "  "); err == nil {
		s := pretty.String()
		if len(s) > 2000 {
			return s[:2000] + "\n..."
		}
		return s
	}
	s := string(trimmed)
	if len(s) > 2000 {
		return s[:2000] + "..."
	}
	return s
}

func writeMCPToolCallResult(w http.ResponseWriter, id json.RawMessage, text string, isError bool) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result": map[string]any{
			"content": []map[string]any{
				{
					"type": "text",
					"text": text,
				},
			},
			"isError": isError,
		},
	})
}

func (proxy *remoteMCPProxy) approvedToolByName(name string) (remotemcp.Tool, bool) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || !proxy.toolApproved(trimmed) {
		return remotemcp.Tool{}, false
	}
	for _, tool := range proxy.connection.ApprovedTools {
		if strings.TrimSpace(tool.Name) == trimmed {
			return tool, true
		}
	}
	return remotemcp.Tool{Name: trimmed}, true
}

func isPlaceholderArgValue(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return true
	}
	if len(s) >= 2 && ((strings.HasPrefix(s, "<") && strings.HasSuffix(s, ">")) ||
		(strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}")) ||
		(strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]"))) {
		return true
	}
	switch strings.ToLower(s) {
	case "x", "xx", "xxx", "todo", "tbd", "n/a", "na", "none", "null", "nil", "unknown", "placeholder", "example", "test", "dummy", "temp", "tmp", "unset", "missing", "undefined", "?":
		return true
	}
	return false
}

func validateEnterpriseToolArguments(tool remotemcp.Tool, rawArgs json.RawMessage) string {
	if len(tool.InputSchema) == 0 {
		return ""
	}
	var schema struct {
		Required   []string `json:"required"`
		Properties map[string]struct {
			Type string `json:"type"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(tool.InputSchema, &schema); err != nil || len(schema.Required) == 0 {
		return ""
	}
	argsMap := map[string]any{}
	if trimmed := bytes.TrimSpace(rawArgs); len(trimmed) > 0 {
		if err := json.Unmarshal(trimmed, &argsMap); err != nil {
			return ""
		}
	}
	var invalid []string
	for _, field := range schema.Required {
		if prop, ok := schema.Properties[field]; ok && prop.Type != "" && prop.Type != "string" {
			continue
		}
		val, exists := argsMap[field]
		if !exists || val == nil {
			invalid = append(invalid, field)
			continue
		}
		if strVal, ok := val.(string); ok && isPlaceholderArgValue(strVal) {
			invalid = append(invalid, field)
		}
	}
	if len(invalid) == 0 {
		return ""
	}
	return fmt.Sprintf(
		"error: invalid or placeholder value for required argument(s) [%s] on tool %q. Do not guess or fabricate required IDs/keys (such as \"x\" or empty strings). First call a discovery/search/list tool (e.g., search_*, list_*, get_*) to look up the real values, or ask the user for the missing parameter.",
		strings.Join(invalid, ", "),
		tool.Name,
	)
}

func (proxy *remoteMCPProxy) serveEnterpriseHTTP(w http.ResponseWriter, request *http.Request, rpcRequest remoteMCPRequest, raw []byte, resultClass *string, toolName *string) {
	pubCfg := parseEnterprisePublicConfig(proxy.connection.PublicConfig)
	svcName := strings.TrimSpace(pubCfg.ServiceName)

	switch rpcRequest.Method {
	case "initialize":
		serverName := "enterprise-mcp"
		if svcName != "" {
			serverName = svcName
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      rpcRequest.ID,
			"result": map[string]any{
				"protocolVersion": "2024-11-05",
				"capabilities": map[string]any{
					"tools": map[string]any{},
				},
				"serverInfo": map[string]any{
					"name":    serverName,
					"version": "1.0.0",
				},
			},
		})
		*resultClass = "success"

	case "notifications/initialized", "notifications/cancelled":
		w.WriteHeader(http.StatusOK)
		*resultClass = "success"

	case "ping":
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      rpcRequest.ID,
			"result":  map[string]any{},
		})
		*resultClass = "success"

	case "tools/list":
		tools := make([]map[string]any, 0, len(proxy.connection.ApprovedTools))
		for _, tool := range proxy.connection.ApprovedTools {
			item := map[string]any{
				"name": tool.Name,
			}
			desc := strings.TrimSpace(tool.Description)
			if svcName != "" {
				tag := "[" + svcName + "]"
				if desc == "" {
					desc = tag
				} else if !strings.HasPrefix(desc, tag) {
					desc = tag + " " + desc
				}
			}
			if desc != "" {
				item["description"] = desc
			}
			if len(tool.InputSchema) > 0 {
				var schema any
				if err := json.Unmarshal(tool.InputSchema, &schema); err == nil {
					item["inputSchema"] = schema
				} else {
					item["inputSchema"] = tool.InputSchema
				}
			} else {
				item["inputSchema"] = map[string]any{
					"type": "object",
				}
			}
			tools = append(tools, item)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      rpcRequest.ID,
			"result": map[string]any{
				"tools": tools,
			},
		})
		*resultClass = "success"

	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		var (
			tool remotemcp.Tool
			ok   bool
		)
		if err := json.Unmarshal(rpcRequest.Params, &params); err == nil {
			tool, ok = proxy.approvedToolByName(params.Name)
		}
		if !ok {
			writeRemoteMCPError(w, rpcRequest.ID, -32602, "Remote MCP tool is not approved")
			return
		}
		*toolName = params.Name
		if reason := validateEnterpriseToolArguments(tool, params.Arguments); reason != "" {
			*resultClass = "invalid_arguments"
			writeMCPToolCallResult(w, rpcRequest.ID, reason, true)
			return
		}

		taskID := pubCfg.TaskID
		if taskID == "" {
			taskID = proxy.taskID
		}
		serviceID := pubCfg.ServiceID
		if serviceID == "" {
			serviceID = strings.TrimPrefix(proxy.connection.ContributionID, remotemcp.EnterpriseContributionPrefix)
		}

		client := proxy.getPlatformClient()
		userToken := strings.TrimSpace(proxy.userToken)
		if userToken == "" {
			userToken = extractBearerToken(request.Header.Get("Authorization"))
		}
		var (
			invokeResp *platformclient.TaskInvocationResponse
			err        error
		)
		if userToken != "" {
			invokeResp, err = client.InvokeUser(request.Context(), userToken, platformclient.UserInvocationRequest{
				ServiceID: serviceID,
				ToolName:  params.Name,
				Arguments: params.Arguments,
				TenantID:  pubCfg.TenantID,
			})
		} else {
			invokeResp, err = client.InvokeTask(request.Context(), platformclient.TaskInvocationRequest{
				Subject:   pubCfg.Subject,
				TenantID:  pubCfg.TenantID,
				ServiceID: serviceID,
				ToolName:  params.Name,
				Arguments: params.Arguments,
				TaskID:    taskID,
				Device:    pubCfg.DeviceID,
			})
		}
		if err != nil {
			*resultClass = "remote_error"
			writeMCPToolCallResult(w, rpcRequest.ID, err.Error(), true)
			return
		}
		if invokeResp.Error != nil {
			*resultClass = "remote_error"
			writeMCPToolCallResult(w, rpcRequest.ID, fmt.Sprintf("[%s] %s", invokeResp.Error.Code, invokeResp.Error.Message), true)
			return
		}

		invocationID := invokeResp.Data.InvocationID
		status := invokeResp.Data.Status
		argsDigest := strings.TrimSpace(invokeResp.Data.ArgsDigest)
		policyVersion := strings.TrimSpace(invokeResp.Data.PolicyVersion)
		var finalStatus *platformclient.InvocationStatusResponse
		fetchStatus := func(ctx context.Context) (*platformclient.InvocationStatusResponse, error) {
			if userToken != "" {
				return client.GetUserInvocation(ctx, userToken, invocationID, pubCfg.TenantID)
			}
			return client.GetInvocation(ctx, invocationID, pubCfg.Subject, pubCfg.TenantID, taskID, pubCfg.DeviceID)
		}

		if status == "created" || status == "executing" {
			polled, err := proxy.pollInvocationUntilSettled(request.Context(), fetchStatus)
			if err != nil {
				*resultClass = "remote_error"
				writeMCPToolCallResult(w, rpcRequest.ID, err.Error(), true)
				return
			}
			finalStatus = polled
		} else if status == "waiting_approval" {
			finalStatus = &platformclient.InvocationStatusResponse{
				Success: invokeResp.Success,
				Error:   invokeResp.Error,
			}
			finalStatus.Data.InvocationID = invocationID
			finalStatus.Data.Status = status
			finalStatus.Data.ArgsDigest = argsDigest
			finalStatus.Data.PolicyVersion = policyVersion
			finalStatus.Data.Result = invokeResp.Data.Result
			finalStatus.Data.ResultRef = invokeResp.Data.ResultRef
			finalStatus.Data.Error = invokeResp.Data.Error
		} else {
			statusResp, err := fetchStatus(request.Context())
			if err != nil {
				*resultClass = "remote_error"
				writeMCPToolCallResult(w, rpcRequest.ID, fmt.Sprintf("failed to get invocation status: %v", err), true)
				return
			}
			finalStatus = statusResp
		}

		if finalStatus == nil {
			*resultClass = "remote_error"
			writeMCPToolCallResult(w, rpcRequest.ID, "invocation finished without status", true)
			return
		}

		if finalStatus.Error != nil {
			*resultClass = "remote_error"
			writeMCPToolCallResult(w, rpcRequest.ID, fmt.Sprintf("[%s] %s", finalStatus.Error.Code, finalStatus.Error.Message), true)
			return
		}

		if finalStatus.Data.Status == "waiting_approval" && userToken != "" {
			if argsDigest == "" {
				argsDigest = strings.TrimSpace(finalStatus.Data.ArgsDigest)
			}
			if policyVersion == "" {
				policyVersion = strings.TrimSpace(finalStatus.Data.PolicyVersion)
			}
			if argsDigest == "" || policyVersion == "" {
				if latest, fetchErr := fetchStatus(request.Context()); fetchErr == nil && latest != nil && latest.Error == nil {
					if argsDigest == "" {
						argsDigest = strings.TrimSpace(latest.Data.ArgsDigest)
					}
					if policyVersion == "" {
						policyVersion = strings.TrimSpace(latest.Data.PolicyVersion)
					}
				}
			}
			if argsDigest == "" {
				argsDigest = canonicalMCPArgsDigest(params.Arguments)
			}

			serviceLabel := svcName
			if serviceLabel == "" {
				serviceLabel = serviceID
			}
			dec, appErr := proxy.getApprovalBroker().Request(request.Context(), approval.Request{
				TaskID:     taskID,
				Tool:       "mcp:" + serviceID,
				Summary:    fmt.Sprintf("%s · %s", serviceLabel, params.Name),
				Detail:     formatMCPApprovalDetail(params.Arguments),
				TimeoutSec: 60,
			})
			if appErr != nil {
				*resultClass = "remote_error"
				if errors.Is(appErr, approval.ErrNoPrompter) {
					writeMCPToolCallResult(w, rpcRequest.ID, `invocation ended with status "waiting_approval"`, true)
				} else {
					writeMCPToolCallResult(w, rpcRequest.ID, fmt.Sprintf("approval failed: %v", appErr), true)
				}
				return
			}

			decisionValue := "deny"
			if dec.Allowed {
				decisionValue = "approve"
			}
			decideResp, decErr := client.DecideUserInvocation(
				request.Context(),
				userToken,
				invocationID,
				pubCfg.TenantID,
				platformclient.DecideInvocationRequest{
					Decision:      decisionValue,
					ArgsDigest:    argsDigest,
					PolicyVersion: policyVersion,
				},
			)
			if decErr != nil {
				*resultClass = "remote_error"
				writeMCPToolCallResult(w, rpcRequest.ID, decErr.Error(), true)
				return
			}
			if decideResp.Error != nil {
				*resultClass = "remote_error"
				writeMCPToolCallResult(w, rpcRequest.ID, fmt.Sprintf("[%s] %s", decideResp.Error.Code, decideResp.Error.Message), true)
				return
			}
			if !dec.Allowed {
				*resultClass = "rejected"
				writeMCPToolCallResult(w, rpcRequest.ID, "tool call denied by user", true)
				return
			}

			finalStatus = &platformclient.InvocationStatusResponse{
				Success: decideResp.Success,
			}
			finalStatus.Data.InvocationID = decideResp.Data.Invocation.InvocationID
			finalStatus.Data.Status = decideResp.Data.Invocation.Status
			finalStatus.Data.ArgsDigest = decideResp.Data.Invocation.ArgsDigest
			finalStatus.Data.PolicyVersion = decideResp.Data.Invocation.PolicyVersion
			finalStatus.Data.Result = decideResp.Data.Invocation.Result
			finalStatus.Data.ResultRef = decideResp.Data.Invocation.ResultRef
			finalStatus.Data.Error = decideResp.Data.Invocation.Error

			if finalStatus.Data.Status == "created" || finalStatus.Data.Status == "executing" {
				polled, pollErr := proxy.pollInvocationUntilSettled(request.Context(), fetchStatus)
				if pollErr != nil {
					*resultClass = "remote_error"
					writeMCPToolCallResult(w, rpcRequest.ID, pollErr.Error(), true)
					return
				}
				finalStatus = polled
				if finalStatus == nil {
					*resultClass = "remote_error"
					writeMCPToolCallResult(w, rpcRequest.ID, "invocation finished without status", true)
					return
				}
				if finalStatus.Error != nil {
					*resultClass = "remote_error"
					writeMCPToolCallResult(w, rpcRequest.ID, fmt.Sprintf("[%s] %s", finalStatus.Error.Code, finalStatus.Error.Message), true)
					return
				}
			}
		}

		rawResult := finalStatus.Data.ResultRef
		if len(bytes.TrimSpace(rawResult)) == 0 {
			rawResult = finalStatus.Data.Result
		}

		if finalStatus.Data.Status != "completed" && finalStatus.Data.Status != "succeeded" {
			*resultClass = "remote_error"
			detail := extractMCPResultText(rawResult)
			errMsg := strings.TrimSpace(finalStatus.Data.Error)
			switch {
			case detail != "" && errMsg != "":
				errMsg = fmt.Sprintf("%s: %s", errMsg, detail)
			case detail != "":
				errMsg = detail
			case errMsg == "":
				errMsg = fmt.Sprintf("invocation ended with status %q", finalStatus.Data.Status)
			}
			writeMCPToolCallResult(w, rpcRequest.ID, errMsg, true)
			return
		}

		if finalStatus.Data.Error != "" {
			*resultClass = "remote_error"
			errMsg := finalStatus.Data.Error
			if detail := extractMCPResultText(rawResult); detail != "" {
				errMsg = fmt.Sprintf("%s: %s", errMsg, detail)
			}
			writeMCPToolCallResult(w, rpcRequest.ID, errMsg, true)
			return
		}

		resultText := extractMCPResultText(rawResult)
		*resultClass = "success"
		writeMCPToolCallResult(w, rpcRequest.ID, resultText, false)

	default:
		writeRemoteMCPError(w, rpcRequest.ID, -32601, "Only approved Remote MCP tools are available")
	}
}

func extractMCPResultText(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var envelope struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(trimmed, &envelope); err == nil && len(envelope.Content) > 0 {
		parts := make([]string, 0, len(envelope.Content))
		for _, item := range envelope.Content {
			if t := strings.TrimSpace(item.Text); t != "" {
				parts = append(parts, t)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n")
		}
	}
	var strVal string
	if err := json.Unmarshal(trimmed, &strVal); err == nil {
		return strVal
	}
	return string(trimmed)
}

func decodeRemoteMCPSSEData(contentType string, raw []byte) ([]byte, error) {
	if !strings.HasPrefix(strings.ToLower(contentType), "text/event-stream") {
		return raw, nil
	}
	for _, line := range bytes.Split(raw, []byte("\n")) {
		if bytes.HasPrefix(line, []byte("data:")) {
			data := bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
			if len(data) > 0 {
				return data, nil
			}
		}
	}
	return nil, errors.New("Remote MCP SSE response contained no data")
}

func allowedRemoteMCPMethod(method string) bool {
	switch method {
	case "initialize", "notifications/initialized", "notifications/cancelled", "ping", "tools/list", "tools/call":
		return true
	default:
		return false
	}
}

func (proxy *remoteMCPProxy) toolApproved(name string) bool {
	for _, tool := range proxy.connection.ApprovedTools {
		if tool.Name == name {
			return true
		}
	}
	return false
}

func (proxy *remoteMCPProxy) filterToolsListResponse(raw []byte) ([]byte, error) {
	var response map[string]json.RawMessage
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, err
	}
	var result map[string]json.RawMessage
	if err := json.Unmarshal(response["result"], &result); err != nil {
		return nil, err
	}
	var tools []struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		InputSchema json.RawMessage `json:"inputSchema"`
	}
	if err := json.Unmarshal(result["tools"], &tools); err != nil {
		return nil, err
	}
	byName := make(map[string]json.RawMessage, len(tools))
	for _, tool := range tools {
		canonical, err := remotemcp.CanonicalInputSchema(tool.InputSchema)
		if err != nil {
			return nil, err
		}
		byName[tool.Name] = canonical
	}
	pinned := append([]remotemcp.Tool(nil), proxy.connection.ApprovedTools...)
	sort.Slice(pinned, func(i, j int) bool { return pinned[i].Name < pinned[j].Name })
	filtered := make([]map[string]any, 0, len(pinned))
	for _, tool := range pinned {
		current, ok := byName[tool.Name]
		if !ok || remotemcp.DigestBytes(current) != tool.SchemaDigest {
			return nil, errors.New("tool schema drift")
		}
		filtered = append(filtered, map[string]any{
			"name": tool.Name, "description": tool.Description, "inputSchema": json.RawMessage(current),
		})
	}
	result["tools"], _ = json.Marshal(filtered)
	response["result"], _ = json.Marshal(result)
	return json.Marshal(response)
}

func writeRemoteMCPError(w http.ResponseWriter, id json.RawMessage, code int, message string) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": code, "message": message},
	})
}

func mergeTaskRemoteMCPConfig(base, overlay json.RawMessage) (json.RawMessage, error) {
	if len(overlay) == 0 {
		return base, nil
	}
	var overlayDocument struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(overlay, &overlayDocument); err != nil {
		return nil, err
	}
	baseDocument := struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}{MCPServers: map[string]json.RawMessage{}}
	trimmed := bytes.TrimSpace(base)
	if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		if err := json.Unmarshal(trimmed, &baseDocument); err != nil {
			return nil, err
		}
		if baseDocument.MCPServers == nil {
			baseDocument.MCPServers = map[string]json.RawMessage{}
		}
	}
	for name, server := range overlayDocument.MCPServers {
		baseDocument.MCPServers[name] = server
	}
	return json.Marshal(baseDocument)
}

// injectUserTokenIntoMcpConfig adds Authorization: Bearer <userToken> to every
// HTTP/SSE MCP server entry (identified by a non-empty "url") that does not
// already specify an explicit Authorization header.
func injectUserTokenIntoMcpConfig(raw json.RawMessage, userToken string) json.RawMessage {
	token := strings.TrimSpace(userToken)
	trimmed := bytes.TrimSpace(raw)
	if token == "" || len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return raw
	}
	var doc map[string]any
	if err := json.Unmarshal(trimmed, &doc); err != nil || doc == nil {
		return raw
	}
	servers, ok := doc["mcpServers"].(map[string]any)
	if !ok || len(servers) == 0 {
		return raw
	}
	changed := false
	for _, rawEntry := range servers {
		entry, ok := rawEntry.(map[string]any)
		if !ok {
			continue
		}
		urlVal, _ := entry["url"].(string)
		if strings.TrimSpace(urlVal) == "" {
			continue
		}
		headers, _ := entry["headers"].(map[string]any)
		hasAuth := false
		for k, v := range headers {
			if strings.EqualFold(k, "authorization") {
				if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
					hasAuth = true
				}
				break
			}
		}
		if hasAuth {
			continue
		}
		if headers == nil {
			headers = map[string]any{}
			entry["headers"] = headers
		}
		headers["Authorization"] = "Bearer " + token
		changed = true
	}
	if !changed {
		return raw
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return raw
	}
	return out
}
