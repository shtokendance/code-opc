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

func TestInjectUserTokenIntoMcpConfig_AfterMergingRemoteMCP(t *testing.T) {
	agentCfg := json.RawMessage(`{
		"mcpServers": {
			"agent-http": {
				"type": "http",
				"url": "https://agent.example.com/mcp"
			},
			"agent-explicit": {
				"type": "http",
				"url": "https://explicit.example.com/mcp",
				"headers": {
					"Authorization": "Bearer explicit-secret"
				}
			}
		}
	}`)
	remoteCfg := json.RawMessage(`{
		"mcpServers": {
			"remote-bridge": {
				"type": "http",
				"url": "http://127.0.0.1:43210/token"
			},
			"knowledge-mcp": {
				"type": "http",
				"url": "http://127.0.0.1:43211/knowledge"
			},
			"codeopc": {
				"command": "/usr/local/bin/codeopc",
				"args": ["mcp"]
			}
		}
	}`)

	merged, err := mergeTaskRemoteMCPConfig(agentCfg, remoteCfg)
	if err != nil {
		t.Fatalf("mergeTaskRemoteMCPConfig: %v", err)
	}
	gotRaw := injectUserTokenIntoMcpConfig(merged, "local-jwt-xyz")

	var got struct {
		MCPServers map[string]struct {
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(gotRaw, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	for _, name := range []string{"agent-http", "remote-bridge", "knowledge-mcp"} {
		if got.MCPServers[name].Headers["Authorization"] != "Bearer local-jwt-xyz" {
			t.Fatalf("%s Authorization = %q, want Bearer local-jwt-xyz", name, got.MCPServers[name].Headers["Authorization"])
		}
	}
	if got.MCPServers["agent-explicit"].Headers["Authorization"] != "Bearer explicit-secret" {
		t.Fatalf("agent-explicit Authorization = %q, want Bearer explicit-secret", got.MCPServers["agent-explicit"].Headers["Authorization"])
	}
	if len(got.MCPServers["codeopc"].Headers) != 0 {
		t.Fatalf("stdio codeopc should not receive headers: %+v", got.MCPServers["codeopc"].Headers)
	}
}
