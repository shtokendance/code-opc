package pm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/issueworkflow"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// CreateStatusPrefix marks a wizard status-mapping value as "create a new workspace status".
const CreateStatusPrefix = "__create__:"

func (s *Service) syncSprints(ctx context.Context, wsID, connID, actorID, providerID, extProjectKey string) error {
	cfg, prov, err := s.loadConnectionAndProvider(ctx, "", connID)
	if err != nil {
		return err
	}
	uk, err := s.requireActorUserKey(ctx, actorID, providerID)
	if err != nil {
		return err
	}
	sprints, err := prov.PullSprints(ctx, cfg, uk, extProjectKey)
	if err != nil {
		return err
	}
	for _, sp := range sprints {
		if sp.ExternalSprintID == "" {
			continue
		}
		_, err := s.pool.Exec(ctx, `
			INSERT INTO pm_sprint (id, workspace_id, connection_id, external_project_key, external_sprint_id, name, status, start_date, end_date, created_at, updated_at)
			VALUES ($1, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9, NOW(), NOW())
			ON CONFLICT (connection_id, external_project_key, external_sprint_id)
			DO UPDATE SET name = EXCLUDED.name, status = EXCLUDED.status, start_date = EXCLUDED.start_date, end_date = EXCLUDED.end_date, updated_at = NOW()
		`, dbid.NewV7(), wsID, connID, extProjectKey, sp.ExternalSprintID, sp.Name, sp.Status, sp.StartAt, sp.EndAt)
		if err != nil {
			return err
		}
	}
	_, _ = s.pool.Exec(ctx, `
		UPDATE pm_sprint sp SET issue_count = (
			SELECT COUNT(*) FROM issue i WHERE i.sprint_id = sp.id
		), updated_at = NOW()
		WHERE sp.workspace_id = $1::uuid AND sp.connection_id = $2::uuid
	`, wsID, connID)
	return nil
}

func (s *Service) resolveSprintUUID(ctx context.Context, connID, extProjectKey, externalSprintID string) (pgtype.UUID, bool) {
	var id pgtype.UUID
	if externalSprintID == "" {
		return id, false
	}
	err := s.pool.QueryRow(ctx, `
		SELECT id FROM pm_sprint WHERE connection_id = $1::uuid AND external_project_key = $2 AND external_sprint_id = $3
	`, connID, extProjectKey, externalSprintID).Scan(&id)
	return id, err == nil
}

