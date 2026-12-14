package pm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/redact"
)

type activeWorkspaceSync struct {
	SyncID             string
	ConnectionID       string
	Provider           string
	ExternalProjectKey string
	SyncDirection      string
	WorkItemTypes      []string
	WorkflowModeByType map[string]string
	StatusMapping      map[string]TypeStatusMapping
	OwnerRoleMapping   map[string]OwnerRoleRule
	SyncOptions        SyncOptionsConfig
	FieldMapping       map[string]string
}

type outboundIssuePayload struct {
	ID           string  `json:"id"`
	Title        string  `json:"title"`
	Description  *string `json:"description"`
	Status       string  `json:"status"`
	Priority     string  `json:"priority"`
	AssigneeType *string `json:"assignee_type"`
	AssigneeID   *string `json:"assignee_id"`
	StartDate    *string `json:"start_date"`
	DueDate      *string `json:"due_date"`
	ProjectID    *string `json:"project_id"`
	ParentID     *string `json:"parent_issue_id"`
}

type decodedCommentEvent struct {
	CommentID    string
	IssueID      string
	Content      string
	AuthorType   string
	AuthorID     string
	SourceTaskID string
	DeletedAt    *string
}

func decodePayloadIssue(payload map[string]any) (outboundIssuePayload, string) {
	raw, ok := payload["issue"]
	if !ok || raw == nil {
		id, _ := payload["issue_id"].(string)
		return outboundIssuePayload{ID: id}, id
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return outboundIssuePayload{}, ""
	}
	var out outboundIssuePayload
	_ = json.Unmarshal(b, &out)
	return out, out.ID
}

func decodeCommentEventPayload(payload map[string]any) decodedCommentEvent {
	var res decodedCommentEvent
	if payload == nil {
		return res
	}
	if raw, ok := payload["comment"]; ok && raw != nil {
		if b, err := json.Marshal(raw); err == nil {
			var c struct {
				ID           string  `json:"id"`
				IssueID      string  `json:"issue_id"`
				Content      string  `json:"content"`
				AuthorType   string  `json:"author_type"`
				AuthorID     string  `json:"author_id"`
				SourceTaskID *string `json:"source_task_id"`
				DeletedAt    *string `json:"deleted_at"`
			}
			if json.Unmarshal(b, &c) == nil {
				res.CommentID = c.ID
				res.IssueID = c.IssueID
				res.Content = c.Content
				res.AuthorType = c.AuthorType
				res.AuthorID = c.AuthorID
				if c.SourceTaskID != nil {
					res.SourceTaskID = *c.SourceTaskID
				}
				res.DeletedAt = c.DeletedAt
			}
		}
	}
	if res.CommentID == "" {
		res.CommentID, _ = payload["comment_id"].(string)
	}
	if res.IssueID == "" {
		res.IssueID, _ = payload["issue_id"].(string)
	}
	if res.Content == "" {
		res.Content, _ = payload["content"].(string)
	}
	if res.AuthorType == "" {
		res.AuthorType, _ = payload["author_type"].(string)
	}
	if res.AuthorID == "" {
		res.AuthorID, _ = payload["author_id"].(string)
	}
	return res
}

func flagTrue(payload map[string]any, key string) bool {
	v, _ := payload[key].(bool)
	return v
}

func strFromMap(payload map[string]any, key string) string {
	s, _ := payload[key].(string)
	return s
}

