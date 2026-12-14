package pm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/multica-ai/multica/server/pkg/dbid"
)

func (s *Service) createImportJob(
	ctx context.Context,
	wsID, connID, syncID, projectID, sourceType, actorUserID string,
	externalProjectKey string,
	scope ScopeFilterConfig,
	workItemTypes []string,
) (string, error) {
	if actorUserID == "" {
		return "", fmt.Errorf("缺少导入执行人")
	}
	id := uuidString(dbid.NewV7())
	filterCfg := map[string]any{
		"external_project_key": externalProjectKey,
		"updated_after":        scope.UpdatedAfter,
		"only_open":            scope.OnlyOpen,
		"sprint_ids":           scope.SprintIDs,
		"work_item_types":      workItemTypes,
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO pm_import_job (
			id, workspace_id, connection_id, project_sync_id, project_id,
			source_type, actor_user_id, filter_config, status, cursor, created_at, updated_at
		) VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6, $7::uuid, $8::jsonb, 'pending', '1', NOW(), NOW())
	`, id, wsID, nullIfEmpty(connID), nullIfEmpty(syncID), nullIfEmpty(projectID), sourceType, actorUserID, marshalJSONString(filterCfg, "{}"))
	if err != nil {
		return "", err
	}
	go s.runImportJob(context.Background(), id)
	return id, nil
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (s *Service) CreateBackfillJob(ctx context.Context, wsID, userID, syncID string, scope ScopeFilterConfig) (*ImportJobView, error) {
	wsID, err := s.requireWorkspaceAdmin(ctx, wsID, userID)
	if err != nil {
		return nil, err
	}
	var connID, targetWSID, extProjectKey, providerID, createdBy string
	var typesRaw []byte
	err = s.pool.QueryRow(ctx, `
		SELECT ps.connection_id::text, COALESCE(ps.target_workspace_id::text, ''), ps.external_project_key, c.provider, ps.work_item_types, COALESCE(ps.created_by::text, '')
		FROM pm_project_sync ps JOIN pm_connection c ON c.id = ps.connection_id
		WHERE ps.id = $1::uuid
	`, syncID).Scan(&connID, &targetWSID, &extProjectKey, &providerID, &typesRaw, &createdBy)
	if err != nil {
		return nil, err
	}
	if !s.isWorkspaceAdmin(ctx, targetWSID, userID) && createdBy != userID {
		return nil, ErrForbidden
	}
	var types []string
	_ = json.Unmarshal(typesRaw, &types)
	if _, err := s.requireActorUserKey(ctx, userID, providerID); err != nil {
		return nil, err
	}
	id, err := s.createImportJob(ctx, targetWSID, connID, syncID, "", "sync_backfill", userID, extProjectKey, scope, types)
	if err != nil {
		return nil, err
	}
	return s.GetImportJob(ctx, wsID, userID, id)
}

func (s *Service) CreateOneTimeImport(ctx context.Context, wsID, userID string, in CreateProjectSyncInput) (*ImportJobView, error) {
	wsID, err := s.requireWorkspaceAdmin(ctx, wsID, userID)
	if err != nil {
		return nil, err
	}
	if err := s.normalizeSyncInput(ctx, wsID, userID, "", &in); err != nil {
		return nil, err
	}
	targetWSID, err := s.resolveTargetWorkspace(ctx, userID, &in)
	if err != nil {
		return nil, err
	}
	id, err := s.createImportJob(ctx, targetWSID, in.ConnectionID, "", "", "api_onetime", userID, in.ExternalProjectKey, in.ScopeFilter, in.WorkItemTypes)
	if err != nil {
		return nil, err
	}
	return s.GetImportJob(ctx, targetWSID, userID, id)
}

func (s *Service) runImportJob(ctx context.Context, jobID string) {
	var wsID, connID, syncID, actorID, cursor string
	var filterRaw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT workspace_id::text, COALESCE(connection_id::text, ''), COALESCE(project_sync_id::text, ''),
		       actor_user_id::text, filter_config, cursor
		FROM pm_import_job WHERE id = $1::uuid AND status IN ('pending', 'running')
	`, jobID).Scan(&wsID, &connID, &syncID, &actorID, &filterRaw, &cursor)
	if errors.Is(err, pgx.ErrNoRows) {
		return
	}
	if err != nil {
		return
	}

	_, _ = s.pool.Exec(ctx, `
		UPDATE pm_import_job SET status = 'running', started_at = COALESCE(started_at, NOW()), updated_at = NOW()
		WHERE id = $1::uuid
	`, jobID)

	var filterCfg struct {
		ExternalProjectKey string   `json:"external_project_key"`
		UpdatedAfter       string   `json:"updated_after"`
		OnlyOpen           bool     `json:"only_open"`
		SprintIDs          []string `json:"sprint_ids"`
		WorkItemTypes      []string `json:"work_item_types"`
	}
	_ = json.Unmarshal(filterRaw, &filterCfg)

	var extProjectKey, providerID, syncDir, syncActorID, createdBy string
	var stRaw, ownerRaw, memRaw, syncOptsRaw, fdRaw []byte
	if syncID != "" {
		_ = s.pool.QueryRow(ctx, `
			SELECT ps.external_project_key, c.provider, ps.sync_direction, ps.status_mapping, ps.owner_role_mapping, ps.member_mapping,
			       COALESCE(ps.sync_options, '{}'::jsonb), COALESCE(ps.field_mapping, '{}'::jsonb),
			       COALESCE(ps.sync_actor_user_id::text, ''), COALESCE(ps.created_by::text, '')
			FROM pm_project_sync ps JOIN pm_connection c ON c.id = ps.connection_id
			WHERE ps.id = $1::uuid
		`, syncID).Scan(&extProjectKey, &providerID, &syncDir, &stRaw, &ownerRaw, &memRaw, &syncOptsRaw, &fdRaw, &syncActorID, &createdBy)
	} else {
		_ = s.pool.QueryRow(ctx, `SELECT provider FROM pm_connection WHERE id = $1::uuid`, connID).Scan(&providerID)
	}
	if providerID == "" {
		providerID = "feishu_project"
	}
	if extProjectKey == "" {
		extProjectKey = filterCfg.ExternalProjectKey
	}

	statusMap := map[string]TypeStatusMapping{}
	ownerMap := map[string]OwnerRoleRule{}
	memberMap := MemberMappingConfig{}
	syncOpts := SyncOptionsConfig{}
	fieldMap := map[string]string{}
	_ = json.Unmarshal(stRaw, &statusMap)
	_ = json.Unmarshal(ownerRaw, &ownerMap)
	_ = json.Unmarshal(memRaw, &memberMap)
	_ = json.Unmarshal(syncOptsRaw, &syncOpts)
	_ = json.Unmarshal(fdRaw, &fieldMap)

	if updatedMap, _, stErr := s.syncProjectStatuses(ctx, syncID, wsID, connID, actorID, providerID, extProjectKey, syncDir, filterCfg.WorkItemTypes, statusMap); stErr == nil {
		statusMap = updatedMap
	}
	if _, _, wtErr := s.syncWorkItemTypePropertyFromSchema(ctx, syncID, wsID, connID, actorID, providerID, extProjectKey, filterCfg.WorkItemTypes, fieldMap); wtErr != nil {
		slog.Warn("pm: sync work item type property during import failed", "job_id", jobID, "error", wtErr)
	}
	if syncID != "" {
		if emailResolved, memErr := s.syncWorkspaceMembers(
			ctx, syncID, wsID, connID, actorID, providerID, extProjectKey,
			memberMap, syncOpts, syncActorID, createdBy,
		); memErr != nil {
			slog.Warn("pm: sync workspace members during import failed", "job_id", jobID, "sync_id", syncID, "error", memErr)
		} else {
			memberMap.EmailResolved = emailResolved
		}
	}
	if err := s.syncSprints(ctx, wsID, connID, actorID, providerID, extProjectKey); err != nil {
		// Continue even if sprint metadata fails; work items can still be imported.
		_ = err
	}
	filter := WorkItemFilter{
		WorkItemTypes: filterCfg.WorkItemTypes,
		OnlyOpen:      filterCfg.OnlyOpen,
		SprintIDs:     filterCfg.SprintIDs,
	}
	if filterCfg.UpdatedAfter != "" {
		if t, pErr := time.Parse(time.RFC3339, filterCfg.UpdatedAfter); pErr == nil {
			filter.UpdatedAfter = &t
		}
	}

	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()

	_, _, _, runErr := s.runPullLoop(ctx, wsID, connID, extProjectKey, actorID, providerID, filter, &cursor,
		statusMap, ownerMap, memberMap,
		func(created, updated, failed int, nextCursor string, total int64, samples []string) error {
			<-ticker.C
			var cancelled bool
			_ = s.pool.QueryRow(ctx, `SELECT status = 'cancelled' FROM pm_import_job WHERE id = $1::uuid`, jobID).Scan(&cancelled)
			if cancelled {
				return context.Canceled
			}
			_, err := s.pool.Exec(ctx, `
				UPDATE pm_import_job SET
					total_count = $2, processed_count = $3, created_count = $4, updated_count = $5,
					failed_count = $6, cursor = $7, error_samples = $8::jsonb, updated_at = NOW()
				WHERE id = $1::uuid
			`, jobID, total, created+updated+failed, created, updated, failed, nextCursor, marshalJSONString(samples, "[]"))
			return err
		})

	if errors.Is(runErr, context.Canceled) {
		_, _ = s.pool.Exec(ctx, `UPDATE pm_import_job SET status = 'cancelled', finished_at = NOW(), updated_at = NOW() WHERE id = $1::uuid`, jobID)
		return
	}
	_ = s.syncSprints(ctx, wsID, connID, actorID, providerID, extProjectKey)
	if runErr != nil {
		if syncID != "" {
			_, _ = s.pool.Exec(ctx, `UPDATE pm_project_sync SET last_sync_error = $2, updated_at = NOW() WHERE id = $1::uuid`, syncID, runErr.Error())
		}
		_, _ = s.pool.Exec(ctx, `
			UPDATE pm_import_job SET status = 'failed', error_summary = $2, finished_at = NOW(), updated_at = NOW()
			WHERE id = $1::uuid
		`, jobID, runErr.Error())
		return
	}
	if syncID != "" {
		_, _ = s.pool.Exec(ctx, `UPDATE pm_project_sync SET last_synced_at = NOW(), last_sync_error = '', updated_at = NOW() WHERE id = $1::uuid`, syncID)
	}
	_, _ = s.pool.Exec(ctx, `
		UPDATE pm_import_job SET status = 'completed', finished_at = NOW(), updated_at = NOW() WHERE id = $1::uuid
	`, jobID)
}

