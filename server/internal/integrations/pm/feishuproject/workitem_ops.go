package feishuproject

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/integrations/pm"
)

const metadataCacheTTL = 5 * time.Minute

type fieldConf struct {
	FieldKey     string `json:"field_key"`
	FieldName    string `json:"field_name"`
	FieldTypeKey string `json:"field_type_key"`
	IsRequired   int    `json:"is_required"`
	DefaultValue *struct {
		DefaultAppear int32 `json:"default_appear"`
		Value         any   `json:"value"`
	} `json:"default_value"`
	Options []struct {
		Label string `json:"label"`
		Value string `json:"value"`
	} `json:"options"`
}

type cachedFieldConfs struct {
	fields    []fieldConf
	expiresAt time.Time
}

type cachedTemplateID struct {
	id        int64
	expiresAt time.Time
}

type cachedRoles struct {
	roles     []pm.RoleDefinition
	expiresAt time.Time
}

type rawWorkflowQueryResp struct {
	WorkflowNodes  []rawWorkflowNode `json:"workflow_nodes"`
	StateFlowNodes []struct {
		ID          string `json:"id"`
		StateKey    string `json:"state_key"`
		Name        string `json:"name"`
		Status      int    `json:"status"`
		TargetState struct {
			StateKey     string `json:"state_key"`
			TransitionID int64  `json:"transition_id"`
		} `json:"target_state"`
	} `json:"state_flow_nodes"`
	Connections []struct {
		SourceStateKey string `json:"source_state_key"`
		TargetStateKey string `json:"target_state_key"`
		TransitionID   int64  `json:"transition_id"`
	} `json:"connections"`
}

func workItemURL(baseURL, projectKey, workItemTypeKey, workItemID string) string {
	wt := strings.TrimSpace(workItemTypeKey)
	if wt == "" {
		wt = "story"
	}
	return fmt.Sprintf("%s/%s/%s/detail/%s", strings.TrimRight(baseURL, "/"), projectKey, wt, workItemID)
}

// decodeExternalID handles Feishu Project's response data shapes:
// bare int64 (real OpenAPI), string, or object with id/work_item_id/comment_id/task_id.
func decodeExternalID(raw json.RawMessage) (string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "", fmt.Errorf("empty feishu external id in response")
	}
	var num int64
	if json.Unmarshal(raw, &num) == nil && num > 0 {
		return strconv.FormatInt(num, 10), nil
	}
	var str string
	if json.Unmarshal(raw, &str) == nil && strings.TrimSpace(str) != "" {
		return strings.TrimSpace(str), nil
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) == nil && obj != nil {
		if wi, ok := obj["work_item"].(map[string]any); ok {
			for _, k := range []string{"work_item_id", "id"} {
				if id := parseAnyID(wi[k]); id != "" {
					return id, nil
				}
			}
		}
		for _, k := range []string{"id", "work_item_id", "comment_id", "task_id"} {
			if id := parseAnyID(obj[k]); id != "" {
				return id, nil
			}
		}
	}
	return "", fmt.Errorf("unrecognized feishu id response: %s", trimmed)
}

func parseAnyID(v any) string {
	switch val := v.(type) {
	case float64:
		if val > 0 {
			return strconv.FormatInt(int64(val), 10)
		}
	case int64:
		if val > 0 {
			return strconv.FormatInt(val, 10)
		}
	case string:
		s := strings.TrimSpace(val)
		if s != "" && s != "0" {
			return s
		}
	}
	return ""
}

