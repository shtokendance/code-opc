package pm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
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
			var existingKey, category string
			err := s.pool.QueryRow(ctx, `
				SELECT key, category FROM issue_status
				WHERE workspace_id = $1::uuid AND lower(name) = lower($2) AND archived_at IS NULL
				LIMIT 1
			`, targetWSID, name).Scan(&existingKey, &category)
			if err == nil {
				tm.Inbound[remoteKey] = existingKey
				changed = true
				continue
			}
			category = inferStatusCategory(name)
			sum := sha256.Sum256([]byte(targetWSID + ":" + remoteKey + ":" + name))
			key := "fs_" + hex.EncodeToString(sum[:])[:10]
			_, err = s.queries.CreateIssueStatusEntry(ctx, db.CreateIssueStatusEntryParams{
				WorkspaceID: wsUUID,
				Key:         key,
				Name:        name,
				Category:    category,
				Color:       "#64748b",
			})
			if err != nil {
				return fmt.Errorf("创建工作区状态 %q 失败: %w", name, err)
			}
			tm.Inbound[remoteKey] = key
			changed = true
		}
		if changed {
			in.StatusMapping[typeKey] = tm
		}
	}
	return nil
}

func inferStatusCategory(name string) string {
	s := strings.ToLower(name)
	switch {
	case containsAny(s, "取消", "终止", "关闭", "cancel", "closed", "abort"):
		return "closed"
	case containsAny(s, "完成", "结束", "已解决", "已上线", "已发布", "done", "resolved", "finished", "complete"):
		return "done"
	case containsAny(s, "进行", "开发", "评审", "回归", "测试", "验收", "处理中", "doing", "progress", "review", "testing"):
		return "started"
	default:
		return "unstarted"
	}
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
