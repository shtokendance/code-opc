package pm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

func (s *Service) CreateBackfillJob(ctx context.Context, userID, syncID string, scope ScopeFilterConfig) (*ImportJobView, error) {
	var connID, wsID, extProjectKey, providerID string
	var typesRaw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT ps.connection_id::text, ps.target_workspace_id::text, ps.external_project_key, c.provider, ps.work_item_types
		FROM pm_project_sync ps JOIN pm_connection c ON c.id = ps.connection_id
		WHERE ps.id = $1::uuid AND ps.created_by = $2::uuid
	`, syncID, userID).Scan(&connID, &wsID, &extProjectKey, &providerID, &typesRaw)
	if err != nil {
		return nil, err
	}
	var types []string
	_ = json.Unmarshal(typesRaw, &types)
	if _, err := s.requireActorUserKey(ctx, userID, providerID); err != nil {
		return nil, err
	}
	id, err := s.createImportJob(ctx, wsID, connID, syncID, "", "sync_backfill", userID, extProjectKey, scope, types)
	if err != nil {
		return nil, err
	}
	return s.GetImportJob(ctx, userID, id)
}

func (s *Service) CreateOneTimeImport(ctx context.Context, userID string, in CreateProjectSyncInput) (*ImportJobView, error) {
	if err := s.normalizeSyncInput(ctx, userID, "", &in); err != nil {
		return nil, err
	}
	wsID, err := s.resolveTargetWorkspace(ctx, userID, &in)
	if err != nil {
		return nil, err
	}
	id, err := s.createImportJob(ctx, wsID, in.ConnectionID, "", "", "api_onetime", userID, in.ExternalProjectKey, in.ScopeFilter, in.WorkItemTypes)
	if err != nil {
		return nil, err
	}
	return s.GetImportJob(ctx, userID, id)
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

	var extProjectKey, providerID, syncDir string
	var stRaw, ownerRaw, memRaw []byte
	if syncID != "" {
		_ = s.pool.QueryRow(ctx, `
			SELECT ps.external_project_key, c.provider, ps.sync_direction, ps.status_mapping, ps.owner_role_mapping, ps.member_mapping
			FROM pm_project_sync ps JOIN pm_connection c ON c.id = ps.connection_id
			WHERE ps.id = $1::uuid
		`, syncID).Scan(&extProjectKey, &providerID, &syncDir, &stRaw, &ownerRaw, &memRaw)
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
	_ = json.Unmarshal(stRaw, &statusMap)
	_ = json.Unmarshal(ownerRaw, &ownerMap)
	_ = json.Unmarshal(memRaw, &memberMap)

	if updatedMap, _, stErr := s.syncProjectStatuses(ctx, syncID, wsID, connID, actorID, providerID, extProjectKey, syncDir, filterCfg.WorkItemTypes, statusMap); stErr == nil {
		statusMap = updatedMap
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

func (s *Service) ListImportJobs(ctx context.Context, userID string, syncID string) ([]ImportJobView, error) {
	query := `
		SELECT id::text, workspace_id::text, COALESCE(connection_id::text, ''), COALESCE(project_sync_id::text, ''),
		       COALESCE(project_id::text, ''), source_type, status, total_count, processed_count, created_count, updated_count,
		       failed_count, error_summary, error_samples, filter_config, started_at, finished_at, created_at, updated_at
		FROM pm_import_job WHERE actor_user_id = $1::uuid`
	args := []any{userID}
	if syncID != "" {
		query += ` AND project_sync_id = $2::uuid`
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

func (s *Service) GetImportJob(ctx context.Context, userID, jobID string) (*ImportJobView, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT id::text, workspace_id::text, COALESCE(connection_id::text, ''), COALESCE(project_sync_id::text, ''),
		       COALESCE(project_id::text, ''), source_type, status, total_count, processed_count, created_count, updated_count,
		       failed_count, error_summary, error_samples, filter_config, started_at, finished_at, created_at, updated_at
		FROM pm_import_job WHERE id = $1::uuid AND actor_user_id = $2::uuid
	`, jobID, userID)
	return scanImportJob(row)
}

func (s *Service) CancelImportJob(ctx context.Context, userID, jobID string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE pm_import_job SET status = 'cancelled', updated_at = NOW()
		WHERE id = $1::uuid AND actor_user_id = $2::uuid AND status IN ('pending', 'running')
	`, jobID, userID)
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
