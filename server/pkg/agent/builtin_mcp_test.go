package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestBuiltinBackend_HTTPMCPTools(t *testing.T) {
	var calledTools []string
	mcpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mcp-secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req struct {
			ID     any            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Mcp-Session-Id", "sess-1")
		switch req.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": "2025-03-26",
					"capabilities":    map[string]any{"tools": map[string]any{}},
					"serverInfo":      map[string]any{"name": "invoice-mcp", "version": "1.0"},
				},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{
							"name":        "list_unoffset_invoice_applications",
							"description": "Query unoffset pre-invoice applications",
							"inputSchema": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"page": map[string]any{"type": "integer"},
								},
							},
						},
					},
				},
			})
		case "tools/call":
			name, _ := req.Params["name"].(string)
			calledTools = append(calledTools, name)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"content": []map[string]any{
						{"type": "text", "text": `{"total":1,"items":[{"id":"INV-100"}]}`},
					},
				},
			})
		default:
			http.Error(w, "unknown method", http.StatusBadRequest)
		}
	}))
	defer mcpSrv.Close()

	var llmTurn atomic.Int32
	var sawMCPToolInDefs bool
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
			Messages []map[string]any `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for _, tool := range body.Tools {
			if tool.Function.Name == "list_unoffset_invoice_applications" {
				sawMCPToolInDefs = true
			}
		}

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		turn := llmTurn.Add(1)
		if turn == 1 {
			chunk1 := `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_mcp_1","type":"function","function":{"name":"list_unoffset_invoice_applications","arguments":"{\"page\":1}"}}]}}]}`
			fmt.Fprintf(w, "data: %s\n\n", chunk1)
			fmt.Fprintf(w, "data: [DONE]\n\n")
		} else {
			var toolOutput string
			for _, m := range body.Messages {
				if m["role"] == "tool" {
					toolOutput, _ = m["content"].(string)
				}
			}
			if !strings.Contains(toolOutput, "INV-100") {
				t.Fatalf("expected MCP tool output in second LLM request, got %q", toolOutput)
			}
			chunk2 := `{"choices":[{"delta":{"content":"Found INV-100."}}]}`
			fmt.Fprintf(w, "data: %s\n\n", chunk2)
			fmt.Fprintf(w, "data: [DONE]\n\n")
		}
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer llmSrv.Close()

	backend, err := ResolveBackend("builtin", Config{
		Env: map[string]string{
			"CODEOPC_BUILTIN_LLM_BASE_URL": llmSrv.URL,
			"CODEOPC_BUILTIN_LLM_API_KEY":  "k-test",
			"CODEOPC_BUILTIN_LLM_MODEL":    "gpt-4o",
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	mcpCfg := fmt.Sprintf(`{"mcpServers":{"finance":{"type":"http","url":%q,"headers":{"Authorization":"Bearer mcp-secret"}}}}`, mcpSrv.URL)
	sess, err := backend.Execute(context.Background(), "Query unoffset invoices", ExecOptions{
		Cwd:       t.TempDir(),
		McpConfig: json.RawMessage(mcpCfg),
	})
	if err != nil {
		t.Fatal(err)
	}
	for range sess.Messages {
	}
	res := <-sess.Result
	if res.Status != "completed" {
		t.Fatalf("expected completed, got %s (err=%s)", res.Status, res.Error)
	}
	if !sawMCPToolInDefs {
		t.Fatal("expected list_unoffset_invoice_applications to be registered in LLM tools")
	}
	if len(calledTools) != 1 || calledTools[0] != "list_unoffset_invoice_applications" {
		t.Fatalf("unexpected MCP calls: %v", calledTools)
	}
	if res.Output != "Found INV-100." {
		t.Fatalf("unexpected output: %q", res.Output)
	}
}
