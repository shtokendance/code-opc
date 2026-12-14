package feishuproject

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/internal/integrations/pm"
)

const ProviderName = "feishu_project"

// Provider implements pm.PMProvider for Feishu Project (project.feishu.cn).
type Provider struct {
	client *Client

	cacheMu       sync.RWMutex
	metaCache     map[string]cachedFieldConfs
	templateCache map[string]cachedTemplateID
	rolesCache    map[string]cachedRoles
}

// NewProvider returns a new Feishu Project provider adapter.
func NewProvider() *Provider {
	return &Provider{
		client:        NewClient(),
		metaCache:     make(map[string]cachedFieldConfs),
		templateCache: make(map[string]cachedTemplateID),
		rolesCache:    make(map[string]cachedRoles),
	}
}

func (p *Provider) ProviderID() string {
	return ProviderName
}

func (p *Provider) Descriptor() pm.ProviderDescriptor {
	return pm.ProviderDescriptor{
		ID:                ProviderName,
		Name:              "飞书项目",
		Description:       "将飞书项目的需求、缺陷与工作流导入到 CodeOPC 并保持同步。",
		Category:          "task_management",
		Status:            "available",
		SpaceLabel:        "飞书项目空间",
		AuthMode:          "plugin_user_key",
		SupportsUserOAuth: true,
		CredentialFields: []pm.CredentialFieldSchema{
			{Key: "name", Label: "实例名称", Type: "text", Required: true, Placeholder: "如：本来技术飞书项目"},
			{Key: "base_url", Label: "服务地址", Type: "url", Required: false, Default: "https://project.feishu.cn", Placeholder: "https://project.feishu.cn"},
			{Key: "plugin_id", Label: "Plugin ID", Type: "text", Required: true, Placeholder: "MII_..."},
			{Key: "plugin_secret", Label: "Plugin Secret", Type: "password", Required: true, Placeholder: "飞书项目插件 Secret"},
			{Key: "app_id", Label: "飞书开放平台 App ID", Type: "text", Required: false, Placeholder: "cli_...（选填，用于飞书登录绑定）"},
			{Key: "app_secret", Label: "飞书开放平台 App Secret", Type: "password", Required: false, Placeholder: "选填，与 App ID 配套使用"},
			{Key: "webhook_secret", Label: "Webhook Secret", Type: "password", Required: false, Placeholder: "选填，用于事件回调验签"},
		},
		Capabilities: p.Capabilities(),
	}
}

func (p *Provider) Capabilities() pm.ProviderCapabilities {
	return pm.ProviderCapabilities{
		SupportsDAG:                 true,
		SupportsStateMachine:        true,
		SupportsWebhook:             true,
		RequiresDynamicForm:         true,
		SupportsComments:            true,
		SupportsBidirectionalStatus: true,
		SupportsCreateWorkItem:      true,
		SupportsFileImport:          false,
		AuthMode:                    "plugin_user_key",
	}
}

func (p *Provider) TestConnection(ctx context.Context, conn pm.ConnectionConfig) error {
	if _, err := p.client.getPluginToken(ctx, conn); err != nil {
		return err
	}
	userKey := strings.TrimSpace(conn.Extra["default_user_key"])
	if userKey == "" {
		return nil
	}
	var spaces []string
	return p.client.doJSON(ctx, conn, http.MethodPost, "/open_api/projects", userKey, "", map[string]any{"user_key": userKey}, &spaces)
}

func (p *Provider) ResolveUserIdentity(ctx context.Context, conn pm.ConnectionConfig, projectKey, unionID, email, manualUserKey string) (string, map[string]any, error) {
	if uk := strings.TrimSpace(manualUserKey); uk != "" {
		return uk, map[string]any{"source": "manual", "user_key": uk}, nil
	}
	var candidates []map[string]any
	if u := strings.TrimSpace(unionID); u != "" {
		candidates = append(candidates, map[string]any{"out_ids": []string{u}})
	}
	if em := strings.TrimSpace(email); em != "" {
		candidates = append(candidates, map[string]any{"emails": []string{em}})
	}
	if len(candidates) == 0 {
		return "", nil, fmt.Errorf("union_id, email, or manual user_key is required")
	}

	var lastErr error
	for _, reqBody := range candidates {
		users, err := p.queryUsers(ctx, conn, "", reqBody)
		if err != nil {
			lastErr = err
			continue
		}
		if len(users) == 0 || users[0].ExternalUserID == "" {
			continue
		}
		u := users[0]
		return u.ExternalUserID, map[string]any{
			"name":       u.Name,
			"email":      u.Email,
			"avatar_url": u.AvatarURL,
			"user_key":   u.ExternalUserID,
		}, nil
	}
	if lastErr != nil {
		return "", nil, lastErr
	}
	return "", nil, fmt.Errorf("no matching feishu project user found")
}

func (p *Provider) ListSpaces(ctx context.Context, conn pm.ConnectionConfig, actorExternalID string) ([]pm.RemoteProject, error) {
	userKey := strings.TrimSpace(actorExternalID)
	var projectKeys []string
	if err := p.client.doJSON(ctx, conn, http.MethodPost, "/open_api/projects", userKey, "", map[string]any{"user_key": userKey}, &projectKeys); err != nil {
		return nil, fmt.Errorf("list feishu projects: %w", err)
	}
	projectNames := map[string]string{}
	if len(projectKeys) > 0 {
		var details map[string]struct {
			Name string `json:"name"`
		}
		if err := p.client.doJSON(ctx, conn, http.MethodPost, "/open_api/projects/detail", userKey, "", map[string]any{
			"project_keys": projectKeys,
			"user_key":     userKey,
		}, &details); err == nil {
			for k, d := range details {
				if name := strings.TrimSpace(d.Name); name != "" {
					projectNames[k] = name
				}
			}
		}
	}
	out := make([]pm.RemoteProject, 0, len(projectKeys))
	for _, k := range projectKeys {
		name := projectNames[k]
		if name == "" {
			name = k
		}
		out = append(out, pm.RemoteProject{Key: k, Name: name})
	}
	return out, nil
}