func deriveOutboundMapFromInbound(inbound map[string]string) map[string]string {
	if len(inbound) == 0 {
		return map[string]string{}
	}
	keys := make([]string, 0, len(inbound))
	for k := range inbound {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make(map[string]string)
	for _, remoteKey := range keys {
		localVal := inbound[remoteKey]
		if localVal == "" || strings.HasPrefix(localVal, CreateStatusPrefix) {
			continue
		}
		if _, exists := out[localVal]; !exists {
			out[localVal] = remoteKey
		}
	}
	return out
}

func resolveOutboundTargetState(tm TypeStatusMapping, localStatus string) string {
	if localStatus == "" {
		return ""
	}
	if tm.Outbound != nil {
		if explicit, ok := tm.Outbound[localStatus]; ok {
			if explicit == "__none__" {
				return ""
			}
			if explicit != "" {
				return explicit
			}
		}
	}
	keys := make([]string, 0, len(tm.Inbound))
	for k := range tm.Inbound {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, remoteKey := range keys {
		if tm.Inbound[remoteKey] == localStatus {
			return remoteKey
		}
	}
	return ""
}

func shouldSkipEchoDelta(origin string, pushedAt *time.Time, remoteUpdatedAt time.Time) bool {
	if origin != "local" || pushedAt == nil || remoteUpdatedAt.IsZero() {
		return false
	}
	return remoteUpdatedAt.Before(pushedAt.Add(5 * time.Second))
}

func shouldUpdateRemoteOwners(hasLocalOwner bool, resolvedOwnerKeys []string) bool {
	return len(resolvedOwnerKeys) > 0 || !hasLocalOwner
}

func hasSliceValue(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

func findSliceValueFold(items []string, target string) (string, bool) {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return "", false
	}
	for _, item := range items {
		if strings.EqualFold(strings.TrimSpace(item), trimmed) {
			return item, true
		}
	}
	return "", false
}

// resolveOutboundIssueType classifies a local CodeOPC issue into either a workflow subtask
// (created under a parent story's active DAG node) or a standalone Feishu work item type.
func resolveOutboundIssueType(wsSync *activeWorkspaceSync, labels []string, hasParentStory bool) (mode string, workItemType string) {
	for _, raw := range labels {
		l := strings.ToLower(strings.TrimSpace(raw))
		switch l {
		case "缺陷", "bug", "defect", "issue":
			if hasSliceValue(wsSync.WorkItemTypes, "issue") {
				return "work_item", "issue"
			}
		case "需求", "story", "requirement":
			if hasSliceValue(wsSync.WorkItemTypes, "story") {
				return "work_item", "story"
			}
		case "任务", "task", "sub_task", "subtask":
			if hasParentStory {
				return "subtask_or_work_item", "sub_task"
			}
			if hasSliceValue(wsSync.WorkItemTypes, "sub_task") {
				return "work_item", "sub_task"
			}
		}
		if wt, ok := findSliceValueFold(wsSync.WorkItemTypes, l); ok {
			return "work_item", wt
		}
	}
	if hasParentStory {
		return "workflow_subtask", "sub_task"
	}
	if hasSliceValue(wsSync.WorkItemTypes, "issue") {
		return "work_item", "issue"
	}
	if hasSliceValue(wsSync.WorkItemTypes, "sub_task") {
		return "work_item", "sub_task"
	}
	for _, wt := range wsSync.WorkItemTypes {
		if wt != "" && wt != "story" && wt != "sprint" {
			return "work_item", wt
		}
	}
	if hasSliceValue(wsSync.WorkItemTypes, "story") {
		return "work_item", "story"
	}
	return "work_item", "issue"
}

func (s *Service) loadWorkspaceBidirectionalSync(ctx context.Context, wsID string) (*activeWorkspaceSync, error) {
	if s.pool == nil || wsID == "" {
		return nil, pgx.ErrNoRows
	}
	var out activeWorkspaceSync
	var typesRaw, wfRaw, stRaw, ownerRaw, optsRaw, fdRaw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT ps.id::text, ps.connection_id::text, c.provider, ps.external_project_key, ps.sync_direction,
		       COALESCE(ps.work_item_types, '[]'::jsonb), COALESCE(ps.workflow_mode_by_type, '{}'::jsonb),
		       COALESCE(ps.status_mapping, '{}'::jsonb), COALESCE(ps.owner_role_mapping, '{}'::jsonb),
		       COALESCE(ps.sync_options, '{}'::jsonb), COALESCE(ps.field_mapping, '{}'::jsonb)
		FROM pm_project_sync ps
		JOIN pm_connection c ON c.id = ps.connection_id
		WHERE ps.target_workspace_id = $1::uuid AND ps.sync_enabled = TRUE AND ps.sync_direction = 'bidirectional'
		ORDER BY ps.created_at ASC
		LIMIT 1
	`, wsID).Scan(&out.SyncID, &out.ConnectionID, &out.Provider, &out.ExternalProjectKey, &out.SyncDirection,
		&typesRaw, &wfRaw, &stRaw, &ownerRaw, &optsRaw, &fdRaw)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(typesRaw, &out.WorkItemTypes)
	_ = json.Unmarshal(wfRaw, &out.WorkflowModeByType)
	_ = json.Unmarshal(stRaw, &out.StatusMapping)
	_ = json.Unmarshal(ownerRaw, &out.OwnerRoleMapping)
	_ = json.Unmarshal(optsRaw, &out.SyncOptions)
	_ = json.Unmarshal(fdRaw, &out.FieldMapping)
	if out.WorkflowModeByType == nil {
		out.WorkflowModeByType = map[string]string{}
	}
	if out.StatusMapping == nil {
		out.StatusMapping = map[string]TypeStatusMapping{}
	}
	if out.OwnerRoleMapping == nil {
		out.OwnerRoleMapping = map[string]OwnerRoleRule{}
	}
	if out.FieldMapping == nil {
		out.FieldMapping = map[string]string{}
	}
	return &out, nil
}

// resolveOutboundActor strictly resolves the accountable CodeOPC human user and their bound external user_key.
// Never falls back to virtual users, sync creators, or unrelated workspace members.
func (s *Service) resolveOutboundActor(ctx context.Context, providerID, actorType, actorID, issueID, sourceTaskID string) (userID string, extUserKey string, agentName string) {
	if actorType == "member" && actorID != "" {
		return actorID, s.lookupUserExternalID(ctx, actorID, providerID), ""
	}
	var originatorID, initiatorID, taskAgentID string
	if sourceTaskID != "" {
		_ = s.pool.QueryRow(ctx, `
			SELECT COALESCE(originator_user_id::text, ''), COALESCE(initiator_user_id::text, ''), COALESCE(agent_id::text, '')
			FROM agent_task_queue WHERE id = $1::uuid
		`, sourceTaskID).Scan(&originatorID, &initiatorID, &taskAgentID)
	}
	agentID := actorID
	if actorType != "agent" && taskAgentID != "" {
		agentID = taskAgentID
	}
	var ownerID string
	if agentID != "" {
		_ = s.pool.QueryRow(ctx, `
			SELECT COALESCE(name, ''), COALESCE(owner_id::text, '') FROM agent WHERE id = $1::uuid
		`, agentID).Scan(&agentName, &ownerID)
		if originatorID == "" && initiatorID == "" && issueID != "" {
			_ = s.pool.QueryRow(ctx, `
				SELECT COALESCE(originator_user_id::text, ''), COALESCE(initiator_user_id::text, '')
				FROM agent_task_queue
				WHERE agent_id = $1::uuid AND issue_id = $2::uuid
				ORDER BY created_at DESC LIMIT 1
			`, agentID, issueID).Scan(&originatorID, &initiatorID)
		}
	}
	for _, cand := range []string{originatorID, initiatorID, ownerID} {
		if cand == "" {
			continue
		}
		return cand, s.lookupUserExternalID(ctx, cand, providerID), agentName
	}
	return "", "", agentName
}

func (s *Service) recordSyncLog(ctx context.Context, wsID, syncID, eventType, entityType, entityID, extID, actorUserID, status, msg string, started time.Time) {
	s.recordSyncLogWithDirection(ctx, "outbound", wsID, syncID, eventType, entityType, entityID, extID, actorUserID, status, msg, started)
}

func (s *Service) recordInboundSyncLog(ctx context.Context, wsID, syncID, eventType, entityType, entityID, extID, actorUserID, status, msg string, started time.Time) {
	s.recordSyncLogWithDirection(ctx, "inbound", wsID, syncID, eventType, entityType, entityID, extID, actorUserID, status, msg, started)
}

func (s *Service) recordSyncLogWithDirection(ctx context.Context, direction, wsID, syncID, eventType, entityType, entityID, extID, actorUserID, status, msg string, started time.Time) {
	if s.pool == nil || wsID == "" {
		return
	}
	if direction == "" {
		direction = "outbound"
	}
	dur := int(time.Since(started).Milliseconds())
	_, _ = s.pool.Exec(ctx, `
		INSERT INTO pm_sync_log (id, workspace_id, project_sync_id, direction, event_type, entity_type, entity_id, external_id, actor_user_id, status, message, duration_ms, created_at)
		VALUES ($1, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9::uuid, $10, $11, $12, NOW())
	`, dbid.NewV7(), wsID, nullIfEmpty(syncID), direction, eventType, entityType, entityID, extID, nullIfEmpty(actorUserID), status, msg, dur)
}

func (s *Service) markIssueLinkSync(ctx context.Context, issueID string, syncErr error) {
	if s.pool == nil || issueID == "" {
		return
	}
	if syncErr != nil {
		_, _ = s.pool.Exec(ctx, `
			UPDATE pm_issue_link SET sync_status = 'failed', sync_error = $2, updated_at = NOW() WHERE issue_id = $1::uuid
		`, issueID, syncErr.Error())
		return
	}
	_, _ = s.pool.Exec(ctx, `
		UPDATE pm_issue_link SET last_sync_origin = 'local', last_local_pushed_at = NOW(), sync_status = 'synced', sync_error = '', updated_at = NOW() WHERE issue_id = $1::uuid
	`, issueID)
}

func (s *Service) markStoryLinkSync(ctx context.Context, projectID string, syncErr error) {
	if s.pool == nil || projectID == "" {
		return
	}
	if syncErr != nil {
		_, _ = s.pool.Exec(ctx, `
			UPDATE pm_story_link SET sync_status = 'failed', sync_error = $2, updated_at = NOW() WHERE project_id = $1::uuid
		`, projectID, syncErr.Error())
		return
	}
	_, _ = s.pool.Exec(ctx, `
		UPDATE pm_story_link SET last_sync_origin = 'local', last_local_pushed_at = NOW(), sync_status = 'synced', sync_error = '', updated_at = NOW() WHERE project_id = $1::uuid
	`, projectID)
}

func (s *Service) issueStatusInfo(ctx context.Context, wsID, statusKey string) (category, name string) {
	if s.pool == nil || wsID == "" || statusKey == "" {
		return "", ""
	}
	_ = s.pool.QueryRow(ctx, `SELECT COALESCE(category, ''), COALESCE(name, '') FROM issue_status WHERE workspace_id = $1::uuid AND key = $2 LIMIT 1`, wsID, statusKey).Scan(&category, &name)
	return category, name
}

func (s *Service) issueStatusCategory(ctx context.Context, wsID, statusKey string) string {
	cat, _ := s.issueStatusInfo(ctx, wsID, statusKey)
	return cat
}

func (s *Service) pushIssueStatusOutbound(
	ctx context.Context,
	cfg ConnectionConfig,
	prov PMProvider,
	wsID, actorExtID, projectKey, issueID, issueType, extIssueID, nodeID, parentType, parentIssueID, parentStoryID, status, prevStatus string,
	wfModes map[string]string,
	statusMap map[string]TypeStatusMapping,
	extraFields map[string]any,
) (bool, error) {
	cat, statusName := s.issueStatusInfo(ctx, wsID, status)
	prevCat := s.issueStatusCategory(ctx, wsID, prevStatus)

	if nodeID != "" {
		pType := parentType
		if pType == "" {
			pType = "story"
		}
		pID := parentIssueID
		if pID == "" {
			pID = parentStoryID
		}
		if cat == "done" || status == "done" {
			return true, prov.ModifySubTask(ctx, cfg, actorExtID, projectKey, pType, pID, nodeID, extIssueID, "confirm")
		}
		if prevStatus != "" && (prevCat == "done" || prevStatus == "done") {
			return true, prov.ModifySubTask(ctx, cfg, actorExtID, projectKey, pType, pID, nodeID, extIssueID, "rollback")
		}
		return false, nil
	}

	wfMode := wfModes[issueType]
	if wfMode == "" {
		if issueType == "issue" {
			wfMode = "state_machine"
		} else {
			wfMode = "dag_nodes"
		}
	}
	targetRemote := resolveOutboundTargetState(statusMap[issueType], status)

	if prevStatus != "" && (prevStatus == "cancelled" || prevCat == "closed") && status != "cancelled" && cat != "closed" {
		_ = prov.AbortWorkItem(ctx, cfg, actorExtID, projectKey, issueType, extIssueID, false, "Reopened in CodeOPC")
	}

	if wfMode == "state_machine" {
		if targetRemote != "" {
			_, err := prov.PushStatus(ctx, cfg, actorExtID, TransitionRequest{
				ExternalProjectKey: projectKey,
				ExternalIssueType:  issueType,
				ExternalIssueID:    extIssueID,
				Action:             "transition_state",
				TargetState:        targetRemote,
				Fields:             extraFields,
				IdempotencyKey:     uuidString(dbid.NewV7()),
			})
			return true, err
		}
		if status == "cancelled" || cat == "closed" {
			return true, prov.AbortWorkItem(ctx, cfg, actorExtID, projectKey, issueType, extIssueID, true, "Cancelled in CodeOPC")
		}
		return false, nil
	}

	if status == "cancelled" || cat == "closed" {
		return true, prov.AbortWorkItem(ctx, cfg, actorExtID, projectKey, issueType, extIssueID, true, "Cancelled in CodeOPC")
	}
	if cat == "done" || status == "done" || targetRemote != "" {
		snap, qErr := prov.QueryWorkflow(ctx, cfg, actorExtID, projectKey, issueType, extIssueID, "dag_nodes")
		if qErr != nil || snap == nil {
			return false, nil
		}
		if len(snap.Nodes) > 0 {
			_ = s.replaceWorkflowNodes(ctx, issueID, snap.Nodes)
		}
		targetNodeIdx := -1
		activeIdx := -1
		for idx, n := range snap.Nodes {
			if n.Status == "in_progress" && activeIdx < 0 {
				activeIdx = idx
			}
			if targetRemote != "" && (n.NodeKey == targetRemote || (statusName != "" && strings.EqualFold(strings.TrimSpace(n.Name), strings.TrimSpace(statusName)))) {
				targetNodeIdx = idx
			}
		}
		attempted := false
		for _, n := range snap.Nodes {
			if n.Status != "in_progress" {
				continue
			}
			if cat == "done" || status == "done" || (targetNodeIdx > activeIdx && activeIdx >= 0) {
				attempted = true
				res, tErr := prov.PushTransition(ctx, cfg, actorExtID, TransitionRequest{
					ExternalProjectKey: projectKey,
					ExternalIssueType:  issueType,
					ExternalIssueID:    extIssueID,
					Action:             "complete_node",
					NodeKey:            n.NodeKey,
					IdempotencyKey:     uuidString(dbid.NewV7()),
				})
				if tErr != nil {
					return true, tErr
				}
				if res != nil && len(res.Nodes) > 0 {
					_ = s.replaceWorkflowNodes(ctx, issueID, res.Nodes)
				}
				if !(cat == "done" || status == "done") {
					break
				}
			}
		}
		return attempted, nil
	}
	return false, nil
}

func datePtrToMillis(startStr, dueStr *string) (startMs, endMs *int64) {
	if startStr != nil && *startStr != "" {
		if t, err := time.ParseInLocation("2006-01-02", *startStr, cnZone); err == nil {
			ms := t.UnixMilli()
			startMs = &ms
		}
	}
	if dueStr != nil && *dueStr != "" {
		if t, err := time.ParseInLocation("2006-01-02", *dueStr, cnZone); err == nil {
			ms := t.Add(24*time.Hour - time.Millisecond).UnixMilli()
			endMs = &ms
		}
	}
	return startMs, endMs
}

func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "..."
}

func formatCommentBody(content, authorType, agentName, nodeSubtaskTitle string) string {
	body := content
	if authorType == "agent" {
		if agentName != "" {
			body = fmt.Sprintf("🤖 [CodeOPC Agent · %s]\n%s", agentName, body)
		} else {
			body = fmt.Sprintf("🤖 [CodeOPC Agent]\n%s", body)
		}
	}
	if nodeSubtaskTitle != "" {
		body = fmt.Sprintf("[子任务: %s]\n%s", nodeSubtaskTitle, body)
	}
	return body
}

// ---------- Comment Outbound Sync ----------

func (s *Service) handleCommentCreatedOutbound(ctx context.Context, e events.Event) {
	if s.pool == nil {
		return
	}
	payload, ok := e.Payload.(map[string]any)
	if !ok {
		return
	}
	c := decodeCommentEventPayload(payload)
	if c.IssueID == "" || c.Content == "" || c.AuthorType == "system" {
		return
	}
	started := time.Now()

	var wsID, connID, syncID, projectKey, issueType, extIssueID, nodeID, parentType, parentIssueID, parentStoryID, issueTitle, providerID string
	var optsRaw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT i.workspace_id::text, l.connection_id::text, ps.id::text, l.external_project_key, l.external_issue_type, l.external_issue_id,
		       COALESCE(l.external_node_id, ''), COALESCE(l.external_parent_type, ''), COALESCE(l.external_parent_issue_id, ''), COALESCE(l.external_parent_story_id, ''),
		       i.title, c.provider, COALESCE(ps.sync_options, '{}'::jsonb)
		FROM pm_issue_link l
		JOIN issue i ON i.id = l.issue_id
		JOIN pm_connection c ON c.id = l.connection_id
		JOIN pm_project_sync ps ON ps.connection_id = l.connection_id
			AND ps.external_project_key = l.external_project_key
			AND ps.target_workspace_id = i.workspace_id
			AND ps.sync_enabled = TRUE
			AND ps.sync_direction = 'bidirectional'
		WHERE l.issue_id = $1::uuid
		LIMIT 1
	`, c.IssueID).Scan(&wsID, &connID, &syncID, &projectKey, &issueType, &extIssueID, &nodeID, &parentType, &parentIssueID, &parentStoryID, &issueTitle, &providerID, &optsRaw)
	if err != nil {
		return
	}
	var opts SyncOptionsConfig
	_ = json.Unmarshal(optsRaw, &opts)
	if !opts.ShouldSyncComments() {
		return
	}

	userID, actorExtID, agentName := s.resolveOutboundActor(ctx, providerID, c.AuthorType, c.AuthorID, c.IssueID, c.SourceTaskID)
	if actorExtID == "" {
		msg := "操作人未绑定飞书项目账号"
		s.recordSyncLog(ctx, wsID, syncID, e.Type, "comment", c.CommentID, extIssueID, userID, "failed", msg, started)
		s.markIssueLinkSync(ctx, c.IssueID, fmt.Errorf("%s", msg))
		return
	}
	cfg, prov, err := s.loadConnectionAndProvider(ctx, "", connID)
	if err != nil {
		return
	}

	targetType, targetID := issueType, extIssueID
	subtaskPrefix := ""
	if nodeID != "" {
		targetID = parentIssueID
		if targetID == "" {
			targetID = parentStoryID
		}
		if targetType = parentType; targetType == "" {
			targetType = "story"
		}
		subtaskPrefix = issueTitle
	}
	if targetID == "" {
		return
	}

	body := formatCommentBody(c.Content, c.AuthorType, agentName, subtaskPrefix)
	extCommentID, pushErr := prov.PushComment(ctx, cfg, actorExtID, projectKey, targetType, targetID, body)
	if pushErr != nil {
		slog.Warn("pm: outbound comment create failed", "issue_id", c.IssueID, "comment_id", c.CommentID, "error", pushErr)
		s.markIssueLinkSync(ctx, c.IssueID, pushErr)
		s.recordSyncLog(ctx, wsID, syncID, e.Type, "comment", c.CommentID, targetID, userID, "failed", pushErr.Error(), started)
		return
	}
	if c.CommentID != "" && extCommentID != "" {
		_, _ = s.pool.Exec(ctx, `
			INSERT INTO pm_comment_link (id, workspace_id, comment_id, issue_id, source_task_id, connection_id, external_project_key, external_issue_type, external_issue_id, external_comment_id, created_at, updated_at)
			VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6::uuid, $7, $8, $9, $10, NOW(), NOW())
			ON CONFLICT (comment_id) DO UPDATE SET external_comment_id = EXCLUDED.external_comment_id, updated_at = NOW()
		`, dbid.NewV7(), wsID, c.CommentID, c.IssueID, nullIfEmpty(c.SourceTaskID), connID, projectKey, targetType, targetID, extCommentID)
	}
	s.markIssueLinkSync(ctx, c.IssueID, nil)
	s.recordSyncLog(ctx, wsID, syncID, e.Type, "comment", c.CommentID, extCommentID, userID, "success", "", started)
}

func (s *Service) handleCommentUpdatedOutbound(ctx context.Context, e events.Event) {
	if s.pool == nil {
		return
	}
	payload, ok := e.Payload.(map[string]any)
	if !ok {
		return
	}
	c := decodeCommentEventPayload(payload)
	if c.CommentID == "" {
		return
	}
	if c.DeletedAt != nil && *c.DeletedAt != "" {
		s.deleteLinkedCommentOutbound(ctx, e.Type, c.CommentID, e.ActorType, e.ActorID)
		return
	}
	if c.Content == "" {
		return
	}
	started := time.Now()

	var wsID, syncID, connID, projectKey, extIssueType, extIssueID, extCommentID, issueID, nodeID, issueTitle, providerID string
	var optsRaw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT cl.workspace_id::text, ps.id::text, cl.connection_id::text, cl.external_project_key,
		       cl.external_issue_type, cl.external_issue_id, cl.external_comment_id, cl.issue_id::text,
		       COALESCE(l.external_node_id, ''), COALESCE(i.title, ''), c.provider, COALESCE(ps.sync_options, '{}'::jsonb)
		FROM pm_comment_link cl
		JOIN pm_connection c ON c.id = cl.connection_id
		JOIN pm_project_sync ps ON ps.connection_id = cl.connection_id
			AND ps.external_project_key = cl.external_project_key
			AND ps.target_workspace_id = cl.workspace_id
			AND ps.sync_enabled = TRUE
			AND ps.sync_direction = 'bidirectional'
		LEFT JOIN pm_issue_link l ON l.issue_id = cl.issue_id
		LEFT JOIN issue i ON i.id = cl.issue_id
		WHERE cl.comment_id = $1::uuid
		LIMIT 1
	`, c.CommentID).Scan(&wsID, &syncID, &connID, &projectKey, &extIssueType, &extIssueID, &extCommentID, &issueID, &nodeID, &issueTitle, &providerID, &optsRaw)
	if err != nil {
		return
	}
	var opts SyncOptionsConfig
	_ = json.Unmarshal(optsRaw, &opts)
	if !opts.ShouldSyncComments() {
		return
	}
	actorType, actorID := e.ActorType, e.ActorID
	if actorID == "" {
		actorType, actorID = c.AuthorType, c.AuthorID
	}
	userID, actorExtID, agentName := s.resolveOutboundActor(ctx, providerID, actorType, actorID, issueID, c.SourceTaskID)
	if actorExtID == "" {
		s.recordSyncLog(ctx, wsID, syncID, e.Type, "comment", c.CommentID, extCommentID, userID, "failed", "操作人未绑定飞书项目账号", started)
		return
	}
	cfg, prov, err := s.loadConnectionAndProvider(ctx, "", connID)
	if err != nil {
		return
	}
	subtaskPrefix := ""
	if nodeID != "" {
		subtaskPrefix = issueTitle
	}
	body := formatCommentBody(c.Content, c.AuthorType, agentName, subtaskPrefix)
	if err := prov.UpdateComment(ctx, cfg, actorExtID, projectKey, extIssueType, extIssueID, extCommentID, body); err != nil {
		slog.Warn("pm: outbound comment update failed", "comment_id", c.CommentID, "error", err)
		s.recordSyncLog(ctx, wsID, syncID, e.Type, "comment", c.CommentID, extCommentID, userID, "failed", err.Error(), started)
		return
	}
	_, _ = s.pool.Exec(ctx, `UPDATE pm_comment_link SET updated_at = NOW() WHERE comment_id = $1::uuid`, c.CommentID)
	s.recordSyncLog(ctx, wsID, syncID, e.Type, "comment", c.CommentID, extCommentID, userID, "success", "", started)
}

func (s *Service) handleCommentDeletedOutbound(ctx context.Context, e events.Event) {
	if s.pool == nil {
		return
	}
	payload, ok := e.Payload.(map[string]any)
	if !ok {
		return
	}
	c := decodeCommentEventPayload(payload)
	if c.CommentID == "" {
		return
	}
	s.deleteLinkedCommentOutbound(ctx, e.Type, c.CommentID, e.ActorType, e.ActorID)
}

func (s *Service) deleteLinkedCommentOutbound(ctx context.Context, eventType, commentID, actorType, actorID string) {
	started := time.Now()
	var wsID, syncID, connID, projectKey, extIssueType, extIssueID, extCommentID, issueID, sourceTaskID, providerID string
	var optsRaw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT cl.workspace_id::text, ps.id::text, cl.connection_id::text, cl.external_project_key,
		       cl.external_issue_type, cl.external_issue_id, cl.external_comment_id, cl.issue_id::text,
		       COALESCE(cl.source_task_id::text, ''), c.provider, COALESCE(ps.sync_options, '{}'::jsonb)
		FROM pm_comment_link cl
		JOIN pm_connection c ON c.id = cl.connection_id
		JOIN pm_project_sync ps ON ps.connection_id = cl.connection_id
			AND ps.external_project_key = cl.external_project_key
			AND ps.target_workspace_id = cl.workspace_id
			AND ps.sync_enabled = TRUE
			AND ps.sync_direction = 'bidirectional'
		WHERE cl.comment_id = $1::uuid
		LIMIT 1
	`, commentID).Scan(&wsID, &syncID, &connID, &projectKey, &extIssueType, &extIssueID, &extCommentID, &issueID, &sourceTaskID, &providerID, &optsRaw)
	if err != nil {
		return
	}
	var opts SyncOptionsConfig
	_ = json.Unmarshal(optsRaw, &opts)
	if !opts.ShouldSyncComments() {
		return
	}
	userID, actorExtID, _ := s.resolveOutboundActor(ctx, providerID, actorType, actorID, issueID, sourceTaskID)
	if actorExtID == "" {
		s.recordSyncLog(ctx, wsID, syncID, eventType, "comment", commentID, extCommentID, userID, "failed", "操作人未绑定飞书项目账号", started)
		return
	}
	cfg, prov, err := s.loadConnectionAndProvider(ctx, "", connID)
	if err != nil {
		return
	}
	if err := prov.DeleteComment(ctx, cfg, actorExtID, projectKey, extIssueType, extIssueID, extCommentID); err != nil {
		s.recordSyncLog(ctx, wsID, syncID, eventType, "comment", commentID, extCommentID, userID, "failed", err.Error(), started)
		return
	}
	_, _ = s.pool.Exec(ctx, `DELETE FROM pm_comment_link WHERE comment_id = $1::uuid`, commentID)
	s.recordSyncLog(ctx, wsID, syncID, eventType, "comment", commentID, extCommentID, userID, "success", "", started)
}

