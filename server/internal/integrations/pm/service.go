package pm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// Service coordinates PM providers, sync state, user bindings, and transitions.
type Service struct {
	pool      *pgxpool.Pool
	queries   *db.Queries
	box       *secretbox.Box
	publicURL string

	mu        sync.RWMutex
	providers map[string]PMProvider
}

// NewService creates a PM integration service.
func NewService(pool *pgxpool.Pool, queries *db.Queries, box *secretbox.Box, publicURL string) *Service {
	return &Service{
		pool:      pool,
		queries:   queries,
		box:       box,
		publicURL: strings.TrimRight(strings.TrimSpace(publicURL), "/"),
		providers: make(map[string]PMProvider),
	}
}

// RegisterProvider registers a pluggable PMProvider implementation.
func (s *Service) RegisterProvider(p PMProvider) {
	if p == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.providers[p.ProviderID()] = p
}

func (s *Service) provider(id string) (PMProvider, error) {
	s.mu.RLock()
	p, ok := s.providers[id]
	s.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("unknown pm provider: %q", id)
	}
	return p, nil
}

func (s *Service) sealConfig(cfg ConnectionConfig) ([]byte, error) {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	if s.box == nil {
		return raw, nil
	}
	return s.box.Seal(raw)
}

func (s *Service) openConfig(ciphertext []byte) (ConnectionConfig, error) {
	var cfg ConnectionConfig
	if len(ciphertext) == 0 {
		return cfg, nil
	}
	plain := ciphertext
	if s.box != nil {
		opened, err := s.box.Open(ciphertext)
		if err == nil {
			plain = opened
		}
	}
	if err := json.Unmarshal(plain, &cfg); err != nil {
		return ConnectionConfig{}, fmt.Errorf("decode pm connection config: %w", err)
	}
	return cfg, nil
}

// SubscribeEvents hooks weak-validation outbound sync (e.g. comments) onto the existing Bus.
func (s *Service) SubscribeEvents(bus *events.Bus) {
	if bus == nil || s.pool == nil {
		return
	}
	bus.Subscribe("comment:created", func(e events.Event) {
		go s.handleCommentCreatedEvent(context.Background(), e)
	})
}

func envFirstNonEmpty(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

// serverDefaultFeishuConfig reads server-level Feishu Project credentials from env.
// Syncing projects on the server uses this credential and does not depend on any user.
func serverDefaultFeishuConfig() (ConnectionConfig, bool) {
	id := envFirstNonEmpty("FEISHU_PROJECT_PLUGIN_ID", "FEISHU_PROJECT_APP_ID")
	secret := envFirstNonEmpty("FEISHU_PROJECT_PLUGIN_SECRET", "FEISHU_PROJECT_APP_SECRET")
	if id == "" || secret == "" {
		return ConnectionConfig{}, false
	}
	extra := map[string]string{}
	if uk := envFirstNonEmpty("FEISHU_PROJECT_DEFAULT_USER_KEY"); uk != "" {
		extra["default_user_key"] = uk
	}
	return ConnectionConfig{
		Provider:      "feishu_project",
		Name:          "服务端飞书项目",
		BaseURL:       envFirstNonEmpty("FEISHU_PROJECT_BASE_URL"),
		PluginID:      id,
		PluginSecret:  secret,
		WebhookSecret: envFirstNonEmpty("FEISHU_PROJECT_WEBHOOK_SECRET"),
		Extra:         extra,
	}, true
}

// StartReconciler periodically discovers Feishu Project spaces and syncs all
// enabled pm_project_sync mappings on the server independently of any user.
func (s *Service) StartReconciler(ctx context.Context, interval time.Duration) {
	if s.pool == nil {
		return
	}
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	go func() {
		// Run an initial discovery/sync pass shortly after startup.
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
			s.reconcileAll(ctx)
		}

		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.reconcileAll(ctx)
			}
		}
	}()
}

func (s *Service) reconcileAll(ctx context.Context) {
	rows, err := s.pool.Query(ctx, `SELECT id::text, workspace_id::text FROM pm_project_sync WHERE sync_enabled = TRUE`)
	if err != nil {
		return
	}
	type syncTarget struct {
		id   string
		wsID string
	}
	var targets []syncTarget
	for rows.Next() {
		var t syncTarget
		if rows.Scan(&t.id, &t.wsID) == nil {
			targets = append(targets, t)
		}
	}
	rows.Close()

	for _, t := range targets {
		if _, syncErr := s.SyncProject(ctx, t.wsID, t.id, "", false); syncErr != nil {
			slog.Warn("pm: scheduled sync failed", "sync_id", t.id, "error", syncErr)
		}
	}
}