func (s *Service) repairStoredParentLinks(ctx context.Context, connID, extProjectKey string) {
	if s.pool == nil {
		return
	}
	_, _ = s.pool.Exec(ctx, `
		UPDATE pm_issue_link
		SET
			external_parent_issue_id = COALESCE(
				NULLIF(external_parent_issue_id, ''),
				CASE
					WHEN external_issue_type = 'sub_task'
					 AND jsonb_typeof(remote_fields->'linked_work_item') IN ('string', 'number')
					 AND NULLIF(BTRIM(remote_fields->>'linked_work_item'), '') IS NOT NULL
					 AND BTRIM(remote_fields->>'linked_work_item') <> '0'
					THEN BTRIM(remote_fields->>'linked_work_item')
					WHEN external_issue_type = 'issue'
					 AND jsonb_typeof(remote_fields->'_field_linked_story') IN ('string', 'number')
					 AND NULLIF(BTRIM(remote_fields->>'_field_linked_story'), '') IS NOT NULL
					 AND BTRIM(remote_fields->>'_field_linked_story') <> '0'
					THEN BTRIM(remote_fields->>'_field_linked_story')
					ELSE ''
				END
			),
			external_parent_story_id = COALESCE(
				NULLIF(external_parent_story_id, ''),
				CASE
					WHEN external_issue_type = 'sub_task'
					 AND jsonb_typeof(remote_fields->'linked_work_item') IN ('string', 'number')
					 AND NULLIF(BTRIM(remote_fields->>'linked_work_item'), '') IS NOT NULL
					 AND BTRIM(remote_fields->>'linked_work_item') <> '0'
					THEN BTRIM(remote_fields->>'linked_work_item')
					WHEN external_issue_type = 'issue'
					 AND jsonb_typeof(remote_fields->'_field_linked_story') IN ('string', 'number')
					 AND NULLIF(BTRIM(remote_fields->>'_field_linked_story'), '') IS NOT NULL
					 AND BTRIM(remote_fields->>'_field_linked_story') <> '0'
					THEN BTRIM(remote_fields->>'_field_linked_story')
					ELSE ''
				END
			),
			external_node_id = COALESCE(
				NULLIF(external_node_id, ''),
				CASE
					WHEN jsonb_typeof(remote_fields->'related_node') = 'string'
					 AND NULLIF(BTRIM(remote_fields->>'related_node'), '') IS NOT NULL THEN
						CASE
							WHEN jsonb_typeof(remote_fields->'linked_work_item') IN ('string', 'number')
							 AND NULLIF(BTRIM(remote_fields->>'linked_work_item'), '') IS NOT NULL
							 AND BTRIM(remote_fields->>'related_node') LIKE ('node_%_' || BTRIM(remote_fields->>'linked_work_item'))
							THEN regexp_replace(
								regexp_replace(BTRIM(remote_fields->>'related_node'), '^node_', ''),
								'_' || BTRIM(remote_fields->>'linked_work_item') || '$',
								''
							)
							ELSE regexp_replace(
								regexp_replace(BTRIM(remote_fields->>'related_node'), '^node_', ''),
								'_[0-9]{6,}$',
								''
							)
						END
					ELSE ''
				END
			),
			external_parent_type = COALESCE(
				NULLIF(external_parent_type, ''),
				CASE
					WHEN external_issue_type = 'sub_task'
					 AND (
						(jsonb_typeof(remote_fields->'related_node') = 'string' AND NULLIF(BTRIM(remote_fields->>'related_node'), '') IS NOT NULL)
						OR (jsonb_typeof(remote_fields->'linked_work_item') IN ('string', 'number') AND NULLIF(BTRIM(remote_fields->>'linked_work_item'), '') IS NOT NULL AND BTRIM(remote_fields->>'linked_work_item') <> '0')
					 )
					THEN 'story'
					ELSE ''
				END
			),
			updated_at = NOW()
		WHERE connection_id = $1::uuid
		  AND external_project_key = $2
		  AND (
			(external_parent_issue_id = '' AND (
				(external_issue_type = 'sub_task' AND jsonb_typeof(remote_fields->'linked_work_item') IN ('string', 'number') AND NULLIF(BTRIM(remote_fields->>'linked_work_item'), '') IS NOT NULL AND BTRIM(remote_fields->>'linked_work_item') <> '0')
				OR (external_issue_type = 'issue' AND jsonb_typeof(remote_fields->'_field_linked_story') IN ('string', 'number') AND NULLIF(BTRIM(remote_fields->>'_field_linked_story'), '') IS NOT NULL AND BTRIM(remote_fields->>'_field_linked_story') <> '0')
			))
			OR (external_parent_story_id = '' AND (
				(external_issue_type = 'sub_task' AND jsonb_typeof(remote_fields->'linked_work_item') IN ('string', 'number') AND NULLIF(BTRIM(remote_fields->>'linked_work_item'), '') IS NOT NULL AND BTRIM(remote_fields->>'linked_work_item') <> '0')
				OR (external_issue_type = 'issue' AND jsonb_typeof(remote_fields->'_field_linked_story') IN ('string', 'number') AND NULLIF(BTRIM(remote_fields->>'_field_linked_story'), '') IS NOT NULL AND BTRIM(remote_fields->>'_field_linked_story') <> '0')
			))
			OR (external_node_id = '' AND jsonb_typeof(remote_fields->'related_node') = 'string' AND NULLIF(BTRIM(remote_fields->>'related_node'), '') IS NOT NULL)
			OR (external_parent_type = '' AND external_issue_type = 'sub_task' AND (
				(jsonb_typeof(remote_fields->'related_node') = 'string' AND NULLIF(BTRIM(remote_fields->>'related_node'), '') IS NOT NULL)
				OR (jsonb_typeof(remote_fields->'linked_work_item') IN ('string', 'number') AND NULLIF(BTRIM(remote_fields->>'linked_work_item'), '') IS NOT NULL AND BTRIM(remote_fields->>'linked_work_item') <> '0')
			))
		  )
	`, connID, extProjectKey)
}