// ---------- Agent Task Completion / Failure Outbound Sync ----------

func (s *Service) handleTaskCompletedOutbound(ctx context.Context, e events.Event) {
	if s.pool == nil {
		return
	}
	payload, ok := e.Payload.(map[string]any)
	if !ok {
		return
	}
	taskID := strFromMap(payload, "task_id")
	issueID := strFromMap(payload, "issue_id")
	if taskID == "" || issueID == "" {
		return
	}
	started := time.Now()

	var wsID, syncID, connID, projectKey, issueType, extIssueID, nodeID, parentType, parentIssueID, parentStoryID, issueTitle, issueStatus, providerID string
	var optsRaw, wfRaw, stRaw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT i.workspace_id::text, ps.id::text, l.connection_id::text, l.external_project_key, l.external_issue_type, l.external_issue_id,
		       COALESCE(l.external_node_id, ''), COALESCE(l.external_parent_type, ''), COALESCE(l.external_parent_issue_id, ''), COALESCE(l.external_parent_story_id, ''),
		       i.title, i.status, c.provider, COALESCE(ps.sync_options, '{}'::jsonb),
		       COALESCE(ps.workflow_mode_by_type, '{}'::jsonb), COALESCE(ps.status_mapping, '{}'::jsonb)
		FROM pm_issue_link l
		JOIN issue i ON i.id = l.issue_id
		JOIN pm_connection c ON c.id = l.connection_id
		JOIN pm_project_sync ps ON ps.connection_id = l.connection_id
			AND ps.external_project_key = l.external_project_key
			AND ps.target_workspace_id = i.workspace_id
			AND ps.sync_enabled = TRUE
			AND ps.sync_direction = 'bidirectional'
		WHERE l.issue_id = $1::uuid
		LIMIT 1
	`, issueID).Scan(&wsID, &syncID, &connID, &projectKey, &issueType, &extIssueID, &nodeID, &parentType, &parentIssueID, &parentStoryID, &issueTitle, &issueStatus, &providerID, &optsRaw, &wfRaw, &stRaw)
	if err != nil {
		return
	}
	var opts SyncOptionsConfig
	_ = json.Unmarshal(optsRaw, &opts)
	wfModes := map[string]string{}
	statusMap := map[string]TypeStatusMapping{}
	_ = json.Unmarshal(wfRaw, &wfModes)
	_ = json.Unmarshal(stRaw, &statusMap)

	var agentCommented bool
	_ = s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM comment WHERE source_task_id = $1::uuid AND author_type = 'agent')`, taskID).Scan(&agentCommented)

	shouldPostSummary := opts.ShouldSyncAgentRuns() && !(agentCommented && opts.ShouldSyncComments())
	cat := s.issueStatusCategory(ctx, wsID, issueStatus)
	var needsStatusSync bool
	if nodeID != "" {
		needsStatusSync = cat == "done" || issueStatus == "done"
	} else {
		needsStatusSync = resolveOutboundTargetState(statusMap[issueType], issueStatus) != "" ||
			cat == "done" || issueStatus == "done" || issueStatus == "cancelled" || cat == "closed"
	}
	if !shouldPostSummary && !needsStatusSync {
		return
	}

	var agentID, branchName string
	var resultRaw []byte
	_ = s.pool.QueryRow(ctx, `
		SELECT COALESCE(agent_id::text, ''), COALESCE(branch_name, ''), result
		FROM agent_task_queue WHERE id = $1::uuid
	`, taskID).Scan(&agentID, &branchName, &resultRaw)
	if agentID == "" {
		agentID = strFromMap(payload, "agent_id")
	}

	userID, actorExtID, agentName := s.resolveOutboundActor(ctx, providerID, "agent", agentID, issueID, taskID)
	if actorExtID == "" {
		msg := "操作人未绑定飞书项目账号"
		s.recordSyncLog(ctx, wsID, syncID, e.Type, "agent_task", taskID, extIssueID, userID, "failed", msg, started)
		s.markIssueLinkSync(ctx, issueID, fmt.Errorf("%s", msg))
		return
	}
	cfg, prov, err := s.loadConnectionAndProvider(ctx, "", connID)
	if err != nil {
		return
	}

	var commentErr error
	if shouldPostSummary {
		var resPayload protocol.TaskCompletedPayload
		_ = json.Unmarshal(resultRaw, &resPayload)
		var sb strings.Builder
		label := "CodeOPC Agent"
		if agentName != "" {
			label = "CodeOPC Agent · " + agentName
		}
		if nodeID != "" && issueTitle != "" {
			fmt.Fprintf(&sb, "[子任务: %s]\n", issueTitle)
		}
		fmt.Fprintf(&sb, "✅ [%s] 执行完成\n- 当前状态：%s", label, issueStatus)
		if branchName != "" {
			fmt.Fprintf(&sb, "\n- 分支：%s", branchName)
		}
		if resPayload.PRURL != "" {
			fmt.Fprintf(&sb, "\n- PR：%s", resPayload.PRURL)
		}
		if out := strings.TrimSpace(redact.Text(resPayload.Output)); out != "" {
			fmt.Fprintf(&sb, "\n\n%s", truncateRunes(out, 1500))
		}

		targetType, targetID := issueType, extIssueID
		if nodeID != "" {
			targetID = parentIssueID
			if targetID == "" {
				targetID = parentStoryID
			}
			if targetType = parentType; targetType == "" {
				targetType = "story"
			}
		}
		if targetID != "" {
			extCommentID, pushErr := prov.PushComment(ctx, cfg, actorExtID, projectKey, targetType, targetID, sb.String())
			commentErr = pushErr
			if pushErr != nil {
				s.markIssueLinkSync(ctx, issueID, pushErr)
				s.recordSyncLog(ctx, wsID, syncID, e.Type, "agent_task", taskID, targetID, userID, "failed", pushErr.Error(), started)
			} else {
				s.markIssueLinkSync(ctx, issueID, nil)
				s.recordSyncLog(ctx, wsID, syncID, e.Type, "agent_task", taskID, extCommentID, userID, "success", "", started)
			}
		}
	}

	if needsStatusSync {
		pushed, statusErr := s.pushIssueStatusOutbound(
			ctx, cfg, prov,
			wsID, actorExtID, projectKey, issueID, issueType, extIssueID,
			nodeID, parentType, parentIssueID, parentStoryID,
			issueStatus, "", wfModes, statusMap, nil,
		)
		if pushed {
			if statusErr != nil {
				s.markIssueLinkSync(ctx, issueID, statusErr)
				s.recordSyncLog(ctx, wsID, syncID, e.Type+":status", issueType, issueID, extIssueID, userID, "failed", statusErr.Error(), started)
			} else {
				if commentErr == nil {
					s.markIssueLinkSync(ctx, issueID, nil)
				}
				s.recordSyncLog(ctx, wsID, syncID, e.Type+":status", issueType, issueID, extIssueID, userID, "success", "", started)
			}
		}
	}
}

