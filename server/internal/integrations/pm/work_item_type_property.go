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

	"github.com/multica-ai/multica/server/pkg/dbid"
)

const (
	// WorkItemTypePropertyName is the workspace select property used to classify issues.
	WorkItemTypePropertyName = "任务类型"
	// WorkItemTypePropertyIcon matches an icon key in handler.validPropertyIcons.
	WorkItemTypePropertyIcon         = "layers-3"
	WorkItemTypePropertyDesc         = "任务的工作项类型（由同步配置自动维护）"
	legacyPMTypeLabelDesc            = "从飞书项目同步的工作项类型"
	maxWorkItemTypeOptions           = 200
	fieldMapWorkItemTypePropertyID   = "work_item_type.property_id"
	fieldMapWorkItemTypeOptionPrefix = "work_item_type.option."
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

func isTaskWorkItemTypeKey(typeKey string) bool {
	trimmed := strings.TrimSpace(typeKey)
	return trimmed != "" && !strings.EqualFold(trimmed, "sprint")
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

func inferWorkItemTypeKeyFromLegacyLabel(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "需求", "story", "requirement":
		return "story"
	case "缺陷", "issue", "bug", "defect":
		return "issue"
	case "任务", "sub_task", "subtask", "task":
		return "sub_task"
	case "迭代", "sprint":
		return "sprint"
	default:
		return ""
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

func buildWorkItemTypeSpecsFromSchema(selectedTypes []string, schema *SpaceSchema) []workItemTypeSpec {
	schemaByKey := make(map[string]string)
	if schema != nil {
		for _, t := range schema.WorkItemTypes {
			key := strings.ToLower(strings.TrimSpace(t.Key))
			name := strings.TrimSpace(t.Name)
			if key != "" && name != "" {
				schemaByKey[key] = name
			}
		}
	}
	seen := make(map[string]struct{}, len(selectedTypes))
	specs := make([]workItemTypeSpec, 0, len(selectedTypes))
	for _, rawKey := range selectedTypes {
		key := strings.TrimSpace(rawKey)
		if !isTaskWorkItemTypeKey(key) {
			continue
		}
		lowerKey := strings.ToLower(key)
		if _, dup := seen[lowerKey]; dup {
			continue
		}
		seen[lowerKey] = struct{}{}
		name := schemaByKey[lowerKey]
		if name == "" {
			name = canonicalWorkItemTypeName(key, "")
		}
		if name == "" {
			continue
		}
		specs = append(specs, workItemTypeSpec{Key: key, Name: name})
	}
	return specs
}

func extractWorkItemTypeOptionMap(fieldMap map[string]string) map[string]string {
	out := make(map[string]string)
	for k, v := range fieldMap {
		if !strings.HasPrefix(k, fieldMapWorkItemTypeOptionPrefix) {
			continue
		}
		typeKey := strings.TrimSpace(strings.TrimPrefix(k, fieldMapWorkItemTypeOptionPrefix))
		optID := strings.TrimSpace(v)
		if typeKey != "" && optID != "" {
			out[typeKey] = optID
		}
	}
	return out
}

func workItemTypePropertyIDFromFieldMap(fieldMap map[string]string) string {
	if fieldMap == nil {
		return ""
	}
	return strings.TrimSpace(fieldMap[fieldMapWorkItemTypePropertyID])
}

func workItemTypeOptionIDFromFieldMap(fieldMap map[string]string, typeKey string) string {
	trimmed := strings.TrimSpace(typeKey)
	if trimmed == "" || fieldMap == nil {
		return ""
	}
	if v := strings.TrimSpace(fieldMap[fieldMapWorkItemTypeOptionPrefix+trimmed]); v != "" {
		return v
	}
	for k, v := range fieldMap {
		if !strings.HasPrefix(k, fieldMapWorkItemTypeOptionPrefix) {
			continue
		}
		suffix := strings.TrimSpace(strings.TrimPrefix(k, fieldMapWorkItemTypeOptionPrefix))
		if strings.EqualFold(suffix, trimmed) {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func workItemTypeKeyForOptionID(fieldMap map[string]string, optionID string) string {
	target := strings.TrimSpace(optionID)
	if target == "" || len(fieldMap) == 0 {
		return ""
	}
	keys := make([]string, 0, len(fieldMap))
	for k := range fieldMap {
		if strings.HasPrefix(k, fieldMapWorkItemTypeOptionPrefix) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		if strings.TrimSpace(fieldMap[k]) == target {
			return strings.TrimSpace(strings.TrimPrefix(k, fieldMapWorkItemTypeOptionPrefix))
		}
	}
	return ""
}

func applyWorkItemTypeFieldMapping(fieldMap map[string]string, propID string, typeToOptionID map[string]string) (map[string]string, bool) {
	out := make(map[string]string, len(fieldMap)+len(typeToOptionID)+1)
	for k, v := range fieldMap {
		out[k] = v
	}
	changed := false
	trimmedProp := strings.TrimSpace(propID)
	if trimmedProp != "" && out[fieldMapWorkItemTypePropertyID] != trimmedProp {
		out[fieldMapWorkItemTypePropertyID] = trimmedProp
		changed = true
	}

	keys := make([]string, 0, len(typeToOptionID))
	for k := range typeToOptionID {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, rawKey := range keys {
		typeKey := strings.TrimSpace(rawKey)
		optID := strings.TrimSpace(typeToOptionID[rawKey])
		if !isTaskWorkItemTypeKey(typeKey) || optID == "" {
			continue
		}
		mapKey := fieldMapWorkItemTypeOptionPrefix + typeKey
		for existingKey := range out {
			if strings.HasPrefix(existingKey, fieldMapWorkItemTypeOptionPrefix) && existingKey != mapKey {
				suffix := strings.TrimSpace(strings.TrimPrefix(existingKey, fieldMapWorkItemTypeOptionPrefix))
				if strings.EqualFold(suffix, typeKey) {
					delete(out, existingKey)
					changed = true
				}
			}
		}
		if out[mapKey] != optID {
			out[mapKey] = optID
			changed = true
		}
	}
	return out, changed
}

func hasMissingWorkItemTypeMapping(selectedTypes []string, fieldMap map[string]string) bool {
	hasTaskType := false
	for _, tk := range selectedTypes {
		if isTaskWorkItemTypeKey(tk) {
			hasTaskType = true
			break
		}
	}
	if !hasTaskType {
		return false
	}
	if workItemTypePropertyIDFromFieldMap(fieldMap) == "" {
		return true
	}
	for _, tk := range selectedTypes {
		if !isTaskWorkItemTypeKey(tk) {
			continue
		}
		if workItemTypeOptionIDFromFieldMap(fieldMap, tk) == "" {
			return true
		}
	}
	return false
}

func mergePreservedFieldMapping(prev, incoming map[string]string) map[string]string {
	out := make(map[string]string, len(prev)+len(incoming))
	for k, v := range prev {
		out[k] = v
	}
	for k, v := range incoming {
		out[k] = v
	}
	return out
}

func mergeWorkItemTypeOptions(
	existing []workItemTypeOption,
	specs []workItemTypeSpec,
	mappedOptionIDs map[string]string,
) ([]workItemTypeOption, map[string]string, bool) {
	out := make([]workItemTypeOption, len(existing))
	copy(out, existing)

	indexByID := make(map[string]int, len(out))
	indexByLowerName := make(map[string]int, len(out))
	for i, opt := range out {
		if id := strings.TrimSpace(opt.ID); id != "" {
			indexByID[id] = i
		}
		if lowerName := strings.ToLower(strings.TrimSpace(opt.Name)); lowerName != "" {
			if _, exists := indexByLowerName[lowerName]; !exists {
				indexByLowerName[lowerName] = i
			}
		}
	}

	mappedByLowerKey := make(map[string]string, len(mappedOptionIDs))
	for k, v := range mappedOptionIDs {
		lowerKey := strings.ToLower(strings.TrimSpace(k))
		if lowerKey != "" && strings.TrimSpace(v) != "" {
			mappedByLowerKey[lowerKey] = strings.TrimSpace(v)
		}
	}

	resolved := make(map[string]string, len(specs))
	changed := false
	for _, spec := range specs {
		key := strings.TrimSpace(spec.Key)
		name := strings.TrimSpace(spec.Name)
		if name == "" {
			continue
		}
		if strings.EqualFold(key, "sprint") || (key == "" && (strings.EqualFold(name, "迭代") || strings.EqualFold(name, "sprint"))) {
			continue
		}
		lowerKey := strings.ToLower(key)
		if lowerKey != "" {
			if mappedID := mappedByLowerKey[lowerKey]; mappedID != "" {
				if idx, ok := indexByID[mappedID]; ok {
					oldLowerName := strings.ToLower(strings.TrimSpace(out[idx].Name))
					if strings.TrimSpace(out[idx].Name) != name {
						out[idx].Name = name
						if oldLowerName != "" && indexByLowerName[oldLowerName] == idx {
							delete(indexByLowerName, oldLowerName)
						}
						indexByLowerName[strings.ToLower(name)] = idx
						changed = true
					}
					resolved[key] = out[idx].ID
					continue
				}
			}
		}

		lowerName := strings.ToLower(name)
		if idx, ok := indexByLowerName[lowerName]; ok {
			if key != "" {
				resolved[key] = out[idx].ID
			}
			continue
		}
		if len(out) >= maxWorkItemTypeOptions {
			continue
		}
		opt := workItemTypeOption{
			ID:    uuidString(dbid.NewV7()),
			Name:  name,
			Color: workItemTypeColor(key, name),
		}
		out = append(out, opt)
		idx := len(out) - 1
		indexByID[opt.ID] = idx
		indexByLowerName[lowerName] = idx
		if key != "" {
			resolved[key] = opt.ID
		}
		changed = true
	}
	return out, resolved, changed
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

func (s *Service) ensureWorkItemTypeProperty(
	ctx context.Context,
	wsID, preferredPropID string,
	mappedOptionIDs map[string]string,
	specs ...workItemTypeSpec,
) (string, []workItemTypeOption, map[string]string, error) {
	if s.pool == nil {
		return "", nil, nil, fmt.Errorf("pm: database pool not initialized")
	}
	wsUUID, err := parseUUID(wsID)
	if err != nil || !wsUUID.Valid {
		return "", nil, nil, fmt.Errorf("invalid workspace id: %q", wsID)
	}

	validSpecs := make([]workItemTypeSpec, 0, len(specs))
	for _, spec := range specs {
		name := strings.TrimSpace(spec.Name)
		key := strings.TrimSpace(spec.Key)
		if name == "" {
			continue
		}
		if strings.EqualFold(key, "sprint") || (key == "" && (strings.EqualFold(name, "迭代") || strings.EqualFold(name, "sprint"))) {
			continue
		}
		validSpecs = append(validSpecs, workItemTypeSpec{Key: key, Name: name})
	}
	if len(validSpecs) == 0 {
		return "", nil, nil, nil
	}

	s.typePropMu.Lock()
	defer s.typePropMu.Unlock()

	loadExisting := func() (string, string, []byte, *time.Time, error) {
		var id, propType string
		var cfgRaw []byte
		var archivedAt *time.Time
		if pref := strings.TrimSpace(preferredPropID); pref != "" {
			if prefUUID, pErr := parseUUID(pref); pErr == nil && prefUUID.Valid {
				qErr := s.pool.QueryRow(ctx, `
					SELECT id::text, type, config, archived_at
					FROM issue_property
					WHERE id = $1::uuid AND workspace_id = $2::uuid
					LIMIT 1
				`, pref, wsID).Scan(&id, &propType, &cfgRaw, &archivedAt)
				if qErr == nil || !errors.Is(qErr, pgx.ErrNoRows) {
					return id, propType, cfgRaw, archivedAt, qErr
				}
			}
		}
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
		options, resolved, _ := mergeWorkItemTypeOptions(nil, validSpecs, mappedOptionIDs)
		cfgBytes, mErr := json.Marshal(workItemTypeConfig{Options: options})
		if mErr != nil {
			return "", nil, nil, mErr
		}
		newID := dbid.NewV7()
		_, insErr := s.pool.Exec(ctx, `
			INSERT INTO issue_property (id, workspace_id, name, type, description, icon, config, position)
			SELECT $1, $2::uuid, $3, 'select', $4, $5, $6::jsonb,
			       COALESCE((SELECT MAX(position) FROM issue_property WHERE workspace_id = $2::uuid), 0) + 1
			ON CONFLICT (workspace_id, LOWER(name)) DO NOTHING
		`, newID, wsID, WorkItemTypePropertyName, WorkItemTypePropertyDesc, WorkItemTypePropertyIcon, cfgBytes)
		if insErr != nil {
			return "", nil, nil, insErr
		}
		propID, propType, cfgRaw, archivedAt, err = loadExisting()
		if err != nil {
			return "", nil, nil, err
		}
		if propType == "select" && len(cfgRaw) > 0 && propID == uuidString(newID) {
			return propID, options, resolved, nil
		}
	} else if err != nil {
		return "", nil, nil, err
	}

	if propType != "select" {
		return "", nil, nil, fmt.Errorf("property %q has type %q, expected select", WorkItemTypePropertyName, propType)
	}

	var cfg workItemTypeConfig
	_ = json.Unmarshal(cfgRaw, &cfg)
	merged, resolved, changed := mergeWorkItemTypeOptions(cfg.Options, validSpecs, mappedOptionIDs)
	if archivedAt != nil || changed {
		cfgBytes, mErr := json.Marshal(workItemTypeConfig{Options: merged})
		if mErr != nil {
			return "", nil, nil, mErr
		}
		if _, upErr := s.pool.Exec(ctx, `
			UPDATE issue_property
			SET config = $2::jsonb, archived_at = NULL, updated_at = NOW()
			WHERE id = $1::uuid
		`, propID, cfgBytes); upErr != nil {
			return "", nil, nil, upErr
		}
	}
	return propID, merged, resolved, nil
}

func (s *Service) syncWorkItemTypePropertyFromSchema(
	ctx context.Context,
	syncID, wsID, connID, actorID, providerID, extProjectKey string,
	selectedTypes []string,
	fieldMap map[string]string,
) (map[string]string, bool, error) {
	hasTaskType := false
	for _, tk := range selectedTypes {
		if isTaskWorkItemTypeKey(tk) {
			hasTaskType = true
			break
		}
	}
	if !hasTaskType || s.pool == nil || wsID == "" {
		return fieldMap, false, nil
	}

	var schema *SpaceSchema
	if connID != "" && extProjectKey != "" {
		cfg, prov, err := s.loadConnectionAndProvider(ctx, "", connID)
		if err != nil {
			slog.Warn("pm: load provider for work item types failed", "sync_id", syncID, "error", err)
		} else if uk, ukErr := s.requireActorUserKey(ctx, actorID, providerID); ukErr != nil {
			slog.Warn("pm: require actor key for work item types failed", "sync_id", syncID, "error", ukErr)
		} else if fetched, sErr := prov.GetSpaceSchema(ctx, cfg, uk, extProjectKey, selectedTypes); sErr != nil {
			slog.Warn("pm: fetch space schema for work item types failed", "sync_id", syncID, "error", sErr)
		} else {
			schema = fetched
		}
	}

	specs := buildWorkItemTypeSpecsFromSchema(selectedTypes, schema)
	if len(specs) == 0 {
		return fieldMap, false, nil
	}

	propID, _, resolvedOpts, err := s.ensureWorkItemTypeProperty(
		ctx,
		wsID,
		workItemTypePropertyIDFromFieldMap(fieldMap),
		extractWorkItemTypeOptionMap(fieldMap),
		specs...,
	)
	if err != nil || propID == "" {
		return fieldMap, false, err
	}

	updatedFM, changed := applyWorkItemTypeFieldMapping(fieldMap, propID, resolvedOpts)
	if syncID != "" && changed {
		if _, upErr := s.pool.Exec(ctx, `
			UPDATE pm_project_sync SET field_mapping = $2::jsonb, updated_at = NOW() WHERE id = $1::uuid
		`, syncID, marshalJSONString(updatedFM, "{}")); upErr != nil {
			return updatedFM, changed, upErr
		}
	}
	return updatedFM, changed, nil
}

func (s *Service) ensureWorkItemTypeValue(
	ctx context.Context,
	wsID, connID, extProjectKey, issueID string,
	delta CanonicalWorkItemDelta,
) error {
	if !isTaskWorkItemTypeKey(delta.ExternalIssueType) {
		return nil
	}

	var syncID string
	var fieldMap map[string]string
	if connID != "" && extProjectKey != "" {
		var fdRaw []byte
		if err := s.pool.QueryRow(ctx, `
			SELECT id::text, COALESCE(field_mapping, '{}'::jsonb)
			FROM pm_project_sync
			WHERE target_workspace_id = $1::uuid AND connection_id = $2::uuid AND external_project_key = $3
			LIMIT 1
		`, wsID, connID, extProjectKey).Scan(&syncID, &fdRaw); err == nil {
			_ = json.Unmarshal(fdRaw, &fieldMap)
		}
	}

	propID := workItemTypePropertyIDFromFieldMap(fieldMap)
	optID := workItemTypeOptionIDFromFieldMap(fieldMap, delta.ExternalIssueType)
	if propID == "" || optID == "" {
		remoteTypeName, _ := delta.RemoteFields["work_item_type_name"].(string)
		typeName := canonicalWorkItemTypeName(delta.ExternalIssueType, remoteTypeName)
		if typeName == "" {
			return nil
		}
		var options []workItemTypeOption
		var resolvedOpts map[string]string
		var err error
		propID, options, resolvedOpts, err = s.ensureWorkItemTypeProperty(
			ctx,
			wsID,
			propID,
			extractWorkItemTypeOptionMap(fieldMap),
			workItemTypeSpec{
				Key:  delta.ExternalIssueType,
				Name: typeName,
			},
		)
		if err != nil || propID == "" {
			return err
		}
		if mapped := resolvedOpts[strings.TrimSpace(delta.ExternalIssueType)]; mapped != "" {
			optID = mapped
		} else {
			optID = findWorkItemTypeOptionID(options, typeName)
		}
		if optID == "" {
			return nil
		}
		if syncID != "" {
			updatedFM, fmChanged := applyWorkItemTypeFieldMapping(fieldMap, propID, resolvedOpts)
			if fmChanged {
				_, _ = s.pool.Exec(ctx, `
					UPDATE pm_project_sync SET field_mapping = $2::jsonb, updated_at = NOW() WHERE id = $1::uuid
				`, syncID, marshalJSONString(updatedFM, "{}"))
			}
		}
	}

	_, err := s.pool.Exec(ctx, `
		UPDATE issue
		SET properties = jsonb_set(properties, ARRAY[$2::text], to_jsonb($3::text), true),
		    updated_at = NOW()
		WHERE id = $1::uuid AND workspace_id = $4::uuid
		  AND (properties ->> $2::text) IS DISTINCT FROM $3::text
	`, issueID, propID, optID, wsID)
	return err
}

func (s *Service) resolveIssueWorkItemTypeSelection(ctx context.Context, wsID, issueID string, fieldMap map[string]string) (optionID, optionName string) {
	if s.pool == nil || wsID == "" || issueID == "" {
		return "", ""
	}
	var propID string
	var cfgRaw []byte
	found := false
	if prefID := workItemTypePropertyIDFromFieldMap(fieldMap); prefID != "" {
		if prefUUID, pErr := parseUUID(prefID); pErr == nil && prefUUID.Valid {
			if err := s.pool.QueryRow(ctx, `
				SELECT id::text, config
				FROM issue_property
				WHERE id = $1::uuid
				  AND workspace_id = $2::uuid
				  AND type = 'select'
				  AND archived_at IS NULL
				LIMIT 1
			`, prefID, wsID).Scan(&propID, &cfgRaw); err == nil {
				found = true
			}
		}
	}
	if !found {
		if err := s.pool.QueryRow(ctx, `
			SELECT id::text, config
			FROM issue_property
			WHERE workspace_id = $1::uuid
			  AND LOWER(name) = LOWER($2)
			  AND type = 'select'
			  AND archived_at IS NULL
			LIMIT 1
		`, wsID, WorkItemTypePropertyName).Scan(&propID, &cfgRaw); err != nil {
			return "", ""
		}
	}
	var optID string
	if err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(properties ->> $2::text, '')
		FROM issue
		WHERE id = $1::uuid AND workspace_id = $3::uuid
	`, issueID, propID, wsID).Scan(&optID); err != nil || optID == "" {
		return "", ""
	}
	var cfg workItemTypeConfig
	if err := json.Unmarshal(cfgRaw, &cfg); err != nil {
		return optID, ""
	}
	for _, opt := range cfg.Options {
		if opt.ID == optID {
			return optID, strings.TrimSpace(opt.Name)
		}
	}
	return optID, ""
}

// MigrateWorkItemTypeLabelsToProperty ensures the "任务类型" select property exists for active PM-synced
// workspaces, backfills missing values from existing links/labels, and deletes legacy PM type labels.
func (s *Service) MigrateWorkItemTypeLabelsToProperty(ctx context.Context) error {
	if s.pool == nil {
		return nil
	}
	wsRows, err := s.pool.Query(ctx, `
		SELECT DISTINCT w.id::text
		FROM workspace w
		WHERE EXISTS (SELECT 1 FROM pm_project_sync ps WHERE ps.target_workspace_id = w.id)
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
	var syncID string
	var syncTypesRaw, syncFieldRaw []byte
	var syncTypes []string
	var syncFieldMap map[string]string
	if err := s.pool.QueryRow(ctx, `
		SELECT id::text, COALESCE(work_item_types, '[]'::jsonb), COALESCE(field_mapping, '{}'::jsonb)
		FROM pm_project_sync
		WHERE target_workspace_id = $1::uuid
		ORDER BY created_at ASC
		LIMIT 1
	`, wsID).Scan(&syncID, &syncTypesRaw, &syncFieldRaw); err == nil {
		_ = json.Unmarshal(syncTypesRaw, &syncTypes)
		_ = json.Unmarshal(syncFieldRaw, &syncFieldMap)
	}

	specs := make([]workItemTypeSpec, 0)
	for _, tk := range syncTypes {
		if !isTaskWorkItemTypeKey(tk) {
			continue
		}
		if name := canonicalWorkItemTypeName(tk, ""); name != "" {
			specs = append(specs, workItemTypeSpec{Key: strings.TrimSpace(tk), Name: name})
		}
	}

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
			if !isTaskWorkItemTypeKey(extType) {
				continue
			}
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
				key := inferWorkItemTypeKeyFromLegacyLabel(trimmed)
				if strings.EqualFold(key, "sprint") {
					continue
				}
				specs = append(specs, workItemTypeSpec{Key: key, Name: trimmed})
			}
		}
	}
	labelSpecRows.Close()
	if err := labelSpecRows.Err(); err != nil {
		return err
	}

	if len(specs) == 0 {
		return nil
	}

	propID, options, resolvedOpts, err := s.ensureWorkItemTypeProperty(
		ctx,
		wsID,
		workItemTypePropertyIDFromFieldMap(syncFieldMap),
		extractWorkItemTypeOptionMap(syncFieldMap),
		specs...,
	)
	if err != nil || propID == "" {
		return err
	}
	if syncID != "" {
		if updatedFM, fmChanged := applyWorkItemTypeFieldMapping(syncFieldMap, propID, resolvedOpts); fmChanged {
			_, _ = s.pool.Exec(ctx, `
				UPDATE pm_project_sync SET field_mapping = $2::jsonb, updated_at = NOW() WHERE id = $1::uuid
			`, syncID, marshalJSONString(updatedFM, "{}"))
		}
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
			if !isTaskWorkItemTypeKey(extType) {
				continue
			}
			optID := resolvedOpts[strings.TrimSpace(extType)]
			if optID == "" {
				typeName := canonicalWorkItemTypeName(extType, remoteName)
				optID = optionByName[strings.ToLower(strings.TrimSpace(typeName))]
			}
			if optID != "" {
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
			if strings.EqualFold(inferWorkItemTypeKeyFromLegacyLabel(labelName), "sprint") {
				continue
			}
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