func (s *Service) backfillParentIssues(ctx context.Context, connID, extProjectKey string) {
	if s.pool == nil {
		return
	}
	_, _ = s.pool.Exec(ctx, `
		UPDATE issue i
		SET parent_issue_id = parent_link.issue_id,
		    project_id = COALESCE(i.project_id, parent_issue.project_id),
		    sprint_id = COALESCE(i.sprint_id, parent_issue.sprint_id),
		    updated_at = NOW()
		FROM pm_issue_link child_link
		JOIN pm_issue_link parent_link
		  ON parent_link.connection_id = child_link.connection_id
		 AND parent_link.external_project_key = child_link.external_project_key
		 AND parent_link.external_issue_id = COALESCE(NULLIF(child_link.external_parent_issue_id, ''), child_link.external_parent_story_id)
		JOIN issue parent_issue
		  ON parent_issue.id = parent_link.issue_id
		WHERE i.id = child_link.issue_id
		  AND child_link.connection_id = $1::uuid
		  AND child_link.external_project_key = $2
		  AND COALESCE(NULLIF(child_link.external_parent_issue_id, ''), child_link.external_parent_story_id) <> ''
		  AND parent_link.issue_id <> i.id
		  AND (
			i.parent_issue_id IS DISTINCT FROM parent_link.issue_id
			OR (i.project_id IS NULL AND parent_issue.project_id IS NOT NULL)
			OR (i.sprint_id IS NULL AND parent_issue.sprint_id IS NOT NULL)
		  )
	`, connID, extProjectKey)

	_, _ = s.pool.Exec(ctx, `
		UPDATE issue i
		SET project_id = COALESCE(i.project_id, sl.project_id),
		    parent_issue_id = COALESCE(i.parent_issue_id, CASE WHEN sl.root_issue_id <> i.id THEN sl.root_issue_id ELSE NULL END),
		    updated_at = NOW()
		FROM pm_issue_link child_link
		JOIN pm_story_link sl
		  ON sl.connection_id = child_link.connection_id
		 AND sl.external_project_key = child_link.external_project_key
		 AND sl.external_story_id = COALESCE(NULLIF(child_link.external_parent_story_id, ''), child_link.external_parent_issue_id)
		WHERE i.id = child_link.issue_id
		  AND child_link.connection_id = $1::uuid
		  AND child_link.external_project_key = $2
		  AND COALESCE(NULLIF(child_link.external_parent_story_id, ''), child_link.external_parent_issue_id) <> ''
		  AND (
			(i.project_id IS NULL AND sl.project_id IS NOT NULL)
			OR (i.parent_issue_id IS NULL AND sl.root_issue_id IS NOT NULL AND sl.root_issue_id <> i.id)
		  )
	`, connID, extProjectKey)
}

func (s *Service) backfillSprintLinks(ctx context.Context, wsID, connID, extProjectKey string) {
	if s.pool == nil {
		return
	}
	steps := []struct {
		name string
		sql  string
		args []any
	}{
		{
			name: "link_from_remote_fields",
			sql: `
				UPDATE pm_issue_link l
				SET sprint_id = matched.sprint_id,
				    updated_at = NOW()
				FROM (
					SELECT DISTINCT ON (l2.id) l2.id AS link_id, sp.id AS sprint_id
					FROM pm_issue_link l2
					CROSS JOIN LATERAL jsonb_each(l2.remote_fields) AS kv(k, v)
					JOIN pm_sprint sp
					  ON sp.connection_id = l2.connection_id
					 AND sp.external_project_key = l2.external_project_key
					 AND sp.external_sprint_id = BTRIM(kv.v #>> '{}')
					WHERE l2.connection_id = $1::uuid
					  AND l2.external_project_key = $2
					  AND l2.sprint_id IS NULL
					  AND l2.external_issue_type <> 'sprint'
					  AND jsonb_typeof(l2.remote_fields) = 'object'
					  AND (kv.k = 'sprint' OR kv.k LIKE 'field_%')
					  AND jsonb_typeof(kv.v) IN ('string', 'number')
					  AND NULLIF(BTRIM(kv.v #>> '{}'), '') IS NOT NULL
					ORDER BY l2.id, CASE WHEN kv.k = 'sprint' THEN 0 ELSE 1 END, kv.k
				) matched
				WHERE l.id = matched.link_id
			`,
			args: []any{connID, extProjectKey},
		},
		{
			name: "sync_issue_from_link",
			sql: `
				UPDATE issue i
				SET sprint_id = l.sprint_id,
				    updated_at = NOW()
				FROM pm_issue_link l
				WHERE l.issue_id = i.id
				  AND l.connection_id = $1::uuid
				  AND l.external_project_key = $2
				  AND l.sprint_id IS NOT NULL
				  AND (
					i.sprint_id IS NULL
					OR (COALESCE(l.last_sync_origin, 'remote') <> 'local' AND i.sprint_id IS DISTINCT FROM l.sprint_id)
				  )
			`,
			args: []any{connID, extProjectKey},
		},
		{
			name: "inherit_parent_sprint",
			sql: `
				UPDATE issue i
				SET sprint_id = parent.sprint_id,
				    updated_at = NOW()
				FROM pm_issue_link child_link, issue parent
				WHERE i.id = child_link.issue_id
				  AND parent.id = i.parent_issue_id
				  AND child_link.connection_id = $1::uuid
				  AND child_link.external_project_key = $2
				  AND parent.sprint_id IS NOT NULL
				  AND (
					i.sprint_id IS NULL
					OR (
						COALESCE(child_link.last_sync_origin, 'remote') <> 'local'
						AND child_link.external_issue_type IN ('sub_task', 'issue')
						AND child_link.sprint_id IS NULL
						AND i.sprint_id IS DISTINCT FROM parent.sprint_id
					)
				  )
			`,
			args: []any{connID, extProjectKey},
		},
		{
			name: "inherit_project_root_sprint",
			sql: `
				UPDATE issue i
				SET sprint_id = root.sprint_id,
				    updated_at = NOW()
				FROM pm_story_link sl
				JOIN issue root ON root.id = sl.root_issue_id
				WHERE i.project_id = sl.project_id
				  AND sl.connection_id = $1::uuid
				  AND sl.external_project_key = $2
				  AND i.sprint_id IS NULL
				  AND root.sprint_id IS NOT NULL
			`,
			args: []any{connID, extProjectKey},
		},
		{
			name: "mirror_link_from_issue",
			sql: `
				UPDATE pm_issue_link l
				SET sprint_id = i.sprint_id,
				    updated_at = NOW()
				FROM issue i
				WHERE l.issue_id = i.id
				  AND l.connection_id = $1::uuid
				  AND l.external_project_key = $2
				  AND l.sprint_id IS NULL
				  AND i.sprint_id IS NOT NULL
			`,
			args: []any{connID, extProjectKey},
		},
		{
			name: "recount_sprints",
			sql: `
				UPDATE pm_sprint sp
				SET issue_count = (
					SELECT COUNT(*) FROM issue i WHERE i.sprint_id = sp.id
				), updated_at = NOW()
				WHERE sp.workspace_id = $1::uuid
				  AND sp.connection_id = $2::uuid
			`,
			args: []any{wsID, connID},
		},
	}
	for _, st := range steps {
		if _, err := s.pool.Exec(ctx, st.sql, st.args...); err != nil {
			slog.Warn("pm: backfill sprint links step failed", "step", st.name, "project_key", extProjectKey, "error", err)
		}
	}
}