func (s *Service) handleTaskFailedOutbound(ctx context.Context, e events.Event) {
	if s.pool == nil {
		return
	}
	payload, ok := e.Payload.(map[string]any)
	if !ok {
		return
	}
	if flagTrue(payload, "retry_pending") {
		return
	}
	taskID := strFromMap(payload, "task_id")
	issueID := strFromMap(payload, "issue_id")
	if taskID == "" || issueID == "" {
		return
	}
	started := time.Now()

	var wsID, syncID, connID, projectKey, issueType, extIssueID, nodeID, parentType, parentIssueID, parentStoryID, issueTitle, providerID string
	var optsRaw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT i.workspace_id::text, ps.id::text, l.connection_id::text, l.external_project_key, l.external_issue_type, l.external_issue_id,
		       COALESCE(l.external_node_id, ''), COALESCE(l.external_parent_type, ''), COALESCE(l.external_parent_issue_id, ''), COALESCE(l.external_parent_story_id, ''),
		       i.title, c.provider, COALESCE(ps.sync_options, '{}'::jsonb)
		FROM pm_issue_link l
		JOIN issue i ON i.id = l.issue_id
		JOIN pm_connection c ON c.id = l.connection_id
		JOIN pm_project_sync ps ON ps.connection_id = l.connection_id
			AND ps.external_project_key = l.external_project_key
			AND ps.target_workspace_id = i.workspace_id
			AND ps.sync_enabled = TRUE
			AND ps.sync_direction = 'bidirectional'
		WHERE l.issue_id = $1::uuid
		LIMIT 1
	`, issueID).Scan(&wsID, &syncID, &connID, &projectKey, &issueType, &extIssueID, &nodeID, &parentType, &parentIssueID, &parentStoryID, &issueTitle, &providerID, &optsRaw)
	if err != nil {
		return
	}
	var opts SyncOptionsConfig
	_ = json.Unmarshal(optsRaw, &opts)
	if !opts.ShouldSyncAgentRuns() {
		return
	}

	agentID := strFromMap(payload, "agent_id")
	userID, actorExtID, agentName := s.resolveOutboundActor(ctx, providerID, "agent", agentID, issueID, taskID)
	if actorExtID == "" {
		msg := "操作人未绑定飞书项目账号"
		s.recordSyncLog(ctx, wsID, syncID, e.Type, "agent_task", taskID, extIssueID, userID, "failed", msg, started)
		return
	}
	cfg, prov, err := s.loadConnectionAndProvider(ctx, "", connID)
	if err != nil {
		return
	}

	reason := strFromMap(payload, "failure_reason")
	errText := strFromMap(payload, "error")
	if errText == "" {
		errText = reason
	}
	label := "CodeOPC Agent"
	if agentName != "" {
		label = "CodeOPC Agent · " + agentName
	}
	var sb strings.Builder
	if nodeID != "" && issueTitle != "" {
		fmt.Fprintf(&sb, "[子任务: %s]\n", issueTitle)
	}
	fmt.Fprintf(&sb, "⚠️ [%s] 执行失败", label)
	if errText != "" {
		fmt.Fprintf(&sb, "\n- 原因：%s", truncateRunes(redact.Text(errText), 800))
	}

	targetType, targetID := issueType, extIssueID
	if nodeID != "" {
		targetID = parentIssueID
		if targetID == "" {
			targetID = parentStoryID
		}
		if targetType = parentType; targetType == "" {
			targetType = "story"
		}
	}
	if targetID == "" {
		return
	}

	extCommentID, pushErr := prov.PushComment(ctx, cfg, actorExtID, projectKey, targetType, targetID, sb.String())
	if pushErr != nil {
		s.recordSyncLog(ctx, wsID, syncID, e.Type, "agent_task", taskID, targetID, userID, "failed", pushErr.Error(), started)
		return
	}
	s.recordSyncLog(ctx, wsID, syncID, e.Type, "agent_task", taskID, extCommentID, userID, "success", "", started)
}

// ---------- Issue Create / Labels / Update / Delete Outbound Sync ----------

func (s *Service) handleIssueCreatedOutbound(ctx context.Context, e events.Event) {
	if s.pool == nil || e.ActorID == "" || (e.ActorType != "member" && e.ActorType != "agent") {
		return
	}
	payload, ok := e.Payload.(map[string]any)
	if !ok {
		return
	}
	_, issueID := decodePayloadIssue(payload)
	if issueID == "" {
		return
	}
	_ = s.syncCreateIssueToRemote(ctx, e.WorkspaceID, issueID, e.ActorType, e.ActorID, nil)
}

func (s *Service) handleIssueLabelsChangedOutbound(ctx context.Context, e events.Event) {
	s.handleUnlinkedIssueMetadataChangedOutbound(ctx, e)
}

func (s *Service) handleIssuePropertiesChangedOutbound(ctx context.Context, e events.Event) {
	s.handleUnlinkedIssueMetadataChangedOutbound(ctx, e)
}

func (s *Service) handleUnlinkedIssueMetadataChangedOutbound(ctx context.Context, e events.Event) {
	if s.pool == nil || e.ActorID == "" || (e.ActorType != "member" && e.ActorType != "agent") {
		return
	}
	payload, ok := e.Payload.(map[string]any)
	if !ok {
		return
	}
	issueID := strFromMap(payload, "issue_id")
	if issueID == "" {
		return
	}
	var linked bool
	_ = s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pm_issue_link WHERE issue_id = $1::uuid)`, issueID).Scan(&linked)
	if linked {
		return
	}
	_ = s.syncCreateIssueToRemote(ctx, e.WorkspaceID, issueID, e.ActorType, e.ActorID, nil)
}