func (p *Provider) GetSpaceSchema(ctx context.Context, conn pm.ConnectionConfig, actorExternalID, projectKey string, workItemTypes []string) (*pm.SpaceSchema, error) {
	userKey := strings.TrimSpace(actorExternalID)
	schema := &pm.SpaceSchema{
		WorkItemTypes:     []pm.RemoteWorkItemType{},
		StatusesByType:    map[string][]pm.RemoteStatus{},
		StagesByType:      map[string][]pm.RemoteStatus{},
		TransitionsByType: map[string]map[string]string{},
		Sprints:           []pm.RemoteSprint{},
		RolesByType:       map[string][]pm.RoleDefinition{},
	}

	var allTypes []struct {
		TypeKey   string `json:"type_key"`
		Name      string `json:"name"`
		IsDisable int    `json:"is_disable"`
	}
	if err := p.client.doJSON(ctx, conn, http.MethodGet, fmt.Sprintf("/open_api/%s/work_item/all-types", projectKey), userKey, "", nil, &allTypes); err != nil {
		return nil, fmt.Errorf("list work item types: %w", err)
	}
	enabled := map[string]bool{}
	for _, t := range allTypes {
		if t.IsDisable == 2 || t.IsDisable == 0 {
			enabled[t.TypeKey] = true
		}
	}

	targetTypes := workItemTypes
	if len(targetTypes) == 0 {
		for _, t := range allTypes {
			if enabled[t.TypeKey] && (t.TypeKey == "story" || t.TypeKey == "issue" || t.TypeKey == "sub_task") {
				targetTypes = append(targetTypes, t.TypeKey)
			}
		}
	}

	workflowModeByType := map[string]string{}
	for _, t := range allTypes {
		if !enabled[t.TypeKey] {
			continue
		}
		mode := "dag_nodes"
		var detail struct {
			FlowMode   string `json:"flow_mode"`
			IsDisabled bool   `json:"is_disabled"`
		}
		if err := p.client.doJSON(ctx, conn, http.MethodGet, fmt.Sprintf("/open_api/%s/work_item/type/%s", projectKey, t.TypeKey), userKey, "", nil, &detail); err == nil {
			if strings.EqualFold(detail.FlowMode, "stateflow") || strings.EqualFold(detail.FlowMode, "state_machine") {
				mode = "state_machine"
			}
		}
		workflowModeByType[t.TypeKey] = mode
		schema.WorkItemTypes = append(schema.WorkItemTypes, pm.RemoteWorkItemType{
			Key:          t.TypeKey,
			Name:         t.Name,
			WorkflowMode: mode,
		})
	}

	for _, typeKey := range targetTypes {
		if !enabled[typeKey] {
			continue
		}
		schema.RolesByType[typeKey] = p.fetchFlowRoles(ctx, conn, userKey, projectKey, typeKey)
		statusOpts := p.fetchStatusOptions(ctx, conn, userKey, projectKey, typeKey)
		stages, stateNodes, transitions := p.fetchSampleWorkflow(ctx, conn, userKey, projectKey, typeKey, workflowModeByType[typeKey])
		if len(stages) > 0 {
			schema.StagesByType[typeKey] = stages
		}
		if merged := mergeRemoteStatuses(statusOpts, stateNodes); len(merged) > 0 {
			schema.StatusesByType[typeKey] = merged
		}
		if len(transitions) > 0 {
			schema.TransitionsByType[typeKey] = transitions
		}
	}

	var sprints []rawWorkItem
	if pg, err := p.client.doJSONPage(ctx, conn, http.MethodPost, fmt.Sprintf("/open_api/%s/work_item/filter", projectKey), userKey, "", map[string]any{
		"work_item_type_keys": []string{"sprint"},
		"page_num":            1,
		"page_size":           50,
	}, &sprints); err == nil {
		_ = pg
		for _, sp := range sprints {
			schema.Sprints = append(schema.Sprints, pm.RemoteSprint{
				ID:   strconv.FormatInt(sp.ID, 10),
				Name: sp.Name,
			})
		}
	}
	return schema, nil
}

func (p *Provider) fetchFlowRoles(ctx context.Context, conn pm.ConnectionConfig, userKey, projectKey, typeKey string) []pm.RoleDefinition {
	var raw []struct {
		ID            string `json:"id"`
		Name          string `json:"name"`
		IsOwner       bool   `json:"is_owner"`
		IsRequired    int    `json:"is_required"`
		IsMemberMulti bool   `json:"is_member_multi"`
	}
	if err := p.client.doJSON(ctx, conn, http.MethodGet, fmt.Sprintf("/open_api/%s/flow_roles/%s", projectKey, typeKey), userKey, "", nil, &raw); err != nil {
		return nil
	}
	out := make([]pm.RoleDefinition, 0, len(raw))
	for _, r := range raw {
		out = append(out, pm.RoleDefinition{
			ID:            r.ID,
			Name:          r.Name,
			IsOwner:       r.IsOwner,
			IsRequired:    r.IsRequired == 1,
			IsMemberMulti: r.IsMemberMulti,
		})
	}
	return out
}

type fieldAllOption struct {
	Label      string `json:"label"`
	Value      string `json:"value"`
	Color      string `json:"color"`
	IsDisabled int    `json:"is_disabled"`
}

type fieldAllEntry struct {
	FieldKey     string           `json:"field_key"`
	FieldName    string           `json:"field_name"`
	FieldTypeKey string           `json:"field_type_key"`
	IsRequired   int              `json:"is_required"`
	Options      []fieldAllOption `json:"options"`
}

func (p *Provider) fetchFieldAll(ctx context.Context, conn pm.ConnectionConfig, userKey, projectKey, typeKey string) ([]fieldAllEntry, error) {
	var rawData json.RawMessage
	if err := p.client.doJSON(ctx, conn, http.MethodPost, fmt.Sprintf("/open_api/%s/field/all", projectKey), userKey, "", map[string]any{
		"work_item_type_key": typeKey,
	}, &rawData); err != nil {
		return nil, err
	}
	if len(rawData) == 0 {
		return nil, nil
	}
	var entries []fieldAllEntry
	if json.Unmarshal(rawData, &entries) != nil || entries == nil {
		var wrapper struct {
			Fields []fieldAllEntry `json:"fields"`
		}
		if err := json.Unmarshal(rawData, &wrapper); err != nil {
			return nil, err
		}
		entries = wrapper.Fields
	}
	return entries, nil
}

func (p *Provider) fetchStatusOptions(ctx context.Context, conn pm.ConnectionConfig, userKey, projectKey, typeKey string) []pm.RemoteStatus {
	if entries, err := p.fetchFieldAll(ctx, conn, userKey, projectKey, typeKey); err == nil {
		for _, f := range entries {
			if f.FieldKey != "work_item_status" {
				continue
			}
			out := make([]pm.RemoteStatus, 0, len(f.Options))
			seen := make(map[string]bool, len(f.Options))
			for _, o := range f.Options {
				if o.IsDisabled == 1 {
					continue
				}
				val := strings.TrimSpace(o.Value)
				if val == "" || seen[val] {
					continue
				}
				seen[val] = true
				name := strings.TrimSpace(o.Label)
				if name == "" {
					name = val
				}
				out = append(out, pm.RemoteStatus{
					Key:   val,
					Name:  name,
					Color: strings.TrimSpace(o.Color),
				})
			}
			if len(out) > 0 {
				return out
			}
		}
	}

	fields, err := p.fetchWorkItemMeta(ctx, conn, userKey, projectKey, typeKey)
	if err != nil {
		return nil
	}
	for _, f := range fields {
		if f.FieldKey == "work_item_status" {
			out := make([]pm.RemoteStatus, 0, len(f.Options))
			for _, o := range f.Options {
				val := strings.TrimSpace(o.Value)
				if val == "" {
					continue
				}
				name := strings.TrimSpace(o.Label)
				if name == "" {
					name = val
				}
				out = append(out, pm.RemoteStatus{Key: val, Name: name})
			}
			return out
		}
	}
	return nil
}

func mergeRemoteStatuses(primary, extra []pm.RemoteStatus) []pm.RemoteStatus {
	out := make([]pm.RemoteStatus, 0, len(primary)+len(extra))
	indexByKey := make(map[string]int, len(primary)+len(extra))
	for _, st := range primary {
		key := strings.TrimSpace(st.Key)
		if key == "" {
			continue
		}
		if _, exists := indexByKey[key]; exists {
			continue
		}
		st.Key = key
		indexByKey[key] = len(out)
		out = append(out, st)
	}
	for _, st := range extra {
		key := strings.TrimSpace(st.Key)
		if key == "" {
			continue
		}
		st.Key = key
		if idx, exists := indexByKey[key]; exists {
			if (out[idx].Name == "" || out[idx].Name == out[idx].Key) && st.Name != "" {
				out[idx].Name = st.Name
			}
			if out[idx].Color == "" && st.Color != "" {
				out[idx].Color = st.Color
			}
			continue
		}
		indexByKey[key] = len(out)
		out = append(out, st)
	}
	return out
}

