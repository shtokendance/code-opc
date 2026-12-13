package pm

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/multica-ai/multica/server/internal/middleware"
)

// ErrForbidden indicates the authenticated caller lacks required workspace role permissions.
var ErrForbidden = errors.New("仅工作区管理员或所有者可执行此操作")

func (s *Service) requestWorkspaceID(r *http.Request) string {
	if s.queries != nil {
		return strings.TrimSpace(middleware.ResolveWorkspaceIDFromRequest(r, s.queries))
	}
	if id := strings.TrimSpace(middleware.WorkspaceIDFromContext(r.Context())); id != "" {
		return id
	}
	if id := strings.TrimSpace(r.Header.Get("X-Workspace-ID")); id != "" {
		return id
	}
	return strings.TrimSpace(r.URL.Query().Get("workspace_id"))
}

func (s *Service) workspaceRole(ctx context.Context, wsID, userID string) (string, bool) {
	wsID = strings.TrimSpace(wsID)
	userID = strings.TrimSpace(userID)
	if wsID == "" || userID == "" {
		return "", false
	}
	if s.roleLookupFn != nil {
		return s.roleLookupFn(ctx, wsID, userID)
	}
	if s.pool == nil {
		return "", false
	}
	wsUUID, err := parseUUID(wsID)
	if err != nil || !wsUUID.Valid {
		return "", false
	}
	userUUID, err := parseUUID(userID)
	if err != nil || !userUUID.Valid {
		return "", false
	}
	var role string
	if err := s.pool.QueryRow(ctx, `
		SELECT role FROM member WHERE workspace_id = $1::uuid AND user_id = $2::uuid
	`, wsID, userID).Scan(&role); err != nil {
		return "", false
	}
	return role, true
}

func (s *Service) isWorkspaceAdmin(ctx context.Context, wsID, userID string) bool {
	role, ok := s.workspaceRole(ctx, wsID, userID)
	return ok && (role == "owner" || role == "admin")
}

func (s *Service) isAnyWorkspaceAdmin(ctx context.Context, userID string) bool {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return false
	}
	if s.anyAdminFn != nil {
		return s.anyAdminFn(ctx, userID)
	}
	if s.pool == nil {
		return false
	}
	userUUID, err := parseUUID(userID)
	if err != nil || !userUUID.Valid {
		return false
	}
	var exists bool
	_ = s.pool.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM member WHERE user_id = $1::uuid AND role IN ('owner', 'admin'))
	`, userID).Scan(&exists)
	return exists
}

func (s *Service) resolveMemberWorkspaceID(ctx context.Context, requestedWSID, userID string) (string, error) {
	requestedWSID = strings.TrimSpace(requestedWSID)
	if requestedWSID == "" {
		return "", nil
	}
	if !s.isWorkspaceMember(ctx, requestedWSID, userID) {
		return "", ErrForbidden
	}
	return requestedWSID, nil
}

func (s *Service) requireWorkspaceAdmin(ctx context.Context, requestedWSID, userID string) (string, error) {
	requestedWSID = strings.TrimSpace(requestedWSID)
	if requestedWSID != "" {
		if !s.isWorkspaceAdmin(ctx, requestedWSID, userID) {
			return "", ErrForbidden
		}
		return requestedWSID, nil
	}
	if !s.isAnyWorkspaceAdmin(ctx, userID) {
		return "", ErrForbidden
	}
	return "", nil
}

func (s *Service) canViewConnection(ctx context.Context, wsID, userID, connID string) bool {
	if s.pool == nil {
		return false
	}
	connUUID, err := parseUUID(connID)
	if err != nil || !connUUID.Valid {
		return false
	}
	userUUID, err := parseUUID(userID)
	if err != nil || !userUUID.Valid {
		return false
	}
	var allowed bool
	if wsID != "" {
		wsUUID, err := parseUUID(wsID)
		if err != nil || !wsUUID.Valid {
			return false
		}
		isAdmin := s.isWorkspaceAdmin(ctx, wsID, userID)
		_ = s.pool.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM pm_connection c
				WHERE c.id = $1::uuid AND (
					c.workspace_id = $2::uuid
					OR EXISTS(SELECT 1 FROM pm_project_sync ps WHERE ps.connection_id = c.id AND ps.target_workspace_id = $2::uuid)
					OR ($4::boolean AND c.created_by = $3::uuid)
				)
			)
		`, connID, wsID, userID, isAdmin).Scan(&allowed)
		return allowed
	}
	_ = s.pool.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM pm_connection c
			WHERE c.id = $1::uuid AND (
				c.created_by = $2::uuid
				OR EXISTS(
					SELECT 1 FROM pm_project_sync ps
					JOIN member m ON m.workspace_id = ps.target_workspace_id
					WHERE ps.connection_id = c.id AND m.user_id = $2::uuid
				)
				OR EXISTS(
					SELECT 1 FROM member m
					WHERE m.workspace_id = c.workspace_id AND m.user_id = $2::uuid
				)
			)
		)
	`, connID, userID).Scan(&allowed)
	return allowed
}

func (s *Service) canManageConnection(ctx context.Context, wsID, userID, connID string) bool {
	if s.pool == nil {
		return false
	}
	connUUID, err := parseUUID(connID)
	if err != nil || !connUUID.Valid {
		return false
	}
	userUUID, err := parseUUID(userID)
	if err != nil || !userUUID.Valid {
		return false
	}
	var createdBy, connWSID string
	err = s.pool.QueryRow(ctx, `
		SELECT COALESCE(created_by::text, ''), COALESCE(workspace_id::text, '')
		FROM pm_connection WHERE id = $1::uuid
	`, connID).Scan(&createdBy, &connWSID)
	if err != nil {
		return false
	}
	if createdBy == userID {
		return true
	}
	if connWSID != "" && s.isWorkspaceAdmin(ctx, connWSID, userID) {
		return true
	}
	if connWSID == "" && wsID != "" && s.isWorkspaceAdmin(ctx, wsID, userID) {
		var linked bool
		_ = s.pool.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM pm_project_sync ps WHERE ps.connection_id = $1::uuid AND ps.target_workspace_id = $2::uuid)
		`, connID, wsID).Scan(&linked)
		if linked {
			return true
		}
	}
	return false
}