func (s *Service) syncCreateIssueToRemote(ctx context.Context, wsID, issueID, actorType, actorID string, extraFields map[string]any) error {
	if s.pool == nil || issueID == "" {
		return nil
	}
	var exists bool
	_ = s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pm_issue_link WHERE issue_id = $1::uuid)`, issueID).Scan(&exists)
	if exists {
		return nil
	}

	var dbWsID, title, desc, priority string
	var projectID, parentIssueID, sprintID, assigneeType, assigneeID *string
	var startDate, dueDate *time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT workspace_id::text, title, COALESCE(description, ''), priority,
		       project_id::text, parent_issue_id::text, sprint_id::text,
		       assignee_type, assignee_id::text, start_date, due_date
		FROM issue WHERE id = $1::uuid
	`, issueID).Scan(&dbWsID, &title, &desc, &priority, &projectID, &parentIssueID, &sprintID, &assigneeType, &assigneeID, &startDate, &dueDate)
	if err != nil {
		return err
	}
	if wsID == "" {
		wsID = dbWsID
	}

	wsSync, err := s.loadWorkspaceBidirectionalSync(ctx, wsID)
	if err != nil || !wsSync.SyncOptions.ShouldSyncCreateRemote() {
		return nil
	}

	started := time.Now()
	userID, actorExtID, _ := s.resolveOutboundActor(ctx, wsSync.Provider, actorType, actorID, issueID, "")
	if actorExtID == "" {
		msg := "操作人未绑定飞书项目账号"
		s.recordSyncLog(ctx, wsID, wsSync.SyncID, "issue:created", "issue", issueID, "", userID, "failed", msg, started)
		return fmt.Errorf("%s", msg)
	}
	cfg, prov, err := s.loadConnectionAndProvider(ctx, "", wsSync.ConnectionID)
	if err != nil {
		return err
	}

	// Collect label names to classify story / issue / sub_task.
	var labels []string
	lRows, lErr := s.pool.Query(ctx, `
		SELECT lb.name FROM issue_to_label il
		JOIN issue_label lb ON lb.id = il.label_id
		WHERE il.issue_id = $1::uuid
	`, issueID)
	if lErr == nil {
		for lRows.Next() {
			var name string
			if lRows.Scan(&name) == nil {
				labels = append(labels, name)
			}
		}
		lRows.Close()
	}

	var parentExtType, parentExtID, extStoryID string
	if parentIssueID != nil && *parentIssueID != "" {
		var pType, pID, pStoryID string
		if pErr := s.pool.QueryRow(ctx, `
			SELECT external_issue_type, external_issue_id, COALESCE(external_parent_story_id, '')
			FROM pm_issue_link
			WHERE issue_id = $1::uuid AND connection_id = $2::uuid AND external_project_key = $3
		`, *parentIssueID, wsSync.ConnectionID, wsSync.ExternalProjectKey).Scan(&pType, &pID, &pStoryID); pErr == nil {
			parentExtType = pType
			parentExtID = pID
			if pType == "story" {
				extStoryID = pID
			} else if pStoryID != "" {
				extStoryID = pStoryID
			}
		}
	}
	if projectID != nil && *projectID != "" && extStoryID == "" {
		var sID string
		if sErr := s.pool.QueryRow(ctx, `
			SELECT external_story_id FROM pm_story_link
			WHERE project_id = $1::uuid AND connection_id = $2::uuid AND external_project_key = $3
		`, *projectID, wsSync.ConnectionID, wsSync.ExternalProjectKey).Scan(&sID); sErr == nil && sID != "" {
			extStoryID = sID
			if parentExtID == "" {
				parentExtType = "story"
				parentExtID = sID
			}
		}
	}

	var extSprintID string
	if sprintID != nil && *sprintID != "" {
		_ = s.pool.QueryRow(ctx, `
			SELECT external_sprint_id FROM pm_sprint WHERE id = $1::uuid
		`, *sprintID).Scan(&extSprintID)
	}

	var startMs, endMs int64
	if startDate != nil {
		startMs = startDate.UnixMilli()
	}
	if dueDate != nil {
		endMs = dueDate.Add(24*time.Hour - time.Millisecond).UnixMilli()
	}

	var assignees []string
	if assigneeID != nil && *assigneeID != "" && (assigneeType == nil || *assigneeType == "member") {
		if uk := s.lookupUserExternalID(ctx, *assigneeID, wsSync.Provider); uk != "" {
			assignees = append(assignees, uk)
		}
	}

	optID, typeName := s.resolveIssueWorkItemTypeSelection(ctx, wsID, issueID, wsSync.FieldMapping)
	var typeHints []string
	if mappedKey := workItemTypeKeyForOptionID(wsSync.FieldMapping, optID); mappedKey != "" {
		typeHints = append(typeHints, mappedKey)
	}
	if typeName != "" {
		typeHints = append(typeHints, typeName)
	}
	typeHints = append(typeHints, labels...)
	mode, workItemType := resolveOutboundIssueType(wsSync, typeHints, parentExtID != "")

	// Workflow-node subtask creation when parent is a linked Feishu work item (usually story).
	if mode == "workflow_subtask" || mode == "subtask_or_work_item" {
		if parentExtType == "" {
			parentExtType = "story"
		}
		taskID, nodeID, subErr := prov.CreateSubTask(ctx, cfg, actorExtID, wsSync.ExternalProjectKey, parentExtType, parentExtID, title, desc, assignees, startMs, endMs)
		if subErr == nil && taskID != "" {
			extURL := fmt.Sprintf("%s/%s/%s/detail/%s", strings.TrimRight(cfg.BaseURL, "/"), wsSync.ExternalProjectKey, parentExtType, parentExtID)
			_, _ = s.pool.Exec(ctx, `
				INSERT INTO pm_issue_link (id, workspace_id, issue_id, connection_id, external_project_key, external_issue_type, external_issue_id, external_url, external_parent_story_id, external_parent_issue_id, external_node_id, external_parent_type, last_sync_origin, last_local_pushed_at, sync_status, created_at, updated_at)
				VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5, 'sub_task', $6, $7, $8, $9, $10, $11, 'local', NOW(), 'synced', NOW(), NOW())
				ON CONFLICT (connection_id, external_project_key, external_issue_id) DO NOTHING
			`, dbid.NewV7(), wsID, issueID, wsSync.ConnectionID, wsSync.ExternalProjectKey, taskID, extURL, extStoryID, parentExtID, nodeID, parentExtType)
			s.recordSyncLog(ctx, wsID, wsSync.SyncID, "issue:created", "sub_task", issueID, taskID, userID, "success", "", started)
			return nil
		}
		if mode == "workflow_subtask" && !hasSliceValue(wsSync.WorkItemTypes, "sub_task") && !hasSliceValue(wsSync.WorkItemTypes, "issue") {
			if subErr != nil {
				s.recordSyncLog(ctx, wsID, wsSync.SyncID, "issue:created", "sub_task", issueID, "", userID, "failed", subErr.Error(), started)
			}
			return subErr
		}
		// Fall back to creating a standalone work item if the parent has no DAG workflow nodes.
		if !hasSliceValue(wsSync.WorkItemTypes, "sub_task") {
			workItemType = "issue"
		}
	}

	mergedExtra := map[string]any{}
	if defaults := wsSync.SyncOptions.DefaultCreateFields[workItemType]; len(defaults) > 0 {
		for k, v := range defaults {
			mergedExtra[k] = v
		}
	}
	for k, v := range extraFields {
		mergedExtra[k] = v
	}

	created, createErr := prov.CreateWorkItem(ctx, cfg, actorExtID, wsSync.ExternalProjectKey, CreateWorkItemInput{
		WorkItemTypeKey:       workItemType,
		Name:                  title,
		Description:           desc,
		Priority:              priority,
		OwnerUserKeys:         assignees,
		OwnerRoleID:           wsSync.OwnerRoleMapping[workItemType].RoleID,
		StartMs:               startMs,
		EndMs:                 endMs,
		SprintExternalID:      extSprintID,
		ParentStoryExternalID: extStoryID,
		ExtraFields:           mergedExtra,
	})
	if createErr != nil {
		slog.Warn("pm: outbound CreateWorkItem failed", "issue_id", issueID, "type", workItemType, "error", createErr)
		s.recordSyncLog(ctx, wsID, wsSync.SyncID, "issue:created", workItemType, issueID, "", userID, "failed", createErr.Error(), started)
		return createErr
	}

	_, _ = s.pool.Exec(ctx, `
		INSERT INTO pm_issue_link (id, workspace_id, issue_id, connection_id, external_project_key, external_issue_type, external_issue_id, external_url, external_parent_story_id, external_parent_issue_id, external_node_id, external_parent_type, last_sync_origin, last_local_pushed_at, sync_status, created_at, updated_at)
		VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5, $6, $7, $8, $9, $10, '', '', 'local', NOW(), 'synced', NOW(), NOW())
		ON CONFLICT (connection_id, external_project_key, external_issue_id) DO NOTHING
	`, dbid.NewV7(), wsID, issueID, wsSync.ConnectionID, wsSync.ExternalProjectKey, workItemType, created.ExternalID, created.ExternalURL, extStoryID, parentExtID)
	s.recordSyncLog(ctx, wsID, wsSync.SyncID, "issue:created", workItemType, issueID, created.ExternalID, userID, "success", "", started)
	return nil
}