func (s *Service) autoDiscoverSpaces(ctx context.Context, envCfg ConnectionConfig) {
	prov, err := s.provider("feishu_project")
	if err != nil {
		return
	}
	schema, err := prov.PullSchema(ctx, envCfg, "")
	if err != nil {
		slog.Warn("pm: auto-discover feishu spaces failed", "error", err)
		return
	}
	if schema == nil || len(schema.Projects) == 0 {
		return
	}

	wsRows, err := s.pool.Query(ctx, `SELECT id::text FROM workspace`)
	if err != nil {
		return
	}
	var wsIDs []string
	for wsRows.Next() {
		var wsID string
		if wsRows.Scan(&wsID) == nil {
			wsIDs = append(wsIDs, wsID)
		}
	}
	wsRows.Close()

	for _, wsID := range wsIDs {
		var connID string
		_ = s.pool.QueryRow(ctx, `SELECT id::text FROM pm_connection WHERE workspace_id = $1::uuid AND provider = 'feishu_project' ORDER BY created_at ASC LIMIT 1`, wsID).Scan(&connID)
		if connID == "" {
			created, createErr := s.CreateConnection(ctx, wsID, ConnectionConfig{
				Provider: "feishu_project",
				Name:     "飞书项目（服务端默认）",
			})
			if createErr != nil {
				continue
			}
			connID = created.ID
		}
		for _, rp := range schema.Projects {
			var exists bool
			_ = s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pm_project_sync WHERE connection_id = $1::uuid AND external_project_key = $2)`, connID, rp.Key).Scan(&exists)
			if exists {
				continue
			}
			_, _ = s.CreateProjectSync(ctx, wsID, "", CreateProjectSyncInput{
				ConnectionID:        connID,
				ExternalProjectKey:  rp.Key,
				ExternalProjectName: rp.Name,
			})
		}
	}
}

func (s *Service) handleCommentCreatedEvent(ctx context.Context, e events.Event) {
	payload, ok := e.Payload.(map[string]any)
	if !ok {
		return
	}
	issueID, _ := payload["issue_id"].(string)
	content, _ := payload["content"].(string)
	authorID, _ := payload["author_id"].(string)
	authorType, _ := payload["author_type"].(string)
	if issueID == "" || content == "" || authorType == "system" {
		return
	}

	var connID, wsID, projectKey, issueType, extIssueID string
	err := s.pool.QueryRow(ctx, `
		SELECT connection_id::text, workspace_id::text, external_project_key, external_issue_type, external_issue_id
		FROM pm_issue_link WHERE issue_id = $1::uuid
	`, issueID).Scan(&connID, &wsID, &projectKey, &issueType, &extIssueID)
	if err != nil {
		return
	}
	conn, prov, err := s.loadConnectionAndProvider(ctx, wsID, connID)
	if err != nil {
		return
	}
	actorExtID := s.lookupUserExternalID(ctx, wsID, authorID, conn.Provider)
	if actorExtID == "" {
		return
	}
	if pushErr := prov.PushComment(ctx, conn, actorExtID, projectKey, issueType, extIssueID, content); pushErr != nil {
		slog.Warn("pm: async comment push failed", "issue_id", issueID, "error", pushErr)
		_, _ = s.pool.Exec(ctx, `UPDATE pm_issue_link SET sync_status = 'failed', sync_error = $2, updated_at = NOW() WHERE issue_id = $1::uuid`, issueID, pushErr.Error())
	}
}

func (s *Service) webhookURL(provider, connID string) string {
	if s.publicURL == "" {
		return fmt.Sprintf("/api/webhooks/pm/%s/%s", provider, connID)
	}
	return fmt.Sprintf("%s/api/webhooks/pm/%s/%s", s.publicURL, provider, connID)
}

func (s *Service) CreateConnection(ctx context.Context, wsID string, in ConnectionConfig) (*ConnectionView, error) {
	if _, err := s.provider(in.Provider); err != nil {
		return nil, err
	}
	id := dbid.NewV7()
	idStr := uuidString(id)
	in.ID = idStr
	in.WorkspaceID = wsID
	if strings.TrimSpace(in.Name) == "" {
		in.Name = in.Provider
	}

	sealed, err := s.sealConfig(in)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	_, err = s.pool.Exec(ctx, `
		INSERT INTO pm_connection (id, workspace_id, provider, name, config_encrypted, status, created_at, updated_at)
		VALUES ($1, $2::uuid, $3, $4, $5, 'active', $6, $6)
	`, id, wsID, in.Provider, in.Name, sealed, now)
	if err != nil {
		return nil, err
	}
	return &ConnectionView{
		ID:          idStr,
		WorkspaceID: wsID,
		Provider:    in.Provider,
		Name:        in.Name,
		BaseURL:     in.BaseURL,
		PluginID:    in.PluginID,
		HasSecret:   in.PluginSecret != "",
		Status:      "active",
		WebhookURL:  s.webhookURL(in.Provider, idStr),
		CreatedAt:   now,
		UpdatedAt:   now,
	}, nil
}

func (s *Service) ListConnections(ctx context.Context, wsID string) ([]ConnectionView, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, workspace_id::text, provider, name, config_encrypted, status, created_at, updated_at
		FROM pm_connection WHERE workspace_id = $1::uuid ORDER BY created_at DESC
	`, wsID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []ConnectionView{}
	for rows.Next() {
		var id, wID, provider, name, status string
		var enc []byte
		var createdAt, updatedAt time.Time
		if err := rows.Scan(&id, &wID, &provider, &name, &enc, &status, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		cfg, _ := s.openConfig(enc)
		out = append(out, ConnectionView{
			ID:          id,
			WorkspaceID: wID,
			Provider:    provider,
			Name:        name,
			BaseURL:     cfg.BaseURL,
			PluginID:    cfg.PluginID,
			HasSecret:   cfg.PluginSecret != "",
			Status:      status,
			WebhookURL:  s.webhookURL(provider, id),
			CreatedAt:   createdAt,
			UpdatedAt:   updatedAt,
		})
	}
	return out, rows.Err()
}

func (s *Service) DeleteConnection(ctx context.Context, wsID, connID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM pm_connection WHERE id = $1::uuid AND workspace_id = $2::uuid`, connID, wsID)
	return err
}

func (s *Service) loadConnectionAndProvider(ctx context.Context, wsID, connID string) (ConnectionConfig, PMProvider, error) {
	var provider, name string
	var enc []byte
	var row pgx.Row
	if wsID != "" {
		row = s.pool.QueryRow(ctx, `SELECT provider, name, config_encrypted FROM pm_connection WHERE id = $1::uuid AND workspace_id = $2::uuid`, connID, wsID)
	} else {
		row = s.pool.QueryRow(ctx, `SELECT provider, name, config_encrypted FROM pm_connection WHERE id = $1::uuid`, connID)
	}
	if err := row.Scan(&provider, &name, &enc); err != nil {
		return ConnectionConfig{}, nil, err
	}
	cfg, err := s.openConfig(enc)
	if err != nil {
		return ConnectionConfig{}, nil, err
	}
	if envCfg, ok := serverDefaultFeishuConfig(); ok && provider == "feishu_project" {
		if cfg.PluginID == "" {
			cfg.PluginID = envCfg.PluginID
		}
		if cfg.PluginSecret == "" {
			cfg.PluginSecret = envCfg.PluginSecret
		}
		if cfg.BaseURL == "" {
			cfg.BaseURL = envCfg.BaseURL
		}
		if cfg.WebhookSecret == "" {
			cfg.WebhookSecret = envCfg.WebhookSecret
		}
		if cfg.Extra == nil {
			cfg.Extra = envCfg.Extra
		}
	}
	cfg.ID = connID
	cfg.Provider = provider
	cfg.Name = name
	prov, err := s.provider(provider)
	if err != nil {
		return ConnectionConfig{}, nil, err
	}
	return cfg, prov, nil
}

func (s *Service) TestConnection(ctx context.Context, wsID, connID, actorUserID string) error {
	cfg, prov, err := s.loadConnectionAndProvider(ctx, wsID, connID)
	if err != nil {
		return err
	}
	uk := ""
	if strings.TrimSpace(actorUserID) != "" {
		uk = strings.TrimSpace(s.lookupUserExternalID(ctx, wsID, actorUserID, cfg.Provider))
	}
	if uk == "" {
		return fmt.Errorf("请先绑定飞书项目账号")
	}
	if cfg.Extra == nil {
		cfg.Extra = map[string]string{}
	}
	cfg.Extra["default_user_key"] = uk
	return prov.TestConnection(ctx, cfg)
}

func (s *Service) PullSchema(ctx context.Context, wsID, connID, actorUserID, projectKey string) (*RemoteSchema, error) {
	cfg, prov, err := s.loadConnectionAndProvider(ctx, wsID, connID)
	if err != nil {
		return nil, err
	}
	uk := ""
	if strings.TrimSpace(actorUserID) != "" {
		uk = strings.TrimSpace(s.lookupUserExternalID(ctx, wsID, actorUserID, cfg.Provider))
	}
	if uk == "" {
		return nil, fmt.Errorf("请先绑定飞书项目账号")
	}
	if cfg.Extra == nil {
		cfg.Extra = map[string]string{}
	}
	cfg.Extra["default_user_key"] = uk
	return prov.PullSchema(ctx, cfg, projectKey)
}

type CreateProjectSyncInput struct {
	ConnectionID        string            `json:"connection_id"`
	ProjectID           string            `json:"project_id"`
	ExternalProjectKey  string            `json:"external_project_key"`
	ExternalProjectName string            `json:"external_project_name,omitempty"`
	WorkflowModeByType  map[string]string `json:"workflow_mode_by_type"`
	StatusMapping       map[string]string `json:"status_mapping"`
	FieldMapping        map[string]string `json:"field_mapping"`
}

func (s *Service) GetOverview(ctx context.Context, wsID, userID string) (*OverviewView, error) {
	envCfg, serverConfigured := serverDefaultFeishuConfig()
	view := &OverviewView{
		ServerConfigured:  serverConfigured,
		HasDefaultUserKey: envCfg.Extra["default_user_key"] != "",
		RemoteProjects:    []RemoteProject{},
	}

	var connID string
	_ = s.pool.QueryRow(ctx, `SELECT id::text FROM pm_connection WHERE workspace_id = $1::uuid AND provider = 'feishu_project' ORDER BY created_at ASC LIMIT 1`, wsID).Scan(&connID)
	if connID == "" && serverConfigured {
		created, err := s.CreateConnection(ctx, wsID, ConnectionConfig{
			Provider: "feishu_project",
			Name:     "飞书项目（服务端默认）",
		})
		if err == nil {
			connID = created.ID
		}
	}
	view.DefaultConnectionID = connID

	if binding, err := s.GetUserBinding(ctx, wsID, userID, "feishu_project"); err == nil && binding != nil {
		view.UserBound = true
		view.UserKey = binding.ExternalUserID
	}

	if connID != "" && view.UserBound && strings.TrimSpace(view.UserKey) != "" {
		cfg, prov, err := s.loadConnectionAndProvider(ctx, wsID, connID)
		if err == nil {
			if cfg.Extra == nil {
				cfg.Extra = map[string]string{}
			}
			cfg.Extra["default_user_key"] = strings.TrimSpace(view.UserKey)
			schema, pullErr := prov.PullSchema(ctx, cfg, "")
			if pullErr != nil {
				view.SchemaError = pullErr.Error()
			} else if schema != nil {
				view.RemoteProjects = schema.Projects
			}
		}
	}

	return view, nil
}

func (s *Service) CreateProjectSync(ctx context.Context, wsID, actorUserID string, in CreateProjectSyncInput) (*ProjectSyncView, error) {
	if strings.TrimSpace(actorUserID) != "" && strings.TrimSpace(s.lookupUserExternalID(ctx, wsID, actorUserID, "feishu_project")) == "" {
		return nil, fmt.Errorf("请先绑定飞书项目账号后再添加同步项目")
	}
	id := dbid.NewV7()
	idStr := uuidString(id)
	if in.ConnectionID == "" {
		_ = s.pool.QueryRow(ctx, `SELECT id::text FROM pm_connection WHERE workspace_id = $1::uuid AND provider = 'feishu_project' ORDER BY created_at ASC LIMIT 1`, wsID).Scan(&in.ConnectionID)
	}
	if in.ConnectionID == "" {
		return nil, fmt.Errorf("请先配置飞书项目连接")
	}

	if strings.TrimSpace(in.ProjectID) == "" || in.ProjectID == "__auto__" {
		wsUUID, err := parseUUID(wsID)
		if err != nil {
			return nil, err
		}
		creatorUUID, _ := parseUUID(actorUserID)
		title := strings.TrimSpace(in.ExternalProjectName)
		if title == "" {
			title = strings.TrimSpace(in.ExternalProjectKey)
		}
		proj, err := s.queries.CreateProject(ctx, db.CreateProjectParams{
			WorkspaceID: wsUUID,
			Title:       title,
			Description: pgtype.Text{String: "从飞书项目自动同步", Valid: true},
			Status:      "in_progress",
			Priority:    "medium",
			CreatorType: pgtype.Text{String: "member", Valid: creatorUUID.Valid},
			CreatorID:   creatorUUID,
		})
		if err != nil {
			return nil, fmt.Errorf("自动创建本地项目失败: %w", err)
		}
		in.ProjectID = uuidString(proj.ID)
	}
	if in.WorkflowModeByType == nil {
		in.WorkflowModeByType = map[string]string{}
	}
	if in.StatusMapping == nil {
		in.StatusMapping = map[string]string{
			"open":        "todo",
			"in_progress": "in_progress",
			"in_review":   "in_review",
			"done":        "done",
		}
	}
	if in.FieldMapping == nil {
		in.FieldMapping = map[string]string{}
	}

	_, err := s.pool.Exec(ctx, `
		INSERT INTO pm_project_sync (id, connection_id, workspace_id, project_id, external_project_key, workflow_mode_by_type, status_mapping, field_mapping)
		VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5, $6::jsonb, $7::jsonb, $8::jsonb)
	`, id, in.ConnectionID, wsID, in.ProjectID, in.ExternalProjectKey,
		marshalJSONString(in.WorkflowModeByType, "{}"),
		marshalJSONString(in.StatusMapping, "{}"),
		marshalJSONString(in.FieldMapping, "{}"))
	if err != nil {
		return nil, err
	}
	return &ProjectSyncView{
		ID:                 idStr,
		ConnectionID:       in.ConnectionID,
		WorkspaceID:        wsID,
		ProjectID:          in.ProjectID,
		ExternalProjectKey: in.ExternalProjectKey,
		WorkflowModeByType: in.WorkflowModeByType,
		StatusMapping:      in.StatusMapping,
		FieldMapping:       in.FieldMapping,
		SyncEnabled:        true,
	}, nil
}

func (s *Service) ListProjectSyncs(ctx context.Context, wsID string) ([]ProjectSyncView, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT ps.id::text, ps.connection_id::text, ps.workspace_id::text, ps.project_id::text,
		       ps.external_project_key, ps.workflow_mode_by_type, ps.status_mapping, ps.field_mapping,
		       ps.sync_cursor, ps.last_synced_at, ps.sync_enabled,
		       COALESCE((SELECT COUNT(*) FROM pm_issue_link l WHERE l.connection_id = ps.connection_id AND l.external_project_key = ps.external_project_key), 0),
		       COALESCE((SELECT COUNT(*) FROM pm_issue_link l WHERE l.connection_id = ps.connection_id AND l.external_project_key = ps.external_project_key AND l.sync_status = 'failed'), 0)
		FROM pm_project_sync ps
		WHERE ps.workspace_id = $1::uuid
		ORDER BY ps.created_at DESC
	`, wsID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []ProjectSyncView{}
	for rows.Next() {
		var v ProjectSyncView
		var wfRaw, stRaw, fdRaw []byte
		if err := rows.Scan(&v.ID, &v.ConnectionID, &v.WorkspaceID, &v.ProjectID,
			&v.ExternalProjectKey, &wfRaw, &stRaw, &fdRaw,
			&v.SyncCursor, &v.LastSyncedAt, &v.SyncEnabled,
			&v.SyncedIssuesCount, &v.FailedIssuesCount); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(wfRaw, &v.WorkflowModeByType)
		_ = json.Unmarshal(stRaw, &v.StatusMapping)
		_ = json.Unmarshal(fdRaw, &v.FieldMapping)
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Service) DeleteProjectSync(ctx context.Context, wsID, syncID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM pm_project_sync WHERE id = $1::uuid AND workspace_id = $2::uuid`, syncID, wsID)
	return err
}

// SyncProject pulls incremental/full work items from the external PM provider into CodeOPC.
func (s *Service) SyncProject(ctx context.Context, wsID, syncID, actorUserID string, full bool) (int, error) {
	var connID, projectID, extProjectKey, cursor string
	var statusRaw []byte
	var lastSyncedAt *time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT connection_id::text, project_id::text, external_project_key, status_mapping, sync_cursor, last_synced_at
		FROM pm_project_sync WHERE id = $1::uuid AND workspace_id = $2::uuid
	`, syncID, wsID).Scan(&connID, &projectID, &extProjectKey, &statusRaw, &cursor, &lastSyncedAt)
	if err != nil {
		return 0, err
	}
	statusMap := map[string]string{}
	_ = json.Unmarshal(statusRaw, &statusMap)

	cfg, prov, err := s.loadConnectionAndProvider(ctx, wsID, connID)
	if err != nil {
		return 0, err
	}
	if cfg.Extra == nil {
		cfg.Extra = map[string]string{}
	}
	uk := ""
	if strings.TrimSpace(actorUserID) != "" {
		uk = strings.TrimSpace(s.lookupUserExternalID(ctx, wsID, actorUserID, cfg.Provider))
	}
	if uk == "" {
		return 0, fmt.Errorf("请先绑定飞书项目账号后再同步")
	}
	cfg.Extra["default_user_key"] = uk

	var since *time.Time
	if !full {
		since = lastSyncedAt
		if cursor == "" {
			cursor = "1"
		}
	} else {
		cursor = "1"
	}

	totalSynced := 0
	for {
		deltas, nextCursor, pullErr := prov.PullIncremental(ctx, cfg, extProjectKey, since, cursor)
		if pullErr != nil {
			return totalSynced, pullErr
		}
		for _, delta := range deltas {
			if applyErr := s.applyDelta(ctx, wsID, connID, projectID, actorUserID, statusMap, delta); applyErr != nil {
				return totalSynced, applyErr
			}
			totalSynced++
		}
		if nextCursor == "" || nextCursor == cursor {
			cursor = nextCursor
			break
		}
		cursor = nextCursor
	}

	_, err = s.pool.Exec(ctx, `
		UPDATE pm_project_sync SET sync_cursor = $2, last_synced_at = NOW(), updated_at = NOW() WHERE id = $1::uuid
	`, syncID, cursor)
	return totalSynced, err
}

func (s *Service) HandleWebhook(ctx context.Context, providerID, connID string, r *http.Request) (int, error) {
	var wsID string
	err := s.pool.QueryRow(ctx, `SELECT workspace_id::text FROM pm_connection WHERE id = $1::uuid AND provider = $2`, connID, providerID).Scan(&wsID)
	if err != nil {
		return 0, err
	}
	cfg, prov, err := s.loadConnectionAndProvider(ctx, wsID, connID)
	if err != nil {
		return 0, err
	}
	deltas, err := prov.ParseWebhook(ctx, cfg, r)
	if err != nil {
		return 0, err
	}
	applied := 0
	for _, d := range deltas {
		var projectID string
		var statusRaw []byte
		if err := s.pool.QueryRow(ctx, `
			SELECT project_id::text, status_mapping FROM pm_project_sync
			WHERE connection_id = $1::uuid AND external_project_key = $2 AND sync_enabled = TRUE
		`, connID, d.ExternalProjectKey).Scan(&projectID, &statusRaw); err != nil {
			continue
		}
		statusMap := map[string]string{}
		_ = json.Unmarshal(statusRaw, &statusMap)
		if err := s.applyDelta(ctx, wsID, connID, projectID, "", statusMap, d); err == nil {
			applied++
		}
	}
	return applied, nil
}

func (s *Service) applyDelta(
	ctx context.Context,
	wsID, connID, projectID, fallbackCreatorID string,
	statusMap map[string]string,
	delta CanonicalWorkItemDelta,
) error {
	var existingIssueID string
	var existingUpdatedAt *time.Time
	var existingHash string
	err := s.pool.QueryRow(ctx, `
		SELECT issue_id::text, remote_updated_at, last_sync_hash
		FROM pm_issue_link
		WHERE connection_id = $1::uuid AND external_project_key = $2 AND external_issue_id = $3
	`, connID, delta.ExternalProjectKey, delta.ExternalIssueID).Scan(&existingIssueID, &existingUpdatedAt, &existingHash)

	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}

	// Monotonic timestamp guard: drop out-of-order stale events.
	if existingUpdatedAt != nil && !delta.RemoteUpdatedAt.IsZero() && !delta.RemoteUpdatedAt.After(*existingUpdatedAt) {
		return nil
	}

	newHash := hashDelta(delta)
	if existingHash == newHash && existingIssueID != "" {
		return nil
	}

	mappedStatus := mapStatus(statusMap, delta.RemoteStatus, delta.Nodes)
	priority := normalizePriority(delta.Priority)

	if existingIssueID == "" {
		if delta.Deleted {
			return nil
		}
		wsUUID, parseErr := parseUUID(wsID)
		if parseErr != nil {
			return parseErr
		}
		projUUID, parseErr := parseUUID(projectID)
		if parseErr != nil {
			return parseErr
		}
		creatorUUID := pgtype.UUID{}
		if fallbackCreatorID != "" {
			creatorUUID, _ = parseUUID(fallbackCreatorID)
		}
		if !creatorUUID.Valid {
			_ = s.pool.QueryRow(ctx, `SELECT user_id FROM member WHERE workspace_id = $1::uuid LIMIT 1`, wsID).Scan(&creatorUUID)
		}
		num, numErr := s.queries.IncrementIssueCounter(ctx, wsUUID)
		if numErr != nil {
			return numErr
		}
		issueID := dbid.NewV7()
		_, err = s.queries.CreateIssue(ctx, db.CreateIssueParams{
			ID:          issueID,
			WorkspaceID: wsUUID,
			Title:       delta.Title,
			Description: pgtype.Text{String: delta.Description, Valid: delta.Description != ""},
			Status:      mappedStatus,
			Priority:    priority,
			CreatorType: "member",
			CreatorID:   creatorUUID,
			ProjectID:   projUUID,
			Number:      num,
			Position:    float64(num) * 1000,
			Properties:  []byte("{}"),
		})
		if err != nil {
			return err
		}
		existingIssueID = uuidString(issueID)

		_, err = s.pool.Exec(ctx, `
			INSERT INTO pm_issue_link (id, workspace_id, issue_id, connection_id, external_project_key, external_issue_type, external_issue_id, external_url, remote_updated_at, last_sync_origin, last_sync_hash, sync_status, remote_fields)
			VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5, $6, $7, $8, $9, 'remote', $10, 'synced', $11::jsonb)
		`, dbid.NewV7(), wsID, existingIssueID, connID, delta.ExternalProjectKey, delta.ExternalIssueType, delta.ExternalIssueID, delta.ExternalURL, delta.RemoteUpdatedAt, newHash, marshalJSONString(delta.RemoteFields, "{}"))
		if err != nil {
			return err
		}
	} else {
		if delta.Deleted {
			_, _ = s.pool.Exec(ctx, `UPDATE pm_issue_link SET sync_status = 'archived', updated_at = NOW() WHERE issue_id = $1::uuid`, existingIssueID)
			return nil
		}
		_, err = s.pool.Exec(ctx, `
			UPDATE issue SET title = $2, description = $3, status = $4, priority = $5, updated_at = NOW()
			WHERE id = $1::uuid
		`, existingIssueID, delta.Title, delta.Description, mappedStatus, priority)
		if err != nil {
			return err
		}
		_, err = s.pool.Exec(ctx, `
			UPDATE pm_issue_link
			SET remote_updated_at = $2, last_sync_origin = 'remote', last_sync_hash = $3, sync_status = 'synced', sync_error = '', remote_fields = $4::jsonb, updated_at = NOW()
			WHERE issue_id = $1::uuid
		`, existingIssueID, delta.RemoteUpdatedAt, newHash, marshalJSONString(delta.RemoteFields, "{}"))
		if err != nil {
			return err
		}
	}

	return s.replaceWorkflowNodes(ctx, existingIssueID, delta.Nodes)
}