func parseIDOrString(s string) any {
	s = strings.TrimSpace(s)
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
		return n
	}
	return s
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func (p *Provider) fetchWorkItemMeta(ctx context.Context, conn pm.ConnectionConfig, userKey, projectKey, typeKey string) ([]fieldConf, error) {
	cacheKey := resolveBaseURL(conn.BaseURL) + "|" + projectKey + "|" + typeKey
	now := time.Now()

	p.cacheMu.RLock()
	if p.metaCache != nil {
		if entry, ok := p.metaCache[cacheKey]; ok && now.Before(entry.expiresAt) {
			p.cacheMu.RUnlock()
			return entry.fields, nil
		}
	}
	p.cacheMu.RUnlock()

	var rawData json.RawMessage
	if err := p.client.doJSON(ctx, conn, http.MethodGet, fmt.Sprintf("/open_api/%s/work_item/%s/meta", projectKey, typeKey), userKey, "", nil, &rawData); err != nil {
		return nil, err
	}

	var fields []fieldConf
	if json.Unmarshal(rawData, &fields) != nil || fields == nil {
		var wrapper struct {
			Fields []fieldConf `json:"fields"`
		}
		if err := json.Unmarshal(rawData, &wrapper); err != nil {
			return nil, err
		}
		fields = wrapper.Fields
	}

	p.cacheMu.Lock()
	if p.metaCache == nil {
		p.metaCache = make(map[string]cachedFieldConfs)
	}
	p.metaCache[cacheKey] = cachedFieldConfs{fields: fields, expiresAt: now.Add(metadataCacheTTL)}
	p.cacheMu.Unlock()
	return fields, nil
}

func (p *Provider) fetchDefaultTemplateID(ctx context.Context, conn pm.ConnectionConfig, userKey, projectKey, typeKey string) int64 {
	cacheKey := resolveBaseURL(conn.BaseURL) + "|" + projectKey + "|" + typeKey
	now := time.Now()

	p.cacheMu.RLock()
	if p.templateCache != nil {
		if entry, ok := p.templateCache[cacheKey]; ok && now.Before(entry.expiresAt) {
			p.cacheMu.RUnlock()
			return entry.id
		}
	}
	p.cacheMu.RUnlock()

	var list []struct {
		TemplateID any   `json:"template_id"`
		IsDisabled int32 `json:"is_disabled"`
	}
	var chosen int64
	if err := p.client.doJSON(ctx, conn, http.MethodGet, fmt.Sprintf("/open_api/%s/template_list/%s", projectKey, typeKey), userKey, "", nil, &list); err == nil {
		for _, item := range list {
			if item.IsDisabled == 1 {
				continue
			}
			if idStr := parseAnyID(item.TemplateID); idStr != "" {
				if n, pErr := strconv.ParseInt(idStr, 10, 64); pErr == nil && n > 0 {
					chosen = n
					break
				}
			}
		}
	}

	p.cacheMu.Lock()
	if p.templateCache == nil {
		p.templateCache = make(map[string]cachedTemplateID)
	}
	p.templateCache[cacheKey] = cachedTemplateID{id: chosen, expiresAt: now.Add(metadataCacheTTL)}
	p.cacheMu.Unlock()
	return chosen
}

func (p *Provider) fetchDefaultOwnerRoleID(ctx context.Context, conn pm.ConnectionConfig, userKey, projectKey, typeKey string) string {
	cacheKey := resolveBaseURL(conn.BaseURL) + "|" + projectKey + "|" + typeKey
	now := time.Now()

	var roles []pm.RoleDefinition
	p.cacheMu.RLock()
	if p.rolesCache != nil {
		if entry, ok := p.rolesCache[cacheKey]; ok && now.Before(entry.expiresAt) {
			roles = entry.roles
		}
	}
	p.cacheMu.RUnlock()

	if roles == nil {
		roles = p.fetchFlowRoles(ctx, conn, userKey, projectKey, typeKey)
		p.cacheMu.Lock()
		if p.rolesCache == nil {
			p.rolesCache = make(map[string]cachedRoles)
		}
		p.rolesCache[cacheKey] = cachedRoles{roles: roles, expiresAt: now.Add(metadataCacheTTL)}
		p.cacheMu.Unlock()
	}

	for _, r := range roles {
		if r.IsOwner && r.ID != "" {
			return r.ID
		}
	}
	if len(roles) > 0 && roles[0].ID != "" {
		return roles[0].ID
	}
	return "owner"
}