func (s *Service) handleIssueUpdatedOutbound(ctx context.Context, e events.Event) {
	if s.pool == nil || e.ActorID == "" || (e.ActorType != "member" && e.ActorType != "agent") {
		return
	}
	payload, ok := e.Payload.(map[string]any)
	if !ok {
		return
	}
	iss, issueID := decodePayloadIssue(payload)
	if issueID == "" {
		return
	}
	hasFieldChange := flagTrue(payload, "title_changed") || flagTrue(payload, "description_changed") ||
		flagTrue(payload, "status_changed") || flagTrue(payload, "priority_changed") ||
		flagTrue(payload, "assignee_changed") || flagTrue(payload, "start_date_changed") ||
		flagTrue(payload, "due_date_changed") || flagTrue(payload, "project_changed") ||
		flagTrue(payload, "parent_changed")
	if !hasFieldChange {
		return
	}

	// If not yet linked and moved into a linked project/parent inside a bidirectional workspace, create remotely.
	var exists bool
	_ = s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pm_issue_link WHERE issue_id = $1::uuid)`, issueID).Scan(&exists)
	if !exists {
		if flagTrue(payload, "project_changed") || flagTrue(payload, "parent_changed") {
			_ = s.syncCreateIssueToRemote(ctx, e.WorkspaceID, issueID, e.ActorType, e.ActorID, nil)
		}
		return
	}

	started := time.Now()
	var wsID, syncID, connID, projectKey, issueType, extIssueID, nodeID, parentType, parentIssueID, parentStoryID, providerID string
	var wfRaw, stRaw, ownerRaw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT i.workspace_id::text, ps.id::text, l.connection_id::text, l.external_project_key, l.external_issue_type, l.external_issue_id,
		       COALESCE(l.external_node_id, ''), COALESCE(l.external_parent_type, ''), COALESCE(l.external_parent_issue_id, ''), COALESCE(l.external_parent_story_id, ''),
		       c.provider, COALESCE(ps.workflow_mode_by_type, '{}'::jsonb), COALESCE(ps.status_mapping, '{}'::jsonb), COALESCE(ps.owner_role_mapping, '{}'::jsonb)
		FROM pm_issue_link l
		JOIN issue i ON i.id = l.issue_id
		JOIN pm_connection c ON c.id = l.connection_id
		JOIN pm_project_sync ps ON ps.connection_id = l.connection_id
			AND ps.external_project_key = l.external_project_key
			AND ps.target_workspace_id = i.workspace_id
			AND ps.sync_enabled = TRUE
			AND ps.sync_direction = 'bidirectional'
		WHERE l.issue_id = $1::uuid
		LIMIT 1
	`, issueID).Scan(&wsID, &syncID, &connID, &projectKey, &issueType, &extIssueID, &nodeID, &parentType, &parentIssueID, &parentStoryID,
		&providerID, &wfRaw, &stRaw, &ownerRaw)
	if err != nil {
		return
	}

	userID, actorExtID, _ := s.resolveOutboundActor(ctx, providerID, e.ActorType, e.ActorID, issueID, "")
	if actorExtID == "" {
		msg := "操作人未绑定飞书项目账号"
		s.markIssueLinkSync(ctx, issueID, fmt.Errorf("%s", msg))
		s.recordSyncLog(ctx, wsID, syncID, e.Type, issueType, issueID, extIssueID, userID, "failed", msg, started)
		return
	}
	cfg, prov, err := s.loadConnectionAndProvider(ctx, "", connID)
	if err != nil {
		return
	}

	wfModes := map[string]string{}
	statusMap := map[string]TypeStatusMapping{}
	ownerMap := map[string]OwnerRoleRule{}
	_ = json.Unmarshal(wfRaw, &wfModes)
	_ = json.Unmarshal(stRaw, &statusMap)
	_ = json.Unmarshal(ownerRaw, &ownerMap)

	var assigneeKeys []string
	if flagTrue(payload, "assignee_changed") && iss.AssigneeID != nil && *iss.AssigneeID != "" &&
		(iss.AssigneeType == nil || *iss.AssigneeType == "member") {
		if uk := s.lookupUserExternalID(ctx, *iss.AssigneeID, providerID); uk != "" {
			assigneeKeys = append(assigneeKeys, uk)
		}
	}
	startMsPtr, endMsPtr := datePtrToMillis(iss.StartDate, iss.DueDate)

	hasAssigneeUpdate := flagTrue(payload, "assignee_changed") && shouldUpdateRemoteOwners(iss.AssigneeID != nil && *iss.AssigneeID != "", assigneeKeys)

	var pushErr error
	if nodeID != "" {
		pType := parentType
		if pType == "" {
			pType = "story"
		}
		pID := parentIssueID
		if pID == "" {
			pID = parentStoryID
		}
		if flagTrue(payload, "title_changed") || flagTrue(payload, "description_changed") ||
			hasAssigneeUpdate || flagTrue(payload, "start_date_changed") || flagTrue(payload, "due_date_changed") {
			subIn := SubTaskUpdateInput{}
			if flagTrue(payload, "title_changed") {
				subIn.Name = &iss.Title
			}
			if flagTrue(payload, "description_changed") && iss.Description != nil {
				subIn.Note = iss.Description
			}
			if hasAssigneeUpdate {
				subIn.UpdateAssignees = true
				subIn.AssigneeKeys = assigneeKeys
			}
			if flagTrue(payload, "start_date_changed") || flagTrue(payload, "due_date_changed") {
				subIn.UpdateSchedule = true
				if startMsPtr != nil {
					subIn.StartMs = *startMsPtr
				}
				if endMsPtr != nil {
					subIn.EndMs = *endMsPtr
				}
			}
			pushErr = prov.UpdateSubTask(ctx, cfg, actorExtID, projectKey, pType, pID, nodeID, extIssueID, subIn)
		}
		if pushErr == nil && flagTrue(payload, "status_changed") {
			prevStatus := strFromMap(payload, "prev_status")
			_, pushErr = s.pushIssueStatusOutbound(
				ctx, cfg, prov,
				wsID, actorExtID, projectKey, issueID, issueType, extIssueID,
				nodeID, parentType, parentIssueID, parentStoryID,
				iss.Status, prevStatus, wfModes, statusMap, nil,
			)
		}
	} else {
		if flagTrue(payload, "title_changed") || flagTrue(payload, "description_changed") ||
			flagTrue(payload, "priority_changed") || hasAssigneeUpdate ||
			flagTrue(payload, "start_date_changed") || flagTrue(payload, "due_date_changed") || flagTrue(payload, "project_changed") {
			upIn := UpdateWorkItemInput{OwnerRoleID: ownerMap[issueType].RoleID}
			if flagTrue(payload, "title_changed") {
				upIn.Name = &iss.Title
			}
			if flagTrue(payload, "description_changed") && iss.Description != nil {
				upIn.Description = iss.Description
			}
			if flagTrue(payload, "priority_changed") && iss.Priority != "" {
				upIn.Priority = &iss.Priority
			}
			if hasAssigneeUpdate {
				upIn.UpdateOwners = true
				upIn.OwnerUserKeys = assigneeKeys
			}
			if flagTrue(payload, "start_date_changed") || flagTrue(payload, "due_date_changed") {
				upIn.UpdateSchedule = true
				upIn.StartMs = startMsPtr
				upIn.EndMs = endMsPtr
			}
			if flagTrue(payload, "project_changed") && iss.ProjectID != nil && *iss.ProjectID != "" {
				var linkedStoryID string
				if s.pool.QueryRow(ctx, `SELECT external_story_id FROM pm_story_link WHERE project_id = $1::uuid AND connection_id = $2::uuid`, *iss.ProjectID, connID).Scan(&linkedStoryID) == nil && linkedStoryID != "" {
					upIn.ParentStoryExternalID = &linkedStoryID
				}
			}
			pushErr = prov.UpdateWorkItem(ctx, cfg, actorExtID, projectKey, issueType, extIssueID, upIn)
		}

		if pushErr == nil && flagTrue(payload, "status_changed") {
			prevStatus := strFromMap(payload, "prev_status")
			_, pushErr = s.pushIssueStatusOutbound(
				ctx, cfg, prov,
				wsID, actorExtID, projectKey, issueID, issueType, extIssueID,
				"", parentType, parentIssueID, parentStoryID,
				iss.Status, prevStatus, wfModes, statusMap, nil,
			)
		}
	}

	s.markIssueLinkSync(ctx, issueID, pushErr)
	if pushErr != nil {
		slog.Warn("pm: outbound issue update failed", "issue_id", issueID, "error", pushErr)
		s.recordSyncLog(ctx, wsID, syncID, e.Type, issueType, issueID, extIssueID, userID, "failed", pushErr.Error(), started)
		return
	}
	s.recordSyncLog(ctx, wsID, syncID, e.Type, issueType, issueID, extIssueID, userID, "success", "", started)
}

