package feishuproject

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/integrations/pm"
)

const ProviderName = "feishu_project"

// Provider implements pm.PMProvider for Feishu Project (project.feishu.cn).
type Provider struct {
	client *Client
}

// NewProvider returns a new Feishu Project provider adapter.
func NewProvider() *Provider {
	return &Provider{client: NewClient()}
}

func (p *Provider) ProviderID() string {
	return ProviderName
}

func (p *Provider) Capabilities() pm.ProviderCapabilities {
	return pm.ProviderCapabilities{
		SupportsDAG:          true,
		SupportsStateMachine: true,
		SupportsWebhook:      true,
		RequiresDynamicForm:  true,
		AuthMode:             "plugin_user_key",
	}
}

func (p *Provider) TestConnection(ctx context.Context, conn pm.ConnectionConfig) error {
	_, err := p.client.getPluginToken(ctx, conn)
	if err != nil {
		return err
	}
	userKey := strings.TrimSpace(conn.Extra["default_user_key"])
	var spaces []string
	// /open_api/projects validates token + basic space visibility.
	return p.client.doJSON(ctx, conn, http.MethodPost, "/open_api/projects", userKey, "", map[string]any{"user_key": userKey}, &spaces)
}

func (p *Provider) PullSchema(ctx context.Context, conn pm.ConnectionConfig, projectKey string) (*pm.RemoteSchema, error) {
	userKey := strings.TrimSpace(conn.Extra["default_user_key"])
	schema := &pm.RemoteSchema{}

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
	for _, k := range projectKeys {
		name := projectNames[k]
		if name == "" {
			name = k
		}
		schema.Projects = append(schema.Projects, pm.RemoteProject{Key: k, Name: name})
	}

	if strings.TrimSpace(projectKey) != "" {
		var types []struct {
			TypeKey string `json:"type_key"`
			Name    string `json:"name"`
			FlowMode string `json:"flow_mode"`
		}
		path := fmt.Sprintf("/open_api/%s/work_item/all-types", projectKey)
		if err := p.client.doJSON(ctx, conn, http.MethodGet, path, userKey, "", nil, &types); err == nil {
			for _, t := range types {
				mode := "dag_nodes"
				if strings.EqualFold(t.FlowMode, "stateflow") || strings.EqualFold(t.FlowMode, "state_machine") {
					mode = "state_machine"
				}
				schema.WorkItemTypes = append(schema.WorkItemTypes, pm.RemoteWorkItemType{
					Key:          t.TypeKey,
					Name:         t.Name,
					WorkflowMode: mode,
				})
			}
		}
	}

	if len(schema.Statuses) == 0 {
		schema.Statuses = []pm.RemoteStatus{
			{Key: "open", Name: "待处理"},
			{Key: "in_progress", Name: "进行中"},
			{Key: "in_review", Name: "验收/评审中"},
			{Key: "done", Name: "已完成"},
		}
	}
	return schema, nil
}

type rawWorkItem struct {
	ID              int64          `json:"id"`
	Name            string         `json:"name"`
	WorkItemTypeKey string         `json:"work_item_type_key"`
	ProjectKey      string         `json:"project_key"`
	UpdatedAt       int64          `json:"updated_at"`
	CreatedAt       int64          `json:"created_at"`
	WorkItemStatus  struct {
		StateKey string `json:"state_key"`
	} `json:"work_item_status"`
	Fields []struct {
		FieldKey   string `json:"field_key"`
		FieldValue any    `json:"field_value"`
	} `json:"fields"`
	WorkflowNodes []rawWorkflowNode `json:"workflow_nodes,omitempty"`
}

type rawWorkflowNode struct {
	ID               string   `json:"id"`
	StateKey         string   `json:"state_key"`
	Name             string   `json:"name"`
	Status           int      `json:"status"` // 1: pending, 2: in_progress, 3: completed
	Owners           []string `json:"owners"`
	DependsOn        []string `json:"depends_on"`
	EstimateStartAt  int64    `json:"node_schedule_start"`
	EstimateEndAt    int64    `json:"node_schedule_end"`
	ActualFinishedAt int64    `json:"actual_finish_time"`
}