func (s *Service) replaceWorkflowNodes(ctx context.Context, issueID string, nodes []CanonicalWorkflowNode) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM pm_workflow_node WHERE issue_id = $1::uuid`, issueID); err != nil {
		return err
	}
	for _, n := range nodes {
		_, err := s.pool.Exec(ctx, `
			INSERT INTO pm_workflow_node (id, issue_id, node_key, name, node_type, status, depends_on, available_actions, owner_ids, estimate_start_at, estimate_end_at, actual_finished_at, sort_order)
			VALUES ($1, $2::uuid, $3, $4, $5, $6, $7::jsonb, $8::jsonb, $9::jsonb, $10, $11, $12, $13)
		`, dbid.NewV7(), issueID, n.NodeKey, n.Name, n.NodeType, n.Status,
			marshalJSONString(n.DependsOn, "[]"),
			marshalJSONString(n.AvailableActions, "[]"),
			marshalJSONString(n.OwnerIDs, "[]"),
			n.EstimateStartAt, n.EstimateEndAt, n.ActualFinishedAt, n.SortOrder)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) GetUserBinding(ctx context.Context, wsID, userID, provider string) (*UserBindingView, error) {
	var v UserBindingView
	var metaRaw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, workspace_id::text, user_id::text, provider, external_user_id, external_meta, bind_source, updated_at
		FROM pm_user_binding
		WHERE workspace_id = $1::uuid AND user_id = $2::uuid AND provider = $3
	`, wsID, userID, provider).Scan(&v.ID, &v.WorkspaceID, &v.UserID, &v.Provider, &v.ExternalUserID, &metaRaw, &v.BindSource, &v.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(metaRaw, &v.ExternalMeta)
	return &v, nil
}

