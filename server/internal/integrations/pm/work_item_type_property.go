package pm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/multica-ai/multica/server/pkg/dbid"
)

const (
	// WorkItemTypePropertyName is the workspace select property used to classify issues.
	WorkItemTypePropertyName = "任务类型"
	// WorkItemTypePropertyIcon matches an icon key in handler.validPropertyIcons.
	WorkItemTypePropertyIcon = "layers-3"
	WorkItemTypePropertyDesc = "任务的工作项类型（需求、缺陷、任务等）"
	legacyPMTypeLabelDesc    = "从飞书项目同步的工作项类型"
	maxWorkItemTypeOptions   = 200
)

type workItemTypeOption struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

type workItemTypeConfig struct {
	Options []workItemTypeOption `json:"options,omitempty"`
}

type workItemTypeSpec struct {
	Key  string
	Name string
}

func defaultWorkItemTypeSpecs() []workItemTypeSpec {
	return []workItemTypeSpec{
		{Key: "story", Name: "需求"},
		{Key: "issue", Name: "缺陷"},
		{Key: "sub_task", Name: "任务"},
	}
}

func canonicalWorkItemTypeName(externalIssueType, remoteTypeName string) string {
	if trimmed := strings.TrimSpace(remoteTypeName); trimmed != "" {
		return trimmed
	}
	switch strings.ToLower(strings.TrimSpace(externalIssueType)) {
	case "story":
		return "需求"
	case "issue":
		return "缺陷"
	case "sub_task":
		return "任务"
	case "sprint":
		return "迭代"
	default:
		return strings.TrimSpace(externalIssueType)
	}
}

func workItemTypeColor(typeKey, typeName string) string {
	key := strings.ToLower(strings.TrimSpace(typeKey))
	name := strings.ToLower(strings.TrimSpace(typeName))
	switch {
	case key == "story" || name == "需求" || name == "story" || name == "requirement":
		return "#2563eb"
	case key == "issue" || name == "缺陷" || name == "issue" || name == "bug" || name == "defect":
		return "#ea580c"
	case key == "sprint" || name == "迭代" || name == "sprint":
		return "#0d9488"
	case key == "sub_task" || name == "任务" || name == "task" || name == "sub_task" || name == "subtask":
		return "#64748b"
	default:
		return "#64748b"
	}
}

func mergeWorkItemTypeOptions(existing []workItemTypeOption, specs []workItemTypeSpec) ([]workItemTypeOption, bool) {
	out := make([]workItemTypeOption, len(existing))
	copy(out, existing)
	seen := make(map[string]struct{}, len(out))
	for _, opt := range out {
		if key := strings.ToLower(strings.TrimSpace(opt.Name)); key != "" {
			seen[key] = struct{}{}
		}
	}
	changed := false
	for _, spec := range specs {
		name := strings.TrimSpace(spec.Name)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if _, ok := seen[key]; ok {
			continue
		}
		if len(out) >= maxWorkItemTypeOptions {
			break
		}
		out = append(out, workItemTypeOption{
			ID:    uuidString(dbid.NewV7()),
			Name:  name,
			Color: workItemTypeColor(spec.Key, name),
		})
		seen[key] = struct{}{}
		changed = true
	}
	return out, changed
}

func findWorkItemTypeOptionID(options []workItemTypeOption, typeName string) string {
	target := strings.TrimSpace(typeName)
	if target == "" {
		return ""
	}
	for _, opt := range options {
		if strings.EqualFold(strings.TrimSpace(opt.Name), target) {
			return opt.ID
		}
	}
	return ""
}

