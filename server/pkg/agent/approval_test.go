package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/approval"
)

func TestCheckToolApproval(t *testing.T) {
	origPrompter := approval.DefaultBroker.HasPrompter()
	_ = origPrompter
	t.Cleanup(func() {
		approval.DefaultBroker.SetPrompter(nil)
		approval.DefaultBroker.ClearTask("task-approval-test")
	})

	opts := ExecOptions{
		RequireApproval:       true,
		ApprovalTaskID:        "task-approval-test",
		ApprovalAgentName:     "TestAgent",
		ApprovalInitiatorID:   "user-guest",
		ApprovalInitiatorName: "Guest",
	}

	// Safe read-only tool should pass without prompting even with no prompter.
	if err := checkToolApproval(context.Background(), opts, "read_file", map[string]any{"path": "a.txt"}); err != nil {
		t.Fatalf("read_file should not require approval: %v", err)
	}

	// Dangerous tool denied when prompter rejects.
	approval.DefaultBroker.SetPrompter(approval.PrompterFunc(func(_ context.Context, req approval.Request) (approval.Decision, error) {
		if req.InitiatorName != "Guest" || req.Tool != "bash" {
			t.Fatalf("unexpected request: %+v", req)
		}
		return approval.Decision{Allowed: false, Reason: "not allowed"}, nil
	}))
	err := checkToolApproval(context.Background(), opts, "bash", map[string]any{"command": "rm -rf /tmp/x"})
	if err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("expected permission denied, got: %v", err)
	}

	// Allowed when prompter approves.
	approval.DefaultBroker.SetPrompter(approval.PrompterFunc(func(_ context.Context, _ approval.Request) (approval.Decision, error) {
		return approval.Decision{Allowed: true}, nil
	}))
	if err := checkToolApproval(context.Background(), opts, "bash", map[string]any{"command": "ls"}); err != nil {
		t.Fatalf("expected approved bash to succeed: %v", err)
	}
}
