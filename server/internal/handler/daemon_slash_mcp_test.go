package handler

import (
	"testing"

	"github.com/multica-ai/multica/server/pkg/platformclient"
)

func TestExtractSlashMCPIDs(t *testing.T) {
	t.Parallel()

	ids := extractSlashMCPIDs(
		"请用 [/企业微信消息](slash://mcp/enterprise-svc-wecom) 和 [/WMS\\[出库\\]](slash://mcp/svc-wms) 帮我查一下",
		"ignored [/skill](slash://skill/skill-1)",
	)
	for _, want := range []string{"enterprise-svc-wecom", "svc-wecom", "svc-wms"} {
		if _, ok := ids[want]; !ok {
			t.Fatalf("missing extracted ID %q in %v", want, ids)
		}
	}
	if _, ok := ids["skill-1"]; ok {
		t.Fatalf("skill ID should not be extracted as MCP ID: %v", ids)
	}
}

func TestFilterEnterpriseServicesBySlashSelection(t *testing.T) {
	t.Parallel()

	all := []platformclient.EnterpriseMcpService{
		{ServiceID: "svc-wecom", Name: "企业微信消息"},
		{ServiceID: "svc-wms", Name: "wms出库服务"},
		{ServiceID: "svc-feishu", Name: "飞书项目MCP"},
	}

	// Empty selection keeps all services.
	if got := filterEnterpriseServicesBySlashSelection(all, nil); len(got) != 3 {
		t.Fatalf("empty selection returned %d services, want 3", len(got))
	}

	// Single selection hard-filters to that single service.
	gotOne := filterEnterpriseServicesBySlashSelection(all, extractSlashMCPIDs("[/企业微信消息](slash://mcp/enterprise-svc-wecom)"))
	if len(gotOne) != 1 || gotOne[0].ServiceID != "svc-wecom" {
		t.Fatalf("single selection = %+v, want only svc-wecom", gotOne)
	}

	// Multiple selections keep only matching services.
	gotTwo := filterEnterpriseServicesBySlashSelection(all, extractSlashMCPIDs("[/企微](slash://mcp/svc-wecom) [/WMS](slash://mcp/enterprise-svc-wms)"))
	if len(gotTwo) != 2 || gotTwo[0].ServiceID != "svc-wecom" || gotTwo[1].ServiceID != "svc-wms" {
		t.Fatalf("multi selection = %+v, want svc-wecom + svc-wms", gotTwo)
	}

	// Unknown / stale ID falls back safely to all services.
	gotUnknown := filterEnterpriseServicesBySlashSelection(all, extractSlashMCPIDs("[/旧服务](slash://mcp/enterprise-deleted)"))
	if len(gotUnknown) != 3 {
		t.Fatalf("unknown selection returned %d services, want fallback to 3", len(gotUnknown))
	}
}