func (s *Service) UpsertUserBinding(ctx context.Context, wsID, userID, provider, manualUserKey string) (*UserBindingView, error) {
	prov, err := s.provider(provider)
	if err != nil {
		return nil, err
	}

	var connID string
	_ = s.pool.QueryRow(ctx, `SELECT id::text FROM pm_connection WHERE workspace_id = $1::uuid AND provider = $2 LIMIT 1`, wsID, provider).Scan(&connID)

	bindSource := "manual"
	var unionID, email string
	if strings.TrimSpace(manualUserKey) == "" {
		// Check existing pm_user_binding meta first (e.g. from OAuth), then channel_user_binding, then user email.
		_ = s.pool.QueryRow(ctx, `
			SELECT COALESCE(external_meta->>'union_id', ''), COALESCE(external_meta->>'email', '')
			FROM pm_user_binding
			WHERE workspace_id = $1::uuid AND user_id = $2::uuid AND provider = $3 LIMIT 1
		`, wsID, userID, provider).Scan(&unionID, &email)
		if unionID == "" {
			_ = s.pool.QueryRow(ctx, `
				SELECT config->>'union_id' FROM channel_user_binding
				WHERE workspace_id = $1::uuid AND user_id = $2::uuid AND channel_type = 'feishu' LIMIT 1
			`, wsID, userID).Scan(&unionID)
			if unionID != "" {
				bindSource = "lark_channel"
			}
		} else {
			bindSource = "oauth"
		}
		if email == "" {
			_ = s.pool.QueryRow(ctx, `SELECT email FROM "user" WHERE id = $1::uuid`, userID).Scan(&email)
		}
		if bindSource == "manual" {
			bindSource = "oauth"
		}
	}

	var extID string
	var meta map[string]any
	if connID != "" {
		cfg, _, loadErr := s.loadConnectionAndProvider(ctx, wsID, connID)
		if loadErr == nil {
			extID, meta, err = prov.ResolveUserIdentity(ctx, cfg, "", unionID, email, manualUserKey)
			if err != nil {
				return nil, err
			}
		}
	} else if envCfg, ok := serverDefaultFeishuConfig(); ok && provider == "feishu_project" {
		extID, meta, err = prov.ResolveUserIdentity(ctx, envCfg, "", unionID, email, manualUserKey)
		if err != nil {
			return nil, err
		}
	}
	if extID == "" {
		if strings.TrimSpace(manualUserKey) == "" {
			return nil, fmt.Errorf("未检测到飞书关联身份，请先绑定飞书账号或手动输入 user_key")
		}
		extID = strings.TrimSpace(manualUserKey)
		meta = map[string]any{"source": "manual", "user_key": extID}
	}

	now := time.Now().UTC()
	id := dbid.NewV7()
	_, err = s.pool.Exec(ctx, `
		INSERT INTO pm_user_binding (id, workspace_id, user_id, provider, external_user_id, external_meta, bind_source, updated_at)
		VALUES ($1, $2::uuid, $3::uuid, $4, $5, $6::jsonb, $7, $8)
		ON CONFLICT (workspace_id, user_id, provider)
		DO UPDATE SET external_user_id = EXCLUDED.external_user_id, external_meta = EXCLUDED.external_meta, bind_source = EXCLUDED.bind_source, updated_at = EXCLUDED.updated_at
	`, id, wsID, userID, provider, extID, marshalJSONString(meta, "{}"), bindSource, now)
	if err != nil {
		return nil, err
	}
	return s.GetUserBinding(ctx, wsID, userID, provider)
}