func (p *Provider) fetchSampleWorkflow(ctx context.Context, conn pm.ConnectionConfig, userKey, projectKey, typeKey, flowMode string) ([]pm.RemoteStatus, []pm.RemoteStatus, map[string]string) {
	var items []rawWorkItem
	if err := p.client.doJSON(ctx, conn, http.MethodPost, fmt.Sprintf("/open_api/%s/work_item/filter", projectKey), userKey, "", map[string]any{
		"work_item_type_keys": []string{typeKey},
		"page_num":            1,
		"page_size":           1,
	}, &items); err != nil || len(items) == 0 {
		return nil, nil, nil
	}
	flowType := 0
	if flowMode == "state_machine" {
		flowType = 1
	}
	var wf rawWorkflowQueryResp
	path := fmt.Sprintf("/open_api/%s/work_item/%s/%d/workflow/query", projectKey, typeKey, items[0].ID)
	err := p.client.doJSON(ctx, conn, http.MethodPost, path, userKey, "", map[string]any{"flow_type": flowType}, &wf)
	if flowType == 1 && (err != nil || (len(wf.StateFlowNodes) == 0 && len(wf.WorkflowNodes) == 0 && len(wf.Connections) == 0)) {
		wf = rawWorkflowQueryResp{}
		err = p.client.doJSON(ctx, conn, http.MethodPost, path, userKey, "", map[string]any{"flow_type": 0}, &wf)
	}
	if err != nil {
		return nil, nil, nil
	}
	if len(wf.StateFlowNodes) > 0 {
		transitions := map[string]string{}
		states := make([]pm.RemoteStatus, 0, len(wf.StateFlowNodes))
		seen := map[string]bool{}
		for _, n := range wf.StateFlowNodes {
			key := strings.TrimSpace(n.StateKey)
			if key == "" {
				key = strings.TrimSpace(n.ID)
			}
			if n.TargetState.TransitionID > 0 {
				transitions[key] = strconv.FormatInt(n.TargetState.TransitionID, 10)
			}
			if key != "" && !seen[key] {
				seen[key] = true
				name := strings.TrimSpace(n.Name)
				if name == "" {
					name = key
				}
				states = append(states, pm.RemoteStatus{Key: key, Name: name})
			}
			if n.TargetState.StateKey != "" && !seen[n.TargetState.StateKey] {
				seen[n.TargetState.StateKey] = true
				states = append(states, pm.RemoteStatus{Key: n.TargetState.StateKey, Name: n.TargetState.StateKey})
			}
		}
		for _, c := range wf.Connections {
			if c.TargetStateKey != "" && c.TransitionID > 0 {
				transitions[c.TargetStateKey] = strconv.FormatInt(c.TransitionID, 10)
			}
		}
		return nil, states, transitions
	}
	stages := make([]pm.RemoteStatus, 0, len(wf.WorkflowNodes))
	for _, n := range wf.WorkflowNodes {
		key := strings.TrimSpace(n.StateKey)
		if key == "" {
			key = strings.TrimSpace(n.ID)
		}
		if key != "" {
			stages = append(stages, pm.RemoteStatus{Key: key, Name: n.Name})
		}
	}
	return stages, nil, nil
}

func (p *Provider) ListSpaceMembers(ctx context.Context, conn pm.ConnectionConfig, actorExternalID, projectKey string) ([]pm.ExternalUser, error) {
	dir, err := p.ListSpaceMemberDirectory(ctx, conn, actorExternalID, projectKey)
	if dir == nil {
		return nil, err
	}
	return dir.Members, err
}