func mapPriorityFieldValue(meta []fieldConf, priority string) any {
	norm := strings.ToLower(strings.TrimSpace(priority))
	var aliases []string
	switch norm {
	case "urgent", "p0":
		aliases = []string{"p0", "urgent", "紧急", "特急", "致命", "blocker", "critical", "highest", "0"}
	case "high", "p1":
		aliases = []string{"p1", "high", "高", "重要", "1"}
	case "medium", "p2", "normal":
		aliases = []string{"p2", "medium", "normal", "中", "普通", "一般", "2"}
	case "low", "p3":
		aliases = []string{"p3", "low", "低", "次要", "minor", "lowest", "3"}
	default:
		aliases = []string{norm}
	}

	for _, f := range meta {
		if f.FieldKey != "priority" || len(f.Options) == 0 {
			continue
		}
		for _, alias := range aliases {
			for _, o := range f.Options {
				if strings.EqualFold(o.Value, alias) || strings.EqualFold(o.Label, alias) {
					return map[string]any{"value": o.Value}
				}
			}
		}
		for _, alias := range aliases {
			for _, o := range f.Options {
				if strings.Contains(strings.ToLower(o.Value), alias) || strings.Contains(strings.ToLower(o.Label), alias) {
					return map[string]any{"value": o.Value}
				}
			}
		}
	}
	return map[string]any{"value": priority}
}

func resolveLinkedStoryFieldKey(meta []fieldConf) string {
	for _, f := range meta {
		if f.FieldKey == "_field_linked_story" || f.FieldKey == "parent_work_item_id" {
			return f.FieldKey
		}
	}
	for _, f := range meta {
		if f.FieldTypeKey == "work_item_related_select" &&
			(strings.Contains(f.FieldName, "需求") || strings.Contains(strings.ToLower(f.FieldName), "story")) {
			return f.FieldKey
		}
	}
	return "_field_linked_story"
}

func orderedFieldPairs(m map[string]any) []map[string]any {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		out = append(out, map[string]any{
			"field_key":   k,
			"field_value": m[k],
		})
	}
	return out
}

func (p *Provider) CreateWorkItem(ctx context.Context, conn pm.ConnectionConfig, actorExternalID, projectKey string, in pm.CreateWorkItemInput) (*pm.CreateWorkItemResult, error) {
	userKey := strings.TrimSpace(actorExternalID)
	meta, _ := p.fetchWorkItemMeta(ctx, conn, userKey, projectKey, in.WorkItemTypeKey)

	templateID := in.TemplateID
	if templateID <= 0 {
		templateID = p.fetchDefaultTemplateID(ctx, conn, userKey, projectKey, in.WorkItemTypeKey)
	}

	fieldMap := map[string]any{}
	if strings.TrimSpace(in.Description) != "" {
		fieldMap["description"] = in.Description
	}
	if strings.TrimSpace(in.Priority) != "" {
		fieldMap["priority"] = mapPriorityFieldValue(meta, in.Priority)
	}
	if in.StartMs > 0 || in.EndMs > 0 {
		fieldMap["schedule"] = map[string]any{"start_time": in.StartMs, "end_time": in.EndMs}
	}
	if len(in.OwnerUserKeys) > 0 {
		roleID := strings.TrimSpace(in.OwnerRoleID)
		if roleID == "" {
			roleID = p.fetchDefaultOwnerRoleID(ctx, conn, userKey, projectKey, in.WorkItemTypeKey)
		}
		if roleID != "" {
			fieldMap["role_owners"] = []map[string]any{{"role": roleID, "owners": in.OwnerUserKeys}}
		}
	}
	if strings.TrimSpace(in.SprintExternalID) != "" {
		if sprintKey := p.resolveSprintFieldKey(ctx, conn, userKey, projectKey, []string{in.WorkItemTypeKey}); sprintKey != "" {
			fieldMap[sprintKey] = parseIDOrString(in.SprintExternalID)
		}
	}
	if strings.TrimSpace(in.ParentStoryExternalID) != "" && in.WorkItemTypeKey != "story" {
		linkKey := resolveLinkedStoryFieldKey(meta)
		fieldMap[linkKey] = parseIDOrString(in.ParentStoryExternalID)
	}
	for k, v := range in.ExtraFields {
		if strings.TrimSpace(k) != "" && k != "name" {
			fieldMap[k] = v
		}
	}
	for _, f := range meta {
		if f.IsRequired == 1 && f.FieldKey != "name" && f.FieldKey != "" {
			if _, exists := fieldMap[f.FieldKey]; !exists && f.DefaultValue != nil && f.DefaultValue.Value != nil {
				fieldMap[f.FieldKey] = f.DefaultValue.Value
			}
		}
	}

	body := map[string]any{
		"work_item_type_key": in.WorkItemTypeKey,
		"name":               strings.TrimSpace(in.Name),
	}
	if templateID > 0 {
		body["template_id"] = templateID
	}
	if pairs := orderedFieldPairs(fieldMap); len(pairs) > 0 {
		body["field_value_pairs"] = pairs
	}

	var rawData json.RawMessage
	if err := p.client.doJSON(ctx, conn, http.MethodPost, fmt.Sprintf("/open_api/%s/work_item/create", projectKey), userKey, "", body, &rawData); err != nil {
		return nil, err
	}
	extID, err := decodeExternalID(rawData)
	if err != nil {
		return nil, err
	}
	return &pm.CreateWorkItemResult{
		ExternalID:  extID,
		ExternalURL: workItemURL(resolveBaseURL(conn.BaseURL), projectKey, in.WorkItemTypeKey, extID),
	}, nil
}