func (s *Service) handleIssueDeletedOutbound(ctx context.Context, e events.Event) {
	if s.pool == nil || e.ActorID == "" || (e.ActorType != "member" && e.ActorType != "agent") {
		return
	}
	payload, ok := e.Payload.(map[string]any)
	if !ok {
		return
	}
	issueID := strFromMap(payload, "issue_id")
	if issueID == "" {
		return
	}
	started := time.Now()

	var wsID, syncID, connID, projectKey, issueType, extIssueID, nodeID, parentType, parentIssueID, parentStoryID, providerID string
	var optsRaw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT l.workspace_id::text, ps.id::text, l.connection_id::text, l.external_project_key,
		       l.external_issue_type, l.external_issue_id, COALESCE(l.external_node_id, ''),
		       COALESCE(l.external_parent_type, ''), COALESCE(l.external_parent_issue_id, ''),
		       COALESCE(l.external_parent_story_id, ''), c.provider, COALESCE(ps.sync_options, '{}'::jsonb)
		FROM pm_issue_link l
		JOIN pm_connection c ON c.id = l.connection_id
		JOIN pm_project_sync ps ON ps.connection_id = l.connection_id
			AND ps.external_project_key = l.external_project_key
			AND ps.target_workspace_id = l.workspace_id
			AND ps.sync_enabled = TRUE
			AND ps.sync_direction = 'bidirectional'
		WHERE l.issue_id = $1::uuid
		LIMIT 1
	`, issueID).Scan(&wsID, &syncID, &connID, &projectKey, &issueType, &extIssueID, &nodeID, &parentType, &parentIssueID, &parentStoryID, &providerID, &optsRaw)
	if err != nil {
		return
	}
	var opts SyncOptionsConfig
	_ = json.Unmarshal(optsRaw, &opts)
	if !opts.ShouldSyncDeleteRemote() {
		return
	}

	userID, actorExtID, _ := s.resolveOutboundActor(ctx, providerID, e.ActorType, e.ActorID, issueID, "")
	if actorExtID == "" {
		s.recordSyncLog(ctx, wsID, syncID, e.Type, issueType, issueID, extIssueID, userID, "failed", "操作人未绑定飞书项目账号", started)
		return
	}
	cfg, prov, err := s.loadConnectionAndProvider(ctx, "", connID)
	if err != nil {
		return
	}

	var delErr error
	if nodeID != "" {
		pType := parentType
		if pType == "" {
			pType = "story"
		}
		pID := parentIssueID
		if pID == "" {
			pID = parentStoryID
		}
		delErr = prov.DeleteSubTask(ctx, cfg, actorExtID, projectKey, pType, pID, extIssueID)
	} else {
		delErr = prov.DeleteWorkItem(ctx, cfg, actorExtID, projectKey, issueType, extIssueID)
		if delErr != nil {
			if abortErr := prov.AbortWorkItem(ctx, cfg, actorExtID, projectKey, issueType, extIssueID, true, "Deleted in CodeOPC"); abortErr == nil {
				delErr = nil
			}
		}
	}
	if delErr != nil {
		s.recordSyncLog(ctx, wsID, syncID, e.Type, issueType, issueID, extIssueID, userID, "failed", delErr.Error(), started)
		return
	}
	_, _ = s.pool.Exec(ctx, `DELETE FROM pm_workflow_node WHERE issue_id = $1::uuid`, issueID)
	_, _ = s.pool.Exec(ctx, `DELETE FROM pm_issue_link WHERE issue_id = $1::uuid`, issueID)
	_, _ = s.pool.Exec(ctx, `DELETE FROM pm_comment_link WHERE issue_id = $1::uuid`, issueID)
	s.recordSyncLog(ctx, wsID, syncID, e.Type, issueType, issueID, extIssueID, userID, "success", "", started)
}

// ---------- Project Create / Update / Delete Outbound Sync (Feishu Story) ----------

type outboundProjectPayload struct {
	ID          string  `json:"id"`
	Title       string  `json:"title"`
	Description *string `json:"description"`
	Status      string  `json:"status"`
	Priority    string  `json:"priority"`
	LeadType    *string `json:"lead_type"`
	LeadID      *string `json:"lead_id"`
	StartDate   *string `json:"start_date"`
	DueDate     *string `json:"due_date"`
}

func decodePayloadProject(payload map[string]any) (outboundProjectPayload, bool) {
	if payload == nil || payload["project"] == nil {
		return outboundProjectPayload{}, false
	}
	b, err := json.Marshal(payload["project"])
	if err != nil {
		return outboundProjectPayload{}, false
	}
	var proj outboundProjectPayload
	if json.Unmarshal(b, &proj) != nil || proj.ID == "" {
		return outboundProjectPayload{}, false
	}
	return proj, true
}

func (s *Service) handleProjectCreatedOutbound(ctx context.Context, e events.Event) {
	if s.pool == nil || e.ActorID == "" || (e.ActorType != "member" && e.ActorType != "agent") {
		return
	}
	payload, ok := e.Payload.(map[string]any)
	if !ok {
		return
	}
	proj, ok := decodePayloadProject(payload)
	if !ok {
		return
	}
	wsSync, err := s.loadWorkspaceBidirectionalSync(ctx, e.WorkspaceID)
	if err != nil || !wsSync.SyncOptions.ShouldSyncCreateRemote() || !hasSliceValue(wsSync.WorkItemTypes, "story") {
		return
	}
	var linked bool
	_ = s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pm_story_link WHERE project_id = $1::uuid)`, proj.ID).Scan(&linked)
	if linked {
		return
	}

	started := time.Now()
	userID, actorExtID, _ := s.resolveOutboundActor(ctx, wsSync.Provider, e.ActorType, e.ActorID, "", "")
	if actorExtID == "" {
		s.recordSyncLog(ctx, e.WorkspaceID, wsSync.SyncID, e.Type, "story", proj.ID, "", userID, "failed", "操作人未绑定飞书项目账号", started)
		return
	}
	cfg, prov, err := s.loadConnectionAndProvider(ctx, "", wsSync.ConnectionID)
	if err != nil {
		return
	}

	var owners []string
	if proj.LeadID != nil && *proj.LeadID != "" && (proj.LeadType == nil || *proj.LeadType == "member") {
		if uk := s.lookupUserExternalID(ctx, *proj.LeadID, wsSync.Provider); uk != "" {
			owners = append(owners, uk)
		}
	}
	startMsPtr, endMsPtr := datePtrToMillis(proj.StartDate, proj.DueDate)
	var startMs, endMs int64
	if startMsPtr != nil {
		startMs = *startMsPtr
	}
	if endMsPtr != nil {
		endMs = *endMsPtr
	}
	desc := ""
	if proj.Description != nil {
		desc = *proj.Description
	}
	created, createErr := prov.CreateWorkItem(ctx, cfg, actorExtID, wsSync.ExternalProjectKey, CreateWorkItemInput{
		WorkItemTypeKey: "story",
		Name:            proj.Title,
		Description:     desc,
		Priority:        proj.Priority,
		OwnerUserKeys:   owners,
		OwnerRoleID:     wsSync.OwnerRoleMapping["story"].RoleID,
		StartMs:         startMs,
		EndMs:           endMs,
		ExtraFields:     wsSync.SyncOptions.DefaultCreateFields["story"],
	})
	if createErr != nil {
		slog.Warn("pm: outbound story create failed", "project_id", proj.ID, "error", createErr)
		s.recordSyncLog(ctx, e.WorkspaceID, wsSync.SyncID, e.Type, "story", proj.ID, "", userID, "failed", createErr.Error(), started)
		return
	}

	_, _ = s.pool.Exec(ctx, `
		INSERT INTO pm_story_link (id, workspace_id, connection_id, external_project_key, external_story_id, project_id, external_url, last_sync_origin, last_local_pushed_at, sync_status, created_at, updated_at)
		VALUES ($1, $2::uuid, $3::uuid, $4, $5, $6::uuid, $7, 'local', NOW(), 'synced', NOW(), NOW())
		ON CONFLICT (connection_id, external_project_key, external_story_id) DO NOTHING
	`, dbid.NewV7(), e.WorkspaceID, wsSync.ConnectionID, wsSync.ExternalProjectKey, created.ExternalID, proj.ID, created.ExternalURL)
	s.recordSyncLog(ctx, e.WorkspaceID, wsSync.SyncID, e.Type, "story", proj.ID, created.ExternalID, userID, "success", "", started)
}

