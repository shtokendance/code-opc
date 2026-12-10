package execenv

import (
	"fmt"
	"strings"
	"testing"
)

func TestWriteEnterpriseMCPCapabilities_EmptyIsNoOp(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	writeEnterpriseMCPCapabilities(&b, TaskContextForEnv{})
	if b.Len() != 0 {
		t.Fatalf("expected empty output when no enterprise MCP services, got %q", b.String())
	}
}

func TestWriteEnterpriseMCPCapabilities_RendersAndCapsTools(t *testing.T) {
	t.Parallel()
	tools := make([]string, 0, 15)
	for i := 1; i <= 15; i++ {
		tools = append(tools, fmt.Sprintf("tool_%02d", i))
	}
	brief := buildMetaSkillContentSlim("builtin", TaskContextForEnv{
		ChatSessionID: "chat-1",
		EnterpriseMCPServices: []EnterpriseMCPServiceForEnv{
			{
				ServerName:  "enterprise-svc-wecom-1234",
				ServiceName: "企业微信消息",
				Description: "发送企业微信消息",
				ToolNames:   []string{"send_text", "send_markdown"},
			},
			{
				ServerName:  "enterprise-svc-feishu-5678",
				ServiceName: "飞书项目MCP",
				ToolNames:   tools,
			},
		},
	})

	for _, want := range []string{
		"## Enterprise MCP Capabilities",
		"**企业微信消息**: 发送企业微信消息 — tools: `send_text`, `send_markdown`",
		"**飞书项目MCP** — tools: `tool_01`",
		"(+3 more)",
	} {
		if !strings.Contains(brief, want) {
			t.Fatalf("brief missing %q\n---\n%s", want, brief)
		}
	}
	if strings.Contains(brief, "enterprise-svc-wecom-1234") {
		t.Fatalf("brief should not expose opaque server ID enterprise-svc-wecom-1234")
	}
	if strings.Contains(brief, "tool_13") {
		t.Fatalf("brief should cap tool list at 12 tools, found tool_13")
	}
}