func (s *Service) ensureWorkItemTypeProperty(ctx context.Context, wsID string, extraTypes ...workItemTypeSpec) (string, []workItemTypeOption, error) {
	if s.pool == nil {
		return "", nil, fmt.Errorf("pm: database pool not initialized")
	}
	wsUUID, err := parseUUID(wsID)
	if err != nil || !wsUUID.Valid {
		return "", nil, fmt.Errorf("invalid workspace id: %q", wsID)
	}

	s.typePropMu.Lock()
	defer s.typePropMu.Unlock()

	specs := append(defaultWorkItemTypeSpecs(), extraTypes...)

	loadExisting := func() (string, string, []byte, *time.Time, error) {
		var id, propType string
		var cfgRaw []byte
		var archivedAt *time.Time
		qErr := s.pool.QueryRow(ctx, `
			SELECT id::text, type, config, archived_at
			FROM issue_property
			WHERE workspace_id = $1::uuid AND LOWER(name) = LOWER($2)
			LIMIT 1
		`, wsID, WorkItemTypePropertyName).Scan(&id, &propType, &cfgRaw, &archivedAt)
		return id, propType, cfgRaw, archivedAt, qErr
	}

	propID, propType, cfgRaw, archivedAt, err := loadExisting()
	if errors.Is(err, pgx.ErrNoRows) {
		options, _ := mergeWorkItemTypeOptions(nil, specs)
		cfgBytes, mErr := json.Marshal(workItemTypeConfig{Options: options})
		if mErr != nil {
			return "", nil, mErr
		}
		newID := dbid.NewV7()
		_, insErr := s.pool.Exec(ctx, `
			INSERT INTO issue_property (id, workspace_id, name, type, description, icon, config, position)
			SELECT $1, $2::uuid, $3, 'select', $4, $5, $6::jsonb,
			       COALESCE((SELECT MAX(position) FROM issue_property WHERE workspace_id = $2::uuid), 0) + 1
			ON CONFLICT (workspace_id, LOWER(name)) DO NOTHING
		`, newID, wsID, WorkItemTypePropertyName, WorkItemTypePropertyDesc, WorkItemTypePropertyIcon, cfgBytes)
		if insErr != nil {
			return "", nil, insErr
		}
		propID, propType, cfgRaw, archivedAt, err = loadExisting()
		if err != nil {
			return "", nil, err
		}
	} else if err != nil {
		return "", nil, err
	}

	if propType != "select" {
		return "", nil, fmt.Errorf("property %q has type %q, expected select", WorkItemTypePropertyName, propType)
	}

	var cfg workItemTypeConfig
	_ = json.Unmarshal(cfgRaw, &cfg)
	merged, changed := mergeWorkItemTypeOptions(cfg.Options, specs)
	if archivedAt != nil || changed {
		cfgBytes, mErr := json.Marshal(workItemTypeConfig{Options: merged})
		if mErr != nil {
			return "", nil, mErr
		}
		if _, upErr := s.pool.Exec(ctx, `
			UPDATE issue_property
			SET config = $2::jsonb, archived_at = NULL, updated_at = NOW()
			WHERE id = $1::uuid
		`, propID, cfgBytes); upErr != nil {
			return "", nil, upErr
		}
	}
	return propID, merged, nil
}

func (s *Service) ensureWorkItemTypeValue(ctx context.Context, wsID, issueID string, delta CanonicalWorkItemDelta) error {
	remoteTypeName, _ := delta.RemoteFields["work_item_type_name"].(string)
	typeName := canonicalWorkItemTypeName(delta.ExternalIssueType, remoteTypeName)
	if typeName == "" {
		return nil
	}
	propID, options, err := s.ensureWorkItemTypeProperty(ctx, wsID, workItemTypeSpec{
		Key:  delta.ExternalIssueType,
		Name: typeName,
	})
	if err != nil {
		return err
	}
	optID := findWorkItemTypeOptionID(options, typeName)
	if optID == "" {
		return nil
	}
	_, err = s.pool.Exec(ctx, `
		UPDATE issue
		SET properties = jsonb_set(properties, ARRAY[$2::text], to_jsonb($3::text), true),
		    updated_at = NOW()
		WHERE id = $1::uuid AND workspace_id = $4::uuid
		  AND (properties ->> $2::text) IS DISTINCT FROM $3::text
	`, issueID, propID, optID, wsID)
	return err
}