func (p *Provider) ListSpaceMemberDirectory(ctx context.Context, conn pm.ConnectionConfig, actorExternalID, projectKey string) (*pm.SpaceMemberDirectory, error) {
	userKey := strings.TrimSpace(actorExternalID)
	groupKeys := map[string]bool{}
	userGroupsComplete := true
	var lastErr error

	// 1. Space user groups (requires user-group scope; track completeness for authoritative removals).
	for _, groupType := range []string{"PROJECT_ADMIN", "PROJECT_MEMBER"} {
		pageNum := 1
		for {
			var resp struct {
				List []struct {
					UserMembers []string `json:"user_members"`
				} `json:"list"`
				Pagination struct {
					HasMore bool `json:"has_more"`
				} `json:"pagination"`
			}
			err := p.client.doJSON(ctx, conn, http.MethodPost, fmt.Sprintf("/open_api/%s/user_groups/members/page", projectKey), userKey, "", map[string]any{
				"user_group_type": groupType,
				"page_num":        pageNum,
				"page_size":       100,
			}, &resp)
			if err != nil {
				userGroupsComplete = false
				lastErr = err
				break
			}
			for _, g := range resp.List {
				for _, uk := range g.UserMembers {
					if uk != "" {
						groupKeys[uk] = true
					}
				}
			}
			if !resp.Pagination.HasMore {
				break
			}
			pageNum++
		}
	}

	// 2. Space teams (GET /teams/all works without user-group scope).
	teamKeys := map[string]bool{}
	teamsComplete, teamsErr := p.collectTeamMembers(ctx, conn, userKey, projectKey, teamKeys)
	if teamsErr != nil && lastErr == nil {
		lastErr = teamsErr
	}

	keySet := map[string]bool{}
	authoritative := false
	switch {
	case userGroupsComplete && len(groupKeys) > 0:
		authoritative = true
		for k := range groupKeys {
			keySet[k] = true
		}
		if teamsComplete {
			for k := range teamKeys {
				keySet[k] = true
			}
		}
	case teamsComplete && len(teamKeys) > 0:
		authoritative = true
		for k := range teamKeys {
			keySet[k] = true
		}
	default:
		for k := range groupKeys {
			keySet[k] = true
		}
		for k := range teamKeys {
			keySet[k] = true
		}
	}

	// 3. Resolve current directory keys via user/query (requires X-USER-KEY; virtual tokens only see plugin collaborators).
	keys := make([]string, 0, len(keySet))
	for k := range keySet {
		keys = append(keys, k)
	}
	byKey := map[string]pm.ExternalUser{}
	if len(keys) > 0 {
		users, _ := p.BatchGetUsers(ctx, conn, userKey, keys, nil)
		for _, u := range users {
			byKey[u.ExternalUserID] = u
		}
	}

	needSampling := !authoritative || len(keys) == 0
	if !needSampling {
		for _, k := range keys {
			u, ok := byKey[k]
			if !ok || strings.TrimSpace(u.Name) == "" || u.Name == u.ExternalUserID {
				needSampling = true
				break
			}
		}
	}

	// 4. Sample recent work items only when non-authoritative (to discover members) or to fill missing names/emails.
	if needSampling {
		idsByType := map[string][]int64{}
		extraKeys := []string{}
		for _, typeKey := range []string{"story", "issue"} {
			var items []rawWorkItem
			if err := p.client.doJSON(ctx, conn, http.MethodPost, fmt.Sprintf("/open_api/%s/work_item/filter", projectKey), userKey, "", map[string]any{
				"work_item_type_keys": []string{typeKey},
				"page_num":            1,
				"page_size":           50,
			}, &items); err != nil {
				continue
			}
			for _, it := range items {
				idsByType[typeKey] = append(idsByType[typeKey], it.ID)
				if !authoritative {
					for _, uk := range extractWorkItemUserKeys(it) {
						if !keySet[uk] {
							keySet[uk] = true
							keys = append(keys, uk)
							extraKeys = append(extraKeys, uk)
						}
					}
				}
			}
		}

		if !authoritative && len(extraKeys) > 0 {
			users, _ := p.BatchGetUsers(ctx, conn, userKey, extraKeys, nil)
			for _, u := range users {
				byKey[u.ExternalUserID] = u
			}
		}

		// 5. Fill in names/emails for non-collaborator members via work_item/{type}/query need_user_detail=true.
		for typeKey, ids := range idsByType {
			for i := 0; i < len(ids); i += 50 {
				end := i + 50
				if end > len(ids) {
					end = len(ids)
				}
				var details []struct {
					UserDetails []struct {
						UserKey string `json:"user_key"`
						NameCn  string `json:"name_cn"`
						NameEn  string `json:"name_en"`
						Email   string `json:"email"`
					} `json:"user_details"`
				}
				path := fmt.Sprintf("/open_api/%s/work_item/%s/query", projectKey, typeKey)
				if err := p.client.doJSON(ctx, conn, http.MethodPost, path, userKey, "", map[string]any{
					"work_item_ids": ids[i:end],
					"expand":        map[string]any{"need_user_detail": true},
				}, &details); err != nil {
					continue
				}
				for _, d := range details {
					for _, u := range d.UserDetails {
						if u.UserKey == "" || !keySet[u.UserKey] {
							continue
						}
						name := u.NameCn
						if name == "" {
							name = u.NameEn
						}
						existing := byKey[u.UserKey]
						if existing.Name == "" || existing.Name == existing.ExternalUserID {
							existing.Name = name
						}
						if existing.Email == "" {
							existing.Email = u.Email
						}
						existing.ExternalUserID = u.UserKey
						byKey[u.UserKey] = existing
					}
				}
			}
		}
	}

	out := make([]pm.ExternalUser, 0, len(keys))
	for _, k := range keys {
		if u, ok := byKey[k]; ok {
			out = append(out, u)
		} else {
			out = append(out, pm.ExternalUser{ExternalUserID: k, Name: k})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	if !authoritative && len(out) == 0 && lastErr != nil {
		return nil, lastErr
	}
	return &pm.SpaceMemberDirectory{
		Members:       out,
		Authoritative: authoritative,
	}, nil
}

func (p *Provider) collectTeamMembers(ctx context.Context, conn pm.ConnectionConfig, userKey, projectKey string, keySet map[string]bool) (bool, error) {
	for offset := 0; offset < 20; offset++ {
		var teams []struct {
			Members  []string `json:"members"`
			UserKeys []string `json:"user_keys"`
		}
		path := fmt.Sprintf("/open_api/%s/teams/all?offset=%d&limit=300", projectKey, offset)
		if err := p.client.doJSON(ctx, conn, http.MethodGet, path, userKey, "", nil, &teams); err != nil {
			return false, err
		}
		for _, t := range teams {
			for _, uk := range t.Members {
				if uk != "" {
					keySet[uk] = true
				}
			}
			for _, uk := range t.UserKeys {
				if uk != "" {
					keySet[uk] = true
				}
			}
		}
		if len(teams) < 300 {
			return true, nil
		}
	}
	return false, nil
}

func (p *Provider) BatchGetUsers(ctx context.Context, conn pm.ConnectionConfig, actorExternalID string, userKeys, emails []string) ([]pm.ExternalUser, error) {
	out := []pm.ExternalUser{}
	for i := 0; i < len(userKeys); i += 100 {
		end := i + 100
		if end > len(userKeys) {
			end = len(userKeys)
		}
		users, err := p.queryUsers(ctx, conn, actorExternalID, map[string]any{"user_keys": userKeys[i:end]})
		if err != nil {
			// Virtual tokens return 30006 User Not Found for non-collaborators; skip batch and let detail lookup fill them.
			continue
		}
		out = append(out, users...)
	}
	for i := 0; i < len(emails); i += 100 {
		end := i + 100
		if end > len(emails) {
			end = len(emails)
		}
		users, err := p.queryUsers(ctx, conn, actorExternalID, map[string]any{"emails": emails[i:end]})
		if err != nil {
			continue
		}
		out = append(out, users...)
	}
	return out, nil
}

func (p *Provider) queryUsers(ctx context.Context, conn pm.ConnectionConfig, actorExternalID string, reqBody map[string]any) ([]pm.ExternalUser, error) {
	var users []struct {
		UserKey   string `json:"user_key"`
		NameCn    string `json:"name_cn"`
		NameEn    string `json:"name_en"`
		Email     string `json:"email"`
		AvatarURL string `json:"avatar_url"`
		Status    string `json:"status"`
	}
	if err := p.client.doJSON(ctx, conn, http.MethodPost, "/open_api/user/query", actorExternalID, "", reqBody, &users); err != nil {
		return nil, err
	}
	out := make([]pm.ExternalUser, 0, len(users))
	for _, u := range users {
		name := u.NameCn
		if name == "" {
			name = u.NameEn
		}
		out = append(out, pm.ExternalUser{
			ExternalUserID: u.UserKey,
			Name:           name,
			Email:          u.Email,
			AvatarURL:      u.AvatarURL,
			Status:         u.Status,
		})
	}
	return out, nil
}

func (p *Provider) CountWorkItems(ctx context.Context, conn pm.ConnectionConfig, actorExternalID, projectKey string, filter pm.WorkItemFilter) (int64, map[string]int64, error) {
	userKey := strings.TrimSpace(actorExternalID)
	byType := map[string]int64{}
	var total int64
	types := filter.WorkItemTypes
	if len(types) == 0 {
		types = []string{"story", "issue"}
	}
	for _, typeKey := range types {
		f := filter
		f.WorkItemTypes = []string{typeKey}
		pg, err := p.client.doJSONPage(ctx, conn, http.MethodPost, fmt.Sprintf("/open_api/%s/work_item/filter", projectKey), userKey, "", buildFilterBody(f, 1, 1), nil)
		if err != nil {
			return 0, nil, err
		}
		if pg != nil {
			byType[typeKey] = pg.Total
			total += pg.Total
		}
	}
	return total, byType, nil
}

func (p *Provider) PullWorkItems(ctx context.Context, conn pm.ConnectionConfig, actorExternalID, projectKey string, filter pm.WorkItemFilter, cursor string) (*pm.WorkItemPage, error) {
	userKey := strings.TrimSpace(actorExternalID)
	pageNum := 1
	if n, err := strconv.Atoi(cursor); err == nil && n > 0 {
		pageNum = n
	}
	pageSize := 50
	var items []rawWorkItem
	pg, err := p.client.doJSONPage(ctx, conn, http.MethodPost, fmt.Sprintf("/open_api/%s/work_item/filter", projectKey), userKey, "", buildFilterBody(filter, pageNum, pageSize), &items)
	if err != nil {
		return nil, err
	}
	sprintFieldByType := make(map[string]string)
	resolveTypeSprintField := func(typeKey string) string {
		if typeKey == "" || typeKey == "sprint" {
			return ""
		}
		if key, ok := sprintFieldByType[typeKey]; ok {
			return key
		}
		key := p.resolveSprintFieldKeyForType(ctx, conn, userKey, projectKey, typeKey)
		sprintFieldByType[typeKey] = key
		return key
	}
	typeNames := p.fetchTypeNames(ctx, conn, userKey, projectKey)
	deltas := make([]pm.CanonicalWorkItemDelta, 0, len(items))
	for _, it := range items {
		wt := strings.TrimSpace(it.WorkItemTypeKey)
		if wt == "" && len(filter.WorkItemTypes) == 1 {
			wt = strings.TrimSpace(filter.WorkItemTypes[0])
		}
		d := normalizeWorkItem(resolveBaseURL(conn.BaseURL), projectKey, it, resolveTypeSprintField(wt))
		if name := typeNames[it.WorkItemTypeKey]; name != "" {
			d.RemoteFields["work_item_type_name"] = name
		}
		deltas = append(deltas, d)
	}
	nextCursor := ""
	total := int64(len(items))
	if pg != nil {
		total = pg.Total
		if pg.HasMore || (pg.Total > 0 && int64(pageNum*pageSize) < pg.Total) {
			nextCursor = strconv.Itoa(pageNum + 1)
		}
	} else if len(items) == pageSize {
		nextCursor = strconv.Itoa(pageNum + 1)
	}
	return &pm.WorkItemPage{Items: deltas, NextCursor: nextCursor, Total: total}, nil
}

func parseUniquePositiveIDs(rawIDs []string) []int64 {
	seen := make(map[int64]bool, len(rawIDs))
	ids := make([]int64, 0, len(rawIDs))
	for _, raw := range rawIDs {
		id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil || id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	return ids
}

func fieldAllToConfs(entries []fieldAllEntry) []fieldConf {
	confs := make([]fieldConf, 0, len(entries))
	for _, e := range entries {
		confs = append(confs, fieldConf{
			FieldKey:     e.FieldKey,
			FieldName:    e.FieldName,
			FieldTypeKey: e.FieldTypeKey,
			IsRequired:   e.IsRequired,
		})
	}
	return confs
}

func (p *Provider) PullWorkItemsByIDs(ctx context.Context, conn pm.ConnectionConfig, actorExternalID, projectKey, workItemTypeKey string, workItemIDs []string) ([]pm.CanonicalWorkItemDelta, error) {
	userKey := strings.TrimSpace(actorExternalID)
	wt := strings.TrimSpace(workItemTypeKey)
	if wt == "" {
		wt = "story"
	}
	ids := parseUniquePositiveIDs(workItemIDs)
	if len(ids) == 0 {
		return nil, nil
	}

	sprintField := p.resolveSprintFieldKeyForType(ctx, conn, userKey, projectKey, wt)
	typeNames := p.fetchTypeNames(ctx, conn, userKey, projectKey)
	baseURL := resolveBaseURL(conn.BaseURL)
	path := fmt.Sprintf("/open_api/%s/work_item/%s/query", projectKey, wt)

	out := make([]pm.CanonicalWorkItemDelta, 0, len(ids))
	for i := 0; i < len(ids); i += 50 {
		end := i + 50
		if end > len(ids) {
			end = len(ids)
		}
		var items []rawWorkItem
		reqBody := map[string]any{
			"work_item_ids": ids[i:end],
		}
		if wt != "sub_task" {
			reqBody["expand"] = map[string]any{"need_workflow": true}
		}
		if err := p.client.doJSON(ctx, conn, http.MethodPost, path, userKey, "", reqBody, &items); err != nil {
			return out, err
		}
		for _, it := range items {
			if it.WorkItemTypeKey == "" {
				it.WorkItemTypeKey = wt
			}
			d := normalizeWorkItem(baseURL, projectKey, it, sprintField)
			if name := typeNames[it.WorkItemTypeKey]; name != "" {
				d.RemoteFields["work_item_type_name"] = name
			}
			out = append(out, d)
		}
	}
	return out, nil
}

// PullSubTasksForStories discovers child sub_task IDs from each parent story's workflow/query
// and batch-fetches their full work items via sub_task/query so older subtasks bypassed by updated_after are backfilled.
func (p *Provider) PullSubTasksForStories(ctx context.Context, conn pm.ConnectionConfig, actorExternalID, projectKey string, storyIDs []string) ([]pm.CanonicalWorkItemDelta, error) {
	ids := parseUniquePositiveIDs(storyIDs)
	if len(ids) == 0 {
		return nil, nil
	}
	userKey := strings.TrimSpace(actorExternalID)

	type discoveredSubTask struct {
		id            string
		parentStoryID string
		nodeKey       string
	}

	const maxConcurrency = 4
	perStory := make([][]discoveredSubTask, len(ids))
	jobs := make(chan int, len(ids))
	for i := range ids {
		jobs <- i
	}
	close(jobs)

	workers := maxConcurrency
	if len(ids) < workers {
		workers = len(ids)
	}

	var (
		wg           sync.WaitGroup
		mu           sync.Mutex
		successCount int
		failCount    int
		firstErr     error
	)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					return
				}
				storyID := ids[idx]
				path := fmt.Sprintf("/open_api/%s/work_item/story/%d/workflow/query", projectKey, storyID)
				var wf rawWorkflowQueryResp
				err := p.client.doJSON(ctx, conn, http.MethodPost, path, userKey, "", map[string]any{"flow_type": 0}, &wf)
				if err != nil {
					mu.Lock()
					failCount++
					if firstErr == nil {
						firstErr = err
					}
					mu.Unlock()
					continue
				}
				storyStr := strconv.FormatInt(storyID, 10)
				var found []discoveredSubTask
				for _, n := range wf.WorkflowNodes {
					nodeKey := strings.TrimSpace(n.StateKey)
					if nodeKey == "" {
						nodeKey = strings.TrimSpace(n.ID)
					}
					for _, st := range n.SubTasks {
						sid := parseAnyID(st.ID)
						if sid == "" {
							continue
						}
						found = append(found, discoveredSubTask{
							id:            sid,
							parentStoryID: storyStr,
							nodeKey:       nodeKey,
						})
					}
				}
				perStory[idx] = found
				mu.Lock()
				successCount++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if successCount == 0 && firstErr != nil {
		return nil, firstErr
	}
	if failCount > 0 {
		slog.Warn("pm: feishu story workflow/query partial failures", "project_key", projectKey, "failed", failCount, "total", len(ids), "first_error", firstErr)
	}

	seen := make(map[string]bool)
	subTaskIDs := make([]string, 0)
	metaBySubID := make(map[string]discoveredSubTask)
	for _, list := range perStory {
		for _, st := range list {
			if st.id == "" || seen[st.id] {
				continue
			}
			seen[st.id] = true
			subTaskIDs = append(subTaskIDs, st.id)
			metaBySubID[st.id] = st
		}
	}
	if len(subTaskIDs) == 0 {
		return nil, nil
	}

	items, err := p.PullWorkItemsByIDs(ctx, conn, actorExternalID, projectKey, "sub_task", subTaskIDs)
	for i := range items {
		if meta, ok := metaBySubID[items[i].ExternalIssueID]; ok {
			if items[i].ParentExternalIssueID == "" {
				items[i].ParentExternalIssueID = meta.parentStoryID
			}
			if items[i].ExternalNodeID == "" && meta.nodeKey != "" {
				items[i].ExternalNodeID = meta.nodeKey
			}
			if items[i].ExternalParentType == "" && items[i].ParentExternalIssueID != "" {
				items[i].ExternalParentType = "story"
			}
		}
	}
	return items, err
}

func (p *Provider) fetchTypeNames(ctx context.Context, conn pm.ConnectionConfig, userKey, projectKey string) map[string]string {
	var allTypes []struct {
		TypeKey string `json:"type_key"`
		Name    string `json:"name"`
	}
	out := map[string]string{}
	if err := p.client.doJSON(ctx, conn, http.MethodGet, fmt.Sprintf("/open_api/%s/work_item/all-types", projectKey), userKey, "", nil, &allTypes); err == nil {
		for _, t := range allTypes {
			out[t.TypeKey] = t.Name
		}
	}
	return out
}

func matchSprintFieldKey(fields []fieldConf) string {
	for _, f := range fields {
		key := strings.TrimSpace(f.FieldKey)
		if key == "" {
			continue
		}
		name := strings.TrimSpace(f.FieldName)
		if key == "sprint" || name == "迭代" || strings.EqualFold(name, "sprint") {
			return key
		}
	}
	for _, f := range fields {
		key := strings.TrimSpace(f.FieldKey)
		if key == "" {
			continue
		}
		if strings.HasPrefix(f.FieldTypeKey, "work_item_related") &&
			(strings.Contains(f.FieldName, "迭代") || strings.Contains(strings.ToLower(f.FieldName), "sprint")) {
			return key
		}
	}
	for _, f := range fields {
		key := strings.TrimSpace(f.FieldKey)
		if key == "" {
			continue
		}
		if f.FieldTypeKey != "date" && f.FieldTypeKey != "multi_text" &&
			(strings.Contains(f.FieldName, "迭代") || strings.Contains(strings.ToLower(f.FieldName), "sprint")) {
			return key
		}
	}
	return ""
}

func (p *Provider) resolveSprintFieldKeyForType(ctx context.Context, conn pm.ConnectionConfig, userKey, projectKey, typeKey string) string {
	wt := strings.TrimSpace(typeKey)
	if wt == "" || wt == "sprint" {
		return ""
	}
	if fields, err := p.fetchWorkItemMeta(ctx, conn, userKey, projectKey, wt); err == nil {
		if key := matchSprintFieldKey(fields); key != "" {
			return key
		}
	}
	if entries, err := p.fetchFieldAll(ctx, conn, userKey, projectKey, wt); err == nil && len(entries) > 0 {
		if key := matchSprintFieldKey(fieldAllToConfs(entries)); key != "" {
			return key
		}
	}
	return ""
}

func (p *Provider) resolveSprintFieldKey(ctx context.Context, conn pm.ConnectionConfig, userKey, projectKey string, types []string) string {
	for _, typeKey := range types {
		if key := p.resolveSprintFieldKeyForType(ctx, conn, userKey, projectKey, typeKey); key != "" {
			return key
		}
	}
	return ""
}

func appendUniqueStrings(dst []string, items ...string) []string {
	seen := make(map[string]bool, len(dst)+len(items))
	for _, s := range dst {
		if s != "" {
			seen[s] = true
		}
	}
	for _, s := range items {
		if s != "" && !seen[s] {
			seen[s] = true
			dst = append(dst, s)
		}
	}
	return dst
}

func resolveSprintDateKeys(fields []fieldConf) (startKeys, endKeys []string) {
	var reqDates []string
	for _, f := range fields {
		key := strings.TrimSpace(f.FieldKey)
		if key == "" || f.FieldTypeKey != "date" {
			continue
		}
		lowerName := strings.ToLower(f.FieldName)
		if strings.Contains(f.FieldName, "开始") || strings.Contains(lowerName, "start") {
			startKeys = append(startKeys, key)
		}
		if strings.Contains(f.FieldName, "结束") || strings.Contains(lowerName, "end") {
			endKeys = append(endKeys, key)
		}
		if f.IsRequired == 1 {
			reqDates = append(reqDates, key)
		}
	}
	if len(startKeys) == 0 && len(reqDates) >= 1 {
		startKeys = append(startKeys, reqDates[0])
	}
	if len(endKeys) == 0 && len(reqDates) >= 2 {
		endKeys = append(endKeys, reqDates[1])
	}
	startKeys = appendUniqueStrings(startKeys, "start_date", "field_start_date", "field_d8c964")
	endKeys = appendUniqueStrings(endKeys, "end_date", "end_time", "field_end_date", "field_9e966a")
	return startKeys, endKeys
}

func deriveSprintStatus(stateKey string, archived bool, startAt, endAt *time.Time, now time.Time) string {
	if archived {
		return "completed"
	}
	norm := strings.ToLower(strings.TrimSpace(stateKey))
	switch norm {
	case "done", "completed", "closed", "finished", "已完成", "已结束":
		return "completed"
	case "doing", "in_progress", "active", "进行中":
		return "active"
	}
	if startAt != nil && endAt != nil {
		// Date-only end timestamps represent midnight (00:00:00+08), so treat the end date as inclusive.
		endExclusive := endAt.Add(24 * time.Hour)
		if !now.Before(endExclusive) {
			return "completed"
		}
		if !now.Before(*startAt) {
			return "active"
		}
		return "planned"
	}
	if norm == "started" {
		return "active"
	}
	return "planned"
}

func firstMillisForKeys(fieldVals map[string]any, keys []string) *time.Time {
	for _, k := range keys {
		if ms := extractMillis(fieldVals[k]); ms > 0 {
			t := millisToTime(ms)
			return &t
		}
	}
	return nil
}

func (p *Provider) PullSprints(ctx context.Context, conn pm.ConnectionConfig, actorExternalID, projectKey string) ([]pm.SprintDelta, error) {
	userKey := strings.TrimSpace(actorExternalID)
	metaFields, _ := p.fetchWorkItemMeta(ctx, conn, userKey, projectKey, "sprint")
	if len(metaFields) == 0 {
		if entries, err := p.fetchFieldAll(ctx, conn, userKey, projectKey, "sprint"); err == nil && len(entries) > 0 {
			metaFields = fieldAllToConfs(entries)
		}
	}
	startKeys, endKeys := resolveSprintDateKeys(metaFields)
	now := time.Now().UTC()

	out := []pm.SprintDelta{}
	for pageNum := 1; pageNum <= 20; pageNum++ {
		var items []rawWorkItem
		pg, err := p.client.doJSONPage(ctx, conn, http.MethodPost, fmt.Sprintf("/open_api/%s/work_item/filter", projectKey), userKey, "", map[string]any{
			"work_item_type_keys": []string{"sprint"},
			"page_num":            pageNum,
			"page_size":           200,
		}, &items)
		if err != nil {
			return out, err
		}
		for _, it := range items {
			fieldVals := make(map[string]any, len(it.Fields))
			for _, f := range it.Fields {
				fieldVals[f.FieldKey] = f.FieldValue
			}
			startAt := firstMillisForKeys(fieldVals, startKeys)
			if startAt == nil {
				startAt = firstMillisForKeys(fieldVals, []string{"start_time"})
			}
			endAt := firstMillisForKeys(fieldVals, endKeys)
			archived, _ := fieldVals["archiving_status"].(bool)
			sp := pm.SprintDelta{
				ExternalSprintID: strconv.FormatInt(it.ID, 10),
				Name:             it.Name,
				Status:           deriveSprintStatus(it.WorkItemStatus.StateKey, archived, startAt, endAt, now),
				StartAt:          startAt,
				EndAt:            endAt,
			}
			out = append(out, sp)
		}
		if pg == nil || !pg.HasMore || len(items) < 200 {
			break
		}
	}
	return out, nil
}

func (p *Provider) CreateSprint(ctx context.Context, conn pm.ConnectionConfig, actorExternalID, projectKey string, in pm.CreateSprintInput) (*pm.SprintDelta, error) {
	userKey := strings.TrimSpace(actorExternalID)
	var dateKeys []string
	if fields, err := p.fetchWorkItemMeta(ctx, conn, userKey, projectKey, "sprint"); err == nil {
		for _, f := range fields {
			if f.FieldTypeKey == "date" && (f.IsRequired == 1 || strings.Contains(f.FieldName, "开始") || strings.Contains(f.FieldName, "结束")) {
				dateKeys = append(dateKeys, f.FieldKey)
			}
		}
	}
	if len(dateKeys) < 2 {
		dateKeys = []string{"field_d8c964", "field_9e966a"}
	}
	startMs, err := dateStringToMillis(in.StartAt)
	if err != nil {
		return nil, fmt.Errorf("开始日期格式无效")
	}
	endMs, err := dateStringToMillis(in.EndAt)
	if err != nil {
		return nil, fmt.Errorf("结束日期格式无效")
	}
	body := map[string]any{
		"work_item_type_key": "sprint",
		"name":               strings.TrimSpace(in.Name),
		"field_value_pairs": []map[string]any{
			{"field_key": dateKeys[0], "field_value": startMs},
			{"field_key": dateKeys[1], "field_value": endMs},
		},
	}
	var rawData json.RawMessage
	if err := p.client.doJSON(ctx, conn, http.MethodPost, fmt.Sprintf("/open_api/%s/work_item/create", projectKey), userKey, "", body, &rawData); err != nil {
		return nil, err
	}
	createdID, err := decodeExternalID(rawData)
	if err != nil {
		return nil, err
	}
	startT := millisToTime(startMs)
	endT := millisToTime(endMs)
	return &pm.SprintDelta{
		ExternalSprintID: createdID,
		Name:             strings.TrimSpace(in.Name),
		Status:           "planned",
		StartAt:          &startT,
		EndAt:            &endT,
	}, nil
}

func dateStringToMillis(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("empty date")
	}
	t, err := time.ParseInLocation("2006-01-02", s, cnZoneFeishu)
	if err != nil {
		return 0, err
	}
	return t.UnixMilli(), nil
}

var cnZoneFeishu = func() *time.Location {
	if loc, err := time.LoadLocation("Asia/Shanghai"); err == nil {
		return loc
	}
	return time.FixedZone("CST", 8*3600)
}()

func extractMillis(v any) int64 {
	switch val := v.(type) {
	case float64:
		return int64(val)
	case int64:
		return val
	case string:
		n, _ := strconv.ParseInt(val, 10, 64)
		return n
	case map[string]any:
		for _, k := range []string{"timestamp", "value", "start", "id"} {
			if sub, ok := val[k]; ok {
				if ms := extractMillis(sub); ms > 0 {
					return ms
				}
			}
		}
	}
	return 0
}

func buildFilterBody(filter pm.WorkItemFilter, pageNum, pageSize int) map[string]any {
	body := map[string]any{
		"page_num":  pageNum,
		"page_size": pageSize,
	}
	if len(filter.WorkItemTypes) > 0 {
		body["work_item_type_keys"] = filter.WorkItemTypes
	}
	if filter.UpdatedAfter != nil && !filter.UpdatedAfter.IsZero() {
		body["updated_at"] = map[string]any{"start": filter.UpdatedAfter.UnixMilli()}
	}
	return body
}

func (p *Provider) ParseWebhook(_ context.Context, conn pm.ConnectionConfig, r *http.Request) ([]pm.CanonicalWorkItemDelta, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("read webhook body: %w", err)
	}
	if secret := strings.TrimSpace(conn.WebhookSecret); secret != "" {
		sig := strings.TrimSpace(r.Header.Get("X-Lark-Signature"))
		if sig != "" {
			mac := hmac.New(sha256.New, []byte(secret))
			mac.Write(body)
			expected := hex.EncodeToString(mac.Sum(nil))
			if !hmac.Equal([]byte(sig), []byte(expected)) {
				return nil, fmt.Errorf("invalid feishu project webhook signature")
			}
		}
	}

	var payload struct {
		Header struct {
			EventType string `json:"event_type"`
		} `json:"header"`
		Payload rawWorkItem `json:"payload"`
		Event   rawWorkItem `json:"event"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decode webhook payload: %w", err)
	}
	item := payload.Payload
	if item.ID == 0 {
		item = payload.Event
	}
	if item.ID == 0 {
		return nil, nil
	}
	delta := normalizeWorkItem(resolveBaseURL(conn.BaseURL), item.ProjectKey, item, "")
	if strings.Contains(strings.ToLower(payload.Header.EventType), "delete") {
		delta.Deleted = true
	}
	delta.SprintExternalID = extractSprintID(delta.RemoteFields, "")
	return []pm.CanonicalWorkItemDelta{delta}, nil
}

// Comment and workflow operations are implemented in workitem_ops.go.

type rawWorkItem struct {
	ID              int64  `json:"id"`
	Name            string `json:"name"`
	WorkItemTypeKey string `json:"work_item_type_key"`
	ProjectKey      string `json:"project_key"`
	UpdatedAt       int64  `json:"updated_at"`
	CreatedAt       int64  `json:"created_at"`
	CreatedBy       string `json:"created_by"`
	WorkItemStatus  struct {
		StateKey string `json:"state_key"`
		Name     string `json:"name"`
	} `json:"work_item_status"`
	Fields []struct {
		FieldKey   string `json:"field_key"`
		FieldValue any    `json:"field_value"`
	} `json:"fields"`
	WorkflowNodes []rawWorkflowNode `json:"workflow_nodes,omitempty"`
}

type flexTimeMillis int64

func (f *flexTimeMillis) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "null" || s == `""` {
		*f = 0
		return nil
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		*f = flexTimeMillis(n)
		return nil
	}
	if flt, err := strconv.ParseFloat(s, 64); err == nil {
		*f = flexTimeMillis(int64(flt))
		return nil
	}
	var str string
	if err := json.Unmarshal(b, &str); err == nil {
		str = strings.TrimSpace(str)
		if str == "" {
			*f = 0
			return nil
		}
		if n, err := strconv.ParseInt(str, 10, 64); err == nil {
			*f = flexTimeMillis(n)
			return nil
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05", "2006-01-02"} {
			if t, err := time.Parse(layout, str); err == nil {
				*f = flexTimeMillis(t.UnixMilli())
				return nil
			}
		}
	}
	*f = 0
	return nil
}

type rawNodeSchedule struct {
	EstimateStartDate flexTimeMillis `json:"estimate_start_date"`
	EstimateEndDate   flexTimeMillis `json:"estimate_end_date"`
}

type rawWorkflowSubTask struct {
	ID any `json:"id"`
}

type rawWorkflowNode struct {
	ID               string               `json:"id"`
	StateKey         string               `json:"state_key"`
	Name             string               `json:"name"`
	Status           int                  `json:"status"`
	Owners           []string             `json:"owners"`
	DependsOn        []string             `json:"depends_on"`
	EstimateStartAt  flexTimeMillis       `json:"node_schedule_start"`
	EstimateEndAt    flexTimeMillis       `json:"node_schedule_end"`
	ActualFinishedAt flexTimeMillis       `json:"actual_finish_time"`
	NodeSchedule     *rawNodeSchedule     `json:"node_schedule,omitempty"`
	SubTasks         []rawWorkflowSubTask `json:"sub_tasks,omitempty"`
}

func extractRoleOwners(it rawWorkItem) []pm.RoleOwner {
	for _, f := range it.Fields {
		if f.FieldKey != "role_owners" {
			continue
		}
		raw, err := json.Marshal(f.FieldValue)
		if err != nil {
			continue
		}
		var entries []pm.RoleOwner
		if err := json.Unmarshal(raw, &entries); err == nil {
			return entries
		}
	}
	return nil
}

func extractWorkItemUserKeys(it rawWorkItem) []string {
	set := map[string]bool{}
	if it.CreatedBy != "" {
		set[it.CreatedBy] = true
	}
	for _, ro := range extractRoleOwners(it) {
		for _, uk := range ro.Owners {
			if uk != "" {
				set[uk] = true
			}
		}
	}
	for _, n := range it.WorkflowNodes {
		for _, uk := range n.Owners {
			if uk != "" {
				set[uk] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	return out
}

func extractSprintID(fields map[string]any, sprintFieldKey string) string {
	keys := []string{"sprint"}
	if sprintFieldKey != "" {
		keys = append([]string{sprintFieldKey}, keys...)
	}
	for _, k := range keys {
		v, ok := fields[k]
		if !ok || v == nil {
			continue
		}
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
			if val != "" && val != "0" {
				return val
			}
		case []any:
			if len(val) > 0 {
				if s := extractSprintID(map[string]any{"v": val[0]}, "v"); s != "" {
					return s
				}
			}
		case map[string]any:
			if id, ok := val["id"]; ok {
				return extractSprintID(map[string]any{"v": id}, "v")
			}
			if id, ok := val["value"]; ok {
				return extractSprintID(map[string]any{"v": id}, "v")
			}
		}
	}
	return ""
}

func normalizeWorkItem(baseURL, projectKey string, it rawWorkItem, sprintFieldKey string) pm.CanonicalWorkItemDelta {
	pk := projectKey
	if it.ProjectKey != "" {
		pk = it.ProjectKey
	}
	idStr := strconv.FormatInt(it.ID, 10)
	updatedAt := millisToTime(it.UpdatedAt)
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}

	desc := ""
	priority := "medium"
	extraFields := map[string]any{}
	roleOwners := extractRoleOwners(it)
	if len(roleOwners) > 0 {
		extraFields["role_owners"] = roleOwners
	}
	if it.CreatedBy != "" {
		extraFields["created_by"] = it.CreatedBy
	}
	for _, f := range it.Fields {
		switch f.FieldKey {
		case "description":
			desc = flattenRichText(f.FieldValue)
		case "priority":
			if s, ok := f.FieldValue.(string); ok && s != "" {
				priority = strings.ToLower(s)
			}
		default:
			extraFields[f.FieldKey] = f.FieldValue
		}
	}

	nodes := make([]pm.CanonicalWorkflowNode, 0, len(it.WorkflowNodes))
	for i, n := range it.WorkflowNodes {
		nodes = append(nodes, normalizeNode(i, n))
	}

	parentExtID := ""
	if it.WorkItemTypeKey == "sub_task" {
		for _, k := range []string{"linked_work_item", "parent_work_item_id", "parent_id", "sub_task_parent_info"} {
			if v, ok := extraFields[k]; ok && v != nil {
				parentExtID = extractSprintID(map[string]any{"v": v}, "v")
				if parentExtID != "" {
					break
				}
			}
		}
	}

	extNodeID := ""
	extParentType := ""
	if relNode, ok := extraFields["related_node"].(string); ok {
		if nk := parseRelatedNodeKey(relNode, parentExtID); nk != "" {
			extNodeID = nk
			extParentType = "story"
		}
	}

	return pm.CanonicalWorkItemDelta{
		ExternalProjectKey:    pk,
		ExternalIssueType:     it.WorkItemTypeKey,
		ExternalIssueID:       idStr,
		ExternalURL:           workItemURL(baseURL, pk, it.WorkItemTypeKey, idStr),
		Title:                 it.Name,
		Description:           desc,
		RemoteStatus:          it.WorkItemStatus.StateKey,
		Priority:              priority,
		RemoteUpdatedAt:       updatedAt,
		ParentExternalIssueID: parentExtID,
		ExternalNodeID:        extNodeID,
		ExternalParentType:    extParentType,
		SprintExternalID:      extractSprintID(extraFields, sprintFieldKey),
		Nodes:                 nodes,
		RemoteFields:          extraFields,
	}
}

func parseRelatedNodeKey(relatedNode, parentID string) string {
	s := strings.TrimSpace(relatedNode)
	if s == "" {
		return ""
	}
	s = strings.TrimPrefix(s, "node_")
	if parentID != "" && strings.HasSuffix(s, "_"+parentID) {
		return strings.TrimSuffix(s, "_"+parentID)
	}
	if idx := strings.LastIndex(s, "_"); idx > 0 {
		tail := s[idx+1:]
		if len(tail) >= 6 {
			allDigits := true
			for i := 0; i < len(tail); i++ {
				if tail[i] < '0' || tail[i] > '9' {
					allDigits = false
					break
				}
			}
			if allDigits {
				return s[:idx]
			}
		}
	}
	return s
}

func normalizeNode(idx int, n rawWorkflowNode) pm.CanonicalWorkflowNode {
	status := "pending"
	switch n.Status {
	case 2:
		status = "in_progress"
	case 3:
		status = "completed"
	}
	key := n.StateKey
	if key == "" {
		key = n.ID
	}
	node := pm.CanonicalWorkflowNode{
		NodeKey:   key,
		Name:      n.Name,
		NodeType:  "node",
		Status:    status,
		DependsOn: n.DependsOn,
		OwnerIDs:  n.Owners,
		SortOrder: idx,
	}
	if status == "in_progress" {
		node.AvailableActions = []string{"complete_node"}
	}
	estStart := int64(n.EstimateStartAt)
	estEnd := int64(n.EstimateEndAt)
	if n.NodeSchedule != nil {
		if estStart <= 0 {
			estStart = int64(n.NodeSchedule.EstimateStartDate)
		}
		if estEnd <= 0 {
			estEnd = int64(n.NodeSchedule.EstimateEndDate)
		}
	}
	if estStart > 0 {
		t := millisToTime(estStart)
		node.EstimateStartAt = &t
	}
	if estEnd > 0 {
		t := millisToTime(estEnd)
		node.EstimateEndAt = &t
	}
	if actual := int64(n.ActualFinishedAt); actual > 0 {
		t := millisToTime(actual)
		node.ActualFinishedAt = &t
	}
	return node
}

func fieldsMapToSlice(m map[string]any) []map[string]any {
	if len(m) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(m))
	for k, v := range m {
		out = append(out, map[string]any{
			"field_key":   k,
			"field_value": v,
		})
	}
	return out
}

func millisToTime(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	if ms < 1e12 {
		return time.Unix(ms, 0).UTC()
	}
	return time.UnixMilli(ms).UTC()
}

func flattenRichText(v any) string {
	switch val := v.(type) {
	case string:
		return val
	case []any:
		var parts []string
		for _, item := range val {
			if s := flattenRichText(item); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "\n")
	case map[string]any:
		if text, ok := val["text"].(string); ok {
			return text
		}
		if content, ok := val["content"]; ok {
			return flattenRichText(content)
		}
	}
	return ""
}