func (s *Service) DeleteUserBinding(ctx context.Context, wsID, userID, provider string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM pm_user_binding WHERE workspace_id = $1::uuid AND user_id = $2::uuid AND provider = $3`, wsID, userID, provider)
	return err
}

func (s *Service) lookupUserExternalID(ctx context.Context, wsID, userID, provider string) string {
	var extID string
	_ = s.pool.QueryRow(ctx, `SELECT external_user_id FROM pm_user_binding WHERE workspace_id = $1::uuid AND user_id = $2::uuid AND provider = $3`, wsID, userID, provider).Scan(&extID)
	return extID
}

func (s *Service) GetIssueDetail(ctx context.Context, wsID, issueID string) (*IssueDetailView, error) {
	view := &IssueDetailView{
		IssueID: issueID,
		Nodes:   []CanonicalWorkflowNode{},
	}
	var connID string
	var fieldsRaw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT l.connection_id::text, c.provider, l.external_project_key, l.external_issue_type,
		       l.external_issue_id, l.external_url, l.sync_status, l.sync_error, l.remote_updated_at, l.remote_fields
		FROM pm_issue_link l
		JOIN pm_connection c ON c.id = l.connection_id
		WHERE l.issue_id = $1::uuid AND l.workspace_id = $2::uuid
	`, issueID, wsID).Scan(&connID, &view.Provider, &view.ExternalProjectKey, &view.ExternalIssueType,
		&view.ExternalIssueID, &view.ExternalURL, &view.SyncStatus, &view.SyncError, &view.RemoteUpdatedAt, &fieldsRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		return view, nil
	}
	if err != nil {
		return nil, err
	}
	view.Linked = true
	_ = json.Unmarshal(fieldsRaw, &view.RemoteFields)

	var wfModesRaw []byte
	_ = s.pool.QueryRow(ctx, `SELECT workflow_mode_by_type FROM pm_project_sync WHERE connection_id = $1::uuid AND external_project_key = $2`, connID, view.ExternalProjectKey).Scan(&wfModesRaw)
	wfModes := map[string]string{}
	_ = json.Unmarshal(wfModesRaw, &wfModes)
	view.WorkflowMode = wfModes[view.ExternalIssueType]
	if view.WorkflowMode == "" {
		view.WorkflowMode = "dag_nodes"
	}

	rows, err := s.pool.Query(ctx, `
		SELECT node_key, name, node_type, status, depends_on, available_actions, owner_ids, estimate_start_at, estimate_end_at, actual_finished_at, sort_order
		FROM pm_workflow_node WHERE issue_id = $1::uuid ORDER BY sort_order ASC
	`, issueID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var n CanonicalWorkflowNode
		var depRaw, actRaw, ownRaw []byte
		if err := rows.Scan(&n.NodeKey, &n.Name, &n.NodeType, &n.Status, &depRaw, &actRaw, &ownRaw, &n.EstimateStartAt, &n.EstimateEndAt, &n.ActualFinishedAt, &n.SortOrder); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(depRaw, &n.DependsOn)
		_ = json.Unmarshal(actRaw, &n.AvailableActions)
		_ = json.Unmarshal(ownRaw, &n.OwnerIDs)
		view.Nodes = append(view.Nodes, n)
	}
	return view, rows.Err()
}