func (p *Provider) UpdateWorkItem(ctx context.Context, conn pm.ConnectionConfig, actorExternalID, projectKey, issueType, issueID string, in pm.UpdateWorkItemInput) error {
	userKey := strings.TrimSpace(actorExternalID)
	updateFields := make([]map[string]any, 0, 8)
	var meta []fieldConf

	if in.Name != nil {
		updateFields = append(updateFields, map[string]any{"field_key": "name", "field_value": *in.Name})
	}
	if in.Description != nil {
		updateFields = append(updateFields, map[string]any{"field_key": "description", "field_value": *in.Description})
	}
	if in.Priority != nil {
		meta, _ = p.fetchWorkItemMeta(ctx, conn, userKey, projectKey, issueType)
		updateFields = append(updateFields, map[string]any{"field_key": "priority", "field_value": mapPriorityFieldValue(meta, *in.Priority)})
	}
	if in.UpdateSchedule {
		var startMs, endMs int64
		if in.StartMs != nil {
			startMs = *in.StartMs
		}
		if in.EndMs != nil {
			endMs = *in.EndMs
		}
		updateFields = append(updateFields, map[string]any{
			"field_key":   "schedule",
			"field_value": map[string]any{"start_time": startMs, "end_time": endMs},
		})
	}
	if in.UpdateOwners {
		roleID := strings.TrimSpace(in.OwnerRoleID)
		if roleID == "" {
			roleID = p.fetchDefaultOwnerRoleID(ctx, conn, userKey, projectKey, issueType)
		}
		if roleID != "" {
			updateFields = append(updateFields, map[string]any{
				"field_key":   "role_owners",
				"field_value": []map[string]any{{"role": roleID, "owners": nonNilStrings(in.OwnerUserKeys)}},
			})
		}
	}
	if in.SprintExternalID != nil {
		if sprintKey := p.resolveSprintFieldKey(ctx, conn, userKey, projectKey, []string{issueType}); sprintKey != "" {
			var val any
			if strings.TrimSpace(*in.SprintExternalID) != "" {
				val = parseIDOrString(*in.SprintExternalID)
			}
			updateFields = append(updateFields, map[string]any{"field_key": sprintKey, "field_value": val})
		}
	}
	if in.ParentStoryExternalID != nil && strings.TrimSpace(*in.ParentStoryExternalID) != "" && issueType != "story" {
		if meta == nil {
			meta, _ = p.fetchWorkItemMeta(ctx, conn, userKey, projectKey, issueType)
		}
		linkKey := resolveLinkedStoryFieldKey(meta)
		updateFields = append(updateFields, map[string]any{
			"field_key":   linkKey,
			"field_value": parseIDOrString(*in.ParentStoryExternalID),
		})
	}
	if len(in.ExtraFields) > 0 {
		for _, pair := range orderedFieldPairs(in.ExtraFields) {
			updateFields = append(updateFields, pair)
		}
	}
	if len(updateFields) == 0 {
		return nil
	}

	body := map[string]any{"update_fields": updateFields}
	return p.client.doJSON(ctx, conn, http.MethodPut, fmt.Sprintf("/open_api/%s/work_item/%s/%s", projectKey, issueType, issueID), userKey, "", body, nil)
}

func (p *Provider) DeleteWorkItem(ctx context.Context, conn pm.ConnectionConfig, actorExternalID, projectKey, issueType, issueID string) error {
	return p.client.doJSON(ctx, conn, http.MethodDelete, fmt.Sprintf("/open_api/%s/work_item/%s/%s", projectKey, issueType, issueID), actorExternalID, "", nil, nil)
}