func (s *Service) ListImportJobs(ctx context.Context, wsID, userID string, syncID string) ([]ImportJobView, error) {
	wsID, err := s.resolveMemberWorkspaceID(ctx, wsID, userID)
	if err != nil {
		return nil, err
	}
	query := `
		SELECT id::text, workspace_id::text, COALESCE(connection_id::text, ''), COALESCE(project_sync_id::text, ''),
		       COALESCE(project_id::text, ''), source_type, status, total_count, processed_count, created_count, updated_count,
		       failed_count, error_summary, error_samples, filter_config, started_at, finished_at, created_at, updated_at
		FROM pm_import_job WHERE `
	var args []any
	if wsID != "" {
		if s.isWorkspaceAdmin(ctx, wsID, userID) {
			query += `(workspace_id = $1::uuid OR actor_user_id = $2::uuid)`
			args = []any{wsID, userID}
		} else {
			query += `workspace_id = $1::uuid`
			args = []any{wsID}
		}
	} else {
		query += `actor_user_id = $1::uuid`
		args = []any{userID}
	}
	if syncID != "" {
		query += fmt.Sprintf(` AND project_sync_id = $%d::uuid`, len(args)+1)
		args = append(args, syncID)
	}
	query += ` ORDER BY created_at DESC LIMIT 50`
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ImportJobView{}
	for rows.Next() {
		v, err := scanImportJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *v)
	}
	return out, rows.Err()
}