func (p *Provider) PullIncremental(ctx context.Context, conn pm.ConnectionConfig, projectKey string, since *time.Time, cursor string) ([]pm.CanonicalWorkItemDelta, string, error) {
	if strings.TrimSpace(projectKey) == "" {
		return nil, cursor, fmt.Errorf("project_key is required")
	}
	pageNum := 1
	if n, err := strconv.Atoi(cursor); err == nil && n > 0 {
		pageNum = n
	}

	userKey := strings.TrimSpace(conn.Extra["default_user_key"])
	reqBody := map[string]any{
		"page_num":  pageNum,
		"page_size": 50,
	}
	var allTypes []struct {
		TypeKey string `json:"type_key"`
	}
	typesPath := fmt.Sprintf("/open_api/%s/work_item/all-types", projectKey)
	if err := p.client.doJSON(ctx, conn, http.MethodGet, typesPath, userKey, "", nil, &allTypes); err == nil && len(allTypes) > 0 {
		typeKeys := make([]string, 0, len(allTypes))
		for _, wt := range allTypes {
			if k := strings.TrimSpace(wt.TypeKey); k != "" {
				typeKeys = append(typeKeys, k)
			}
		}
		if len(typeKeys) > 0 {
			reqBody["work_item_type_keys"] = typeKeys
		}
	}
	if since != nil && !since.IsZero() {
		reqBody["updated_at"] = map[string]any{
			"start": since.UnixMilli(),
		}
	}

	var items []rawWorkItem
	path := fmt.Sprintf("/open_api/%s/work_item/filter", projectKey)
	if err := p.client.doJSON(ctx, conn, http.MethodPost, path, userKey, "", reqBody, &items); err != nil {
		return nil, cursor, err
	}

	deltas := make([]pm.CanonicalWorkItemDelta, 0, len(items))
	for _, it := range items {
		deltas = append(deltas, normalizeWorkItem(resolveBaseURL(conn.BaseURL), projectKey, it))
	}
	nextCursor := ""
	if len(items) == 50 {
		nextCursor = strconv.Itoa(pageNum + 1)
	}
	return deltas, nextCursor, nil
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
	delta := normalizeWorkItem(resolveBaseURL(conn.BaseURL), item.ProjectKey, item)
	if strings.Contains(strings.ToLower(payload.Header.EventType), "delete") {
		delta.Deleted = true
	}
	return []pm.CanonicalWorkItemDelta{delta}, nil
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

	type feishuUser struct {
		UserKey   string `json:"user_key"`
		NameCn    string `json:"name_cn"`
		NameEn    string `json:"name_en"`
		Email     string `json:"email"`
		AvatarURL string `json:"avatar_url"`
	}
	var lastErr error
	for _, reqBody := range candidates {
		var users []feishuUser
		if err := p.client.doJSON(ctx, conn, http.MethodPost, "/open_api/user/query", "", "", reqBody, &users); err != nil {
			lastErr = err
			continue
		}
		if len(users) == 0 || strings.TrimSpace(users[0].UserKey) == "" {
			continue
		}
		u := users[0]
		name := u.NameCn
		if name == "" {
			name = u.NameEn
		}
		return u.UserKey, map[string]any{
			"name":       name,
			"email":      u.Email,
			"avatar_url": u.AvatarURL,
			"user_key":   u.UserKey,
		}, nil
	}
	if lastErr != nil {
		return "", nil, lastErr
	}
	return "", nil, fmt.Errorf("no matching feishu project user found")
}

func (p *Provider) PushTransition(ctx context.Context, conn pm.ConnectionConfig, actorExternalID string, req pm.TransitionRequest) (*pm.TransitionResult, error) {
	if strings.TrimSpace(actorExternalID) == "" {
		return nil, fmt.Errorf("feishu project user_key is not bound for current user")
	}

	var path string
	var body map[string]any
	if req.Action == "complete_node" && req.NodeKey != "" {
		path = fmt.Sprintf("/open_api/%s/workflow/%s/%s/node/%s/operate",
			req.ExternalProjectKey, req.ExternalIssueType, req.ExternalIssueID, req.NodeKey)
		body = map[string]any{
			"action": "confirm",
			"fields": fieldsMapToSlice(req.Fields),
		}
	} else {
		path = fmt.Sprintf("/open_api/%s/workflow/%s/%s/node/state_change",
			req.ExternalProjectKey, req.ExternalIssueType, req.ExternalIssueID)
		body = map[string]any{
			"transition_id": req.TargetState,
			"fields":        fieldsMapToSlice(req.Fields),
		}
	}

	var resp rawWorkItem
	if err := p.client.doJSON(ctx, conn, http.MethodPost, path, actorExternalID, req.IdempotencyKey, body, &resp); err != nil {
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

func (p *Provider) PushComment(ctx context.Context, conn pm.ConnectionConfig, actorExternalID, projectKey, issueType, issueID, body string) error {
	path := fmt.Sprintf("/open_api/%s/work_item/%s/%s/comment/create", projectKey, issueType, issueID)
	payload := map[string]any{
		"content": body,
	}
	return p.client.doJSON(ctx, conn, http.MethodPost, path, actorExternalID, "", payload, nil)
}

func normalizeWorkItem(baseURL, projectKey string, it rawWorkItem) pm.CanonicalWorkItemDelta {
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

	return pm.CanonicalWorkItemDelta{
		ExternalProjectKey: pk,
		ExternalIssueType:  it.WorkItemTypeKey,
		ExternalIssueID:    idStr,
		ExternalURL:        fmt.Sprintf("%s/%s/story/detail/%s", strings.TrimRight(baseURL, "/"), pk, idStr),
		Title:              it.Name,
		Description:        desc,
		RemoteStatus:       it.WorkItemStatus.StateKey,
		Priority:           priority,
		RemoteUpdatedAt:    updatedAt,
		Nodes:              nodes,
		RemoteFields:       extraFields,
	}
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
	if n.EstimateStartAt > 0 {
		t := millisToTime(n.EstimateStartAt)
		node.EstimateStartAt = &t
	}
	if n.EstimateEndAt > 0 {
		t := millisToTime(n.EstimateEndAt)
		node.EstimateEndAt = &t
	}
	if n.ActualFinishedAt > 0 {
		t := millisToTime(n.ActualFinishedAt)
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
