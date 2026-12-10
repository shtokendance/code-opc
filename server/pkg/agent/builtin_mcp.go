package agent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type builtinMCPServerSpec struct {
	Type    string            `json:"type"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
	Timeout int               `json:"timeout"`
}

type builtinMCPRegistry struct {
	clients []*builtinMCPClient
	tools   map[string]*builtinMCPEntry
	defs    []builtinToolDef
}

type builtinMCPEntry struct {
	client   *builtinMCPClient
	toolName string
}

type builtinMCPClient struct {
	name      string
	spec      builtinMCPServerSpec
	isHTTP    bool
	httpCli   *http.Client
	sessionID string
	nextID    atomic.Int64

	stdioMu  sync.Mutex
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	stdout   *bufio.Reader
}

func startBuiltinMCPRegistry(ctx context.Context, rawConfig json.RawMessage, cwd string, existingTools []builtinToolDef) *builtinMCPRegistry {
	reg := &builtinMCPRegistry{
		tools: make(map[string]*builtinMCPEntry),
	}
	trimmed := bytes.TrimSpace(rawConfig)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return reg
	}
	var envelope struct {
		McpServers map[string]builtinMCPServerSpec `json:"mcpServers"`
	}
	if err := json.Unmarshal(trimmed, &envelope); err != nil || len(envelope.McpServers) == 0 {
		return reg
	}

	usedNames := make(map[string]struct{}, len(existingTools))
	for _, t := range existingTools {
		usedNames[t.Function.Name] = struct{}{}
	}

	names := make([]string, 0, len(envelope.McpServers))
	for name := range envelope.McpServers {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		spec := envelope.McpServers[name]
		cli, err := connectBuiltinMCPClient(ctx, name, spec, cwd)
		if err != nil {
			continue
		}
		reg.clients = append(reg.clients, cli)

		listCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		listed, err := cli.listTools(listCtx)
		cancel()
		if err != nil {
			continue
		}

		for _, lt := range listed {
			if strings.TrimSpace(lt.Name) == "" {
				continue
			}
			exposedName := lt.Name
			if _, exists := usedNames[exposedName]; exists {
				exposedName = shortMCPCollisionName(name, lt.Name)
			}
			if _, exists := usedNames[exposedName]; exists {
				continue
			}
			usedNames[exposedName] = struct{}{}

			params := lt.InputSchema
			if len(params) == 0 {
				params = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			desc := strings.TrimSpace(lt.Description)
			if desc == "" {
				desc = fmt.Sprintf("MCP tool %s from %s", lt.Name, name)
			}
			reg.tools[exposedName] = &builtinMCPEntry{
				client:   cli,
				toolName: lt.Name,
			}
			reg.defs = append(reg.defs, builtinToolDef{
				Type: "function",
				Function: builtinToolFunction{
					Name:        exposedName,
					Description: desc,
					Parameters:  params,
				},
			})
		}
	}
	return reg
}

func shortMCPCollisionName(serverName, toolName string) string {
	sum := sha256.Sum256([]byte(serverName))
	prefix := "mcp_" + hex.EncodeToString(sum[:2]) + "_"
	const maxLen = 64
	if len(prefix)+len(toolName) <= maxLen {
		return prefix + toolName
	}
	return prefix + toolName[:maxLen-len(prefix)]
}

func (r *builtinMCPRegistry) Close() {
	if r == nil {
		return
	}
	for _, c := range r.clients {
		c.close()
	}
}

func (r *builtinMCPRegistry) HasTool(name string) bool {
	if r == nil {
		return false
	}
	_, ok := r.tools[name]
	return ok
}

func (r *builtinMCPRegistry) CallTool(ctx context.Context, name string, args map[string]any) string {
	if r == nil {
		return fmt.Sprintf("error: unknown tool %q", name)
	}
	entry, ok := r.tools[name]
	if !ok {
		return fmt.Sprintf("error: unknown tool %q", name)
	}
	if args == nil {
		args = map[string]any{}
	}
	timeout := 60 * time.Second
	if entry.client.spec.Timeout > 0 {
		timeout = time.Duration(entry.client.spec.Timeout) * time.Second
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	out, err := entry.client.callTool(callCtx, entry.toolName, args)
	if err != nil {
		return "error: " + err.Error()
	}
	return truncateToolOutput(out)
}

func connectBuiltinMCPClient(ctx context.Context, name string, spec builtinMCPServerSpec, cwd string) (*builtinMCPClient, error) {
	c := &builtinMCPClient{
		name: name,
		spec: spec,
	}
	if strings.TrimSpace(spec.URL) != "" {
		c.isHTTP = true
		c.httpCli = &http.Client{Timeout: 30 * time.Second}
	} else if strings.TrimSpace(spec.Command) != "" {
		cmd := exec.Command(spec.Command, spec.Args...)
		if strings.TrimSpace(cwd) != "" {
			cmd.Dir = cwd
		}
		if len(spec.Env) > 0 {
			env := os.Environ()
			for k, v := range spec.Env {
				env = append(env, k+"="+v)
			}
			cmd.Env = env
		}
		stdin, err := cmd.StdinPipe()
		if err != nil {
			return nil, err
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			stdin.Close()
			return nil, err
		}
		if err := cmd.Start(); err != nil {
			stdin.Close()
			return nil, err
		}
		c.cmd = cmd
		c.stdin = stdin
		c.stdout = bufio.NewReaderSize(stdout, 1024*1024)
	} else {
		return nil, fmt.Errorf("mcp server %q has neither url nor command", name)
	}

	initCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := c.initialize(initCtx); err != nil {
		c.close()
		return nil, err
	}
	return c, nil
}

func (c *builtinMCPClient) close() {
	if c.stdin != nil {
		_ = c.stdin.Close()
	}
	if c.cmd != nil && c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
		_ = c.cmd.Wait()
	}
}

type builtinMCPListedTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func (c *builtinMCPClient) initialize(ctx context.Context) error {
	_, err := c.rpc(ctx, "initialize", map[string]any{
		"protocolVersion": "2025-03-26",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "codeopc-builtin", "version": "1.0"},
	})
	if err != nil {
		return err
	}
	_ = c.notify(ctx, "notifications/initialized", map[string]any{})
	return nil
}

func (c *builtinMCPClient) listTools(ctx context.Context) ([]builtinMCPListedTool, error) {
	var all []builtinMCPListedTool
	cursor := ""
	for page := 0; page < 20; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := c.rpc(ctx, "tools/list", params)
		if err != nil {
			return nil, err
		}
		var res struct {
			Tools      []builtinMCPListedTool `json:"tools"`
			NextCursor string                 `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			return nil, err
		}
		all = append(all, res.Tools...)
		if res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}
	return all, nil
}

