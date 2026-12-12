package pm

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

type outboundIssuePayload struct {
	ID          string  `json:"id"`
	Title       string  `json:"title"`
	Description *string `json:"description"`
	Status      string  `json:"status"`
	StartDate   *string `json:"start_date"`
	DueDate     *string `json:"due_date"`
	ProjectID   *string `json:"project_id"`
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

func flagTrue(payload map[string]any, key string) bool {
	v, _ := payload[key].(bool)
	return v
}

// handleIssueUpdatedOutbound writes local member edits on linked issues back to the external PM provider.
func (s *Service) handleIssueUpdatedOutbound(ctx context.Context, e events.Event) {
	if e.ActorType != "member" || e.ActorID == "" || s.pool == nil {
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
	if !flagTrue(payload, "title_changed") && !flagTrue(payload, "description_changed") &&
		!flagTrue(payload, "status_changed") && !flagTrue(payload, "start_date_changed") && !flagTrue(payload, "due_date_changed") {
		return
	}

	var connID, projectKey, issueType, extIssueID, providerID string
	var stRaw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT l.connection_id::text, l.external_project_key, l.external_issue_type, l.external_issue_id,
		       c.provider, COALESCE(ps.status_mapping, '{}'::jsonb)
		FROM pm_issue_link l
		JOIN issue i ON i.id = l.issue_id
		JOIN pm_connection c ON c.id = l.connection_id
		JOIN pm_project_sync ps ON ps.connection_id = l.connection_id
			AND ps.external_project_key = l.external_project_key
			AND ps.target_workspace_id = i.workspace_id
			AND ps.sync_enabled = TRUE
		WHERE l.issue_id = $1::uuid
		LIMIT 1
	`, issueID).Scan(&connID, &projectKey, &issueType, &extIssueID, &providerID, &stRaw)
	if err != nil {
		return
	}
	actorExtID := s.lookupUserExternalID(ctx, e.ActorID, providerID)
	if actorExtID == "" {
		slog.Warn("pm: outbound issue update skipped, actor not bound", "issue_id", issueID, "user_id", e.ActorID)
		return
	}
	cfg, prov, err := s.loadConnectionAndProvider(ctx, "", connID)
	if err != nil {
		return
	}

	if flagTrue(payload, "title_changed") || flagTrue(payload, "description_changed") ||
		flagTrue(payload, "start_date_changed") || flagTrue(payload, "due_date_changed") {
		fields := map[string]any{}
		if flagTrue(payload, "title_changed") {
			fields["name"] = iss.Title
		}
		if flagTrue(payload, "description_changed") && iss.Description != nil {
			fields["description"] = *iss.Description
		}
		if flagTrue(payload, "start_date_changed") || flagTrue(payload, "due_date_changed") {
			var startMs, endMs int64
			if iss.StartDate != nil {
				if t, pErr := time.ParseInLocation("2006-01-02", *iss.StartDate, cnZone); pErr == nil {
					startMs = t.UnixMilli()
				}
			}
			if iss.DueDate != nil {
				if t, pErr := time.ParseInLocation("2006-01-02", *iss.DueDate, cnZone); pErr == nil {
					endMs = t.Add(24*time.Hour - time.Millisecond).UnixMilli()
				}
			}
			fields["schedule"] = map[string]any{"start_time": startMs, "end_time": endMs}
		}
		if err := prov.UpdateWorkItem(ctx, cfg, actorExtID, projectKey, issueType, extIssueID, fields); err != nil {
			slog.Warn("pm: outbound UpdateWorkItem failed", "issue_id", issueID, "error", err)
		}
	}

	if flagTrue(payload, "status_changed") {
		statusMap := map[string]TypeStatusMapping{}
		_ = json.Unmarshal(stRaw, &statusMap)
		outboundState := statusMap[issueType].Outbound[iss.Status]
		if outboundState != "" {
			if _, err := prov.PushStatus(ctx, cfg, actorExtID, TransitionRequest{
				ExternalProjectKey: projectKey, ExternalIssueType: issueType, ExternalIssueID: extIssueID,
				Action: "transition_state", TargetState: outboundState, IdempotencyKey: uuidString(dbid.NewV7()),
			}); err != nil {
				slog.Warn("pm: outbound PushStatus failed", "issue_id", issueID, "error", err)
			}
		} else if iss.Status == "done" {
			// DAG workflow: complete the currently active node when the local task is marked done.
			if detail, dErr := s.GetIssueDetail(ctx, e.WorkspaceID, issueID); dErr == nil {
				for _, n := range detail.Nodes {
					if n.Status == "in_progress" {
						_, _ = prov.PushTransition(ctx, cfg, actorExtID, TransitionRequest{
							ExternalProjectKey: projectKey, ExternalIssueType: issueType, ExternalIssueID: extIssueID,
							Action: "complete_node", NodeKey: n.NodeKey, IdempotencyKey: uuidString(dbid.NewV7()),
						})
						break
					}
				}
			}
		}
	}
	_, _ = s.pool.Exec(ctx, `UPDATE pm_issue_link SET last_sync_origin = 'local', updated_at = NOW() WHERE issue_id = $1::uuid`, issueID)
}

// handleProjectUpdatedOutbound writes local project edits back to the linked Feishu story.
func (s *Service) handleProjectUpdatedOutbound(ctx context.Context, e events.Event) {
	if e.ActorType != "member" || e.ActorID == "" || s.pool == nil {
		return
	}
	payload, ok := e.Payload.(map[string]any)
	if !ok || payload["project"] == nil {
		return
	}
	b, err := json.Marshal(payload["project"])
	if err != nil {
		return
	}
	var proj struct {
		ID          string  `json:"id"`
		Title       string  `json:"title"`
		Description *string `json:"description"`
		StartDate   *string `json:"start_date"`
		DueDate     *string `json:"due_date"`
	}
	if json.Unmarshal(b, &proj) != nil || proj.ID == "" {
		return
	}
	var connID, extProjectKey, extStoryID, providerID string
	err = s.pool.QueryRow(ctx, `
		SELECT sl.connection_id::text, sl.external_project_key, sl.external_story_id, c.provider
		FROM pm_story_link sl
		JOIN project p ON p.id = sl.project_id
		JOIN pm_connection c ON c.id = sl.connection_id
		JOIN pm_project_sync ps ON ps.connection_id = sl.connection_id
			AND ps.external_project_key = sl.external_project_key
			AND ps.target_workspace_id = p.workspace_id
			AND ps.sync_enabled = TRUE
		WHERE sl.project_id = $1::uuid
	`, proj.ID).Scan(&connID, &extProjectKey, &extStoryID, &providerID)
	if err != nil {
		return
	}
	actorExtID := s.lookupUserExternalID(ctx, e.ActorID, providerID)
	if actorExtID == "" {
		return
	}
	cfg, prov, err := s.loadConnectionAndProvider(ctx, "", connID)
	if err != nil {
		return
	}
	fields := map[string]any{"name": proj.Title}
	if proj.Description != nil {
		fields["description"] = *proj.Description
	}
	var startMs, endMs int64
	if proj.StartDate != nil {
		if t, pErr := time.ParseInLocation("2006-01-02", *proj.StartDate, cnZone); pErr == nil {
			startMs = t.UnixMilli()
		}
	}
	if proj.DueDate != nil {
		if t, pErr := time.ParseInLocation("2006-01-02", *proj.DueDate, cnZone); pErr == nil {
			endMs = t.Add(24*time.Hour - time.Millisecond).UnixMilli()
		}
	}
	if startMs > 0 || endMs > 0 {
		fields["schedule"] = map[string]any{"start_time": startMs, "end_time": endMs}
	}
	if err := prov.UpdateWorkItem(ctx, cfg, actorExtID, extProjectKey, "story", extStoryID, fields); err != nil {
		slog.Warn("pm: outbound project update failed", "project_id", proj.ID, "error", err)
	}
}

// handleIssueCreatedOutbound creates a sub-task in Feishu when a member adds a task inside a story-linked project.
func (s *Service) handleIssueCreatedOutbound(ctx context.Context, e events.Event) {
	if e.ActorType != "member" || e.ActorID == "" || s.pool == nil {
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
	var exists bool
	_ = s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pm_issue_link WHERE issue_id = $1::uuid)`, issueID).Scan(&exists)
	if exists {
		return
	}

	var wsID, title, desc, providerID, actorExtID string
	var projectID *string
	var startDate, dueDate *time.Time
	var assigneeID *string
	err := s.pool.QueryRow(ctx, `
		SELECT i.workspace_id::text, i.title, COALESCE(i.description, ''), i.project_id::text,
		       i.start_date, i.due_date, i.assignee_id::text, c.provider
		FROM issue i
		JOIN pm_project_sync ps ON ps.target_workspace_id = i.workspace_id AND ps.sync_enabled = TRUE
		JOIN pm_connection c ON c.id = ps.connection_id
		WHERE i.id = $1::uuid
		LIMIT 1
	`, issueID).Scan(&wsID, &title, &desc, &projectID, &startDate, &dueDate, &assigneeID, &providerID)
	if err != nil || projectID == nil {
		return
	}
	actorExtID = s.lookupUserExternalID(ctx, e.ActorID, providerID)
	if actorExtID == "" {
		return
	}
	var connID, extProjectKey, extStoryID string
	if scanErr := s.pool.QueryRow(ctx, `
		SELECT ps.connection_id::text, ps.external_project_key, sl.external_story_id
		FROM pm_project_sync ps
		JOIN pm_story_link sl ON sl.connection_id = ps.connection_id AND sl.external_project_key = ps.external_project_key
		WHERE ps.target_workspace_id = $1::uuid AND sl.project_id = $2::uuid AND ps.sync_enabled = TRUE
		LIMIT 1
	`, wsID, *projectID).Scan(&connID, &extProjectKey, &extStoryID); scanErr != nil {
		return
	}
	cfg, prov, err := s.loadConnectionAndProvider(ctx, "", connID)
	if err != nil {
		return
	}
	var startMs, endMs int64
	if startDate != nil {
		startMs = startDate.UnixMilli()
	}
	if dueDate != nil {
		endMs = dueDate.Add(24*time.Hour - time.Millisecond).UnixMilli()
	}
	var assignees []string
	if assigneeID != nil && *assigneeID != "" {
		if uk := s.lookupUserExternalID(ctx, *assigneeID, providerID); uk != "" {
			assignees = append(assignees, uk)
		}
	}
	extID, err := prov.CreateSubTask(ctx, cfg, actorExtID, extProjectKey, extStoryID, title, desc, assignees, startMs, endMs)
	if err != nil {
		slog.Warn("pm: outbound CreateSubTask failed", "issue_id", issueID, "error", err)
		return
	}
	_, _ = s.pool.Exec(ctx, `
		INSERT INTO pm_issue_link (id, workspace_id, issue_id, connection_id, external_project_key, external_issue_type, external_issue_id, external_parent_story_id, external_parent_issue_id, last_sync_origin, sync_status, created_at, updated_at)
		VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5, 'sub_task', $6, $7, $7, 'local', 'synced', NOW(), NOW())
		ON CONFLICT (connection_id, external_project_key, external_issue_id) DO NOTHING
	`, dbid.NewV7(), wsID, issueID, connID, extProjectKey, extID, extStoryID)
}