func (s *Service) TransitionIssue(ctx context.Context, wsID, userID, issueID string, req TransitionRequest) (*IssueDetailView, error) {
	var connID string
	err := s.pool.QueryRow(ctx, `
		SELECT connection_id::text, external_project_key, external_issue_type, external_issue_id
		FROM pm_issue_link WHERE issue_id = $1::uuid AND workspace_id = $2::uuid
	`, issueID, wsID).Scan(&connID, &req.ExternalProjectKey, &req.ExternalIssueType, &req.ExternalIssueID)
	if err != nil {
		return nil, fmt.Errorf("issue is not linked to an external PM project: %w", err)
	}
	cfg, prov, err := s.loadConnectionAndProvider(ctx, wsID, connID)
	if err != nil {
		return nil, err
	}
	actorExtID := s.lookupUserExternalID(ctx, wsID, userID, cfg.Provider)
	if actorExtID == "" {
		return nil, &TransitionValidationError{
			Message: "请先在「设置 → 账号」中绑定飞书项目账号后再推进工作流",
			Code:    "user_not_bound",
		}
	}
	if req.IdempotencyKey == "" {
		req.IdempotencyKey = uuidString(dbid.NewV7())
	}

	res, err := prov.PushTransition(ctx, cfg, actorExtID, req)
	if err != nil {
		return nil, err
	}

	if len(res.Nodes) > 0 {
		if err := s.replaceWorkflowNodes(ctx, issueID, res.Nodes); err != nil {
			return nil, err
		}
	} else if req.Action == "complete_node" && req.NodeKey != "" {
		now := time.Now().UTC()
		_, _ = s.pool.Exec(ctx, `UPDATE pm_workflow_node SET status = 'completed', available_actions = '[]'::jsonb, actual_finished_at = $3, updated_at = NOW() WHERE issue_id = $1::uuid AND node_key = $2`, issueID, req.NodeKey, now)
	}

	var statusRaw []byte
	_ = s.pool.QueryRow(ctx, `SELECT status_mapping FROM pm_project_sync WHERE connection_id = $1::uuid AND external_project_key = $2`, connID, req.ExternalProjectKey).Scan(&statusRaw)
	statusMap := map[string]string{}
	_ = json.Unmarshal(statusRaw, &statusMap)
	nextStatus := mapStatus(statusMap, res.RemoteStatus, res.Nodes)

	_, _ = s.pool.Exec(ctx, `UPDATE issue SET status = $2, updated_at = NOW() WHERE id = $1::uuid`, issueID, nextStatus)
	_, _ = s.pool.Exec(ctx, `UPDATE pm_issue_link SET remote_updated_at = $2, last_sync_origin = 'local', sync_status = 'synced', sync_error = '', updated_at = NOW() WHERE issue_id = $1::uuid`, issueID, res.RemoteUpdatedAt)

	return s.GetIssueDetail(ctx, wsID, issueID)
}

