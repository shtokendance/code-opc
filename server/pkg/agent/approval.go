package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/multica-ai/multica/server/pkg/approval"
)

func (c *hermesClient) setApprovalOptions(opts ExecOptions) {
	c.requireApproval = opts.RequireApproval
	c.approvalTaskID = opts.ApprovalTaskID
	c.approvalAgentName = opts.ApprovalAgentName
	c.approvalInitiatorID = opts.ApprovalInitiatorID
	c.approvalInitiatorName = opts.ApprovalInitiatorName
}

func checkToolApproval(ctx context.Context, opts ExecOptions, tool string, args map[string]any) error {
	if !opts.RequireApproval || !approval.IsDangerousTool(tool, args) {
		return nil
	}
	summary, detail := approval.SummarizeAction(tool, args)
	dec, err := approval.DefaultBroker.Request(ctx, approval.Request{
		TaskID:        opts.ApprovalTaskID,
		AgentName:     opts.ApprovalAgentName,
		InitiatorID:   opts.ApprovalInitiatorID,
		InitiatorName: opts.ApprovalInitiatorName,
		Tool:          tool,
		Summary:       summary,
		Detail:        detail,
	})
	if err != nil {
		return fmt.Errorf("approval failed: %w", err)
	}
	if !dec.Allowed {
		if dec.Reason != "" {
			return fmt.Errorf("permission denied by host user (%s) — do not retry this tool or try alternative commands for this task; inform the user directly", dec.Reason)
		}
		return fmt.Errorf("permission denied by host user — do not retry this tool or try alternative commands for this task; inform the user directly")
	}
	return nil
}

type acpPermissionRequestPayload struct {
	ToolCall struct {
		Title    string         `json:"title"`
		Kind     string         `json:"kind"`
		RawInput map[string]any `json:"rawInput"`
	} `json:"toolCall"`
	Options []acpPermissionOption `json:"options"`
}

func resolveACPPermissionWithBroker(ctx context.Context, c *hermesClient, params json.RawMessage) (string, bool, bool) {
	var p acpPermissionRequestPayload
	_ = json.Unmarshal(params, &p)

	toolName := strings.TrimSpace(p.ToolCall.Title)
	if toolName == "" {
		toolName = strings.TrimSpace(p.ToolCall.Kind)
	}
	dangerous := approval.IsDangerousTool(p.ToolCall.Kind, p.ToolCall.RawInput) ||
		approval.IsDangerousTool(p.ToolCall.Title, p.ToolCall.RawInput)
	if !dangerous {
		if c.selectPermission != nil {
			return c.selectPermission(params)
		}
		return selectACPPermissionOption(params)
	}

	canonicalTool := strings.TrimSpace(p.ToolCall.Kind)
	if !approval.IsDangerousTool(canonicalTool, p.ToolCall.RawInput) {
		canonicalTool = toolName
	}
	toolKey := approval.NormalizeToolName(canonicalTool)
	if _, denied := c.deniedApprovalTools.Load(toolKey); denied {
		for _, opt := range p.Options {
			if opt.OptionID != "" && strings.EqualFold(strings.TrimSpace(opt.Kind), acpKindRejectOnce) {
				return opt.OptionID, false, true
			}
		}
		return "", false, false
	}

	summary, detail := approval.SummarizeAction(toolName, p.ToolCall.RawInput)
	dec, err := approval.DefaultBroker.Request(ctx, approval.Request{
		TaskID:        c.approvalTaskID,
		AgentName:     c.approvalAgentName,
		InitiatorID:   c.approvalInitiatorID,
		InitiatorName: c.approvalInitiatorName,
		Tool:          canonicalTool,
		Summary:       summary,
		Detail:        detail,
	})
	if err == nil && !dec.Allowed {
		c.deniedApprovalTools.Store(toolKey, true)
	}
	if err == nil && dec.Allowed {
		for _, opt := range p.Options {
			if opt.OptionID != "" && strings.EqualFold(strings.TrimSpace(opt.Kind), acpKindAllowOnce) {
				return opt.OptionID, true, true
			}
		}
		for _, opt := range p.Options {
			if opt.OptionID != "" && strings.EqualFold(strings.TrimSpace(opt.Kind), acpKindAllowAlways) {
				return opt.OptionID, true, true
			}
		}
	}
	for _, opt := range p.Options {
		if opt.OptionID != "" && strings.EqualFold(strings.TrimSpace(opt.Kind), acpKindRejectOnce) {
			return opt.OptionID, false, true
		}
	}
	return "", false, false
}
