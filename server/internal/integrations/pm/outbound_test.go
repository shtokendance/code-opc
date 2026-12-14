package pm

import (
	"testing"
	"time"
)

type structCommentForTest struct {
	ID           string  `json:"id"`
	IssueID      string  `json:"issue_id"`
	Content      string  `json:"content"`
	AuthorType   string  `json:"author_type"`
	AuthorID     string  `json:"author_id"`
	SourceTaskID *string `json:"source_task_id"`
}

func TestDecodeCommentEventPayload_StructAndMap(t *testing.T) {
	taskID := "task-123"
	structPayload := map[string]any{
		"comment": structCommentForTest{
			ID:           "c-1",
			IssueID:      "i-1",
			Content:      "from handler",
			AuthorType:   "member",
			AuthorID:     "u-1",
			SourceTaskID: &taskID,
		},
	}
	gotStruct := decodeCommentEventPayload(structPayload)
	if gotStruct.CommentID != "c-1" || gotStruct.IssueID != "i-1" || gotStruct.Content != "from handler" ||
		gotStruct.AuthorType != "member" || gotStruct.AuthorID != "u-1" || gotStruct.SourceTaskID != "task-123" {
		t.Fatalf("unexpected struct decode: %+v", gotStruct)
	}

	mapPayload := map[string]any{
		"comment": map[string]any{
			"id":             "c-2",
			"issue_id":       "i-2",
			"content":        "from agent",
			"author_type":    "agent",
			"author_id":      "a-2",
			"source_task_id": "task-456",
		},
	}
	gotMap := decodeCommentEventPayload(mapPayload)
	if gotMap.CommentID != "c-2" || gotMap.IssueID != "i-2" || gotMap.Content != "from agent" ||
		gotMap.AuthorType != "agent" || gotMap.AuthorID != "a-2" || gotMap.SourceTaskID != "task-456" {
		t.Fatalf("unexpected map decode: %+v", gotMap)
	}
}

func TestDeriveOutboundTargetState_ExplicitAndReverseFallback(t *testing.T) {
	tm := TypeStatusMapping{
		Inbound: map[string]string{
			"open":     "todo",
			"fixing":   "in_progress",
			"resolved": "done",
		},
		Outbound: map[string]string{
			"in_review": "fixing",
			"cancelled": "__none__",
		},
	}
	if got := resolveOutboundTargetState(tm, "in_review"); got != "fixing" {
		t.Fatalf("explicit outbound = %q, want fixing", got)
	}
	if got := resolveOutboundTargetState(tm, "cancelled"); got != "" {
		t.Fatalf("__none__ override should disable outbound write, got %q", got)
	}
	if got := resolveOutboundTargetState(tm, "done"); got != "resolved" {
		t.Fatalf("reverse fallback = %q, want resolved", got)
	}
}

func TestResolveOutboundIssueType_DefectStorySubtaskRouting(t *testing.T) {
	wsSync := &activeWorkspaceSync{
		WorkItemTypes: []string{"story", "issue", "sub_task"},
	}

	if mode, wt := resolveOutboundIssueType(wsSync, []string{"缺陷"}, true); mode != "work_item" || wt != "issue" {
		t.Fatalf("defect label got mode=%q wt=%q", mode, wt)
	}
	if mode, wt := resolveOutboundIssueType(wsSync, []string{"需求"}, false); mode != "work_item" || wt != "story" {
		t.Fatalf("story label got mode=%q wt=%q", mode, wt)
	}
	if mode, _ := resolveOutboundIssueType(wsSync, nil, true); mode != "workflow_subtask" {
		t.Fatalf("parent story child got mode=%q, want workflow_subtask", mode)
	}
	if mode, wt := resolveOutboundIssueType(wsSync, nil, false); mode != "work_item" || wt != "issue" {
		t.Fatalf("standalone default got mode=%q wt=%q", mode, wt)
	}
	if mode, wt := resolveOutboundIssueType(wsSync, []string{"任务"}, true); mode != "subtask_or_work_item" || wt != "sub_task" {
		t.Fatalf("任务 with parent story got mode=%q wt=%q, want subtask_or_work_item/sub_task", mode, wt)
	}
	if mode, wt := resolveOutboundIssueType(wsSync, []string{"任务"}, false); mode != "work_item" || wt != "sub_task" {
		t.Fatalf("任务 standalone with sub_task in WorkItemTypes got mode=%q wt=%q", mode, wt)
	}
	taskOnlySync := &activeWorkspaceSync{
		WorkItemTypes: []string{"story", "issue", "task"},
	}
	if mode, wt := resolveOutboundIssueType(taskOnlySync, []string{"task"}, false); mode != "work_item" || wt != "task" {
		t.Fatalf("direct WorkItemTypes match got mode=%q wt=%q, want work_item/task", mode, wt)
	}
	if mode, wt := resolveOutboundIssueType(taskOnlySync, []string{"任务"}, false); mode != "work_item" || wt != "issue" {
		t.Fatalf("任务 without sub_task configured should fall back to default issue, got mode=%q wt=%q", mode, wt)
	}

	// Custom Feishu type key resolved through work_item_type.option.<type_key> even when type is renamed locally/remotely.
	customSync := &activeWorkspaceSync{
		WorkItemTypes: []string{"story", "issue", "66a8custom"},
		FieldMapping: map[string]string{
			fieldMapWorkItemTypePropertyID:                  "prop-1",
			fieldMapWorkItemTypeOptionPrefix + "story":      "opt-story",
			fieldMapWorkItemTypeOptionPrefix + "66a8custom": "opt-custom",
		},
	}
	if mappedKey := workItemTypeKeyForOptionID(customSync.FieldMapping, "opt-custom"); mappedKey != "66a8custom" {
		t.Fatalf("mappedKey = %q, want 66a8custom", mappedKey)
	} else if mode, wt := resolveOutboundIssueType(customSync, []string{mappedKey, "技术需求"}, false); mode != "work_item" || wt != "66a8custom" {
		t.Fatalf("custom mapped option got mode=%q wt=%q, want work_item/66a8custom", mode, wt)
	}
	if mappedKey := workItemTypeKeyForOptionID(customSync.FieldMapping, "opt-story"); mappedKey != "story" {
		t.Fatalf("mappedKey = %q, want story", mappedKey)
	} else if mode, wt := resolveOutboundIssueType(customSync, []string{mappedKey, "产品需求"}, false); mode != "work_item" || wt != "story" {
		t.Fatalf("renamed story mapped option got mode=%q wt=%q, want work_item/story", mode, wt)
	}
}