// ListWorkspaceStatuses returns the active issue status catalog of a target workspace (owner/admin/member).
func (s *Service) ListWorkspaceStatuses(ctx context.Context, userID, wsID string) ([]WorkspaceStatusView, error) {
	if !s.isWorkspaceMember(ctx, wsID, userID) {
		return nil, fmt.Errorf("无权访问该工作区")
	}
	rows, err := s.pool.Query(ctx, `
		SELECT key, name, category, COALESCE(color, ''), is_system
		FROM issue_status
		WHERE workspace_id = $1::uuid AND archived_at IS NULL
		ORDER BY position ASC
	`, wsID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WorkspaceStatusView{}
	for rows.Next() {
		var v WorkspaceStatusView
		if err := rows.Scan(&v.Key, &v.Name, &v.Category, &v.Color, &v.IsSystem); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Service) CreateWorkspaceSprint(ctx context.Context, userID, wsID string, in CreateSprintInput) (*SprintView, error) {
	if !s.isWorkspaceMember(ctx, wsID, userID) {
		return nil, fmt.Errorf("无权访问该工作区")
	}
	if strings.TrimSpace(in.Name) == "" {
		return nil, fmt.Errorf("请填写迭代名称")
	}
	var connID, extProjectKey, providerID, actorID, syncDir string
	err := s.pool.QueryRow(ctx, `
		SELECT ps.connection_id::text, ps.external_project_key, c.provider,
		       COALESCE(ps.sync_actor_user_id::text, ps.created_by::text), ps.sync_direction
		FROM pm_project_sync ps JOIN pm_connection c ON c.id = ps.connection_id
		WHERE ps.target_workspace_id = $1::uuid AND ps.sync_enabled = TRUE
		ORDER BY CASE WHEN ps.sync_direction = 'bidirectional' THEN 0 ELSE 1 END, ps.created_at ASC LIMIT 1
	`, wsID).Scan(&connID, &extProjectKey, &providerID, &actorID, &syncDir)
	if err != nil {
		return nil, fmt.Errorf("该工作区未绑定飞书项目空间")
	}
	if syncDir != "bidirectional" {
		return nil, fmt.Errorf("该工作区未开启飞书项目双向同步，无法同步新建迭代")
	}
	uk, err := s.requireActorUserKey(ctx, userID, providerID)
	if err != nil {
		return nil, err
	}
	cfg, prov, err := s.loadConnectionAndProvider(ctx, "", connID)
	if err != nil {
		return nil, err
	}
	sp, err := prov.CreateSprint(ctx, cfg, uk, extProjectKey, in)
	if err != nil {
		return nil, fmt.Errorf("同步创建飞书迭代失败: %w", err)
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO pm_sprint (id, workspace_id, connection_id, external_project_key, external_sprint_id, name, status, start_date, end_date, created_at, updated_at)
		VALUES ($1, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9, NOW(), NOW())
		ON CONFLICT (connection_id, external_project_key, external_sprint_id)
		DO UPDATE SET name = EXCLUDED.name, start_date = EXCLUDED.start_date, end_date = EXCLUDED.end_date, updated_at = NOW()
	`, dbid.NewV7(), wsID, connID, extProjectKey, sp.ExternalSprintID, sp.Name, sp.Status, sp.StartAt, sp.EndAt)
	if err != nil {
		return nil, err
	}
	var v SprintView
	_ = s.pool.QueryRow(ctx, `SELECT id::text, name, status, start_date, end_date, 0 FROM pm_sprint WHERE connection_id = $1::uuid AND external_project_key = $2 AND external_sprint_id = $3`, connID, extProjectKey, sp.ExternalSprintID).Scan(&v.ID, &v.Name, &v.Status, &v.StartAt, &v.EndAt, &v.IssueCount)
	_ = actorID
	return &v, nil
}

// GetWorkspaceBinding reports whether the workspace has an enabled external PM provider mapping.
func (s *Service) GetWorkspaceBinding(ctx context.Context, userID, wsID string) (map[string]any, error) {
	if !s.isWorkspaceMember(ctx, wsID, userID) {
		return nil, fmt.Errorf("无权访问该工作区")
	}
	var providerID, syncDir string
	err := s.pool.QueryRow(ctx, `
		SELECT c.provider, ps.sync_direction
		FROM pm_project_sync ps
		JOIN pm_connection c ON c.id = ps.connection_id
		WHERE ps.target_workspace_id = $1::uuid AND ps.sync_enabled = TRUE
		ORDER BY CASE WHEN ps.sync_direction = 'bidirectional' THEN 0 ELSE 1 END, ps.created_at ASC LIMIT 1
	`, wsID).Scan(&providerID, &syncDir)
	if err != nil {
		return map[string]any{"bound": false, "provider": "", "sync_direction": "", "bidirectional": false}, nil
	}
	return map[string]any{
		"bound":          true,
		"provider":       providerID,
		"sync_direction": syncDir,
		"bidirectional":  syncDir == "bidirectional",
	}, nil
}

func (s *Service) ListWorkspaceSprints(ctx context.Context, userID, wsID string) ([]SprintView, error) {
	if !s.isWorkspaceMember(ctx, wsID, userID) {
		return nil, fmt.Errorf("无权访问该工作区")
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, name, status, start_date, end_date,
		       (SELECT COUNT(*) FROM issue i WHERE i.sprint_id = pm_sprint.id) AS issue_count
		FROM pm_sprint
		WHERE workspace_id = $1::uuid
		ORDER BY CASE status WHEN 'active' THEN 0 WHEN 'planned' THEN 1 ELSE 2 END, created_at DESC
		LIMIT 100
	`, wsID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SprintView{}
	for rows.Next() {
		var v SprintView
		if err := rows.Scan(&v.ID, &v.Name, &v.Status, &v.StartAt, &v.EndAt, &v.IssueCount); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// ensureWorkspaceStatuses materializes any "__create__:<name>" mappings into workspace custom issue statuses.
func (s *Service) ensureWorkspaceStatuses(ctx context.Context, targetWSID, connID, userID string, in *CreateProjectSyncInput) error {
	wsUUID, err := parseUUID(targetWSID)
	if err != nil {
		return err
	}
	anyCreated := false
	for typeKey, tm := range in.StatusMapping {
		changed := false
		for remoteKey, localVal := range tm.Inbound {
			if !strings.HasPrefix(localVal, CreateStatusPrefix) {
				continue
			}
			name := strings.TrimSpace(strings.TrimPrefix(localVal, CreateStatusPrefix))
			if name == "" {
				continue
			}
			key, created, err := s.ensureWorkspaceStatusEntry(ctx, targetWSID, wsUUID, remoteKey, name, "")
			if err != nil {
				return err
			}
			if created {
				anyCreated = true
			}
			tm.Inbound[remoteKey] = key
			changed = true
		}
		if changed {
			in.StatusMapping[typeKey] = tm
		}
	}
	if anyCreated {
		s.publishWorkspaceStatusCatalogChanged(targetWSID, userID)
	}
	return nil
}

func (s *Service) ensureWorkspaceStatusEntry(
	ctx context.Context,
	targetWSID string,
	wsUUID pgtype.UUID,
	remoteKey, name, colorHint string,
) (string, bool, error) {
	name = truncateStatusName(strings.TrimSpace(name), 64)
	if name == "" {
		return "", false, fmt.Errorf("empty status name")
	}
	var existingKey string
	err := s.pool.QueryRow(ctx, `
		SELECT key FROM issue_status
		WHERE workspace_id = $1::uuid AND lower(name) = lower($2) AND archived_at IS NULL
		LIMIT 1
	`, targetWSID, name).Scan(&existingKey)
	if err == nil {
		return existingKey, false, nil
	}

	sum := sha256.Sum256([]byte(targetWSID + ":" + remoteKey + ":" + name))
	baseKey := "fs_" + hex.EncodeToString(sum[:])[:10]
	candidate := ""
	for attempt := 0; attempt < 20; attempt++ {
		c := baseKey
		if attempt > 0 {
			c = fmt.Sprintf("%s_%d", baseKey, attempt+1)
		}
		var isArchived bool
		checkErr := s.pool.QueryRow(ctx, `
			SELECT archived_at IS NOT NULL
			FROM issue_status
			WHERE workspace_id = $1::uuid AND key = $2
			LIMIT 1
		`, targetWSID, c).Scan(&isArchived)
		if errors.Is(checkErr, pgx.ErrNoRows) {
			candidate = c
			break
		}
		if checkErr == nil && !isArchived {
			return c, false, nil
		}
		if checkErr != nil && !errors.Is(checkErr, pgx.ErrNoRows) {
			return "", false, checkErr
		}
	}
	if candidate == "" {
		return "", false, fmt.Errorf("无法为状态 %q 分配唯一 key", name)
	}

	category := inferStatusCategory(name)
	color := resolveStatusColor(colorHint, category)
	_, err = s.queries.CreateIssueStatusEntry(ctx, db.CreateIssueStatusEntryParams{
		WorkspaceID: wsUUID,
		Key:         candidate,
		Name:        name,
		Category:    category,
		Color:       color,
	})
	if err != nil {
		return "", false, fmt.Errorf("创建工作区状态 %q 失败: %w", name, err)
	}
	if wfErr := issueworkflow.AddToDefault(ctx, s.queries, wsUUID, candidate); wfErr != nil {
		slog.Warn("pm: add status to default workflow failed", "workspace_id", targetWSID, "key", candidate, "error", wfErr)
	}
	return candidate, true, nil
}

func (s *Service) publishWorkspaceStatusCatalogChanged(wsID, actorUserID string) {
	if s.bus == nil || wsID == "" {
		return
	}
	actorType := "system"
	actorID := ""
	if actorUserID != "" {
		actorType = "member"
		actorID = actorUserID
	}
	s.bus.Publish(events.Event{
		Type:        protocol.EventIssueStatusChanged,
		WorkspaceID: wsID,
		ActorType:   actorType,
		ActorID:     actorID,
		Payload:     map[string]any{"action": "created"},
	})
	s.bus.Publish(events.Event{
		Type:        protocol.EventIssueWorkflowChanged,
		WorkspaceID: wsID,
		ActorType:   actorType,
		ActorID:     actorID,
		Payload:     map[string]any{"action": "updated"},
	})
}

func hasMissingStatusMapping(types []string, statusMap map[string]TypeStatusMapping) bool {
	if len(types) == 0 {
		return len(statusMap) == 0
	}
	for _, typeKey := range types {
		typeKey = strings.TrimSpace(typeKey)
		if typeKey == "" {
			continue
		}
		if len(statusMap[typeKey].Inbound) == 0 {
			return true
		}
	}
	return false
}

func cloneStatusMapping(src map[string]TypeStatusMapping) map[string]TypeStatusMapping {
	if src == nil {
		return map[string]TypeStatusMapping{}
	}
	out := make(map[string]TypeStatusMapping, len(src))
	for k, tm := range src {
		inbound := make(map[string]string, len(tm.Inbound))
		for rk, lv := range tm.Inbound {
			inbound[rk] = lv
		}
		outbound := make(map[string]string, len(tm.Outbound))
		for lk, rk := range tm.Outbound {
			outbound[lk] = rk
		}
		out[k] = TypeStatusMapping{Inbound: inbound, Outbound: outbound}
	}
	return out
}

func (s *Service) syncProjectStatuses(
	ctx context.Context,
	syncID, wsID, connID, actorID, providerID, extProjectKey, syncDirection string,
	types []string,
	statusMap map[string]TypeStatusMapping,
) (map[string]TypeStatusMapping, bool, error) {
	if s.pool == nil || wsID == "" || connID == "" || extProjectKey == "" {
		return statusMap, false, nil
	}
	wsUUID, err := parseUUID(wsID)
	if err != nil {
		return statusMap, false, err
	}
	cfg, prov, err := s.loadConnectionAndProvider(ctx, "", connID)
	if err != nil {
		return statusMap, false, err
	}
	uk, err := s.requireActorUserKey(ctx, actorID, providerID)
	if err != nil {
		return statusMap, false, err
	}
	schema, err := prov.GetSpaceSchema(ctx, cfg, uk, extProjectKey, types)
	if err != nil || schema == nil {
		return statusMap, false, err
	}

	activeKeys := map[string]bool{}
	rows, err := s.pool.Query(ctx, `SELECT key FROM issue_status WHERE workspace_id = $1::uuid AND archived_at IS NULL`, wsID)
	if err != nil {
		return statusMap, false, err
	}
	for rows.Next() {
		var k string
		if rows.Scan(&k) == nil && k != "" {
			activeKeys[k] = true
		}
	}
	rows.Close()

	if statusMap == nil {
		statusMap = map[string]TypeStatusMapping{}
	}
	changed := false
	anyCreated := false
	for _, typeKey := range types {
		typeKey = strings.TrimSpace(typeKey)
		if typeKey == "" {
			continue
		}
		remoteStatuses := schema.StatusesByType[typeKey]
		if len(remoteStatuses) == 0 {
			remoteStatuses = schema.StagesByType[typeKey]
		}
		if len(remoteStatuses) == 0 && len(schema.TransitionsByType[typeKey]) > 0 {
			keys := make([]string, 0, len(schema.TransitionsByType[typeKey]))
			for k := range schema.TransitionsByType[typeKey] {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				remoteStatuses = append(remoteStatuses, RemoteStatus{Key: k, Name: k})
			}
		}
		if len(remoteStatuses) == 0 {
			continue
		}

		tm := statusMap[typeKey]
		if tm.Inbound == nil {
			tm.Inbound = map[string]string{}
		}
		for _, st := range remoteStatuses {
			cur := tm.Inbound[st.Key]
			if cur != "" && !strings.HasPrefix(cur, CreateStatusPrefix) && activeKeys[cur] {
				continue
			}
			name := strings.TrimSpace(st.Name)
			if strings.HasPrefix(cur, CreateStatusPrefix) {
				if customName := strings.TrimSpace(strings.TrimPrefix(cur, CreateStatusPrefix)); customName != "" {
					name = customName
				}
			}
			if name == "" {
				name = st.Key
			}
			key, created, entryErr := s.ensureWorkspaceStatusEntry(ctx, wsID, wsUUID, st.Key, name, st.Color)
			if entryErr != nil {
				slog.Warn("pm: ensure workspace status failed", "workspace_id", wsID, "type", typeKey, "remote_key", st.Key, "error", entryErr)
				continue
			}
			activeKeys[key] = true
			if created {
				anyCreated = true
			}
			if tm.Inbound[st.Key] != key {
				tm.Inbound[st.Key] = key
				changed = true
			}
		}
		statusMap[typeKey] = tm
	}

	if syncDirection == "bidirectional" && populateDefaultOutboundMappings(statusMap) {
		changed = true
	}

	if changed && syncID != "" {
		if _, err = s.pool.Exec(ctx, `UPDATE pm_project_sync SET status_mapping = $2::jsonb, updated_at = NOW() WHERE id = $1::uuid`, syncID, marshalJSONString(statusMap, "{}")); err != nil {
			return statusMap, changed, err
		}
	}
	if anyCreated {
		s.publishWorkspaceStatusCatalogChanged(wsID, actorID)
	}
	return statusMap, changed, nil
}

func (s *Service) refreshLinkedStatuses(
	ctx context.Context,
	wsID, connID, extProjectKey, actorID, providerID string,
	statusMap map[string]TypeStatusMapping,
) {
	if s.pool == nil || wsID == "" || connID == "" || extProjectKey == "" {
		return
	}
	cfg, prov, err := s.loadConnectionAndProvider(ctx, "", connID)
	if err != nil {
		slog.Warn("pm: refresh linked statuses load provider failed", "workspace_id", wsID, "error", err)
		return
	}
	uk, err := s.requireActorUserKey(ctx, actorID, providerID)
	if err != nil {
		slog.Warn("pm: refresh linked statuses missing actor key", "workspace_id", wsID, "error", err)
		return
	}

	type linkedIssueMeta struct {
		issueID string
		origin  string
	}
	rows, err := s.pool.Query(ctx, `
		SELECT external_issue_type, external_issue_id, issue_id::text, COALESCE(last_sync_origin, 'remote')
		FROM pm_issue_link
		WHERE connection_id = $1::uuid
		  AND external_project_key = $2
		  AND sync_status = 'synced'
		  AND external_issue_type <> 'sprint'
		ORDER BY external_issue_type, external_issue_id
	`, connID, extProjectKey)
	if err != nil {
		slog.Warn("pm: refresh linked statuses query links failed", "workspace_id", wsID, "error", err)
		return
	}
	idsByType := map[string][]string{}
	metaByKey := map[string]linkedIssueMeta{}
	for rows.Next() {
		var issueType, extID, issueID, origin string
		if rows.Scan(&issueType, &extID, &issueID, &origin) == nil && issueType != "" && extID != "" {
			idsByType[issueType] = append(idsByType[issueType], extID)
			metaByKey[issueType+":"+extID] = linkedIssueMeta{issueID: issueID, origin: origin}
		}
	}
	rows.Close()

	var updatedIssues, updatedProjects int64
	for issueType, extIDs := range idsByType {
		deltas, pullErr := prov.PullWorkItemsByIDs(ctx, cfg, uk, extProjectKey, issueType, extIDs)
		if pullErr != nil {
			slog.Warn("pm: refresh linked statuses pull failed", "workspace_id", wsID, "type", issueType, "error", pullErr)
		}
		for _, delta := range deltas {
			meta, ok := metaByKey[issueType+":"+delta.ExternalIssueID]
			if !ok || meta.origin == "local" {
				continue
			}
			mappedStatus := mapStatusTyped(statusMap, delta)
			if res, updErr := s.pool.Exec(ctx, `
				UPDATE issue SET status = $2, updated_at = NOW()
				WHERE id = $1::uuid AND status IS DISTINCT FROM $2
			`, meta.issueID, mappedStatus); updErr == nil {
				updatedIssues += res.RowsAffected()
			}
			if issueType == "story" {
				projStatus := s.mapProjectStatusWithCatalog(ctx, wsID, statusMap["story"], delta)
				if res, projErr := s.pool.Exec(ctx, `
					UPDATE project p SET status = $4, updated_at = NOW()
					FROM pm_story_link sl
					WHERE sl.project_id = p.id
					  AND sl.connection_id = $1::uuid
					  AND sl.external_project_key = $2
					  AND sl.external_story_id = $3
					  AND COALESCE(sl.last_sync_origin, 'remote') <> 'local'
					  AND p.status IS DISTINCT FROM $4
				`, connID, extProjectKey, delta.ExternalIssueID, projStatus); projErr == nil {
					updatedProjects += res.RowsAffected()
				}
			}
		}
	}
	slog.Info("pm: refreshed linked issue statuses", "workspace_id", wsID, "updated_issues", updatedIssues, "updated_projects", updatedProjects)
}

func inferStatusCategory(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	switch {
	case containsAny(s, "未完成", "待完成", "unfinished", "incomplete", "未开始", "待开始", "开启", "新建"):
		return "unstarted"
	case containsAny(s, "取消", "终止", "关闭", "拒绝", "cancel", "closed", "abort", "reject"):
		return "closed"
	case containsAny(s, "提测", "测试", "回归", "验收", "merge", "代码合并", "待发布", "进行", "开发", "设计", "评审", "联调", "处理中", "当前", "doing", "progress", "review", "testing"):
		return "started"
	case containsAny(s, "已完成", "已上线", "已发布", "已解决", "已结束", "结束", "完成", "done", "resolved", "finished", "complete"):
		return "done"
	default:
		return "unstarted"
	}
}

func resolveStatusColor(remoteColor, category string) string {
	c := strings.ToLower(strings.TrimSpace(remoteColor))
	switch {
	case strings.Contains(c, "green") || strings.Contains(c, "lime"):
		return "#22c55e"
	case strings.Contains(c, "blue") || strings.Contains(c, "cyan"):
		return "#3b82f6"
	case strings.Contains(c, "purple") || strings.Contains(c, "violet") || strings.Contains(c, "indigo"):
		return "#8b5cf6"
	case strings.Contains(c, "amber") || strings.Contains(c, "yellow") || strings.Contains(c, "orange"):
		return "#f59e0b"
	case strings.Contains(c, "red") || strings.Contains(c, "pink") || strings.Contains(c, "rose"):
		return "#ef4444"
	case strings.Contains(c, "grey") || strings.Contains(c, "gray"):
		return "#6b7280"
	}
	switch category {
	case "done":
		return "#22c55e"
	case "started":
		return "#f59e0b"
	default:
		return "#6b7280"
	}
}

func truncateStatusName(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