func (s *Service) GetImportJob(ctx context.Context, wsID, userID, jobID string) (*ImportJobView, error) {
	if _, err := s.resolveMemberWorkspaceID(ctx, wsID, userID); err != nil {
		return nil, err
	}
	row := s.pool.QueryRow(ctx, `
		SELECT id::text, workspace_id::text, COALESCE(connection_id::text, ''), COALESCE(project_sync_id::text, ''),
		       COALESCE(project_id::text, ''), source_type, status, total_count, processed_count, created_count, updated_count,
		       failed_count, error_summary, error_samples, filter_config, started_at, finished_at, created_at, updated_at,
		       COALESCE(actor_user_id::text, '')
		FROM pm_import_job WHERE id = $1::uuid
	`, jobID)
	var v ImportJobView
	var samplesRaw, filterRaw []byte
	var actorID string
	err := row.Scan(&v.ID, &v.WorkspaceID, &v.ConnectionID, &v.ProjectSyncID, &v.ProjectID, &v.SourceType,
		&v.Status, &v.TotalCount, &v.ProcessedCount, &v.CreatedCount, &v.UpdatedCount, &v.FailedCount,
		&v.ErrorSummary, &samplesRaw, &filterRaw, &v.StartedAt, &v.FinishedAt, &v.CreatedAt, &v.UpdatedAt, &actorID)
	if err != nil {
		return nil, err
	}
	if actorID != userID && !s.isWorkspaceMember(ctx, v.WorkspaceID, userID) {
		return nil, ErrForbidden
	}
	_ = json.Unmarshal(samplesRaw, &v.ErrorSamples)
	_ = json.Unmarshal(filterRaw, &v.FilterConfig)
	if v.ErrorSamples == nil {
		v.ErrorSamples = []string{}
	}
	if v.FilterConfig == nil {
		v.FilterConfig = map[string]any{}
	}
	return &v, nil
}