func (p *Provider) AbortWorkItem(ctx context.Context, conn pm.ConnectionConfig, actorExternalID, projectKey, issueType, issueID string, aborted bool, reason string) error {
	body := map[string]any{"is_aborted": aborted}
	if strings.TrimSpace(reason) != "" {
		body["reason"] = reason
	}
	return p.client.doJSON(ctx, conn, http.MethodPut, fmt.Sprintf("/open_api/%s/work_item/%s/%s/abort", projectKey, issueType, issueID), actorExternalID, "", body, nil)
}

func (p *Provider) CreateSubTask(ctx context.Context, conn pm.ConnectionConfig, actorExternalID, projectKey, parentType, parentID, name, note string, assigneeKeys []string, startMs, endMs int64) (string, string, error) {
	if strings.TrimSpace(parentType) == "" {
		parentType = "story"
	}
	var wf rawWorkflowQueryResp
	nodeID := ""
	if err := p.client.doJSON(ctx, conn, http.MethodPost, fmt.Sprintf("/open_api/%s/work_item/%s/%s/workflow/query", projectKey, parentType, parentID), actorExternalID, "", map[string]any{"flow_type": 0}, &wf); err == nil {
		for _, pass := range []int{2, 1} {
			for _, n := range wf.WorkflowNodes {
				if n.Status == pass {
					nodeID = n.StateKey
					if nodeID == "" {
						nodeID = n.ID
					}
					break
				}
			}
			if nodeID != "" {
				break
			}
		}
		if nodeID == "" && len(wf.WorkflowNodes) > 0 {
			nodeID = wf.WorkflowNodes[0].StateKey
			if nodeID == "" {
				nodeID = wf.WorkflowNodes[0].ID
			}
		}
	}
	if nodeID == "" {
		return "", "", fmt.Errorf("未能获取父工作项的可创建子任务节点")
	}
	body := map[string]any{"node_id": nodeID, "name": name}
	if note != "" {
		body["note"] = note
	}
	if len(assigneeKeys) > 0 {
		body["assignee"] = assigneeKeys
	}
	if startMs > 0 || endMs > 0 {
		body["schedule"] = map[string]any{"estimate_start_date": startMs, "estimate_end_date": endMs}
	}
	var rawData json.RawMessage
	path := fmt.Sprintf("/open_api/%s/work_item/%s/%s/workflow/task", projectKey, parentType, parentID)
	if err := p.client.doJSON(ctx, conn, http.MethodPost, path, actorExternalID, "", body, &rawData); err != nil {
		return "", "", err
	}
	taskID, err := decodeExternalID(rawData)
	if err != nil {
		return "", "", err
	}
	return taskID, nodeID, nil
}

func (p *Provider) UpdateSubTask(ctx context.Context, conn pm.ConnectionConfig, actorExternalID, projectKey, parentType, parentID, nodeID, taskID string, in pm.SubTaskUpdateInput) error {
	if strings.TrimSpace(parentType) == "" {
		parentType = "story"
	}
	body := map[string]any{}
	if in.Name != nil {
		body["name"] = *in.Name
	}
	if in.Note != nil {
		body["note"] = *in.Note
	}
	if in.UpdateAssignees {
		body["assignee"] = nonNilStrings(in.AssigneeKeys)
	}
	if in.UpdateSchedule {
		body["schedule"] = map[string]any{"estimate_start_date": in.StartMs, "estimate_end_date": in.EndMs}
	}
	if len(body) == 0 {
		return nil
	}
	path := fmt.Sprintf("/open_api/%s/work_item/%s/%s/workflow/%s/task/%s", projectKey, parentType, parentID, nodeID, taskID)
	return p.client.doJSON(ctx, conn, http.MethodPost, path, actorExternalID, "", body, nil)
}

func (p *Provider) ModifySubTask(ctx context.Context, conn pm.ConnectionConfig, actorExternalID, projectKey, parentType, parentID, nodeID, taskID, action string) error {
	if strings.TrimSpace(parentType) == "" {
		parentType = "story"
	}
	tid, err := strconv.ParseInt(strings.TrimSpace(taskID), 10, 64)
	if err != nil || tid <= 0 {
		return fmt.Errorf("invalid feishu subtask id: %q", taskID)
	}
	if action == "" {
		action = "confirm"
	}
	path := fmt.Sprintf("/open_api/%s/work_item/%s/%s/subtask/modify", projectKey, parentType, parentID)
	return p.client.doJSON(ctx, conn, http.MethodPost, path, actorExternalID, "", map[string]any{
		"node_id": nodeID,
		"task_id": tid,
		"action":  action,
	}, nil)
}