func (c *builtinMCPClient) callTool(ctx context.Context, toolName string, args map[string]any) (string, error) {
	raw, err := c.rpc(ctx, "tools/call", map[string]any{
		"name":      toolName,
		"arguments": args,
	})
	if err != nil {
		return "", err
	}
	var res struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		StructuredContent any  `json:"structuredContent"`
		IsError           bool `json:"isError"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return string(raw), nil
	}
	var parts []string
	for _, item := range res.Content {
		if item.Text != "" {
			parts = append(parts, item.Text)
		} else if item.Type != "" {
			b, _ := json.Marshal(item)
			parts = append(parts, string(b))
		}
	}
	if len(parts) == 0 && res.StructuredContent != nil {
		b, _ := json.Marshal(res.StructuredContent)
		parts = append(parts, string(b))
	}
	out := strings.Join(parts, "\n")
	if out == "" {
		out = string(raw)
	}
	if res.IsError {
		return "", fmt.Errorf("%s", out)
	}
	return out, nil
}

type builtinMCPJSONRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (c *builtinMCPClient) rpc(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	reqBody := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}
	if c.isHTTP {
		return c.httpRPC(ctx, reqBody, false)
	}
	return c.stdioRPC(ctx, reqBody, id)
}

func (c *builtinMCPClient) notify(ctx context.Context, method string, params any) error {
	reqBody := map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	}
	if c.isHTTP {
		_, err := c.httpRPC(ctx, reqBody, true)
		return err
	}
	c.stdioMu.Lock()
	defer c.stdioMu.Unlock()
	line, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	_, err = c.stdin.Write(append(line, '\n'))
	return err
}

func (c *builtinMCPClient) httpRPC(ctx context.Context, reqBody map[string]any, isNotify bool) (json.RawMessage, error) {
	rawReq, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.spec.URL, bytes.NewReader(rawReq))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if c.sessionID != "" {
		req.Header.Set("Mcp-Session-Id", c.sessionID)
	}
	for k, v := range c.spec.Headers {
		req.Header.Set(k, v)
	}

	resp, err := c.httpCli.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if sid := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id")); sid != "" {
		c.sessionID = sid
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("mcp HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if isNotify || len(bytes.TrimSpace(body)) == 0 {
		return nil, nil
	}

	jsonPayload := body
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		jsonPayload = extractLastSSEData(body)
	}
	var rpcResp builtinMCPJSONRPCResponse
	if err := json.Unmarshal(jsonPayload, &rpcResp); err != nil {
		return nil, fmt.Errorf("decode mcp response: %w", err)
	}
	if rpcResp.Error != nil {
		return nil, fmt.Errorf("mcp error %d: %s", rpcResp.Error.Code, rpcResp.Error.Message)
	}
	return rpcResp.Result, nil
}

func extractLastSSEData(body []byte) []byte {
	var last []byte
	scanner := bufio.NewScanner(bytes.NewReader(body))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "data:") {
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if data != "" && data != "[DONE]" {
				last = []byte(data)
			}
		}
	}
	if len(last) > 0 {
		return last
	}
	return body
}

func (c *builtinMCPClient) stdioRPC(ctx context.Context, reqBody map[string]any, expectedID int64) (json.RawMessage, error) {
	c.stdioMu.Lock()
	defer c.stdioMu.Unlock()

	line, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}
	if _, err := c.stdin.Write(append(line, '\n')); err != nil {
		return nil, err
	}

	type readResult struct {
		raw []byte
		err error
	}
	ch := make(chan readResult, 1)
	go func() {
		for {
			b, rerr := c.stdout.ReadBytes('\n')
			if rerr != nil {
				ch <- readResult{err: rerr}
				return
			}
			trimmed := bytes.TrimSpace(b)
			if len(trimmed) == 0 {
				continue
			}
			var probe builtinMCPJSONRPCResponse
			if json.Unmarshal(trimmed, &probe) != nil || probe.ID == nil {
				// Skip server-initiated notifications or non-JSON log lines.
				continue
			}
			if fmt.Sprintf("%v", probe.ID) != fmt.Sprintf("%d", expectedID) {
				continue
			}
			ch <- readResult{raw: trimmed}
			return
		}
	}()

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ch:
		if r.err != nil {
			return nil, r.err
		}
		var rpcResp builtinMCPJSONRPCResponse
		if err := json.Unmarshal(r.raw, &rpcResp); err != nil {
			return nil, err
		}
		if rpcResp.Error != nil {
			return nil, fmt.Errorf("mcp error %d: %s", rpcResp.Error.Code, rpcResp.Error.Message)
		}
		return rpcResp.Result, nil
	}
}