func (s *Service) CancelImportJob(ctx context.Context, wsID, userID, jobID string) error {
	if _, err := s.requireWorkspaceAdmin(ctx, wsID, userID); err != nil {
		return err
	}
	var jobWSID, actorID string
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(workspace_id::text, ''), COALESCE(actor_user_id::text, '')
		FROM pm_import_job WHERE id = $1::uuid
	`, jobID).Scan(&jobWSID, &actorID)
	if err != nil {
		return err
	}
	if !s.isWorkspaceAdmin(ctx, jobWSID, userID) && actorID != userID {
		return ErrForbidden
	}
	_, err = s.pool.Exec(ctx, `
		UPDATE pm_import_job SET status = 'cancelled', updated_at = NOW()
		WHERE id = $1::uuid AND status IN ('pending', 'running')
	`, jobID)
	return err
}

func scanImportJob(row pgx.Row) (*ImportJobView, error) {
	var v ImportJobView
	var samplesRaw, filterRaw []byte
	err := row.Scan(&v.ID, &v.WorkspaceID, &v.ConnectionID, &v.ProjectSyncID, &v.ProjectID, &v.SourceType,
		&v.Status, &v.TotalCount, &v.ProcessedCount, &v.CreatedCount, &v.UpdatedCount, &v.FailedCount,
		&v.ErrorSummary, &samplesRaw, &filterRaw, &v.StartedAt, &v.FinishedAt, &v.CreatedAt, &v.UpdatedAt)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(samplesRaw, &v.ErrorSamples)
	_ = json.Unmarshal(filterRaw, &v.FilterConfig)
	if v.ErrorSamples == nil {
		v.ErrorSamples = []string{}
	}
	if v.FilterConfig == nil {
		v.FilterConfig = map[string]any{}
	}
	return &v, nil
}