func (p *Provider) DeleteSubTask(ctx context.Context, conn pm.ConnectionConfig, actorExternalID, projectKey, parentType, parentID, taskID string) error {
	if strings.TrimSpace(parentType) == "" {
		parentType = "story"
	}
	path := fmt.Sprintf("/open_api/%s/work_item/%s/%s/task/%s", projectKey, parentType, parentID, taskID)
	return p.client.doJSON(ctx, conn, http.MethodDelete, path, actorExternalID, "", nil, nil)
}

func (p *Provider) QueryWorkflow(ctx context.Context, conn pm.ConnectionConfig, actorExternalID, projectKey, issueType, issueID, flowMode string) (*pm.WorkflowSnapshot, error) {
	flowType := 0
	if flowMode == "state_machine" {
		flowType = 1
	}
	path := fmt.Sprintf("/open_api/%s/work_item/%s/%s/workflow/query", projectKey, issueType, issueID)
	var wf rawWorkflowQueryResp
	err := p.client.doJSON(ctx, conn, http.MethodPost, path, actorExternalID, "", map[string]any{"flow_type": flowType}, &wf)
	if err == nil && flowType == 1 && len(wf.StateFlowNodes) == 0 && len(wf.Connections) == 0 && len(wf.WorkflowNodes) == 0 {
		_ = p.client.doJSON(ctx, conn, http.MethodPost, path, actorExternalID, "", map[string]any{"flow_type": 0}, &wf)
	} else if err != nil {
		return nil, err
	}

	snap := &pm.WorkflowSnapshot{
		FlowMode:             flowMode,
		Nodes:                make([]pm.CanonicalWorkflowNode, 0, len(wf.WorkflowNodes)),
		AvailableTransitions: []pm.RemoteTransition{},
		AllConnections:       []pm.RemoteTransition{},
	}
	if snap.FlowMode == "" {
		if len(wf.StateFlowNodes) > 0 {
			snap.FlowMode = "state_machine"
		} else {
			snap.FlowMode = "dag_nodes"
		}
	}

	stateNames := map[string]string{}
	for _, n := range wf.StateFlowNodes {
		key := strings.TrimSpace(n.StateKey)
		if key == "" {
			key = strings.TrimSpace(n.ID)
		}
		if key == "" {
			continue
		}
		name := strings.TrimSpace(n.Name)
		if name == "" {
			name = key
		}
		stateNames[key] = name
		if n.Status == 2 {
			snap.CurrentStateKey = key
			snap.CurrentStateName = name
		}
	}

	for _, c := range wf.Connections {
		if c.TransitionID <= 0 {
			continue
		}
		targetName := stateNames[c.TargetStateKey]
		if targetName == "" {
			targetName = c.TargetStateKey
		}
		snap.AllConnections = append(snap.AllConnections, pm.RemoteTransition{
			TransitionID:    c.TransitionID,
			SourceStateKey:  c.SourceStateKey,
			TargetStateKey:  c.TargetStateKey,
			TargetStateName: targetName,
		})
	}
	if len(snap.AllConnections) == 0 {
		for _, n := range wf.StateFlowNodes {
			src := strings.TrimSpace(n.StateKey)
			if src == "" {
				src = strings.TrimSpace(n.ID)
			}
			if n.TargetState.TransitionID > 0 && n.TargetState.StateKey != "" {
				targetName := stateNames[n.TargetState.StateKey]
				if targetName == "" {
					targetName = n.TargetState.StateKey
				}
				snap.AllConnections = append(snap.AllConnections, pm.RemoteTransition{
					TransitionID:    n.TargetState.TransitionID,
					SourceStateKey:  src,
					TargetStateKey:  n.TargetState.StateKey,
					TargetStateName: targetName,
				})
			}
		}
	}

	seenTargets := map[string]bool{}
	for _, c := range snap.AllConnections {
		if snap.CurrentStateKey != "" && c.SourceStateKey != snap.CurrentStateKey {
			continue
		}
		if c.TargetStateKey == snap.CurrentStateKey {
			continue
		}
		key := strconv.FormatInt(c.TransitionID, 10) + ":" + c.TargetStateKey
		if !seenTargets[key] {
			seenTargets[key] = true
			snap.AvailableTransitions = append(snap.AvailableTransitions, c)
		}
	}

	depsByTarget := map[string][]string{}
	for _, c := range wf.Connections {
		if c.SourceStateKey != "" && c.TargetStateKey != "" {
			depsByTarget[c.TargetStateKey] = append(depsByTarget[c.TargetStateKey], c.SourceStateKey)
		}
	}
	for i, n := range wf.WorkflowNodes {
		cn := normalizeNode(i, n)
		if len(cn.DependsOn) == 0 {
			if deps := depsByTarget[cn.NodeKey]; len(deps) > 0 {
				cn.DependsOn = deps
			}
		}
		snap.Nodes = append(snap.Nodes, cn)
	}
	return snap, nil
}

