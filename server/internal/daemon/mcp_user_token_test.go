package daemon

import (
	"encoding/json"
	"testing"
)

func TestInjectUserTokenIntoMcpConfig(t *testing.T) {
	input := json.RawMessage(`{
		"mcpServers": {
			"unla": {
				"type": "http",
				"url": "https://opc-mcp-admin.benlai.com/mcp-gateway/demo",
				"headers": {
					"X-Custom": "1"
				}
			},
			"explicit": {
				"type": "http",
				"url": "https://other.example.com/mcp",
				"headers": {
					"authorization": "Bearer custom-key"
				}
			},
			"local": {
				"command": "npx",
				"args": ["-y", "mcp-server"]
			}
		}
	}`)

	gotRaw := injectUserTokenIntoMcpConfig(input, "  tok-user-123  ")
	var got struct {
		MCPServers map[string]struct {
			URL     string            `json:"url"`
			Command string            `json:"command"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(gotRaw, &got); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}

	if got.MCPServers["unla"].Headers["Authorization"] != "Bearer tok-user-123" {
		t.Fatalf("unla Authorization = %q, want %q", got.MCPServers["unla"].Headers["Authorization"], "Bearer tok-user-123")
	}
	if got.MCPServers["unla"].Headers["X-Custom"] != "1" {
		t.Fatalf("unla X-Custom = %q, want 1", got.MCPServers["unla"].Headers["X-Custom"])
	}
	if got.MCPServers["explicit"].Headers["authorization"] != "Bearer custom-key" {
		t.Fatalf("explicit authorization was overwritten: %+v", got.MCPServers["explicit"].Headers)
	}
	if _, ok := got.MCPServers["explicit"].Headers["Authorization"]; ok {
		t.Fatalf("explicit should not gain duplicate Authorization header: %+v", got.MCPServers["explicit"].Headers)
	}
	if len(got.MCPServers["local"].Headers) != 0 {
		t.Fatalf("stdio server should not receive headers: %+v", got.MCPServers["local"].Headers)
	}

	if unchanged := injectUserTokenIntoMcpConfig(input, ""); string(unchanged) != string(input) {
		t.Fatalf("empty token should leave config unchanged")
	}
}