func (s *Service) canDeleteConnection(ctx context.Context, wsID, userID, connID string) bool {
	if !s.canManageConnection(ctx, wsID, userID, connID) {
		return false
	}
	var createdBy, connWSID string
	if err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(created_by::text, ''), COALESCE(workspace_id::text, '')
		FROM pm_connection WHERE id = $1::uuid
	`, connID).Scan(&createdBy, &connWSID); err != nil {
		return false
	}
	if createdBy == userID || (connWSID != "" && connWSID == wsID) {
		return true
	}
	var hasUnmanagedSync bool
	_ = s.pool.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM pm_project_sync ps
			WHERE ps.connection_id = $1::uuid
			  AND NOT EXISTS(
				SELECT 1 FROM member m
				WHERE m.workspace_id = ps.target_workspace_id
				  AND m.user_id = $2::uuid
				  AND m.role IN ('owner', 'admin')
			  )
		)
	`, connID, userID).Scan(&hasUnmanagedSync)
	return !hasUnmanagedSync
}

func (s *Service) firstConnectionIDForWorkspace(ctx context.Context, wsID, userID, providerID string) string {
	if s.pool == nil {
		return ""
	}
	userUUID, err := parseUUID(userID)
	if err != nil || !userUUID.Valid {
		return ""
	}
	var connID string
	if wsID != "" {
		wsUUID, err := parseUUID(wsID)
		if err != nil || !wsUUID.Valid {
			return ""
		}
		if s.isWorkspaceAdmin(ctx, wsID, userID) {
			_ = s.pool.QueryRow(ctx, `
				SELECT c.id::text FROM pm_connection c
				WHERE c.provider = $3 AND (
					c.workspace_id = $1::uuid
					OR EXISTS(SELECT 1 FROM pm_project_sync ps WHERE ps.connection_id = c.id AND ps.target_workspace_id = $1::uuid)
					OR c.created_by = $2::uuid
				)
				ORDER BY CASE
					WHEN c.workspace_id = $1::uuid OR EXISTS(SELECT 1 FROM pm_project_sync ps WHERE ps.connection_id = c.id AND ps.target_workspace_id = $1::uuid) THEN 0
					ELSE 1
				END, c.created_at ASC
				LIMIT 1
			`, wsID, userID, providerID).Scan(&connID)
			return connID
		}
		_ = s.pool.QueryRow(ctx, `
			SELECT c.id::text FROM pm_connection c
			WHERE c.provider = $2 AND (
				c.workspace_id = $1::uuid
				OR EXISTS(SELECT 1 FROM pm_project_sync ps WHERE ps.connection_id = c.id AND ps.target_workspace_id = $1::uuid)
			)
			ORDER BY c.created_at ASC
			LIMIT 1
		`, wsID, providerID).Scan(&connID)
		return connID
	}
	_ = s.pool.QueryRow(ctx, `
		SELECT c.id::text FROM pm_connection c
		WHERE c.provider = $2 AND (
			c.created_by = $1::uuid
			OR EXISTS(
				SELECT 1 FROM pm_project_sync ps
				JOIN member m ON m.workspace_id = ps.target_workspace_id
				WHERE ps.connection_id = c.id AND m.user_id = $1::uuid
			)
			OR EXISTS(
				SELECT 1 FROM member m
				WHERE m.workspace_id = c.workspace_id AND m.user_id = $1::uuid
			)
		)
		ORDER BY CASE WHEN c.created_by = $1::uuid THEN 0 ELSE 1 END, c.created_at ASC
		LIMIT 1
	`, userID, providerID).Scan(&connID)
	return connID
}

func (s *Service) loadConnectionAndProviderForMember(ctx context.Context, wsID, userID, connID string) (ConnectionConfig, PMProvider, error) {
	if userID != "" && !s.canViewConnection(ctx, wsID, userID, connID) {
		return ConnectionConfig{}, nil, ErrForbidden
	}
	return s.loadConnectionAndProvider(ctx, "", connID)
}