func findTransitionPath(conns []pm.RemoteTransition, currentState, targetState string, maxHops int) []pm.RemoteTransition {
	if targetState == "" || len(conns) == 0 {
		return nil
	}
	if currentState == "" {
		for _, c := range conns {
			if c.TargetStateKey == targetState && c.TransitionID > 0 {
				return []pm.RemoteTransition{c}
			}
		}
		return nil
	}
	if maxHops <= 0 {
		maxHops = 4
	}
	type queueItem struct {
		state string
		path  []pm.RemoteTransition
	}
	q := []queueItem{{state: currentState}}
	visited := map[string]bool{currentState: true}
	for len(q) > 0 {
		cur := q[0]
		q = q[1:]
		if len(cur.path) >= maxHops {
			continue
		}
		for _, edge := range conns {
			if edge.SourceStateKey != cur.state || edge.TransitionID <= 0 {
				continue
			}
			nextPath := append(append([]pm.RemoteTransition{}, cur.path...), edge)
			if edge.TargetStateKey == targetState {
				return nextPath
			}
			if !visited[edge.TargetStateKey] {
				visited[edge.TargetStateKey] = true
				q = append(q, queueItem{state: edge.TargetStateKey, path: nextPath})
			}
		}
	}
	return nil
}

func (p *Provider) PushTransition(ctx context.Context, conn pm.ConnectionConfig, actorExternalID string, req pm.TransitionRequest) (*pm.TransitionResult, error) {
	if strings.TrimSpace(actorExternalID) == "" {
		return nil, fmt.Errorf("feishu project user_key is not bound for current user")
	}
	action := "confirm"
	if req.Action == "rollback_node" {
		action = "rollback"
	}
	path := fmt.Sprintf("/open_api/%s/workflow/%s/%s/node/%s/operate",
		req.ExternalProjectKey, req.ExternalIssueType, req.ExternalIssueID, req.NodeKey)
	body := map[string]any{
		"action": action,
		"fields": fieldsMapToSlice(req.Fields),
	}
	return p.doTransition(ctx, conn, actorExternalID, req.IdempotencyKey, path, body)
}