func (s *Service) resolveIssueWorkItemTypeName(ctx context.Context, wsID, issueID string) string {
	if s.pool == nil || wsID == "" || issueID == "" {
		return ""
	}
	var propID string
	var cfgRaw []byte
	if err := s.pool.QueryRow(ctx, `
		SELECT id::text, config
		FROM issue_property
		WHERE workspace_id = $1::uuid
		  AND LOWER(name) = LOWER($2)
		  AND type = 'select'
		  AND archived_at IS NULL
		LIMIT 1
	`, wsID, WorkItemTypePropertyName).Scan(&propID, &cfgRaw); err != nil {
		return ""
	}
	var optID string
	if err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(properties ->> $2::text, '')
		FROM issue
		WHERE id = $1::uuid AND workspace_id = $3::uuid
	`, issueID, propID, wsID).Scan(&optID); err != nil || optID == "" {
		return ""
	}
	var cfg workItemTypeConfig
	if err := json.Unmarshal(cfgRaw, &cfg); err != nil {
		return ""
	}
	for _, opt := range cfg.Options {
		if opt.ID == optID {
			return strings.TrimSpace(opt.Name)
		}
	}
	return ""
}

// MigrateWorkItemTypeLabelsToProperty ensures the "任务类型" select property exists for all PM-synced
// workspaces, backfills missing values from existing links/labels, and deletes legacy PM type labels.
func (s *Service) MigrateWorkItemTypeLabelsToProperty(ctx context.Context) error {
	if s.pool == nil {
		return nil
	}
	wsRows, err := s.pool.Query(ctx, `
		SELECT DISTINCT w.id::text
		FROM workspace w
		WHERE EXISTS (SELECT 1 FROM pm_project_sync ps WHERE ps.target_workspace_id = w.id)
		   OR EXISTS (SELECT 1 FROM pm_issue_link l WHERE l.workspace_id = w.id)
		   OR EXISTS (
			SELECT 1 FROM issue_label lb
			WHERE lb.workspace_id = w.id
			  AND lb.resource_type = 'issue'
			  AND lb.description = $1
		   )
	`, legacyPMTypeLabelDesc)
	if err != nil {
		return err
	}
	var workspaceIDs []string
	for wsRows.Next() {
		var wsID string
		if wsRows.Scan(&wsID) == nil && wsID != "" {
			workspaceIDs = append(workspaceIDs, wsID)
		}
	}
	wsRows.Close()
	if err := wsRows.Err(); err != nil {
		return err
	}

	for _, wsID := range workspaceIDs {
		if err := s.migrateWorkspaceWorkItemTypeLabels(ctx, wsID); err != nil {
			slog.Warn("pm: migrate workspace work item types failed", "workspace_id", wsID, "error", err)
		}
	}
	return nil
}

func (s *Service) migrateWorkspaceWorkItemTypeLabels(ctx context.Context, wsID string) error {
	var specs []workItemTypeSpec

	linkSpecRows, err := s.pool.Query(ctx, `
		SELECT DISTINCT external_issue_type, COALESCE(remote_fields->>'work_item_type_name', '')
		FROM pm_issue_link
		WHERE workspace_id = $1::uuid
	`, wsID)
	if err != nil {
		return err
	}
	for linkSpecRows.Next() {
		var extType, remoteName string
		if linkSpecRows.Scan(&extType, &remoteName) == nil {
			if name := canonicalWorkItemTypeName(extType, remoteName); name != "" {
				specs = append(specs, workItemTypeSpec{Key: extType, Name: name})
			}
		}
	}
	linkSpecRows.Close()
	if err := linkSpecRows.Err(); err != nil {
		return err
	}

	labelSpecRows, err := s.pool.Query(ctx, `
		SELECT DISTINCT lb.name
		FROM issue_label lb
		WHERE lb.workspace_id = $1::uuid
		  AND lb.resource_type = 'issue'
		  AND (
			lb.description = $2
			OR (
				LOWER(lb.name) IN ('需求', '缺陷', '任务')
				AND EXISTS (SELECT 1 FROM pm_project_sync ps WHERE ps.target_workspace_id = $1::uuid)
			)
		  )
	`, wsID, legacyPMTypeLabelDesc)
	if err != nil {
		return err
	}
	for labelSpecRows.Next() {
		var name string
		if labelSpecRows.Scan(&name) == nil {
			if trimmed := strings.TrimSpace(name); trimmed != "" {
				specs = append(specs, workItemTypeSpec{Name: trimmed})
			}
		}
	}
	labelSpecRows.Close()
	if err := labelSpecRows.Err(); err != nil {
		return err
	}

	propID, options, err := s.ensureWorkItemTypeProperty(ctx, wsID, specs...)
	if err != nil {
		return err
	}
	optionByName := make(map[string]string, len(options))
	for _, opt := range options {
		if key := strings.ToLower(strings.TrimSpace(opt.Name)); key != "" {
			optionByName[key] = opt.ID
		}
	}

	type issueBackfill struct {
		issueID  string
		optionID string
	}
	var linkUpdates []issueBackfill
	linkRows, err := s.pool.Query(ctx, `
		SELECT l.issue_id::text, l.external_issue_type, COALESCE(l.remote_fields->>'work_item_type_name', '')
		FROM pm_issue_link l
		JOIN issue i ON i.id = l.issue_id AND i.workspace_id = l.workspace_id
		WHERE l.workspace_id = $1::uuid
		  AND (i.properties ->> $2::text) IS NULL
	`, wsID, propID)
	if err != nil {
		return err
	}
	for linkRows.Next() {
		var issueID, extType, remoteName string
		if linkRows.Scan(&issueID, &extType, &remoteName) == nil {
			typeName := canonicalWorkItemTypeName(extType, remoteName)
			if optID := optionByName[strings.ToLower(strings.TrimSpace(typeName))]; optID != "" {
				linkUpdates = append(linkUpdates, issueBackfill{issueID: issueID, optionID: optID})
			}
		}
	}
	linkRows.Close()
	if err := linkRows.Err(); err != nil {
		return err
	}

	backfilledCount := 0
	for _, item := range linkUpdates {
		res, upErr := s.pool.Exec(ctx, `
			UPDATE issue
			SET properties = jsonb_set(properties, ARRAY[$2::text], to_jsonb($3::text), true),
			    updated_at = NOW()
			WHERE id = $1::uuid AND workspace_id = $4::uuid
			  AND (properties ->> $2::text) IS NULL
		`, item.issueID, propID, item.optionID, wsID)
		if upErr != nil {
			return upErr
		}
		if res.RowsAffected() > 0 {
			backfilledCount++
		}
	}

	var labelUpdates []issueBackfill
	labeledRows, err := s.pool.Query(ctx, `
		SELECT DISTINCT il.issue_id::text, lb.name
		FROM issue_to_label il
		JOIN issue_label lb ON lb.id = il.label_id
		JOIN issue i ON i.id = il.issue_id AND i.workspace_id = lb.workspace_id
		WHERE lb.workspace_id = $1::uuid
		  AND lb.resource_type = 'issue'
		  AND (
			lb.description = $2
			OR (
				LOWER(lb.name) IN ('需求', '缺陷', '任务')
				AND EXISTS (SELECT 1 FROM pm_project_sync ps WHERE ps.target_workspace_id = $1::uuid)
			)
		  )
		  AND (i.properties ->> $3::text) IS NULL
	`, wsID, legacyPMTypeLabelDesc, propID)
	if err != nil {
		return err
	}
	for labeledRows.Next() {
		var issueID, labelName string
		if labeledRows.Scan(&issueID, &labelName) == nil {
			if optID := optionByName[strings.ToLower(strings.TrimSpace(labelName))]; optID != "" {
				labelUpdates = append(labelUpdates, issueBackfill{issueID: issueID, optionID: optID})
			}
		}
	}
	labeledRows.Close()
	if err := labeledRows.Err(); err != nil {
		return err
	}

	for _, item := range labelUpdates {
		res, upErr := s.pool.Exec(ctx, `
			UPDATE issue
			SET properties = jsonb_set(properties, ARRAY[$2::text], to_jsonb($3::text), true),
			    updated_at = NOW()
			WHERE id = $1::uuid AND workspace_id = $4::uuid
			  AND (properties ->> $2::text) IS NULL
		`, item.issueID, propID, item.optionID, wsID)
		if upErr != nil {
			return upErr
		}
		if res.RowsAffected() > 0 {
			backfilledCount++
		}
	}

	// Atomically remove legacy PM type labels and all junction rows.
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	delRows, err := tx.Query(ctx, `
		SELECT lb.id::text
		FROM issue_label lb
		WHERE lb.workspace_id = $1::uuid
		  AND lb.resource_type = 'issue'
		  AND (
			lb.description = $2
			OR (
				LOWER(lb.name) IN ('需求', '缺陷', '任务')
				AND EXISTS (SELECT 1 FROM pm_project_sync ps WHERE ps.target_workspace_id = $1::uuid)
			)
		  )
	`, wsID, legacyPMTypeLabelDesc)
	if err != nil {
		return err
	}
	var legacyLabelIDs []string
	for delRows.Next() {
		var id string
		if delRows.Scan(&id) == nil && id != "" {
			legacyLabelIDs = append(legacyLabelIDs, id)
		}
	}
	delRows.Close()
	if err := delRows.Err(); err != nil {
		return err
	}

	if len(legacyLabelIDs) > 0 {
		for _, delSQL := range []string{
			`DELETE FROM issue_to_label WHERE label_id = ANY($1::uuid[])`,
			`DELETE FROM agent_to_label WHERE label_id = ANY($1::uuid[])`,
			`DELETE FROM skill_to_label WHERE label_id = ANY($1::uuid[])`,
			`DELETE FROM issue_label WHERE id = ANY($1::uuid[])`,
		} {
			if _, delErr := tx.Exec(ctx, delSQL, legacyLabelIDs); delErr != nil {
				return delErr
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if backfilledCount > 0 || len(legacyLabelIDs) > 0 {
		slog.Info("pm: migrated work item type labels to custom property",
			"workspace_id", wsID,
			"property_id", propID,
			"backfilled_issues", backfilledCount,
			"deleted_labels", len(legacyLabelIDs),
		)
	}
	return nil
}
