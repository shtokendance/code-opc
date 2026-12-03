package multicacli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/cli"
)

func TestMCPStdioServer_ToolsListAndCall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/projects" && r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"projects": []map[string]any{{"id": "p-1", "title": "Demo Project"}},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	client := cli.NewAPIClient(srv.URL, "ws-1", "tok-1")
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_projects","arguments":{}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := serveMCPStdio(context.Background(), strings.NewReader(input), &out, client, "ws-1"); err != nil {
		t.Fatalf("serveMCPStdio failed: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 JSON-RPC responses, got %d:\n%s", len(lines), out.String())
	}
	if !strings.Contains(lines[1], `"project_resource_add"`) {
		t.Fatalf("tools/list missing project_resource_add: %s", lines[1])
	}
	if !strings.Contains(lines[2], "Demo Project") {
		t.Fatalf("tools/call list_projects missing Demo Project: %s", lines[2])
	}
}

func TestMCPStdioServer_SquadActivity(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/issues/ENG-42" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "11111111-1111-1111-1111-111111111111", "identifier": "ENG-42"})
		case r.URL.Path == "/api/issues/11111111-1111-1111-1111-111111111111/squad-evaluated" && r.Method == http.MethodPost:
			if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "recorded"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := cli.NewAPIClient(srv.URL, "ws-1", "tok-1")
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"squad_activity","arguments":{"issue_id":"ENG-42","outcome":"no_action","reason":"already handled"}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := serveMCPStdio(context.Background(), strings.NewReader(input), &out, client, "ws-1"); err != nil {
		t.Fatalf("serveMCPStdio failed: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 JSON-RPC responses, got %d:\n%s", len(lines), out.String())
	}
	if !strings.Contains(lines[1], `"squad_activity"`) {
		t.Fatalf("tools/list missing squad_activity: %s", lines[1])
	}
	if !strings.Contains(lines[2], "recorded") {
		t.Fatalf("tools/call squad_activity unexpected response: %s", lines[2])
	}
	if gotBody["outcome"] != "no_action" || gotBody["reason"] != "already handled" {
		t.Fatalf("unexpected POST body: %v", gotBody)
	}
}