func TestSyncOptionsDefaults(t *testing.T) {
	opts := SyncOptionsConfig{}
	if opts.ShouldSyncComments() {
		t.Fatal("zero SyncComments should be false until enabled")
	}
	if !opts.ShouldSyncAgentRuns() || !opts.ShouldSyncCreateRemote() || !opts.ShouldSyncDeleteRemote() {
		t.Fatal("nil pointer bidirectional toggles must default to true for backward compatibility")
	}
	disabled := false
	opts.SyncAgentRuns = &disabled
	opts.SyncCreateRemote = &disabled
	opts.SyncDeleteRemote = &disabled
	if opts.ShouldSyncAgentRuns() || opts.ShouldSyncCreateRemote() || opts.ShouldSyncDeleteRemote() {
		t.Fatal("explicit false pointers must be respected")
	}
}

func TestEchoWindowSkipPredicate(t *testing.T) {
	now := time.Now().UTC()
	if !shouldSkipEchoDelta("local", &now, now.Add(2*time.Second)) {
		t.Fatal("expected delta within 5s of local push to be treated as echo")
	}
	if shouldSkipEchoDelta("local", &now, now.Add(10*time.Second)) {
		t.Fatal("delta after echo window should not be skipped")
	}
	if shouldSkipEchoDelta("remote", &now, now.Add(1*time.Second)) {
		t.Fatal("remote-origin links should not be skipped")
	}
}

func TestShouldUpdateRemoteOwners_PreservesOnAgentOrUnbound(t *testing.T) {
	if !shouldUpdateRemoteOwners(true, []string{"user_123"}) {
		t.Fatal("expected bound member to update remote owners")
	}
	if !shouldUpdateRemoteOwners(false, nil) {
		t.Fatal("expected explicit unassignment to clear remote owners")
	}
	if shouldUpdateRemoteOwners(true, nil) {
		t.Fatal("expected AI agent or unbound member not to wipe remote owners")
	}
}

func TestExtractParentStoryID_SupportsLinkedWorkItem(t *testing.T) {
	if got := extractParentStoryID(CanonicalWorkItemDelta{
		RemoteFields: map[string]any{"linked_work_item": float64(7167217400)},
	}); got != "7167217400" {
		t.Fatalf("float64 linked_work_item got %q, want 7167217400", got)
	}
	if got := extractParentStoryID(CanonicalWorkItemDelta{
		RemoteFields: map[string]any{"linked_work_item": int64(7184053484)},
	}); got != "7184053484" {
		t.Fatalf("int64 linked_work_item got %q, want 7184053484", got)
	}
	if got := extractParentStoryID(CanonicalWorkItemDelta{
		RemoteFields: map[string]any{"linked_work_item": "7199041043"},
	}); got != "7199041043" {
		t.Fatalf("string linked_work_item got %q, want 7199041043", got)
	}
	if got := extractParentStoryID(CanonicalWorkItemDelta{
		RemoteFields: map[string]any{"_field_linked_story": float64(7074978276), "linked_work_item": float64(999999)},
	}); got != "7074978276" {
		t.Fatalf("_field_linked_story should take precedence, got %q", got)
	}
}
