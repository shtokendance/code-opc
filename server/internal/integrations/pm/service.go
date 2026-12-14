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
	"strconv"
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
	bus       *events.Bus
	memberMgr WorkspaceMemberManager

	mu                   sync.RWMutex
	providers            map[string]PMProvider
	typePropMu           sync.Mutex
	parentCacheMu        sync.Mutex
	unresolvableParents  map[string]time.Time
	checkedStorySubTasks map[string]time.Time
	roleLookupFn         func(ctx context.Context, wsID, userID string) (string, bool)
	anyAdminFn           func(ctx context.Context, userID string) bool
}

// SetWorkspaceMemberManager configures the workspace membership writer used by PM sync.
func (s *Service) SetWorkspaceMemberManager(m WorkspaceMemberManager) {
	s.memberMgr = m
}

// NewService creates a PM integration service.
func NewService(pool *pgxpool.Pool, queries *db.Queries, box *secretbox.Box, publicURL string) *Service {
	return &Service{
		pool:                 pool,
		queries:              queries,
		box:                  box,
		publicURL:            strings.TrimRight(strings.TrimSpace(publicURL), "/"),
		providers:            make(map[string]PMProvider),
		unresolvableParents:  make(map[string]time.Time),
		checkedStorySubTasks: make(map[string]time.Time),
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

// ListProviders returns all registered provider descriptors plus planned catalog entries.
func (s *Service) ListProviders() []ProviderDescriptor {
	s.mu.RLock()
	out := make([]ProviderDescriptor, 0, len(s.providers)+3)
	for _, p := range s.providers {
		out = append(out, p.Descriptor())
	}
	s.mu.RUnlock()
	for _, planned := range []ProviderDescriptor{
		{ID: "tapd", Name: "TAPD", Description: "把 TAPD 需求与缺陷导入并同步到工作区。", Category: "task_management", Status: "coming_soon"},
		{ID: "jira", Name: "Jira", Description: "把 Jira 任务与 Epic 导入并同步到工作区。", Category: "task_management", Status: "coming_soon"},
		{ID: "yunxiao", Name: "云效", Description: "把云效工作项导入并同步到工作区。", Category: "task_management", Status: "coming_soon"},
	} {
		if _, err := s.provider(planned.ID); err != nil {
			out = append(out, planned)
		}
	}
	return out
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

// SubscribeEvents hooks outbound sync (comments, agent runs, issues, projects, and status transitions) onto the existing Bus.
func (s *Service) SubscribeEvents(bus *events.Bus) {
	s.bus = bus
	if bus == nil || s.pool == nil {
		return
	}
	bus.Subscribe("comment:created", func(e events.Event) {
		go s.handleCommentCreatedOutbound(context.Background(), e)
	})
	bus.Subscribe("comment:updated", func(e events.Event) {
		go s.handleCommentUpdatedOutbound(context.Background(), e)
	})
	bus.Subscribe("comment:deleted", func(e events.Event) {
		go s.handleCommentDeletedOutbound(context.Background(), e)
	})
	bus.Subscribe("task:completed", func(e events.Event) {
		go s.handleTaskCompletedOutbound(context.Background(), e)
	})
	bus.Subscribe("task:failed", func(e events.Event) {
		go s.handleTaskFailedOutbound(context.Background(), e)
	})
	bus.Subscribe("issue:created", func(e events.Event) {
		go s.handleIssueCreatedOutbound(context.Background(), e)
	})
	bus.Subscribe("issue:updated", func(e events.Event) {
		go s.handleIssueUpdatedOutbound(context.Background(), e)
	})
	bus.Subscribe("issue:deleted", func(e events.Event) {
		go s.handleIssueDeletedOutbound(context.Background(), e)
	})
	bus.Subscribe("issue_labels:changed", func(e events.Event) {
		go s.handleIssueLabelsChangedOutbound(context.Background(), e)
	})
	bus.Subscribe("issue_properties:changed", func(e events.Event) {
		go s.handleIssuePropertiesChangedOutbound(context.Background(), e)
	})
	bus.Subscribe("project:created", func(e events.Event) {
		go s.handleProjectCreatedOutbound(context.Background(), e)
	})
	bus.Subscribe("project:updated", func(e events.Event) {
		go s.handleProjectUpdatedOutbound(context.Background(), e)
	})
	bus.Subscribe("project:deleted", func(e events.Event) {
		go s.handleProjectDeletedOutbound(context.Background(), e)
	})
}

// StartReconciler periodically syncs all enabled pm_project_sync mappings using each link's sync actor.
func (s *Service) StartReconciler(ctx context.Context, interval time.Duration) {
	if s.pool == nil {
		return
	}
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	go func() {
		if err := s.MigrateWorkItemTypeLabelsToProperty(ctx); err != nil {
			slog.Warn("pm: work item type property migration failed", "error", err)
		}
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
	rows, err := s.pool.Query(ctx, `SELECT id::text FROM pm_project_sync WHERE sync_enabled = TRUE`)
	if err != nil {
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()

	for _, id := range ids {
		if _, _, syncErr := s.SyncProject(ctx, id, "", false); syncErr != nil {
			slog.Warn("pm: scheduled sync skipped/failed", "sync_id", id, "error", syncErr)
		}
	}
}

func (s *Service) webhookURL(provider, connID string) string {
	if s.publicURL == "" {
		return fmt.Sprintf("/api/webhooks/pm/%s/%s", provider, connID)
	}
	return fmt.Sprintf("%s/api/webhooks/pm/%s/%s", s.publicURL, provider, connID)
}

func (s *Service) validateConnectionConfig(prov PMProvider, cfg *ConnectionConfig, isUpdate bool) error {
	for _, f := range prov.Descriptor().CredentialFields {
		var val string
		switch f.Key {
		case "name":
			val = strings.TrimSpace(cfg.Name)
		case "base_url":
			val = strings.TrimSpace(cfg.BaseURL)
			if val == "" {
				cfg.BaseURL = f.Default
				val = cfg.BaseURL
			}
		case "plugin_id":
			val = strings.TrimSpace(cfg.PluginID)
		case "plugin_secret":
			val = strings.TrimSpace(cfg.PluginSecret)
		case "app_id":
			val = strings.TrimSpace(cfg.AppID)
		case "app_secret":
			val = strings.TrimSpace(cfg.AppSecret)
		case "webhook_secret":
			val = strings.TrimSpace(cfg.WebhookSecret)
		default:
			if cfg.Extra != nil {
				val = strings.TrimSpace(cfg.Extra[f.Key])
			}
		}
		if f.Required && val == "" {
			if isUpdate && (f.Key == "plugin_secret" || f.Key == "app_secret") {
				continue
			}
			return fmt.Errorf("请填写%s", f.Label)
		}
	}
	if (strings.TrimSpace(cfg.AppID) == "") != (strings.TrimSpace(cfg.AppSecret) == "") {
		return fmt.Errorf("飞书开放平台 App ID 与 App Secret 需同时填写，或同时留空")
	}
	return nil
}

func hasDuplicateConnectionPluginID(existing []ConnectionConfig, provider, pluginID, excludeID string) (string, bool) {
	target := strings.TrimSpace(pluginID)
	if target == "" {
		return "", false
	}
	targetProvider := strings.TrimSpace(provider)
	for _, c := range existing {
		if excludeID != "" && c.ID == excludeID {
			continue
		}
		if targetProvider != "" && strings.TrimSpace(c.Provider) != "" && strings.TrimSpace(c.Provider) != targetProvider {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(c.PluginID), target) {
			return strings.TrimSpace(c.Name), true
		}
	}
	return "", false
}

func (s *Service) checkDuplicatePluginID(ctx context.Context, wsID, userID, provider, pluginID, excludeConnID string) error {
	target := strings.TrimSpace(pluginID)
	if target == "" || s.pool == nil {
		return nil
	}
	var rows pgx.Rows
	var err error
	if wsID != "" {
		rows, err = s.pool.Query(ctx, `
			SELECT c.id::text, c.provider, c.name, c.config_encrypted
			FROM pm_connection c
			WHERE c.provider = $1
			  AND (
				c.workspace_id IS NULL
				OR c.workspace_id = $2::uuid
				OR c.created_by = $3::uuid
				OR EXISTS(SELECT 1 FROM pm_project_sync ps WHERE ps.connection_id = c.id AND ps.target_workspace_id = $2::uuid)
			  )
		`, provider, wsID, userID)
	} else {
		rows, err = s.pool.Query(ctx, `
			SELECT c.id::text, c.provider, c.name, c.config_encrypted
			FROM pm_connection c
			WHERE c.provider = $1
			  AND (c.workspace_id IS NULL OR c.created_by = $2::uuid)
		`, provider, userID)
	}
	if err != nil {
		return err
	}
	defer rows.Close()

	var existing []ConnectionConfig
	for rows.Next() {
		var id, prov, name string
		var enc []byte
		if rows.Scan(&id, &prov, &name, &enc) != nil {
			continue
		}
		cfg, openErr := s.openConfig(enc)
		if openErr != nil {
			continue
		}
		cfg.ID = id
		cfg.Provider = prov
		if strings.TrimSpace(cfg.Name) == "" {
			cfg.Name = name
		}
		existing = append(existing, cfg)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if dupName, ok := hasDuplicateConnectionPluginID(existing, provider, target, excludeConnID); ok {
		if dupName != "" {
			return fmt.Errorf("Plugin ID「%s」已绑定（%s），请直接编辑已有连接，无需重复添加", target, dupName)
		}
		return fmt.Errorf("Plugin ID「%s」已绑定，请直接编辑已有连接，无需重复添加", target)
	}
	return nil
}

func (s *Service) CreateConnection(ctx context.Context, wsID, userID string, in ConnectionConfig) (*ConnectionView, error) {
	wsID, err := s.requireWorkspaceAdmin(ctx, wsID, userID)
	if err != nil {
		return nil, err
	}
	prov, err := s.provider(in.Provider)
	if err != nil {
		return nil, err
	}
	if err := s.validateConnectionConfig(prov, &in, false); err != nil {
		return nil, err
	}
	in.PluginID = strings.TrimSpace(in.PluginID)
	if err := s.checkDuplicatePluginID(ctx, wsID, userID, in.Provider, in.PluginID, ""); err != nil {
		return nil, err
	}
	if err := prov.TestConnection(ctx, in); err != nil {
		return nil, fmt.Errorf("插件凭证校验失败: %w", err)
	}

	id := dbid.NewV7()
	idStr := uuidString(id)
	in.ID = idStr

	sealed, err := s.sealConfig(in)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	_, err = s.pool.Exec(ctx, `
		INSERT INTO pm_connection (id, workspace_id, created_by, provider, name, config_encrypted, status, created_at, updated_at)
		VALUES ($1, $2::uuid, $3::uuid, $4, $5, $6, 'active', $7, $7)
	`, id, nullIfEmpty(wsID), userID, in.Provider, in.Name, sealed, now)
	if err != nil {
		return nil, err
	}
	return s.connectionView(idStr, in, "active", now, now), nil
}

func (s *Service) connectionView(id string, cfg ConnectionConfig, status string, createdAt, updatedAt time.Time) *ConnectionView {
	return &ConnectionView{
		ID:           id,
		Provider:     cfg.Provider,
		Name:         cfg.Name,
		BaseURL:      cfg.BaseURL,
		PluginID:     cfg.PluginID,
		HasSecret:    cfg.PluginSecret != "",
		AppID:        cfg.AppID,
		HasAppSecret: cfg.AppSecret != "",
		Status:       status,
		WebhookURL:   s.webhookURL(cfg.Provider, id),
		CreatedAt:    createdAt,
		UpdatedAt:    updatedAt,
	}
}

func (s *Service) UpdateConnection(ctx context.Context, wsID, userID, connID string, in ConnectionConfig) (*ConnectionView, error) {
	wsID, err := s.requireWorkspaceAdmin(ctx, wsID, userID)
	if err != nil {
		return nil, err
	}
	if !s.canManageConnection(ctx, wsID, userID, connID) {
		return nil, ErrForbidden
	}
	var provider, status string
	var enc []byte
	var createdAt time.Time
	err = s.pool.QueryRow(ctx, `
		SELECT provider, config_encrypted, status, created_at FROM pm_connection WHERE id = $1::uuid
	`, connID).Scan(&provider, &enc, &status, &createdAt)
	if err != nil {
		return nil, err
	}
	existing, err := s.openConfig(enc)
	if err != nil {
		return nil, err
	}
	prov, err := s.provider(provider)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Name) == "" {
		in.Name = existing.Name
	}
	if strings.TrimSpace(in.BaseURL) == "" {
		in.BaseURL = existing.BaseURL
	}
	if strings.TrimSpace(in.PluginID) == "" {
		in.PluginID = existing.PluginID
	}
	if strings.TrimSpace(in.PluginSecret) == "" {
		in.PluginSecret = existing.PluginSecret
	}
	if strings.TrimSpace(in.AppSecret) == "" && strings.TrimSpace(in.AppID) != "" {
		in.AppSecret = existing.AppSecret
	}
	in.Provider = provider
	in.ID = connID
	if err := s.validateConnectionConfig(prov, &in, true); err != nil {
		return nil, err
	}
	in.PluginID = strings.TrimSpace(in.PluginID)
	if err := s.checkDuplicatePluginID(ctx, wsID, userID, provider, in.PluginID, connID); err != nil {
		return nil, err
	}
	if err := prov.TestConnection(ctx, in); err != nil {
		return nil, fmt.Errorf("插件凭证校验失败: %w", err)
	}
	sealed, err := s.sealConfig(in)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	_, err = s.pool.Exec(ctx, `
		UPDATE pm_connection SET name = $2, config_encrypted = $3, updated_at = $4 WHERE id = $1::uuid
	`, connID, in.Name, sealed, now)
	if err != nil {
		return nil, err
	}
	return s.connectionView(connID, in, status, createdAt, now), nil
}

func (s *Service) ListConnections(ctx context.Context, wsID, userID string) ([]ConnectionView, error) {
	wsID, err := s.resolveMemberWorkspaceID(ctx, wsID, userID)
	if err != nil {
		return nil, err
	}
	var rows pgx.Rows
	if wsID != "" {
		if s.isWorkspaceAdmin(ctx, wsID, userID) {
			rows, err = s.pool.Query(ctx, `
				SELECT id::text, provider, name, config_encrypted, status, created_at, updated_at
				FROM pm_connection c
				WHERE c.workspace_id = $1::uuid
				   OR EXISTS(SELECT 1 FROM pm_project_sync ps WHERE ps.connection_id = c.id AND ps.target_workspace_id = $1::uuid)
				   OR c.created_by = $2::uuid
				ORDER BY created_at ASC
			`, wsID, userID)
		} else {
			rows, err = s.pool.Query(ctx, `
				SELECT id::text, provider, name, config_encrypted, status, created_at, updated_at
				FROM pm_connection c
				WHERE c.workspace_id = $1::uuid
				   OR EXISTS(SELECT 1 FROM pm_project_sync ps WHERE ps.connection_id = c.id AND ps.target_workspace_id = $1::uuid)
				ORDER BY created_at ASC
			`, wsID)
		}
	} else {
		rows, err = s.pool.Query(ctx, `
			SELECT id::text, provider, name, config_encrypted, status, created_at, updated_at
			FROM pm_connection c
			WHERE c.created_by = $1::uuid
			   OR EXISTS(
					SELECT 1 FROM pm_project_sync ps
					JOIN member m ON m.workspace_id = ps.target_workspace_id
					WHERE ps.connection_id = c.id AND m.user_id = $1::uuid
			   )
			   OR EXISTS(
					SELECT 1 FROM member m
					WHERE m.workspace_id = c.workspace_id AND m.user_id = $1::uuid
			   )
			ORDER BY created_at ASC
		`, userID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []ConnectionView{}
	for rows.Next() {
		var id, provider, name, status string
		var enc []byte
		var createdAt, updatedAt time.Time
		if err := rows.Scan(&id, &provider, &name, &enc, &status, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		cfg, _ := s.openConfig(enc)
		out = append(out, *s.connectionView(id, ConnectionConfig{
			Provider:     provider,
			Name:         name,
			BaseURL:      cfg.BaseURL,
			PluginID:     cfg.PluginID,
			PluginSecret: cfg.PluginSecret,
			AppID:        cfg.AppID,
			AppSecret:    cfg.AppSecret,
		}, status, createdAt, updatedAt))
	}
	return out, rows.Err()
}

func (s *Service) DeleteConnection(ctx context.Context, wsID, userID, connID string) error {
	wsID, err := s.requireWorkspaceAdmin(ctx, wsID, userID)
	if err != nil {
		return err
	}
	if !s.canDeleteConnection(ctx, wsID, userID, connID) {
		return ErrForbidden
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `DELETE FROM pm_project_sync WHERE connection_id = $1::uuid`, connID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM pm_connection WHERE id = $1::uuid`, connID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) loadConnectionAndProvider(ctx context.Context, userID, connID string) (ConnectionConfig, PMProvider, error) {
	var provider, name string
	var enc []byte
	var row pgx.Row
	if userID != "" {
		row = s.pool.QueryRow(ctx, `SELECT provider, name, config_encrypted FROM pm_connection WHERE id = $1::uuid AND created_by = $2::uuid`, connID, userID)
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
	if strings.TrimSpace(cfg.PluginID) == "" || strings.TrimSpace(cfg.PluginSecret) == "" {
		return ConnectionConfig{}, nil, fmt.Errorf("请先绑定飞书项目实例凭证")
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

func (s *Service) requireActorUserKey(ctx context.Context, userID, providerID string) (string, error) {
	uk := strings.TrimSpace(s.lookupUserExternalID(ctx, userID, providerID))
	if uk == "" {
		return "", fmt.Errorf("请先绑定你的飞书项目账号")
	}
	return uk, nil
}

func (s *Service) TestConnection(ctx context.Context, wsID, userID, connID string) error {
	wsID, err := s.requireWorkspaceAdmin(ctx, wsID, userID)
	if err != nil {
		return err
	}
	if !s.canManageConnection(ctx, wsID, userID, connID) {
		return ErrForbidden
	}
	cfg, prov, err := s.loadConnectionAndProvider(ctx, "", connID)
	if err != nil {
		return err
	}
	if uk := strings.TrimSpace(s.lookupUserExternalID(ctx, userID, cfg.Provider)); uk != "" {
		if cfg.Extra == nil {
			cfg.Extra = map[string]string{}
		}
		cfg.Extra["default_user_key"] = uk
	}
	return prov.TestConnection(ctx, cfg)
}

func (s *Service) ListSpaces(ctx context.Context, wsID, userID, connID string) ([]RemoteProject, error) {
	wsID, err := s.resolveMemberWorkspaceID(ctx, wsID, userID)
	if err != nil {
		return nil, err
	}
	cfg, prov, err := s.loadConnectionAndProviderForMember(ctx, wsID, userID, connID)
	if err != nil {
		return nil, err
	}
	uk, err := s.requireActorUserKey(ctx, userID, cfg.Provider)
	if err != nil {
		return nil, err
	}
	return prov.ListSpaces(ctx, cfg, uk)
}

func (s *Service) GetSpaceSchema(ctx context.Context, wsID, userID, connID, projectKey string, types []string) (*SpaceSchema, error) {
	wsID, err := s.requireWorkspaceAdmin(ctx, wsID, userID)
	if err != nil {
		return nil, err
	}
	cfg, prov, err := s.loadConnectionAndProviderForMember(ctx, wsID, userID, connID)
	if err != nil {
		return nil, err
	}
	uk, err := s.requireActorUserKey(ctx, userID, cfg.Provider)
	if err != nil {
		return nil, err
	}
	return prov.GetSpaceSchema(ctx, cfg, uk, projectKey, types)
}

func (s *Service) PreviewCount(ctx context.Context, wsID, userID, connID, projectKey string, filter WorkItemFilter) (int64, map[string]int64, error) {
	wsID, err := s.requireWorkspaceAdmin(ctx, wsID, userID)
	if err != nil {
		return 0, nil, err
	}
	cfg, prov, err := s.loadConnectionAndProviderForMember(ctx, wsID, userID, connID)
	if err != nil {
		return 0, nil, err
	}
	uk, err := s.requireActorUserKey(ctx, userID, cfg.Provider)
	if err != nil {
		return 0, nil, err
	}
	return prov.CountWorkItems(ctx, cfg, uk, projectKey, filter)
}

func (s *Service) GetSpaceMembers(ctx context.Context, wsID, userID, connID, projectKey string) ([]SpaceMemberMatch, map[string][]RoleDefinition, []LocalUserOption, error) {
	wsID, err := s.requireWorkspaceAdmin(ctx, wsID, userID)
	if err != nil {
		return nil, nil, nil, err
	}
	cfg, prov, err := s.loadConnectionAndProviderForMember(ctx, wsID, userID, connID)
	if err != nil {
		return nil, nil, nil, err
	}
	uk, err := s.requireActorUserKey(ctx, userID, cfg.Provider)
	if err != nil {
		return nil, nil, nil, err
	}
	members, err := prov.ListSpaceMembers(ctx, cfg, uk, projectKey)
	if err != nil {
		return nil, nil, nil, err
	}

	boundRows, err := s.pool.Query(ctx, `
		SELECT b.external_user_id, b.user_id::text, COALESCE(NULLIF(u.name, ''), u.email, '')
		FROM pm_user_binding b
		JOIN "user" u ON u.id = b.user_id
		WHERE b.provider = $1
		  AND b.workspace_id IS NULL
		  AND u.deleted_at IS NULL
	`, cfg.Provider)
	if err != nil {
		return nil, nil, nil, err
	}
	boundMap := map[string][2]string{}
	for boundRows.Next() {
		var extID, uid, uname string
		if boundRows.Scan(&extID, &uid, &uname) == nil {
			boundMap[extID] = [2]string{uid, uname}
		}
	}
	if rowErr := boundRows.Err(); rowErr != nil {
		boundRows.Close()
		return nil, nil, nil, rowErr
	}
	boundRows.Close()

	userRows, err := s.pool.Query(ctx, `
		SELECT u.id::text, COALESCE(u.name, ''), COALESCE(u.email, '')
		FROM "user" u
		WHERE u.deleted_at IS NULL
		ORDER BY u.created_at ASC
	`)
	if err != nil {
		return nil, nil, nil, err
	}
	emailMap := map[string][2]string{}
	localUsers := make([]LocalUserOption, 0)
	for userRows.Next() {
		var uid, uname, email string
		if userRows.Scan(&uid, &uname, &email) == nil {
			localUsers = append(localUsers, LocalUserOption{
				ID:    uid,
				Name:  uname,
				Email: email,
			})
			if lowerEmail := strings.ToLower(strings.TrimSpace(email)); lowerEmail != "" {
				if _, exists := emailMap[lowerEmail]; !exists {
					displayName := uname
					if displayName == "" {
						displayName = email
					}
					emailMap[lowerEmail] = [2]string{uid, displayName}
				}
			}
		}
	}
	if rowErr := userRows.Err(); rowErr != nil {
		userRows.Close()
		return nil, nil, nil, rowErr
	}
	userRows.Close()

	out := make([]SpaceMemberMatch, 0, len(members))
	for _, m := range members {
		item := SpaceMemberMatch{ExternalUser: m, MatchSource: "unmatched"}
		if hit, ok := boundMap[m.ExternalUserID]; ok {
			item.LocalUserID = hit[0]
			item.LocalUserName = hit[1]
			item.MatchSource = "bound"
		} else if m.Email != "" {
			if hit, ok := emailMap[strings.ToLower(strings.TrimSpace(m.Email))]; ok {
				item.LocalUserID = hit[0]
				item.LocalUserName = hit[1]
				item.MatchSource = "email"
			}
		}
		out = append(out, item)
	}

	return out, map[string][]RoleDefinition{}, localUsers, nil
}

func (s *Service) GetOverview(ctx context.Context, wsID, userID, providerID string) (*OverviewView, error) {
	wsID, err := s.resolveMemberWorkspaceID(ctx, wsID, userID)
	if err != nil {
		return nil, err
	}
	prov, err := s.provider(providerID)
	if err != nil {
		return nil, err
	}
	view := &OverviewView{
		Provider:        providerID,
		OAuthConfigured: s.isUserOAuthConfigured(ctx, wsID, userID, providerID),
		RemoteProjects:  []RemoteProject{},
	}

	connID := s.firstConnectionIDForWorkspace(ctx, wsID, userID, providerID)
	view.DefaultConnectionID = connID
	view.HasConnection = connID != ""

	if binding, err := s.GetUserBinding(ctx, userID, providerID); err == nil && binding != nil {
		view.UserBound = true
		view.UserKey = binding.ExternalUserID
	}

	if view.HasConnection && view.UserBound && strings.TrimSpace(view.UserKey) != "" {
		cfg, _, loadErr := s.loadConnectionAndProviderForMember(ctx, wsID, userID, connID)
		if loadErr != nil {
			view.SchemaError = loadErr.Error()
		} else if spaces, pullErr := prov.ListSpaces(ctx, cfg, strings.TrimSpace(view.UserKey)); pullErr != nil {
			view.SchemaError = pullErr.Error()
		} else {
			view.RemoteProjects = spaces
		}
	}
	return view, nil
}

type CreateProjectSyncInput struct {
	ConnectionID        string                       `json:"connection_id"`
	Provider            string                       `json:"provider"`
	TargetWorkspaceID   string                       `json:"target_workspace_id"`
	NewWorkspaceName    string                       `json:"new_workspace_name,omitempty"`
	ExternalProjectKey  string                       `json:"external_project_key"`
	ExternalProjectName string                       `json:"external_project_name,omitempty"`
	SyncDirection       string                       `json:"sync_direction"`
	WorkItemTypes       []string                     `json:"work_item_types"`
	WorkflowModeByType  map[string]string            `json:"workflow_mode_by_type"`
	StatusMapping       map[string]TypeStatusMapping `json:"status_mapping"`
	OwnerRoleMapping    map[string]OwnerRoleRule     `json:"owner_role_mapping"`
	MemberMapping       MemberMappingConfig          `json:"member_mapping"`
	ScopeFilter         ScopeFilterConfig            `json:"scope_filter"`
	SyncOptions         SyncOptionsConfig            `json:"sync_options"`
	FieldMapping        map[string]string            `json:"field_mapping"`
	SyncActorUserID     string                       `json:"sync_actor_user_id,omitempty"`
	ImportHistory       bool                         `json:"import_history"`
	AlsoCreateSync      bool                         `json:"also_create_sync"`
}

func (s *Service) normalizeSyncInput(ctx context.Context, wsID, userID, excludeSyncID string, in *CreateProjectSyncInput) error {
	providerID := in.Provider
	if providerID == "" {
		providerID = "feishu_project"
		in.Provider = providerID
	}
	if _, err := s.provider(providerID); err != nil {
		return err
	}
	if _, err := s.requireActorUserKey(ctx, userID, providerID); err != nil {
		return fmt.Errorf("请先绑定你的外部账号后再添加同步")
	}
	if strings.TrimSpace(in.ExternalProjectKey) == "" {
		return fmt.Errorf("请选择要同步的飞书空间")
	}
	if in.ConnectionID == "" {
		in.ConnectionID = s.firstConnectionIDForWorkspace(ctx, wsID, userID, providerID)
	}
	if in.ConnectionID == "" {
		return fmt.Errorf("请先绑定外部应用实例")
	}
	if !s.canViewConnection(ctx, wsID, userID, in.ConnectionID) {
		return ErrForbidden
	}
	var dupLink bool
	if wsID != "" {
		if excludeSyncID != "" {
			_ = s.pool.QueryRow(ctx, `
				SELECT EXISTS(
					SELECT 1 FROM pm_project_sync
					WHERE connection_id = $1::uuid AND external_project_key = $2
					  AND (target_workspace_id = $3::uuid OR created_by = $4::uuid)
					  AND id <> $5::uuid
				)
			`, in.ConnectionID, in.ExternalProjectKey, wsID, userID, excludeSyncID).Scan(&dupLink)
		} else {
			_ = s.pool.QueryRow(ctx, `
				SELECT EXISTS(
					SELECT 1 FROM pm_project_sync
					WHERE connection_id = $1::uuid AND external_project_key = $2
					  AND (target_workspace_id = $3::uuid OR created_by = $4::uuid)
				)
			`, in.ConnectionID, in.ExternalProjectKey, wsID, userID).Scan(&dupLink)
		}
	} else {
		if excludeSyncID != "" {
			_ = s.pool.QueryRow(ctx, `
				SELECT EXISTS(SELECT 1 FROM pm_project_sync WHERE connection_id = $1::uuid AND external_project_key = $2 AND created_by = $3::uuid AND id <> $4::uuid)
			`, in.ConnectionID, in.ExternalProjectKey, userID, excludeSyncID).Scan(&dupLink)
		} else {
			_ = s.pool.QueryRow(ctx, `
				SELECT EXISTS(SELECT 1 FROM pm_project_sync WHERE connection_id = $1::uuid AND external_project_key = $2 AND created_by = $3::uuid)
			`, in.ConnectionID, in.ExternalProjectKey, userID).Scan(&dupLink)
		}
	}
	if dupLink {
		return fmt.Errorf("该飞书空间已配置同步链路，请在已有链路上「补导历史」或「配置」")
	}
	if len(in.WorkItemTypes) == 0 {
		in.WorkItemTypes = []string{"story", "issue"}
	}
	if in.SyncDirection != "bidirectional" {
		in.SyncDirection = "inbound_only"
	}
	if in.SyncActorUserID == "" {
		in.SyncActorUserID = userID
	} else if _, err := s.requireActorUserKey(ctx, in.SyncActorUserID, providerID); err != nil {
		return fmt.Errorf("后台同步执行人尚未绑定外部账号")
	}
	if in.WorkflowModeByType == nil {
		in.WorkflowModeByType = map[string]string{}
	}
	if in.StatusMapping == nil {
		in.StatusMapping = map[string]TypeStatusMapping{}
	}
	if in.OwnerRoleMapping == nil {
		in.OwnerRoleMapping = map[string]OwnerRoleRule{}
	}
	if in.MemberMapping.Overrides == nil {
		in.MemberMapping.Overrides = map[string]string{}
	}
	if in.MemberMapping.UnmatchedPolicy == "" {
		in.MemberMapping.UnmatchedPolicy = "unassigned"
	}
	if in.SyncOptions.WorkflowFetchMode == "" {
		in.SyncOptions.WorkflowFetchMode = "lazy"
	}
	if in.SyncOptions.ConflictPolicy == "" {
		in.SyncOptions.ConflictPolicy = "feishu_wins"
	}
	if in.FieldMapping == nil {
		in.FieldMapping = map[string]string{}
	}
	return nil
}

func populateDefaultOutboundMappings(statusMapping map[string]TypeStatusMapping) bool {
	changed := false
	for typeKey, tm := range statusMapping {
		if len(tm.Inbound) == 0 {
			continue
		}
		derived := deriveOutboundMapFromInbound(tm.Inbound)
		if len(derived) == 0 {
			continue
		}
		if tm.Outbound == nil {
			tm.Outbound = map[string]string{}
		}
		typeChanged := false
		for localKey, remoteKey := range derived {
			if _, exists := tm.Outbound[localKey]; !exists {
				tm.Outbound[localKey] = remoteKey
				typeChanged = true
			}
		}
		if typeChanged {
			statusMapping[typeKey] = tm
			changed = true
		}
	}
	return changed
}

func (s *Service) CreateProjectSync(ctx context.Context, wsID, userID string, in CreateProjectSyncInput) (*ProjectSyncView, error) {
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
	if updatedFM, _, wtErr := s.syncWorkItemTypePropertyFromSchema(
		ctx, "", targetWSID, in.ConnectionID, in.SyncActorUserID, in.Provider, in.ExternalProjectKey, in.WorkItemTypes, in.FieldMapping,
	); wtErr != nil {
		slog.Warn("pm: sync work item type property failed", "workspace_id", targetWSID, "error", wtErr)
	} else if updatedFM != nil {
		in.FieldMapping = updatedFM
	}
	if err := s.ensureWorkspaceStatuses(ctx, targetWSID, in.ConnectionID, userID, &in); err != nil {
		return nil, err
	}
	if hasMissingStatusMapping(in.WorkItemTypes, in.StatusMapping) {
		if updatedMap, _, stErr := s.syncProjectStatuses(ctx, "", targetWSID, in.ConnectionID, in.SyncActorUserID, in.Provider, in.ExternalProjectKey, in.SyncDirection, in.WorkItemTypes, in.StatusMapping); stErr != nil {
			slog.Warn("pm: sync statuses during create failed", "workspace_id", targetWSID, "error", stErr)
		} else {
			in.StatusMapping = updatedMap
		}
	}
	if in.SyncDirection == "bidirectional" {
		populateDefaultOutboundMappings(in.StatusMapping)
	}

	id := dbid.NewV7()
	idStr := uuidString(id)
	now := time.Now().UTC()
	_, err = s.pool.Exec(ctx, `
		INSERT INTO pm_project_sync (
			id, connection_id, workspace_id, target_workspace_id, created_by, project_id,
			external_project_key, external_project_name, sync_direction, work_item_types,
			workflow_mode_by_type, status_mapping, owner_role_mapping, member_mapping,
			scope_filter, sync_options, field_mapping, sync_actor_user_id,
			sync_cursor, last_synced_at, created_at, updated_at
		) VALUES ($1, $2::uuid, $3::uuid, $3::uuid, $4::uuid, NULL, $5, $6, $7, $8::jsonb, $9::jsonb, $10::jsonb, $11::jsonb, $12::jsonb, $13::jsonb, $14::jsonb, $15::jsonb, $16::uuid, '1', $17, $17, $17)
	`, id, in.ConnectionID, targetWSID, userID, in.ExternalProjectKey, in.ExternalProjectName,
		in.SyncDirection, marshalJSONString(in.WorkItemTypes, "[]"), marshalJSONString(in.WorkflowModeByType, "{}"),
		marshalJSONString(in.StatusMapping, "{}"), marshalJSONString(in.OwnerRoleMapping, "{}"),
		marshalJSONString(in.MemberMapping, "{}"), marshalJSONString(in.ScopeFilter, "{}"),
		marshalJSONString(in.SyncOptions, "{}"), marshalJSONString(in.FieldMapping, "{}"),
		in.SyncActorUserID, now)
	if err != nil {
		return nil, err
	}

	if in.SyncOptions.ShouldSyncMembers() {
		if _, memErr := s.syncWorkspaceMembers(
			ctx, idStr, targetWSID, in.ConnectionID, in.SyncActorUserID, in.Provider, in.ExternalProjectKey,
			in.MemberMapping, in.SyncOptions, userID, in.SyncActorUserID,
		); memErr != nil {
			slog.Warn("pm: sync workspace members during create failed", "sync_id", idStr, "workspace_id", targetWSID, "error", memErr)
		}
	}

	if in.ImportHistory {
		if _, err := s.createImportJob(ctx, targetWSID, in.ConnectionID, idStr, "", "sync_initial", userID, in.ExternalProjectKey, in.ScopeFilter, in.WorkItemTypes); err != nil {
			slog.Warn("pm: create initial import job failed", "sync_id", idStr, "error", err)
		}
	}
	return s.getProjectSyncByID(ctx, idStr)
}

func (s *Service) UpdateProjectSync(ctx context.Context, wsID, userID, syncID string, in CreateProjectSyncInput) (*ProjectSyncView, error) {
	wsID, err := s.requireWorkspaceAdmin(ctx, wsID, userID)
	if err != nil {
		return nil, err
	}
	var connID, targetWSID, extProjectKey, createdBy string
	var prevStatusRaw, prevFieldRaw []byte
	if err := s.pool.QueryRow(ctx, `
		SELECT connection_id::text, COALESCE(target_workspace_id::text, ''), external_project_key, COALESCE(created_by::text, ''), COALESCE(status_mapping, '{}'::jsonb), COALESCE(field_mapping, '{}'::jsonb)
		FROM pm_project_sync WHERE id = $1::uuid
	`, syncID).Scan(&connID, &targetWSID, &extProjectKey, &createdBy, &prevStatusRaw, &prevFieldRaw); err != nil {
		return nil, err
	}
	if !s.isWorkspaceAdmin(ctx, targetWSID, userID) && createdBy != userID {
		return nil, ErrForbidden
	}
	if in.ConnectionID == "" {
		in.ConnectionID = connID
	}
	if in.ExternalProjectKey == "" {
		in.ExternalProjectKey = extProjectKey
	}
	if err := s.normalizeSyncInput(ctx, wsID, userID, syncID, &in); err != nil {
		return nil, err
	}
	prevFieldMap := map[string]string{}
	_ = json.Unmarshal(prevFieldRaw, &prevFieldMap)
	in.FieldMapping = mergePreservedFieldMapping(prevFieldMap, in.FieldMapping)
	if updatedFM, _, wtErr := s.syncWorkItemTypePropertyFromSchema(
		ctx, "", targetWSID, connID, in.SyncActorUserID, in.Provider, extProjectKey, in.WorkItemTypes, in.FieldMapping,
	); wtErr != nil {
		slog.Warn("pm: sync work item type property during update failed", "sync_id", syncID, "error", wtErr)
	} else if updatedFM != nil {
		in.FieldMapping = updatedFM
	}
	if err := s.ensureWorkspaceStatuses(ctx, targetWSID, connID, userID, &in); err != nil {
		return nil, err
	}
	if hasMissingStatusMapping(in.WorkItemTypes, in.StatusMapping) {
		if updatedMap, _, stErr := s.syncProjectStatuses(ctx, "", targetWSID, connID, in.SyncActorUserID, in.Provider, extProjectKey, in.SyncDirection, in.WorkItemTypes, in.StatusMapping); stErr != nil {
			slog.Warn("pm: sync statuses during update failed", "sync_id", syncID, "error", stErr)
		} else {
			in.StatusMapping = updatedMap
		}
	}
	if in.SyncDirection == "bidirectional" {
		populateDefaultOutboundMappings(in.StatusMapping)
	}
	newStatusJSON := marshalJSONString(in.StatusMapping, "{}")
	_, err = s.pool.Exec(ctx, `
		UPDATE pm_project_sync SET
			sync_direction = $2,
			work_item_types = $3::jsonb,
			workflow_mode_by_type = $4::jsonb,
			status_mapping = $5::jsonb,
			owner_role_mapping = $6::jsonb,
			member_mapping = $7::jsonb,
			scope_filter = $8::jsonb,
			sync_options = $9::jsonb,
			field_mapping = $10::jsonb,
			sync_actor_user_id = $11::uuid,
			last_sync_error = '',
			updated_at = NOW()
		WHERE id = $1::uuid
	`, syncID, in.SyncDirection, marshalJSONString(in.WorkItemTypes, "[]"),
		marshalJSONString(in.WorkflowModeByType, "{}"),
		newStatusJSON, marshalJSONString(in.OwnerRoleMapping, "{}"),
		marshalJSONString(in.MemberMapping, "{}"), marshalJSONString(in.ScopeFilter, "{}"),
		marshalJSONString(in.SyncOptions, "{}"), marshalJSONString(in.FieldMapping, "{}"), in.SyncActorUserID)
	if err != nil {
		return nil, err
	}
	prevStatusMap := map[string]TypeStatusMapping{}
	_ = json.Unmarshal(prevStatusRaw, &prevStatusMap)
	if len(in.StatusMapping) > 0 && marshalJSONString(prevStatusMap, "{}") != newStatusJSON {
		go s.refreshLinkedStatuses(context.Background(), targetWSID, connID, extProjectKey, in.SyncActorUserID, in.Provider, cloneStatusMapping(in.StatusMapping))
	}
	if in.SyncOptions.ShouldSyncMembers() {
		if _, memErr := s.syncWorkspaceMembers(
			ctx, syncID, targetWSID, connID, in.SyncActorUserID, in.Provider, extProjectKey,
			in.MemberMapping, in.SyncOptions, userID, createdBy, in.SyncActorUserID,
		); memErr != nil {
			slog.Warn("pm: sync workspace members during update failed", "sync_id", syncID, "workspace_id", targetWSID, "error", memErr)
		}
	}
	if in.ImportHistory {
		var connID, wsID, extKey string
		if err := s.pool.QueryRow(ctx, `SELECT connection_id::text, target_workspace_id::text, external_project_key FROM pm_project_sync WHERE id = $1::uuid`, syncID).Scan(&connID, &wsID, &extKey); err == nil {
			_, _ = s.createImportJob(ctx, wsID, connID, syncID, "", "sync_backfill", userID, extKey, in.ScopeFilter, in.WorkItemTypes)
		}
	}
	return s.getProjectSyncByID(ctx, syncID)
}

func (s *Service) getProjectSyncByID(ctx context.Context, syncID string) (*ProjectSyncView, error) {
	items, err := s.listProjectSyncsWhere(ctx, `WHERE ps.id = $1::uuid`, syncID)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, pgx.ErrNoRows
	}
	return &items[0], nil
}

func (s *Service) ListProjectSyncs(ctx context.Context, wsID, userID string) ([]ProjectSyncView, error) {
	wsID, err := s.resolveMemberWorkspaceID(ctx, wsID, userID)
	if err != nil {
		return nil, err
	}
	if wsID != "" {
		if s.isWorkspaceAdmin(ctx, wsID, userID) {
			return s.listProjectSyncsWhere(ctx, `WHERE ps.target_workspace_id = $1::uuid OR ps.created_by = $2::uuid`, wsID, userID)
		}
		return s.listProjectSyncsWhere(ctx, `WHERE ps.target_workspace_id = $1::uuid`, wsID)
	}
	return s.listProjectSyncsWhere(ctx, `
		WHERE ps.created_by = $1::uuid
		   OR EXISTS(SELECT 1 FROM member m WHERE m.workspace_id = ps.target_workspace_id AND m.user_id = $1::uuid)
	`, userID)
}

func (s *Service) listProjectSyncsWhere(ctx context.Context, where string, args ...any) ([]ProjectSyncView, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT ps.id::text, ps.connection_id::text, COALESCE(c.name, ''), COALESCE(c.provider, ''),
		       ps.target_workspace_id::text, COALESCE(w.name, ''), COALESCE(w.slug, ''),
		       ps.external_project_key, ps.external_project_name,
		       ps.sync_direction, ps.work_item_types, ps.workflow_mode_by_type, ps.status_mapping,
		       ps.owner_role_mapping, ps.member_mapping, ps.scope_filter, ps.sync_options, ps.field_mapping,
		       COALESCE(ps.sync_actor_user_id::text, ''), COALESCE(u.name, ''),
		       ps.sync_cursor, ps.last_synced_at, ps.last_sync_error, ps.sync_enabled,
		       COALESCE((SELECT COUNT(*) FROM pm_issue_link l WHERE l.workspace_id = ps.target_workspace_id AND l.connection_id = ps.connection_id AND l.external_project_key = ps.external_project_key), 0)
		         + COALESCE((SELECT COUNT(*) FROM pm_story_link sl WHERE sl.workspace_id = ps.target_workspace_id AND sl.connection_id = ps.connection_id AND sl.external_project_key = ps.external_project_key), 0),
		       COALESCE((SELECT COUNT(*) FROM pm_issue_link l WHERE l.workspace_id = ps.target_workspace_id AND l.connection_id = ps.connection_id AND l.external_project_key = ps.external_project_key AND l.sync_status = 'failed'), 0)
		         + COALESCE((SELECT COUNT(*) FROM pm_story_link sl WHERE sl.workspace_id = ps.target_workspace_id AND sl.connection_id = ps.connection_id AND sl.external_project_key = ps.external_project_key AND sl.sync_status = 'failed'), 0)
		FROM pm_project_sync ps
		LEFT JOIN pm_connection c ON c.id = ps.connection_id
		LEFT JOIN workspace w ON w.id = ps.target_workspace_id
		LEFT JOIN "user" u ON u.id = ps.sync_actor_user_id
		`+where+`
		ORDER BY ps.created_at DESC
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []ProjectSyncView{}
	for rows.Next() {
		var v ProjectSyncView
		var typesRaw, wfRaw, stRaw, ownerRaw, memRaw, scopeRaw, optRaw, fdRaw []byte
		if err := rows.Scan(&v.ID, &v.ConnectionID, &v.ConnectionName, &v.Provider,
			&v.TargetWorkspaceID, &v.TargetWorkspaceName, &v.TargetWorkspaceSlug,
			&v.ExternalProjectKey, &v.ExternalProjectName, &v.SyncDirection, &typesRaw, &wfRaw, &stRaw,
			&ownerRaw, &memRaw, &scopeRaw, &optRaw, &fdRaw,
			&v.SyncActorUserID, &v.SyncActorName,
			&v.SyncCursor, &v.LastSyncedAt, &v.LastSyncError, &v.SyncEnabled,
			&v.SyncedIssuesCount, &v.FailedIssuesCount); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(typesRaw, &v.WorkItemTypes)
		_ = json.Unmarshal(wfRaw, &v.WorkflowModeByType)
		_ = json.Unmarshal(stRaw, &v.StatusMapping)
		_ = json.Unmarshal(ownerRaw, &v.OwnerRoleMapping)
		_ = json.Unmarshal(memRaw, &v.MemberMapping)
		_ = json.Unmarshal(scopeRaw, &v.ScopeFilter)
		_ = json.Unmarshal(optRaw, &v.SyncOptions)
		_ = json.Unmarshal(fdRaw, &v.FieldMapping)
		if v.WorkItemTypes == nil {
			v.WorkItemTypes = []string{}
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Service) DeleteProjectSync(ctx context.Context, wsID, userID, syncID string) error {
	if _, err := s.requireWorkspaceAdmin(ctx, wsID, userID); err != nil {
		return err
	}
	var targetWSID, createdBy string
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(target_workspace_id::text, ''), COALESCE(created_by::text, '')
		FROM pm_project_sync WHERE id = $1::uuid
	`, syncID).Scan(&targetWSID, &createdBy)
	if err != nil {
		return err
	}
	if !s.isWorkspaceAdmin(ctx, targetWSID, userID) && createdBy != userID {
		return ErrForbidden
	}
	_, err = s.pool.Exec(ctx, `DELETE FROM pm_project_sync WHERE id = $1::uuid`, syncID)
	return err
}

// SyncProject pulls incremental work items inline, or queues an async job for full / first-time syncs.
func (s *Service) SyncProject(ctx context.Context, syncID, actorUserID string, full bool) (int, string, error) {
	var connID, wsID, extProjectKey, cursor, actorID, createdBy, providerID, syncDir string
	var typesRaw, stRaw, ownerRaw, memRaw, scopeRaw, syncOptsRaw, fdRaw []byte
	var lastSyncedAt *time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT ps.connection_id::text, ps.target_workspace_id::text, ps.external_project_key,
		       ps.work_item_types, ps.status_mapping, ps.owner_role_mapping, ps.member_mapping, ps.scope_filter,
		       COALESCE(ps.sync_options, '{}'::jsonb), COALESCE(ps.field_mapping, '{}'::jsonb), ps.sync_cursor, ps.last_synced_at,
		       COALESCE(ps.sync_actor_user_id::text, ''), COALESCE(ps.created_by::text, ''), COALESCE(c.provider, ''), ps.sync_direction
		FROM pm_project_sync ps
		JOIN pm_connection c ON c.id = ps.connection_id
		WHERE ps.id = $1::uuid AND ps.sync_enabled = TRUE
	`, syncID).Scan(&connID, &wsID, &extProjectKey, &typesRaw, &stRaw, &ownerRaw, &memRaw, &scopeRaw, &syncOptsRaw, &fdRaw, &cursor, &lastSyncedAt, &actorID, &createdBy, &providerID, &syncDir)
	if err != nil {
		return 0, "", err
	}
	syncActorID := actorID
	isManual := actorUserID != ""
	if isManual {
		if !s.isWorkspaceAdmin(ctx, wsID, actorUserID) {
			return 0, "", ErrForbidden
		}
		actorID = actorUserID
	}
	if actorID == "" {
		return 0, "", fmt.Errorf("未指定后台同步执行人")
	}
	if _, err := s.requireActorUserKey(ctx, actorID, providerID); err != nil {
		_, _ = s.pool.Exec(ctx, `UPDATE pm_project_sync SET last_sync_error = $2, updated_at = NOW() WHERE id = $1::uuid`, syncID, err.Error())
		return 0, "", err
	}
	if _, _, err := s.loadConnectionAndProvider(ctx, "", connID); err != nil {
		return 0, "", err
	}

	var types []string
	var scope ScopeFilterConfig
	var statusMap map[string]TypeStatusMapping
	var fieldMap map[string]string
	_ = json.Unmarshal(typesRaw, &types)
	_ = json.Unmarshal(scopeRaw, &scope)
	_ = json.Unmarshal(stRaw, &statusMap)
	_ = json.Unmarshal(fdRaw, &fieldMap)
	hadEmptyMapping := len(statusMap) == 0

	if full || isManual || hasMissingWorkItemTypeMapping(types, fieldMap) {
		if _, _, wtErr := s.syncWorkItemTypePropertyFromSchema(ctx, syncID, wsID, connID, actorID, providerID, extProjectKey, types, fieldMap); wtErr != nil {
			slog.Warn("pm: sync work item type property failed", "sync_id", syncID, "error", wtErr)
		}
	}

	if full || isManual || hasMissingStatusMapping(types, statusMap) {
		updatedMap, statusChanged, stErr := s.syncProjectStatuses(ctx, syncID, wsID, connID, actorID, providerID, extProjectKey, syncDir, types, statusMap)
		if stErr != nil {
			slog.Warn("pm: sync project statuses failed", "sync_id", syncID, "error", stErr)
		} else {
			statusMap = updatedMap
			if !isManual && hadEmptyMapping && statusChanged {
				go s.refreshLinkedStatuses(context.Background(), wsID, connID, extProjectKey, actorID, providerID, cloneStatusMapping(statusMap))
			}
		}
	}

	// Full sync or a first-time manual sync with no linked rows can be huge (tens of thousands of items):
	// run it in the background import worker instead of blocking the HTTP request past proxy timeouts.
	if isManual {
		var hasLinks bool
		_ = s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pm_issue_link WHERE connection_id = $1::uuid AND external_project_key = $2) OR EXISTS(SELECT 1 FROM pm_story_link WHERE connection_id = $1::uuid AND external_project_key = $2)`, connID, extProjectKey).Scan(&hasLinks)
		if full || !hasLinks {
			var running bool
			_ = s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pm_import_job WHERE project_sync_id = $1::uuid AND status IN ('pending', 'running'))`, syncID).Scan(&running)
			if running {
				return 0, "", fmt.Errorf("已有同步/导入任务正在进行中，请稍候")
			}
			jobID, err := s.createImportJob(ctx, wsID, connID, syncID, "", "sync_full", actorID, extProjectKey, scope, types)
			return 0, jobID, err
		}
	}

	var ownerMap map[string]OwnerRoleRule
	var memberMap MemberMappingConfig
	var syncOpts SyncOptionsConfig
	_ = json.Unmarshal(ownerRaw, &ownerMap)
	_ = json.Unmarshal(memRaw, &memberMap)
	_ = json.Unmarshal(syncOptsRaw, &syncOpts)

	if emailResolved, memErr := s.syncWorkspaceMembers(
		ctx, syncID, wsID, connID, actorID, providerID, extProjectKey,
		memberMap, syncOpts, syncActorID, createdBy,
	); memErr != nil {
		slog.Warn("pm: sync workspace members failed", "sync_id", syncID, "workspace_id", wsID, "error", memErr)
	} else {
		memberMap.EmailResolved = emailResolved
	}

	filter := WorkItemFilter{WorkItemTypes: types}
	if !full {
		filter.UpdatedAfter = lastSyncedAt
		if cursor == "" {
			cursor = "1"
		}
	} else {
		cursor = "1"
		if scope.UpdatedAfter != "" {
			if t, pErr := time.Parse(time.RFC3339, scope.UpdatedAfter); pErr == nil {
				filter.UpdatedAfter = &t
			}
		}
		filter.OnlyOpen = scope.OnlyOpen
		filter.SprintIDs = scope.SprintIDs
	}

	if err := s.syncSprints(ctx, wsID, connID, actorID, providerID, extProjectKey); err != nil {
		slog.Warn("pm: sync sprints before pull failed", "sync_id", syncID, "error", err)
	}
	created, updated, _, syncErr := s.runPullLoop(ctx, wsID, connID, extProjectKey, actorID, providerID, filter, &cursor, statusMap, ownerMap, memberMap, nil)
	if syncErr != nil {
		_, _ = s.pool.Exec(ctx, `UPDATE pm_project_sync SET last_sync_error = $2, updated_at = NOW() WHERE id = $1::uuid`, syncID, syncErr.Error())
		return created + updated, "", syncErr
	}
	_ = s.syncSprints(ctx, wsID, connID, actorID, providerID, extProjectKey)
	_, err = s.pool.Exec(ctx, `
		UPDATE pm_project_sync SET sync_cursor = $2, last_synced_at = NOW(), last_sync_error = '', updated_at = NOW() WHERE id = $1::uuid
	`, syncID, cursor)
	return created + updated, "", err
}

func (s *Service) runPullLoop(
	ctx context.Context,
	wsID, connID, extProjectKey, actorID, providerID string,
	filter WorkItemFilter,
	cursor *string,
	statusMap map[string]TypeStatusMapping,
	ownerMap map[string]OwnerRoleRule,
	memberMap MemberMappingConfig,
	onBatch func(created, updated, failed int, nextCursor string, total int64, samples []string) error,
) (int, int, int, error) {
	cfg, prov, err := s.loadConnectionAndProvider(ctx, "", connID)
	if err != nil {
		return 0, 0, 0, err
	}
	uk, err := s.requireActorUserKey(ctx, actorID, providerID)
	if err != nil {
		return 0, 0, 0, err
	}
	var created, updated, failed int
	var samples []string
	for {
		if err := ctx.Err(); err != nil {
			return created, updated, failed, err
		}
		page, pullErr := prov.PullWorkItems(ctx, cfg, uk, extProjectKey, filter, *cursor)
		if pullErr != nil {
			return created, updated, failed, pullErr
		}
		for _, delta := range page.Items {
			wasNew, applyErr := s.applyDelta(ctx, wsID, connID, actorID, providerID, extProjectKey, statusMap, ownerMap, memberMap, delta)
			if applyErr != nil {
				failed++
				if len(samples) < 50 {
					samples = append(samples, fmt.Sprintf("%s (%s): %v", delta.Title, delta.ExternalIssueID, applyErr))
				}
				continue
			}
			if wasNew {
				created++
			} else {
				updated++
			}
		}
		if onBatch != nil {
			if err := onBatch(created, updated, failed, page.NextCursor, page.Total, samples); err != nil {
				return created, updated, failed, err
			}
		}
		if page.NextCursor == "" || page.NextCursor == *cursor {
			*cursor = page.NextCursor
			break
		}
		*cursor = page.NextCursor
	}
	s.repairStoredParentLinks(ctx, connID, extProjectKey)
	pulledCreated, pulledUpdated := s.pullMissingParentStories(ctx, wsID, connID, extProjectKey, actorID, providerID, cfg, prov, uk, statusMap, ownerMap, memberMap)
	created += pulledCreated
	updated += pulledUpdated
	subCreated, subUpdated := s.pullMissingChildSubTasks(ctx, wsID, connID, extProjectKey, actorID, providerID, cfg, prov, uk, filter.WorkItemTypes, statusMap, ownerMap, memberMap)
	created += subCreated
	updated += subUpdated
	s.backfillParentIssues(ctx, connID, extProjectKey)
	s.backfillSprintLinks(ctx, wsID, connID, extProjectKey)
	return created, updated, failed, nil
}

func (s *Service) pullMissingParentStories(
	ctx context.Context,
	wsID, connID, extProjectKey, actorID, providerID string,
	cfg ConnectionConfig,
	prov PMProvider,
	actorExtID string,
	statusMap map[string]TypeStatusMapping,
	ownerMap map[string]OwnerRoleRule,
	memberMap MemberMappingConfig,
) (int, int) {
	if s.pool == nil || prov == nil {
		return 0, 0
	}
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT COALESCE(NULLIF(l.external_parent_story_id, ''), l.external_parent_issue_id) AS parent_ext_id
		FROM pm_issue_link l
		WHERE l.connection_id = $1::uuid
		  AND l.external_project_key = $2
		  AND COALESCE(NULLIF(l.external_parent_story_id, ''), l.external_parent_issue_id) <> ''
		  AND NOT EXISTS (
			SELECT 1 FROM pm_story_link sl
			WHERE sl.connection_id = l.connection_id
			  AND sl.external_project_key = l.external_project_key
			  AND sl.external_story_id = COALESCE(NULLIF(l.external_parent_story_id, ''), l.external_parent_issue_id)
		  )
		  AND NOT EXISTS (
			SELECT 1 FROM pm_issue_link pl
			WHERE pl.connection_id = l.connection_id
			  AND pl.external_project_key = l.external_project_key
			  AND pl.external_issue_id = COALESCE(NULLIF(l.external_parent_story_id, ''), l.external_parent_issue_id)
		  )
		LIMIT 500
	`, connID, extProjectKey)
	if err != nil {
		return 0, 0
	}
	var candidates []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil && id != "" {
			candidates = append(candidates, id)
		}
	}
	rows.Close()
	if len(candidates) == 0 {
		return 0, 0
	}

	now := time.Now()
	s.parentCacheMu.Lock()
	toFetch := make([]string, 0, len(candidates))
	for _, id := range candidates {
		cacheKey := connID + ":" + extProjectKey + ":" + id
		if s.unresolvableParents != nil {
			if exp, ok := s.unresolvableParents[cacheKey]; ok && now.Before(exp) {
				continue
			}
		}
		toFetch = append(toFetch, id)
	}
	s.parentCacheMu.Unlock()
	if len(toFetch) == 0 {
		return 0, 0
	}
	const maxStoriesPerPass = 120
	if len(toFetch) > maxStoriesPerPass {
		toFetch = toFetch[:maxStoriesPerPass]
	}

	deltas, pullErr := prov.PullWorkItemsByIDs(ctx, cfg, actorExtID, extProjectKey, "story", toFetch)
	if pullErr != nil {
		slog.Warn("pm: pull missing parent stories failed", "project_key", extProjectKey, "count", len(toFetch), "error", pullErr)
	}

	found := make(map[string]bool, len(deltas))
	var created, updated int
	for _, d := range deltas {
		if d.ExternalIssueID != "" {
			found[d.ExternalIssueID] = true
		}
		wasNew, applyErr := s.applyDelta(ctx, wsID, connID, actorID, providerID, extProjectKey, statusMap, ownerMap, memberMap, d)
		if applyErr != nil {
			slog.Warn("pm: apply missing parent story failed", "story_id", d.ExternalIssueID, "error", applyErr)
			continue
		}
		if wasNew {
			created++
		} else {
			updated++
		}
	}

	if pullErr == nil {
		exp := now.Add(30 * time.Minute)
		s.parentCacheMu.Lock()
		if s.unresolvableParents == nil {
			s.unresolvableParents = make(map[string]time.Time)
		}
		for _, id := range toFetch {
			if !found[id] {
				s.unresolvableParents[connID+":"+extProjectKey+":"+id] = exp
			}
		}
		s.parentCacheMu.Unlock()
	}
	return created, updated
}

func (s *Service) pullMissingChildSubTasks(
	ctx context.Context,
	wsID, connID, extProjectKey, actorID, providerID string,
	cfg ConnectionConfig,
	prov PMProvider,
	actorExtID string,
	filterTypes []string,
	statusMap map[string]TypeStatusMapping,
	ownerMap map[string]OwnerRoleRule,
	memberMap MemberMappingConfig,
) (int, int) {
	if s.pool == nil || prov == nil {
		return 0, 0
	}
	subTaskPuller, ok := prov.(StorySubTaskPuller)
	if !ok {
		return 0, 0
	}
	if len(filterTypes) > 0 && !containsTypeKey(filterTypes, "sub_task") {
		return 0, 0
	}

	rows, err := s.pool.Query(ctx, `
		SELECT sl.external_story_id
		FROM pm_story_link sl
		WHERE sl.connection_id = $1::uuid
		  AND sl.external_project_key = $2
		  AND sl.external_story_id <> ''
		ORDER BY
		  EXISTS (
			SELECT 1 FROM pm_issue_link cl
			WHERE cl.connection_id = sl.connection_id
			  AND cl.external_project_key = sl.external_project_key
			  AND cl.external_issue_type = 'sub_task'
			  AND COALESCE(NULLIF(cl.external_parent_story_id, ''), cl.external_parent_issue_id) = sl.external_story_id
		  ) ASC,
		  sl.updated_at DESC
		LIMIT 2000
	`, connID, extProjectKey)
	if err != nil {
		return 0, 0
	}
	var candidates []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil && id != "" {
			candidates = append(candidates, id)
		}
	}
	rows.Close()
	if len(candidates) == 0 {
		return 0, 0
	}

	now := time.Now()
	s.parentCacheMu.Lock()
	toFetch := make([]string, 0, len(candidates))
	for _, id := range candidates {
		cacheKey := connID + ":" + extProjectKey + ":" + id
		if s.checkedStorySubTasks != nil {
			if exp, cached := s.checkedStorySubTasks[cacheKey]; cached && now.Before(exp) {
				continue
			}
		}
		toFetch = append(toFetch, id)
	}
	s.parentCacheMu.Unlock()
	if len(toFetch) == 0 {
		return 0, 0
	}
	const maxStoriesPerPass = 120
	if len(toFetch) > maxStoriesPerPass {
		toFetch = toFetch[:maxStoriesPerPass]
	}

	deltas, pullErr := subTaskPuller.PullSubTasksForStories(ctx, cfg, actorExtID, extProjectKey, toFetch)
	var created, updated int
	for _, d := range deltas {
		wasNew, applyErr := s.applyDelta(ctx, wsID, connID, actorID, providerID, extProjectKey, statusMap, ownerMap, memberMap, d)
		if applyErr != nil {
			slog.Warn("pm: apply missing child sub-task failed", "sub_task_id", d.ExternalIssueID, "error", applyErr)
			continue
		}
		if wasNew {
			created++
		} else {
			updated++
		}
	}

	if pullErr != nil {
		slog.Warn("pm: pull missing child sub-tasks failed", "project_key", extProjectKey, "checked_stories", len(toFetch), "pulled_subtasks", len(deltas), "created", created, "updated", updated, "error", pullErr)
		return created, updated
	}

	exp := now.Add(6 * time.Hour)
	s.parentCacheMu.Lock()
	if s.checkedStorySubTasks == nil {
		s.checkedStorySubTasks = make(map[string]time.Time)
	}
	for _, id := range toFetch {
		s.checkedStorySubTasks[connID+":"+extProjectKey+":"+id] = exp
	}
	s.parentCacheMu.Unlock()
	slog.Info("pm: checked missing child sub-tasks", "project_key", extProjectKey, "checked_stories", len(toFetch), "pulled_subtasks", len(deltas), "created", created, "updated", updated)
	return created, updated
}

func containsTypeKey(types []string, target string) bool {
	for _, t := range types {
		if strings.EqualFold(strings.TrimSpace(t), target) {
			return true
		}
	}
	return false
}

func (s *Service) HandleWebhook(ctx context.Context, providerID, connID string, r *http.Request) (int, error) {
	cfg, prov, err := s.loadConnectionAndProvider(ctx, "", connID)
	if err != nil {
		return 0, err
	}
	deltas, err := prov.ParseWebhook(ctx, cfg, r)
	if err != nil {
		return 0, err
	}
	applied := 0
	for _, d := range deltas {
		var wsID, actorID string
		var stRaw, ownerRaw, memRaw []byte
		if err := s.pool.QueryRow(ctx, `
			SELECT target_workspace_id::text, COALESCE(sync_actor_user_id::text, ''), status_mapping, owner_role_mapping, member_mapping
			FROM pm_project_sync
			WHERE connection_id = $1::uuid AND external_project_key = $2 AND sync_enabled = TRUE
			LIMIT 1
		`, connID, d.ExternalProjectKey).Scan(&wsID, &actorID, &stRaw, &ownerRaw, &memRaw); err != nil {
			continue
		}
		var statusMap map[string]TypeStatusMapping
		var ownerMap map[string]OwnerRoleRule
		var memberMap MemberMappingConfig
		_ = json.Unmarshal(stRaw, &statusMap)
		_ = json.Unmarshal(ownerRaw, &ownerMap)
		_ = json.Unmarshal(memRaw, &memberMap)
		if _, err := s.applyDelta(ctx, wsID, connID, actorID, providerID, d.ExternalProjectKey, statusMap, ownerMap, memberMap, d); err == nil {
			applied++
		}
	}
	return applied, nil
}

func (s *Service) applyDelta(
	ctx context.Context,
	wsID, connID, fallbackCreatorID, providerID, extProjectKey string,
	statusMap map[string]TypeStatusMapping,
	ownerMap map[string]OwnerRoleRule,
	memberMap MemberMappingConfig,
	delta CanonicalWorkItemDelta,
) (bool, error) {
	if delta.ExternalIssueType == "sprint" {
		return false, nil
	}
	if delta.ExternalIssueType == "story" {
		return s.applyStoryDelta(ctx, wsID, connID, fallbackCreatorID, providerID, statusMap, ownerMap, memberMap, extProjectKey, delta)
	}

	parentStoryID := extractParentStoryID(delta)
	issueProjectID := pgtype.UUID{}
	defaultParentExtID := ""
	if parentStoryID != "" {
		var storyProjectID, rootIssueID string
		_ = s.pool.QueryRow(ctx, `
			SELECT project_id::text, COALESCE(root_issue_id::text, '') FROM pm_story_link
			WHERE connection_id = $1::uuid AND external_project_key = $2 AND external_story_id = $3
		`, connID, extProjectKey, parentStoryID).Scan(&storyProjectID, &rootIssueID)
		if storyProjectID != "" {
			issueProjectID, _ = parseUUID(storyProjectID)
		}
		if delta.ExternalIssueType == "issue" || delta.ExternalIssueType == "sub_task" {
			defaultParentExtID = parentStoryID
		}
	}
	return s.applyIssueDelta(ctx, wsID, connID, fallbackCreatorID, providerID, extProjectKey, issueProjectID, parentStoryID, defaultParentExtID, statusMap, ownerMap, memberMap, delta)
}

func (s *Service) applyIssueDelta(
	ctx context.Context,
	wsID, connID, fallbackCreatorID, providerID, extProjectKey string,
	issueProjectID pgtype.UUID,
	parentStoryID, defaultParentExtID string,
	statusMap map[string]TypeStatusMapping,
	ownerMap map[string]OwnerRoleRule,
	memberMap MemberMappingConfig,
	delta CanonicalWorkItemDelta,
) (bool, error) {
	parentExtID := delta.ParentExternalIssueID
	if parentExtID == "" {
		parentExtID = defaultParentExtID
	}
	if parentExtID == delta.ExternalIssueID {
		parentExtID = ""
	}
	parentIssueID := pgtype.UUID{}
	if parentExtID != "" {
		_ = s.pool.QueryRow(ctx, `
			SELECT issue_id FROM pm_issue_link
			WHERE connection_id = $1::uuid AND external_project_key = $2 AND external_issue_id = $3
		`, connID, extProjectKey, parentExtID).Scan(&parentIssueID)
		if !parentIssueID.Valid {
			_ = s.pool.QueryRow(ctx, `
				SELECT root_issue_id FROM pm_story_link
				WHERE connection_id = $1::uuid AND external_project_key = $2 AND external_story_id = $3 AND root_issue_id IS NOT NULL
			`, connID, extProjectKey, parentExtID).Scan(&parentIssueID)
		}
	}
	sprintUUID, _ := s.resolveSprintUUID(ctx, connID, extProjectKey, delta.SprintExternalID)
	if !sprintUUID.Valid && parentIssueID.Valid {
		_ = s.pool.QueryRow(ctx, `
			SELECT COALESCE(i.sprint_id, l.sprint_id)
			FROM issue i
			LEFT JOIN pm_issue_link l ON l.issue_id = i.id
			WHERE i.id = $1::uuid
		`, parentIssueID).Scan(&sprintUUID)
	}
	if !sprintUUID.Valid && parentStoryID != "" {
		_ = s.pool.QueryRow(ctx, `
			SELECT COALESCE(ri.sprint_id, rl.sprint_id)
			FROM pm_story_link sl
			LEFT JOIN issue ri ON ri.id = sl.root_issue_id
			LEFT JOIN pm_issue_link rl ON rl.issue_id = sl.root_issue_id
			WHERE sl.connection_id = $1::uuid AND sl.external_project_key = $2 AND sl.external_story_id = $3
			LIMIT 1
		`, connID, extProjectKey, parentStoryID).Scan(&sprintUUID)
	}

	var existingIssueID, existingLocalStatus string
	var existingUpdatedAt, existingPushedAt *time.Time
	var existingHash, existingOrigin string
	var existingLinkSprintID, existingIssueSprintID pgtype.UUID
	err := s.pool.QueryRow(ctx, `
		SELECT l.issue_id::text, l.remote_updated_at, l.last_sync_hash, l.last_sync_origin, l.last_local_pushed_at, COALESCE(i.status, ''),
		       l.sprint_id, i.sprint_id
		FROM pm_issue_link l
		LEFT JOIN issue i ON i.id = l.issue_id
		WHERE l.connection_id = $1::uuid AND l.external_project_key = $2 AND l.external_issue_id = $3
	`, connID, delta.ExternalProjectKey, delta.ExternalIssueID).Scan(
		&existingIssueID, &existingUpdatedAt, &existingHash, &existingOrigin, &existingPushedAt, &existingLocalStatus,
		&existingLinkSprintID, &existingIssueSprintID,
	)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	isNew := existingIssueID == ""
	newHash := hashDelta(delta)
	if !isNew && shouldSkipEchoDelta(existingOrigin, existingPushedAt, delta.RemoteUpdatedAt) {
		_, _ = s.pool.Exec(ctx, `UPDATE pm_issue_link SET remote_updated_at = $2, last_sync_hash = $3, updated_at = NOW() WHERE issue_id = $1::uuid`, existingIssueID, delta.RemoteUpdatedAt, newHash)
		return false, nil
	}

	mappedStatus := mapStatusTyped(statusMap, delta)
	statusMismatch := !isNew && existingOrigin != "local" && existingLocalStatus != "" && existingLocalStatus != mappedStatus
	sprintMismatch := !isNew && existingOrigin != "local" && sprintUUID.Valid &&
		(existingLinkSprintID != sprintUUID || existingIssueSprintID != sprintUUID)
	if !statusMismatch && !sprintMismatch {
		if existingUpdatedAt != nil && !delta.RemoteUpdatedAt.IsZero() && !delta.RemoteUpdatedAt.After(*existingUpdatedAt) {
			return false, nil
		}
		if existingHash == newHash && !isNew {
			return false, nil
		}
	}
	priority := normalizePriority(delta.Priority)
	assigneeUUID, assigneeType := s.resolveAssignee(ctx, wsID, providerID, delta, ownerMap[delta.ExternalIssueType], memberMap, fallbackCreatorID)

	if isNew {
		if delta.Deleted {
			return false, nil
		}
		wsUUID, err := parseUUID(wsID)
		if err != nil {
			return false, err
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
			return false, numErr
		}
		issueID := dbid.NewV7()
		_, err = s.queries.CreateIssue(ctx, db.CreateIssueParams{
			ID:            issueID,
			WorkspaceID:   wsUUID,
			Title:         delta.Title,
			Description:   pgtype.Text{String: delta.Description, Valid: delta.Description != ""},
			Status:        mappedStatus,
			Priority:      priority,
			AssigneeType:  assigneeType,
			AssigneeID:    assigneeUUID,
			CreatorType:   "member",
			CreatorID:     creatorUUID,
			ProjectID:     issueProjectID,
			ParentIssueID: parentIssueID,
			Number:        num,
			Position:      float64(num) * 1000,
			Properties:    []byte("{}"),
		})
		if err != nil {
			return false, err
		}
		existingIssueID = uuidString(issueID)
		startDate, dueDate, remoteCreatedAt := extractScheduleDates(delta)
		_, _ = s.pool.Exec(ctx, `
			UPDATE issue SET sprint_id = $2, start_date = $3, due_date = $4,
				created_at = COALESCE($5, created_at), updated_at = COALESCE($6, updated_at)
			WHERE id = $1::uuid
		`, existingIssueID, sprintUUID, startDate, dueDate, remoteCreatedAt, delta.RemoteUpdatedAt)

		_, err = s.pool.Exec(ctx, `
			INSERT INTO pm_issue_link (id, workspace_id, issue_id, connection_id, external_project_key, external_issue_type, external_issue_id, external_url, external_parent_story_id, external_parent_issue_id, external_node_id, external_parent_type, sprint_id, remote_updated_at, last_sync_origin, last_sync_hash, sync_status, remote_fields)
			VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, 'remote', $15, 'synced', $16::jsonb)
		`, dbid.NewV7(), wsID, existingIssueID, connID, delta.ExternalProjectKey, delta.ExternalIssueType, delta.ExternalIssueID, delta.ExternalURL, parentStoryID, parentExtID, delta.ExternalNodeID, delta.ExternalParentType, sprintUUID, delta.RemoteUpdatedAt, newHash, marshalJSONString(delta.RemoteFields, "{}"))
		if err != nil {
			return false, err
		}
	} else {
		if delta.Deleted {
			_, _ = s.pool.Exec(ctx, `UPDATE pm_issue_link SET sync_status = 'archived', updated_at = NOW() WHERE issue_id = $1::uuid`, existingIssueID)
			return false, nil
		}
		startDate, dueDate, _ := extractScheduleDates(delta)
		_, err = s.pool.Exec(ctx, `
			UPDATE issue SET title = $2, description = $3, status = $4, priority = $5,
				assignee_type = COALESCE($6, assignee_type), assignee_id = $7,
				project_id = COALESCE($8, project_id),
				parent_issue_id = COALESCE($9, parent_issue_id),
				sprint_id = COALESCE($10, sprint_id),
				start_date = COALESCE($11, start_date), due_date = COALESCE($12, due_date),
				updated_at = NOW()
			WHERE id = $1::uuid
		`, existingIssueID, delta.Title, delta.Description, mappedStatus, priority, assigneeType, assigneeUUID, issueProjectID, parentIssueID, sprintUUID, startDate, dueDate)
		if err != nil {
			return false, err
		}
		_, err = s.pool.Exec(ctx, `
			UPDATE pm_issue_link
			SET remote_updated_at = $2, last_sync_origin = 'remote', last_sync_hash = $3, sync_status = 'synced', sync_error = '',
			    external_parent_story_id = $4, external_parent_issue_id = $5,
			    external_node_id = COALESCE(NULLIF($6, ''), external_node_id),
			    external_parent_type = COALESCE(NULLIF($7, ''), external_parent_type),
			    sprint_id = COALESCE($8, sprint_id), remote_fields = $9::jsonb, updated_at = NOW()
			WHERE issue_id = $1::uuid
		`, existingIssueID, delta.RemoteUpdatedAt, newHash, parentStoryID, parentExtID, delta.ExternalNodeID, delta.ExternalParentType, sprintUUID, marshalJSONString(delta.RemoteFields, "{}"))
		if err != nil {
			return false, err
		}
	}

	if err := s.ensureWorkItemTypeValue(ctx, wsID, connID, extProjectKey, existingIssueID, delta); err != nil {
		slog.Warn("pm: attach work item type property failed", "issue_id", existingIssueID, "error", err)
	}

	if len(delta.Nodes) > 0 {
		if err := s.replaceWorkflowNodes(ctx, existingIssueID, delta.Nodes); err != nil {
			return false, err
		}
	}
	return isNew, nil
}

func (s *Service) applyStoryDelta(
	ctx context.Context,
	wsID, connID, fallbackCreatorID, providerID string,
	statusMap map[string]TypeStatusMapping,
	ownerMap map[string]OwnerRoleRule,
	memberMap MemberMappingConfig,
	extProjectKey string,
	delta CanonicalWorkItemDelta,
) (bool, error) {
	var existingProjectID, rootIssueID, existingProjectStatus string
	var existingUpdatedAt, existingPushedAt *time.Time
	var existingHash, existingOrigin string
	var existingRootLinkSprint, existingRootIssueSprint pgtype.UUID
	err := s.pool.QueryRow(ctx, `
		SELECT sl.project_id::text, COALESCE(sl.root_issue_id::text, ''), sl.remote_updated_at, sl.last_sync_hash,
		       COALESCE(sl.last_sync_origin, 'remote'), sl.last_local_pushed_at, COALESCE(p.status, ''),
		       il.sprint_id, ri.sprint_id
		FROM pm_story_link sl
		LEFT JOIN project p ON p.id = sl.project_id
		LEFT JOIN pm_issue_link il ON il.issue_id = sl.root_issue_id
		LEFT JOIN issue ri ON ri.id = sl.root_issue_id
		WHERE sl.connection_id = $1::uuid AND sl.external_project_key = $2 AND sl.external_story_id = $3
	`, connID, extProjectKey, delta.ExternalIssueID).Scan(
		&existingProjectID, &rootIssueID, &existingUpdatedAt, &existingHash,
		&existingOrigin, &existingPushedAt, &existingProjectStatus,
		&existingRootLinkSprint, &existingRootIssueSprint,
	)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	isNew := existingProjectID == ""
	newHash := hashDelta(delta)
	if !isNew && shouldSkipEchoDelta(existingOrigin, existingPushedAt, delta.RemoteUpdatedAt) {
		_, _ = s.pool.Exec(ctx, `UPDATE pm_story_link SET remote_updated_at = $2, last_sync_hash = $3, updated_at = NOW() WHERE project_id = $1::uuid`, existingProjectID, delta.RemoteUpdatedAt, newHash)
		return false, nil
	}

	projStatus := s.mapProjectStatusWithCatalog(ctx, wsID, statusMap["story"], delta)
	statusMismatch := !isNew && existingOrigin != "local" && existingProjectStatus != "" && existingProjectStatus != projStatus
	desiredSprintUUID, hasDesiredSprint := s.resolveSprintUUID(ctx, connID, extProjectKey, delta.SprintExternalID)
	sprintMismatch := !isNew && existingOrigin != "local" && hasDesiredSprint &&
		(existingRootLinkSprint != desiredSprintUUID || existingRootIssueSprint != desiredSprintUUID)
	if !statusMismatch && !sprintMismatch {
		if existingUpdatedAt != nil && !delta.RemoteUpdatedAt.IsZero() && !delta.RemoteUpdatedAt.After(*existingUpdatedAt) && rootIssueID != "" {
			return false, nil
		}
		if existingHash == newHash && !isNew && rootIssueID != "" {
			return false, nil
		}
	}
	assigneeUUID, _ := s.resolveAssignee(ctx, wsID, providerID, delta, ownerMap["story"], memberMap, fallbackCreatorID)
	creatorUUID := pgtype.UUID{}
	if fallbackCreatorID != "" {
		creatorUUID, _ = parseUUID(fallbackCreatorID)
	}

	if isNew {
		if delta.Deleted {
			return false, nil
		}
		wsUUID, err := parseUUID(wsID)
		if err != nil {
			return false, err
		}
		projStart, projDue, _ := extractScheduleDates(delta)
		proj, err := s.queries.CreateProject(ctx, db.CreateProjectParams{
			WorkspaceID: wsUUID,
			Title:       delta.Title,
			Description: pgtype.Text{String: delta.Description, Valid: delta.Description != ""},
			Status:      projStatus,
			Priority:    normalizePriority(delta.Priority),
			LeadType:    pgtype.Text{String: "member", Valid: assigneeUUID.Valid},
			LeadID:      assigneeUUID,
			CreatorType: pgtype.Text{String: "member", Valid: creatorUUID.Valid},
			CreatorID:   creatorUUID,
			StartDate:   projStart,
			DueDate:     projDue,
		})
		if err != nil {
			return false, err
		}
		existingProjectID = uuidString(proj.ID)
		_, err = s.pool.Exec(ctx, `
			INSERT INTO pm_story_link (id, workspace_id, connection_id, external_project_key, external_story_id, project_id, external_url, remote_updated_at, last_sync_origin, last_sync_hash, sync_status, created_at, updated_at)
			VALUES ($1, $2::uuid, $3::uuid, $4, $5, $6::uuid, $7, $8, 'remote', $9, 'synced', NOW(), NOW())
		`, dbid.NewV7(), wsID, connID, extProjectKey, delta.ExternalIssueID, existingProjectID, delta.ExternalURL, delta.RemoteUpdatedAt, newHash)
		if err != nil {
			return false, err
		}
	} else {
		if delta.Deleted {
			_, _ = s.pool.Exec(ctx, `UPDATE pm_story_link SET sync_status = 'archived', updated_at = NOW() WHERE project_id = $1::uuid`, existingProjectID)
			return false, nil
		}
		projStart, projDue, _ := extractScheduleDates(delta)
		_, err = s.pool.Exec(ctx, `
			UPDATE project SET title = $2, description = $3, status = $4, priority = $5,
				lead_type = COALESCE($6, lead_type), lead_id = $7,
				start_date = COALESCE($8, start_date), due_date = COALESCE($9, due_date), updated_at = NOW()
			WHERE id = $1::uuid
		`, existingProjectID, delta.Title, delta.Description, projStatus, normalizePriority(delta.Priority), pgtype.Text{String: "member", Valid: assigneeUUID.Valid}, assigneeUUID, projStart, projDue)
		if err != nil {
			return false, err
		}
		_, err = s.pool.Exec(ctx, `
			UPDATE pm_story_link SET external_url = COALESCE(NULLIF($2, ''), external_url), remote_updated_at = $3, last_sync_origin = 'remote', last_sync_hash = $4, sync_status = 'synced', sync_error = '', updated_at = NOW()
			WHERE project_id = $1::uuid
		`, existingProjectID, delta.ExternalURL, delta.RemoteUpdatedAt, newHash)
		if err != nil {
			return false, err
		}
	}

	// Every story also materializes a root task inside its project so sub-tasks and defects have a parent task.
	projUUID, err := parseUUID(existingProjectID)
	if err != nil {
		return false, err
	}
	rootDelta := delta
	rootDelta.ParentExternalIssueID = ""
	rootCreated, err := s.applyIssueDelta(ctx, wsID, connID, fallbackCreatorID, providerID, extProjectKey, projUUID, "", "", statusMap, ownerMap, memberMap, rootDelta)
	if err != nil {
		return false, err
	}
	if err := s.pool.QueryRow(ctx, `SELECT issue_id::text FROM pm_issue_link WHERE connection_id = $1::uuid AND external_project_key = $2 AND external_issue_id = $3`, connID, extProjectKey, delta.ExternalIssueID).Scan(&rootIssueID); err == nil && rootIssueID != "" {
		_, _ = s.pool.Exec(ctx, `UPDATE pm_story_link SET root_issue_id = $2::uuid WHERE project_id = $1::uuid`, existingProjectID, rootIssueID)
	}
	return isNew || rootCreated, nil
}

var cnZone = func() *time.Location {
	if loc, err := time.LoadLocation("Asia/Shanghai"); err == nil {
		return loc
	}
	return time.FixedZone("CST", 8*3600)
}()

func calendarDateFromMillis(ms int64) pgtype.Date {
	if ms <= 0 {
		return pgtype.Date{}
	}
	t := time.UnixMilli(ms).In(cnZone)
	return pgtype.Date{Time: t, Valid: true}
}

// extractScheduleDates maps Feishu schedule (start_time/end_time ms), system start_time (created)
// and finish_time into CodeOPC calendar dates and original creation timestamp.
func extractScheduleDates(delta CanonicalWorkItemDelta) (startDate, dueDate pgtype.Date, createdAt *time.Time) {
	var scheduleStart, scheduleEnd int64
	if sc, ok := delta.RemoteFields["schedule"].(map[string]any); ok && sc != nil {
		scheduleStart = int64(extractNumericMillis(sc["start_time"]))
		scheduleEnd = int64(extractNumericMillis(sc["end_time"]))
	}
	startMs := scheduleStart
	if startMs <= 0 {
		startMs = int64(extractNumericMillis(delta.RemoteFields["start_time"]))
	}
	endMs := scheduleEnd
	if endMs <= 0 {
		endMs = int64(extractNumericMillis(delta.RemoteFields["finish_time"]))
	}
	if sysStartMs := int64(extractNumericMillis(delta.RemoteFields["start_time"])); sysStartMs > 0 {
		t := time.UnixMilli(sysStartMs).UTC()
		createdAt = &t
	}
	return calendarDateFromMillis(startMs), calendarDateFromMillis(endMs), createdAt
}

func extractNumericMillis(v any) float64 {
	switch val := v.(type) {
	case float64:
		return val
	case int64:
		return float64(val)
	case string:
		n, _ := strconv.ParseFloat(val, 64)
		return n
	case map[string]any:
		for _, k := range []string{"timestamp", "value", "start_time"} {
			if sub, ok := val[k]; ok {
				if ms := extractNumericMillis(sub); ms > 0 {
					return ms
				}
			}
		}
	}
	return 0
}

func (s *Service) mapProjectStatusWithCatalog(ctx context.Context, wsID string, tm TypeStatusMapping, delta CanonicalWorkItemDelta) string {
	if m, ok := tm.Inbound[delta.RemoteStatus]; ok && m != "" {
		switch m {
		case "done", "completed":
			return "completed"
		case "cancelled":
			return "cancelled"
		case "in_progress", "paused", "planned":
			return m
		}
		switch s.issueStatusCategory(ctx, wsID, m) {
		case "done":
			return "completed"
		case "closed":
			return "cancelled"
		case "started":
			return "in_progress"
		case "unstarted":
			return "planned"
		}
	}
	return mapProjectStatus(tm, delta)
}

func mapProjectStatus(tm TypeStatusMapping, delta CanonicalWorkItemDelta) string {
	if m, ok := tm.Inbound[delta.RemoteStatus]; ok && m != "" {
		switch m {
		case "done", "completed":
			return "completed"
		case "cancelled":
			return "cancelled"
		case "in_progress", "paused", "planned":
			return m
		}
	}
	switch strings.ToLower(delta.RemoteStatus) {
	case "done", "closed", "completed", "resolved", "结束", "已完成":
		return "completed"
	case "cancelled", "canceled", "已取消", "已终止":
		return "cancelled"
	case "in_progress", "doing", "processing", "进行中":
		return "in_progress"
	default:
		return "planned"
	}
}

func extractParentStoryID(delta CanonicalWorkItemDelta) string {
	for _, key := range []string{"_field_linked_story", "linked_work_item", "parent_work_item_id", "linked_story"} {
		raw, ok := delta.RemoteFields[key]
		if !ok || raw == nil {
			continue
		}
		switch v := raw.(type) {
		case float64:
			if v > 0 {
				return strconv.FormatInt(int64(v), 10)
			}
		case int64:
			if v > 0 {
				return strconv.FormatInt(v, 10)
			}
		case string:
			if v != "" && v != "0" {
				return v
			}
		case map[string]any:
			if id, ok := v["id"]; ok {
				return fmt.Sprintf("%v", id)
			}
		}
	}
	return ""
}

func (s *Service) resolveAssignee(
	ctx context.Context,
	wsID, providerID string,
	delta CanonicalWorkItemDelta,
	rule OwnerRoleRule,
	memberMap MemberMappingConfig,
	fallbackUserID string,
) (pgtype.UUID, pgtype.Text) {
	var userKeys []string
	mode := rule.Mode
	if mode == "" {
		mode = "is_owner"
	}
	if mode == "created_by" {
		if cb, ok := delta.RemoteFields["created_by"].(string); ok && cb != "" {
			userKeys = []string{cb}
		}
	} else if mode == "current_node" {
		for _, n := range delta.Nodes {
			if n.Status == "in_progress" && len(n.OwnerIDs) > 0 {
				userKeys = append(userKeys, n.OwnerIDs...)
			}
		}
	} else if rawRoles, ok := delta.RemoteFields["role_owners"]; ok && rawRoles != nil {
		if b, err := json.Marshal(rawRoles); err == nil {
			var roles []RoleOwner
			if json.Unmarshal(b, &roles) == nil {
				for _, ro := range roles {
					if len(ro.Owners) == 0 {
						continue
					}
					if mode == "role" && rule.RoleID != "" && ro.Role == rule.RoleID {
						userKeys = append(userKeys, ro.Owners...)
						break
					}
					if mode == "is_owner" {
						if rule.RoleID != "" && ro.Role != rule.RoleID {
							continue
						}
						userKeys = append(userKeys, ro.Owners...)
						break
					}
				}
			}
		}
	}

	for _, uk := range userKeys {
		if override, ok := memberMap.Overrides[uk]; ok && override != "" {
			if strings.TrimSpace(override) == UnassignedMemberSentinel {
				continue
			}
			if u, err := parseUUID(override); err == nil && u.Valid && s.isWorkspaceMember(ctx, wsID, override) {
				return u, pgtype.Text{String: "member", Valid: true}
			}
		}
		if bound := s.lookupUserExternalIDReverse(ctx, providerID, uk); bound != "" {
			if u, err := parseUUID(bound); err == nil && u.Valid && s.isWorkspaceMember(ctx, wsID, bound) {
				return u, pgtype.Text{String: "member", Valid: true}
			}
		}
		if emailUID := memberMap.EmailResolved[uk]; emailUID != "" {
			if u, err := parseUUID(emailUID); err == nil && u.Valid && s.isWorkspaceMember(ctx, wsID, emailUID) {
				return u, pgtype.Text{String: "member", Valid: true}
			}
		}
	}
	if memberMap.UnmatchedPolicy == "default_actor" && fallbackUserID != "" {
		if u, err := parseUUID(fallbackUserID); err == nil && u.Valid {
			return u, pgtype.Text{String: "member", Valid: true}
		}
	}
	return pgtype.UUID{}, pgtype.Text{}
}

func (s *Service) isWorkspaceMember(ctx context.Context, wsID, userID string) bool {
	_, ok := s.workspaceRole(ctx, wsID, userID)
	return ok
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

func (s *Service) GetUserBinding(ctx context.Context, userID, provider string) (*UserBindingView, error) {
	var v UserBindingView
	var metaRaw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, user_id::text, provider, external_user_id, external_meta, bind_source, updated_at
		FROM pm_user_binding
		WHERE user_id = $1::uuid AND provider = $2 AND workspace_id IS NULL
		LIMIT 1
	`, userID, provider).Scan(&v.ID, &v.UserID, &v.Provider, &v.ExternalUserID, &metaRaw, &v.BindSource, &v.UpdatedAt)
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
	wsID, err := s.resolveMemberWorkspaceID(ctx, wsID, userID)
	if err != nil {
		return nil, err
	}
	prov, err := s.provider(provider)
	if err != nil {
		return nil, err
	}

	connID := s.firstConnectionIDForWorkspace(ctx, wsID, userID, provider)
	bindSource := "manual"
	var unionID, email string
	if strings.TrimSpace(manualUserKey) == "" {
		_ = s.pool.QueryRow(ctx, `
			SELECT COALESCE(external_meta->>'union_id', ''), COALESCE(external_meta->>'email', '')
			FROM pm_user_binding
			WHERE user_id = $1::uuid AND provider = $2 AND workspace_id IS NULL LIMIT 1
		`, userID, provider).Scan(&unionID, &email)
		if unionID == "" && provider == "feishu_project" {
			_ = s.pool.QueryRow(ctx, `
				SELECT config->>'union_id' FROM channel_user_binding
				WHERE user_id = $1::uuid AND channel_type = 'feishu' LIMIT 1
			`, userID).Scan(&unionID)
			if unionID != "" {
				bindSource = "lark_channel"
			}
		} else if unionID != "" {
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
		cfg, _, loadErr := s.loadConnectionAndProviderForMember(ctx, wsID, userID, connID)
		if loadErr != nil {
			return nil, loadErr
		}
		extID, meta, err = prov.ResolveUserIdentity(ctx, cfg, "", unionID, email, manualUserKey)
		if err != nil {
			return nil, err
		}
	} else {
		if strings.TrimSpace(manualUserKey) == "" {
			return nil, fmt.Errorf("请先绑定应用实例，或手动输入 user_key")
		}
		extID = strings.TrimSpace(manualUserKey)
		meta = map[string]any{"source": "manual", "user_key": extID}
	}

	now := time.Now().UTC()
	id := dbid.NewV7()
	_, err = s.pool.Exec(ctx, `
		INSERT INTO pm_user_binding (id, workspace_id, user_id, provider, external_user_id, external_meta, bind_source, updated_at)
		VALUES ($1, NULL, $2::uuid, $3, $4, $5::jsonb, $6, $7)
		ON CONFLICT (user_id, provider) WHERE workspace_id IS NULL
		DO UPDATE SET external_user_id = EXCLUDED.external_user_id, external_meta = EXCLUDED.external_meta, bind_source = EXCLUDED.bind_source, updated_at = EXCLUDED.updated_at
	`, id, userID, provider, extID, marshalJSONString(meta, "{}"), bindSource, now)
	if err != nil {
		return nil, err
	}
	return s.GetUserBinding(ctx, userID, provider)
}

func (s *Service) DeleteUserBinding(ctx context.Context, userID, provider string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM pm_user_binding WHERE user_id = $1::uuid AND provider = $2 AND workspace_id IS NULL`, userID, provider)
	return err
}

func (s *Service) lookupUserExternalID(ctx context.Context, userID, provider string) string {
	var extID string
	_ = s.pool.QueryRow(ctx, `SELECT external_user_id FROM pm_user_binding WHERE user_id = $1::uuid AND provider = $2 AND workspace_id IS NULL LIMIT 1`, userID, provider).Scan(&extID)
	return extID
}

func (s *Service) lookupUserExternalIDReverse(ctx context.Context, providerID, externalUserID string) string {
	var uid string
	_ = s.pool.QueryRow(ctx, `SELECT user_id::text FROM pm_user_binding WHERE provider = $1 AND external_user_id = $2 AND workspace_id IS NULL LIMIT 1`, providerID, externalUserID).Scan(&uid)
	return uid
}

func (s *Service) GetIssueDetail(ctx context.Context, wsID, userID, issueID string, refreshWorkflow bool) (*IssueDetailView, error) {
	view := &IssueDetailView{
		IssueID:              issueID,
		Nodes:                []CanonicalWorkflowNode{},
		AvailableTransitions: []RemoteTransition{},
	}
	var connID string
	var fieldsRaw, wfModesRaw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT l.connection_id::text, c.provider, COALESCE(ps.sync_direction, ''), l.external_project_key, l.external_issue_type,
		       l.external_issue_id, COALESCE(l.external_node_id, ''), l.external_url, l.sync_status, l.sync_error,
		       l.remote_updated_at, l.remote_fields, COALESCE(ps.workflow_mode_by_type, '{}'::jsonb)
		FROM pm_issue_link l
		JOIN pm_connection c ON c.id = l.connection_id
		LEFT JOIN pm_project_sync ps ON ps.connection_id = l.connection_id
			AND ps.external_project_key = l.external_project_key
			AND ps.target_workspace_id = l.workspace_id
		WHERE l.issue_id = $1::uuid AND l.workspace_id = $2::uuid
		LIMIT 1
	`, issueID, wsID).Scan(&connID, &view.Provider, &view.SyncDirection, &view.ExternalProjectKey, &view.ExternalIssueType,
		&view.ExternalIssueID, &view.ExternalNodeID, &view.ExternalURL, &view.SyncStatus, &view.SyncError,
		&view.RemoteUpdatedAt, &fieldsRaw, &wfModesRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		return view, nil
	}
	if err != nil {
		return nil, err
	}
	view.Linked = true
	_ = json.Unmarshal(fieldsRaw, &view.RemoteFields)

	wfModes := map[string]string{}
	_ = json.Unmarshal(wfModesRaw, &wfModes)
	view.WorkflowMode = wfModes[view.ExternalIssueType]
	if view.WorkflowMode == "" {
		if view.ExternalIssueType == "issue" {
			view.WorkflowMode = "state_machine"
		} else {
			view.WorkflowMode = "dag_nodes"
		}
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
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if (refreshWorkflow || len(view.Nodes) == 0) && view.ExternalNodeID == "" && userID != "" {
		if actorExtID := strings.TrimSpace(s.lookupUserExternalID(ctx, userID, view.Provider)); actorExtID != "" {
			if cfg, prov, loadErr := s.loadConnectionAndProvider(ctx, "", connID); loadErr == nil {
				if snap, qErr := prov.QueryWorkflow(ctx, cfg, actorExtID, view.ExternalProjectKey, view.ExternalIssueType, view.ExternalIssueID, view.WorkflowMode); qErr == nil && snap != nil {
					if snap.FlowMode != "" {
						view.WorkflowMode = snap.FlowMode
					}
					if len(snap.Nodes) > 0 {
						_ = s.replaceWorkflowNodes(ctx, issueID, snap.Nodes)
						view.Nodes = snap.Nodes
					}
					view.CurrentStateKey = snap.CurrentStateKey
					view.CurrentStateName = snap.CurrentStateName
					if snap.AvailableTransitions != nil {
						view.AvailableTransitions = snap.AvailableTransitions
					}
				}
			}
		}
	}
	return view, nil
}

func (s *Service) TransitionIssue(ctx context.Context, wsID, userID, issueID string, req TransitionRequest) (*IssueDetailView, error) {
	var connID, providerID string
	err := s.pool.QueryRow(ctx, `
		SELECT l.connection_id::text, c.provider, l.external_project_key, l.external_issue_type, l.external_issue_id
		FROM pm_issue_link l
		JOIN pm_connection c ON c.id = l.connection_id
		WHERE l.issue_id = $1::uuid AND l.workspace_id = $2::uuid
	`, issueID, wsID).Scan(&connID, &providerID, &req.ExternalProjectKey, &req.ExternalIssueType, &req.ExternalIssueID)
	if err != nil {
		return nil, fmt.Errorf("issue is not linked to an external PM project: %w", err)
	}
	cfg, prov, err := s.loadConnectionAndProvider(ctx, "", connID)
	if err != nil {
		return nil, err
	}
	actorExtID := s.lookupUserExternalID(ctx, userID, providerID)
	if actorExtID == "" {
		return nil, &TransitionValidationError{
			Message: "请先绑定你的外部账号后再推进工作流",
			Code:    "user_not_bound",
		}
	}
	if req.IdempotencyKey == "" {
		req.IdempotencyKey = uuidString(dbid.NewV7())
	}

	var res *TransitionResult
	if req.Action == "transition_state" {
		res, err = prov.PushStatus(ctx, cfg, actorExtID, req)
	} else {
		res, err = prov.PushTransition(ctx, cfg, actorExtID, req)
	}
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

	nextStatus := s.inboundStatusForIssue(ctx, connID, req.ExternalProjectKey, req.ExternalIssueType, res.RemoteStatus, res.Nodes)
	_, _ = s.pool.Exec(ctx, `UPDATE issue SET status = $2, updated_at = NOW() WHERE id = $1::uuid`, issueID, nextStatus)
	_, _ = s.pool.Exec(ctx, `UPDATE pm_issue_link SET remote_updated_at = $2, last_sync_origin = 'local', last_local_pushed_at = NOW(), sync_status = 'synced', sync_error = '', updated_at = NOW() WHERE issue_id = $1::uuid`, issueID, res.RemoteUpdatedAt)

	return s.GetIssueDetail(ctx, wsID, userID, issueID, true)
}

func (s *Service) ListSyncLogs(ctx context.Context, wsID, userID, syncID string) ([]SyncLogView, error) {
	if _, err := s.resolveMemberWorkspaceID(ctx, wsID, userID); err != nil {
		return nil, err
	}
	var targetWSID, createdBy string
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(target_workspace_id::text, ''), COALESCE(created_by::text, '')
		FROM pm_project_sync WHERE id = $1::uuid
	`, syncID).Scan(&targetWSID, &createdBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, pgx.ErrNoRows
	}
	if err != nil {
		return nil, err
	}
	if createdBy != userID && !s.isWorkspaceMember(ctx, targetWSID, userID) {
		return nil, ErrForbidden
	}
	rows, err := s.pool.Query(ctx, `
		SELECT l.id::text, l.direction, l.event_type, l.entity_type, l.entity_id,
		       l.external_id, COALESCE(u.name, u.email, ''), l.status, l.message,
		       l.duration_ms, l.created_at
		FROM pm_sync_log l
		LEFT JOIN "user" u ON u.id = l.actor_user_id
		WHERE l.project_sync_id = $1::uuid
		ORDER BY l.created_at DESC
		LIMIT 30
	`, syncID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SyncLogView{}
	for rows.Next() {
		var v SyncLogView
		if err := rows.Scan(&v.ID, &v.Direction, &v.EventType, &v.EntityType, &v.EntityID,
			&v.ExternalID, &v.ActorName, &v.Status, &v.Message, &v.DurationMs, &v.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Service) inboundStatusForIssue(ctx context.Context, connID, projectKey, issueType, remoteStatus string, nodes []CanonicalWorkflowNode) string {
	var stRaw []byte
	_ = s.pool.QueryRow(ctx, `SELECT status_mapping FROM pm_project_sync WHERE connection_id = $1::uuid AND external_project_key = $2`, connID, projectKey).Scan(&stRaw)
	statusMap := map[string]TypeStatusMapping{}
	_ = json.Unmarshal(stRaw, &statusMap)
	return mapStatusTyped(statusMap, CanonicalWorkItemDelta{ExternalIssueType: issueType, RemoteStatus: remoteStatus, Nodes: nodes})
}

func hashDelta(d CanonicalWorkItemDelta) string {
	raw, _ := json.Marshal(d)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func mapStatusTyped(statusMap map[string]TypeStatusMapping, delta CanonicalWorkItemDelta) string {
	if tm, ok := statusMap[delta.ExternalIssueType]; ok {
		if mapped, ok := tm.Inbound[delta.RemoteStatus]; ok && mapped != "" {
			return mapped
		}
	}
	if len(delta.Nodes) > 0 {
		allDone := true
		anyInProgress := false
		for _, n := range delta.Nodes {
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
	switch strings.ToLower(delta.RemoteStatus) {
	case "done", "closed", "completed", "resolved":
		return "done"
	case "in_progress", "doing", "processing", "fixing":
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