func (s *Service) handleProjectUpdatedOutbound(ctx context.Context, e events.Event) {
	if s.pool == nil || e.ActorID == "" || (e.ActorType != "member" && e.ActorType != "agent") {
		return
	}
	payload, ok := e.Payload.(map[string]any)
	if !ok {
		return
	}
	proj, ok := decodePayloadProject(payload)
	if !ok {
		return
	}
	started := time.Now()

	var wsID, syncID, connID, extProjectKey, extStoryID, providerID string
	var ownerRaw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT p.workspace_id::text, ps.id::text, sl.connection_id::text, sl.external_project_key, sl.external_story_id, c.provider,
		       COALESCE(ps.owner_role_mapping, '{}'::jsonb)
		FROM pm_story_link sl
		JOIN project p ON p.id = sl.project_id
		JOIN pm_connection c ON c.id = sl.connection_id
		JOIN pm_project_sync ps ON ps.connection_id = sl.connection_id
			AND ps.external_project_key = sl.external_project_key
			AND ps.target_workspace_id = p.workspace_id
			AND ps.sync_enabled = TRUE
			AND ps.sync_direction = 'bidirectional'
		WHERE sl.project_id = $1::uuid
		LIMIT 1
	`, proj.ID).Scan(&wsID, &syncID, &connID, &extProjectKey, &extStoryID, &providerID, &ownerRaw)
	if err != nil {
		return
	}
	userID, actorExtID, _ := s.resolveOutboundActor(ctx, providerID, e.ActorType, e.ActorID, "", "")
	if actorExtID == "" {
		msg := "操作人未绑定飞书项目账号"
		s.markStoryLinkSync(ctx, proj.ID, fmt.Errorf("%s", msg))
		s.recordSyncLog(ctx, wsID, syncID, e.Type, "story", proj.ID, extStoryID, userID, "failed", msg, started)
		return
	}
	cfg, prov, err := s.loadConnectionAndProvider(ctx, "", connID)
	if err != nil {
		return
	}

	ownerMap := map[string]OwnerRoleRule{}
	_ = json.Unmarshal(ownerRaw, &ownerMap)

	var owners []string
	if proj.LeadID != nil && *proj.LeadID != "" && (proj.LeadType == nil || *proj.LeadType == "member") {
		if uk := s.lookupUserExternalID(ctx, *proj.LeadID, providerID); uk != "" {
			owners = append(owners, uk)
		}
	}
	startMsPtr, endMsPtr := datePtrToMillis(proj.StartDate, proj.DueDate)
	upIn := UpdateWorkItemInput{
		Name:           &proj.Title,
		Description:    proj.Description,
		OwnerRoleID:    ownerMap["story"].RoleID,
		UpdateOwners:   shouldUpdateRemoteOwners(proj.LeadID != nil && *proj.LeadID != "", owners),
		OwnerUserKeys:  owners,
		UpdateSchedule: proj.StartDate != nil || proj.DueDate != nil,
		StartMs:        startMsPtr,
		EndMs:          endMsPtr,
	}
	if proj.Priority != "" {
		upIn.Priority = &proj.Priority
	}

	pushErr := prov.UpdateWorkItem(ctx, cfg, actorExtID, extProjectKey, "story", extStoryID, upIn)
	if pushErr == nil {
		switch proj.Status {
		case "cancelled":
			pushErr = prov.AbortWorkItem(ctx, cfg, actorExtID, extProjectKey, "story", extStoryID, true, "Cancelled in CodeOPC")
		case "completed":
			if snap, qErr := prov.QueryWorkflow(ctx, cfg, actorExtID, extProjectKey, "story", extStoryID, "dag_nodes"); qErr == nil && snap != nil {
				for _, n := range snap.Nodes {
					if n.Status == "in_progress" {
						_, _ = prov.PushTransition(ctx, cfg, actorExtID, TransitionRequest{
							ExternalProjectKey: extProjectKey,
							ExternalIssueType:  "story",
							ExternalIssueID:    extStoryID,
							Action:             "complete_node",
							NodeKey:            n.NodeKey,
							IdempotencyKey:     uuidString(dbid.NewV7()),
						})
					}
				}
			}
		}
	}
	s.markStoryLinkSync(ctx, proj.ID, pushErr)
	if pushErr != nil {
		slog.Warn("pm: outbound project update failed", "project_id", proj.ID, "error", pushErr)
		s.recordSyncLog(ctx, wsID, syncID, e.Type, "story", proj.ID, extStoryID, userID, "failed", pushErr.Error(), started)
		return
	}
	s.recordSyncLog(ctx, wsID, syncID, e.Type, "story", proj.ID, extStoryID, userID, "success", "", started)
}

func (s *Service) handleProjectDeletedOutbound(ctx context.Context, e events.Event) {
	if s.pool == nil || e.ActorID == "" || (e.ActorType != "member" && e.ActorType != "agent") {
		return
	}
	payload, ok := e.Payload.(map[string]any)
	if !ok {
		return
	}
	projectID := strFromMap(payload, "project_id")
	if projectID == "" {
		return
	}
	started := time.Now()

	var wsID, syncID, connID, extProjectKey, extStoryID, providerID string
	var optsRaw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT sl.workspace_id::text, ps.id::text, sl.connection_id::text, sl.external_project_key,
		       sl.external_story_id, c.provider, COALESCE(ps.sync_options, '{}'::jsonb)
		FROM pm_story_link sl
		JOIN pm_connection c ON c.id = sl.connection_id
		JOIN pm_project_sync ps ON ps.connection_id = sl.connection_id
			AND ps.external_project_key = sl.external_project_key
			AND ps.target_workspace_id = sl.workspace_id
			AND ps.sync_enabled = TRUE
			AND ps.sync_direction = 'bidirectional'
		WHERE sl.project_id = $1::uuid
		LIMIT 1
	`, projectID).Scan(&wsID, &syncID, &connID, &extProjectKey, &extStoryID, &providerID, &optsRaw)
	if err != nil {
		return
	}
	var opts SyncOptionsConfig
	_ = json.Unmarshal(optsRaw, &opts)
	if !opts.ShouldSyncDeleteRemote() {
		return
	}
	userID, actorExtID, _ := s.resolveOutboundActor(ctx, providerID, e.ActorType, e.ActorID, "", "")
	if actorExtID == "" {
		s.recordSyncLog(ctx, wsID, syncID, e.Type, "story", projectID, extStoryID, userID, "failed", "操作人未绑定飞书项目账号", started)
		return
	}
	cfg, prov, err := s.loadConnectionAndProvider(ctx, "", connID)
	if err != nil {
		return
	}
	delErr := prov.DeleteWorkItem(ctx, cfg, actorExtID, extProjectKey, "story", extStoryID)
	if delErr != nil {
		if abortErr := prov.AbortWorkItem(ctx, cfg, actorExtID, extProjectKey, "story", extStoryID, true, "Deleted in CodeOPC"); abortErr == nil {
			delErr = nil
		}
	}
	if delErr != nil {
		s.recordSyncLog(ctx, wsID, syncID, e.Type, "story", projectID, extStoryID, userID, "failed", delErr.Error(), started)
		return
	}
	_, _ = s.pool.Exec(ctx, `DELETE FROM pm_story_link WHERE project_id = $1::uuid`, projectID)
	s.recordSyncLog(ctx, wsID, syncID, e.Type, "story", projectID, extStoryID, userID, "success", "", started)
}

// ---------- Manual Retry Sync Endpoint ----------

func (s *Service) RetryIssueSync(ctx context.Context, wsID, userID, issueID string, extraFields map[string]any) (*IssueDetailView, error) {
	if s.pool == nil {
		return nil, fmt.Errorf("database unavailable")
	}
	if !s.isWorkspaceMember(ctx, wsID, userID) {
		return nil, fmt.Errorf("无权访问该工作区")
	}
	wsSync, err := s.loadWorkspaceBidirectionalSync(ctx, wsID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("该工作区未开启双向同步")
		}
		return nil, err
	}
	actorExtID, err := s.requireActorUserKey(ctx, userID, wsSync.Provider)
	if err != nil {
		return nil, &TransitionValidationError{Message: err.Error(), Code: "user_not_bound"}
	}

	var exists bool
	_ = s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pm_issue_link WHERE issue_id = $1::uuid)`, issueID).Scan(&exists)
	if !exists {
		if createErr := s.syncCreateIssueToRemote(ctx, wsID, issueID, "member", userID, extraFields); createErr != nil {
			return nil, createErr
		}
		return s.GetIssueDetail(ctx, wsID, userID, issueID, false)
	}

	var connID, projectKey, issueType, extIssueID, nodeID, parentType, parentIssueID, parentStoryID string
	var title, desc, status, priority string
	var assigneeType, assigneeID, projectID *string
	var startDate, dueDate *time.Time
	err = s.pool.QueryRow(ctx, `
		SELECT l.connection_id::text, l.external_project_key, l.external_issue_type, l.external_issue_id,
		       COALESCE(l.external_node_id, ''), COALESCE(l.external_parent_type, ''),
		       COALESCE(l.external_parent_issue_id, ''), COALESCE(l.external_parent_story_id, ''),
		       i.title, COALESCE(i.description, ''), i.status, i.priority,
		       i.assignee_type, i.assignee_id::text, i.project_id::text, i.start_date, i.due_date
		FROM pm_issue_link l
		JOIN issue i ON i.id = l.issue_id
		WHERE l.issue_id = $1::uuid AND l.workspace_id = $2::uuid
		LIMIT 1
	`, issueID, wsID).Scan(&connID, &projectKey, &issueType, &extIssueID, &nodeID, &parentType, &parentIssueID, &parentStoryID,
		&title, &desc, &status, &priority, &assigneeType, &assigneeID, &projectID, &startDate, &dueDate)
	if err != nil {
		return nil, err
	}
	cfg, prov, err := s.loadConnectionAndProvider(ctx, "", connID)
	if err != nil {
		return nil, err
	}

	started := time.Now()
	var assignees []string
	if assigneeID != nil && *assigneeID != "" && (assigneeType == nil || *assigneeType == "member") {
		if uk := s.lookupUserExternalID(ctx, *assigneeID, wsSync.Provider); uk != "" {
			assignees = append(assignees, uk)
		}
	}
	var startMsPtr, endMsPtr *int64
	if startDate != nil {
		ms := startDate.UnixMilli()
		startMsPtr = &ms
	}
	if dueDate != nil {
		ms := dueDate.Add(24*time.Hour - time.Millisecond).UnixMilli()
		endMsPtr = &ms
	}

	var pushErr error
	if nodeID != "" {
		pType := parentType
		if pType == "" {
			pType = "story"
		}
		pID := parentIssueID
		if pID == "" {
			pID = parentStoryID
		}
		subIn := SubTaskUpdateInput{
			Name:            &title,
			Note:            &desc,
			UpdateAssignees: len(assignees) > 0,
			AssigneeKeys:    assignees,
			UpdateSchedule:  startMsPtr != nil || endMsPtr != nil,
		}
		if startMsPtr != nil {
			subIn.StartMs = *startMsPtr
		}
		if endMsPtr != nil {
			subIn.EndMs = *endMsPtr
		}
		pushErr = prov.UpdateSubTask(ctx, cfg, actorExtID, projectKey, pType, pID, nodeID, extIssueID, subIn)
		if pushErr == nil {
			_, pushErr = s.pushIssueStatusOutbound(
				ctx, cfg, prov,
				wsID, actorExtID, projectKey, issueID, issueType, extIssueID,
				nodeID, parentType, parentIssueID, parentStoryID,
				status, "", wsSync.WorkflowModeByType, wsSync.StatusMapping, extraFields,
			)
		}
	} else {
		upIn := UpdateWorkItemInput{
			Name:           &title,
			Description:    &desc,
			Priority:       &priority,
			OwnerRoleID:    wsSync.OwnerRoleMapping[issueType].RoleID,
			UpdateOwners:   len(assignees) > 0,
			OwnerUserKeys:  assignees,
			UpdateSchedule: startMsPtr != nil || endMsPtr != nil,
			StartMs:        startMsPtr,
			EndMs:          endMsPtr,
			ExtraFields:    extraFields,
		}
		if projectID != nil && *projectID != "" {
			var linkedStoryID string
			if s.pool.QueryRow(ctx, `SELECT external_story_id FROM pm_story_link WHERE project_id = $1::uuid AND connection_id = $2::uuid`, *projectID, connID).Scan(&linkedStoryID) == nil && linkedStoryID != "" {
				upIn.ParentStoryExternalID = &linkedStoryID
			}
		}
		pushErr = prov.UpdateWorkItem(ctx, cfg, actorExtID, projectKey, issueType, extIssueID, upIn)
		if pushErr == nil {
			_, pushErr = s.pushIssueStatusOutbound(
				ctx, cfg, prov,
				wsID, actorExtID, projectKey, issueID, issueType, extIssueID,
				"", parentType, parentIssueID, parentStoryID,
				status, "", wsSync.WorkflowModeByType, wsSync.StatusMapping, extraFields,
			)
		}
	}

	s.markIssueLinkSync(ctx, issueID, pushErr)
	if pushErr != nil {
		s.recordSyncLog(ctx, wsID, wsSync.SyncID, "issue:retry_sync", issueType, issueID, extIssueID, userID, "failed", pushErr.Error(), started)
		return nil, pushErr
	}
	s.recordSyncLog(ctx, wsID, wsSync.SyncID, "issue:retry_sync", issueType, issueID, extIssueID, userID, "success", "", started)
	return s.GetIssueDetail(ctx, wsID, userID, issueID, true)
}