func (p *Provider) PushStatus(ctx context.Context, conn pm.ConnectionConfig, actorExternalID string, req pm.TransitionRequest) (*pm.TransitionResult, error) {
	if strings.TrimSpace(actorExternalID) == "" {
		return nil, fmt.Errorf("feishu project user_key is not bound for current user")
	}
	path := fmt.Sprintf("/open_api/%s/workflow/%s/%s/node/state_change",
		req.ExternalProjectKey, req.ExternalIssueType, req.ExternalIssueID)

	if tid, err := strconv.ParseInt(strings.TrimSpace(req.TargetState), 10, 64); err == nil && tid > 0 {
		body := map[string]any{
			"transition_id": tid,
			"fields":        fieldsMapToSlice(req.Fields),
		}
		res, err := p.doTransition(ctx, conn, actorExternalID, req.IdempotencyKey, path, body)
		if err != nil {
			return nil, err
		}
		if res.RemoteStatus == "" {
			if snap, qErr := p.QueryWorkflow(ctx, conn, actorExternalID, req.ExternalProjectKey, req.ExternalIssueType, req.ExternalIssueID, "state_machine"); qErr == nil && snap.CurrentStateKey != "" {
				res.RemoteStatus = snap.CurrentStateKey
			}
		}
		return res, nil
	}

	snap, err := p.QueryWorkflow(ctx, conn, actorExternalID, req.ExternalProjectKey, req.ExternalIssueType, req.ExternalIssueID, "state_machine")
	if err != nil {
		return nil, err
	}
	if snap.CurrentStateKey != "" && snap.CurrentStateKey == req.TargetState {
		return &pm.TransitionResult{
			RemoteStatus:    req.TargetState,
			RemoteUpdatedAt: time.Now().UTC(),
		}, nil
	}
	hops := findTransitionPath(snap.AllConnections, snap.CurrentStateKey, req.TargetState, 4)
	if len(hops) == 0 {
		return nil, fmt.Errorf("飞书状态流无法从 %q 流转到 %q", snap.CurrentStateKey, req.TargetState)
	}

	var lastRes *pm.TransitionResult
	for i, hop := range hops {
		idemKey := req.IdempotencyKey
		if idemKey != "" && len(hops) > 1 {
			idemKey = fmt.Sprintf("%s-%d", idemKey, i)
		}
		var fields []map[string]any
		if i == len(hops)-1 {
			fields = fieldsMapToSlice(req.Fields)
		}
		body := map[string]any{
			"transition_id": hop.TransitionID,
			"fields":        fields,
		}
		res, stepErr := p.doTransition(ctx, conn, actorExternalID, idemKey, path, body)
		if stepErr != nil {
			return nil, stepErr
		}
		lastRes = res
	}
	if lastRes == nil {
		lastRes = &pm.TransitionResult{RemoteUpdatedAt: time.Now().UTC()}
	}
	if lastRes.RemoteStatus == "" {
		lastRes.RemoteStatus = req.TargetState
	}
	return lastRes, nil
}

func (p *Provider) doTransition(ctx context.Context, conn pm.ConnectionConfig, actorExternalID, idemKey, path string, body map[string]any) (*pm.TransitionResult, error) {
	var resp rawWorkItem
	if err := p.client.doJSON(ctx, conn, http.MethodPost, path, actorExternalID, idemKey, body, &resp); err != nil {
		return nil, err
	}
	res := &pm.TransitionResult{
		RemoteStatus:    resp.WorkItemStatus.StateKey,
		RemoteUpdatedAt: time.Now().UTC(),
	}
	if resp.UpdatedAt > 0 {
		res.RemoteUpdatedAt = millisToTime(resp.UpdatedAt)
	}
	for idx, n := range resp.WorkflowNodes {
		res.Nodes = append(res.Nodes, normalizeNode(idx, n))
	}
	return res, nil
}

func (p *Provider) PushComment(ctx context.Context, conn pm.ConnectionConfig, actorExternalID, projectKey, issueType, issueID, body string) (string, error) {
	path := fmt.Sprintf("/open_api/%s/work_item/%s/%s/comment/create", projectKey, issueType, issueID)
	var rawData json.RawMessage
	if err := p.client.doJSON(ctx, conn, http.MethodPost, path, actorExternalID, "", map[string]any{"content": body}, &rawData); err != nil {
		return "", err
	}
	if len(strings.TrimSpace(string(rawData))) == 0 {
		return "", nil
	}
	id, err := decodeExternalID(rawData)
	if err != nil {
		return "", nil
	}
	return id, nil
}

func (p *Provider) UpdateComment(ctx context.Context, conn pm.ConnectionConfig, actorExternalID, projectKey, issueType, issueID, commentID, body string) error {
	path := fmt.Sprintf("/open_api/%s/work_item/%s/%s/comment/%s", projectKey, issueType, issueID, commentID)
	return p.client.doJSON(ctx, conn, http.MethodPut, path, actorExternalID, "", map[string]any{"content": body}, nil)
}

func (p *Provider) DeleteComment(ctx context.Context, conn pm.ConnectionConfig, actorExternalID, projectKey, issueType, issueID, commentID string) error {
	path := fmt.Sprintf("/open_api/%s/work_item/%s/%s/comment/%s", projectKey, issueType, issueID, commentID)
	return p.client.doJSON(ctx, conn, http.MethodDelete, path, actorExternalID, "", nil, nil)
}