func hashDelta(d CanonicalWorkItemDelta) string {
	raw, _ := json.Marshal(d)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func mapStatus(statusMap map[string]string, remoteStatus string, nodes []CanonicalWorkflowNode) string {
	if mapped, ok := statusMap[remoteStatus]; ok && mapped != "" {
		return mapped
	}
	if len(nodes) > 0 {
		allDone := true
		anyInProgress := false
		for _, n := range nodes {
			if n.Status != "completed" {
				allDone = false
			}
			if n.Status == "in_progress" {
				anyInProgress = true
			}
		}
		if allDone {
			return "done"
		}
		if anyInProgress {
			return "in_progress"
		}
	}
	switch strings.ToLower(remoteStatus) {
	case "done", "closed", "completed", "resolved":
		return "done"
	case "in_progress", "doing", "processing":
		return "in_progress"
	case "in_review", "review", "testing":
		return "in_review"
	case "cancelled", "canceled":
		return "cancelled"
	default:
		return "todo"
	}
}

func normalizePriority(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "urgent", "p0":
		return "urgent"
	case "high", "p1":
		return "high"
	case "low", "p3":
		return "low"
	default:
		return "medium"
	}
}

func parseUUID(s string) (pgtype.UUID, error) {
	var u pgtype.UUID
	err := u.Scan(strings.TrimSpace(s))
	return u, err
}

func uuidString(u pgtype.UUID) string {
	if !u.Valid {
		return ""
	}
	b := u.Bytes
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
