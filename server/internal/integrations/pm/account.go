package pm

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// TargetWorkspaceView is a CodeOPC workspace the current user can bind a PM space to.
type TargetWorkspaceView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Slug      string `json:"slug"`
	Role      string `json:"role"`
	HasPMSync bool   `json:"has_pm_sync"`
}

// ListTargetWorkspaces returns workspaces where the user is owner/admin, marking those already bound to a PM link.
func (s *Service) ListTargetWorkspaces(ctx context.Context, userID string) ([]TargetWorkspaceView, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT w.id::text, w.name, w.slug, m.role,
		       EXISTS(SELECT 1 FROM pm_project_sync ps WHERE ps.target_workspace_id = w.id) AS has_pm_sync
		FROM workspace w
		JOIN member m ON m.workspace_id = w.id
		WHERE m.user_id = $1::uuid AND m.role IN ('owner', 'admin')
		ORDER BY w.created_at ASC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TargetWorkspaceView{}
	for rows.Next() {
		var v TargetWorkspaceView
		if err := rows.Scan(&v.ID, &v.Name, &v.Slug, &v.Role, &v.HasPMSync); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// resolveTargetWorkspace validates an existing target workspace or provisions a new CodeOPC workspace.
func (s *Service) resolveTargetWorkspace(ctx context.Context, userID string, in *CreateProjectSyncInput) (string, error) {
	if strings.TrimSpace(in.TargetWorkspaceID) != "" && in.TargetWorkspaceID != "__auto__" {
		var role string
		err := s.pool.QueryRow(ctx, `
			SELECT role FROM member WHERE workspace_id = $1::uuid AND user_id = $2::uuid
		`, in.TargetWorkspaceID, userID).Scan(&role)
		if err != nil || (role != "owner" && role != "admin") {
			return "", fmt.Errorf("需要目标工作区的管理员或所有者权限")
		}
		var bound bool
		if err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pm_project_sync WHERE target_workspace_id = $1::uuid)`, in.TargetWorkspaceID).Scan(&bound); err != nil {
			return "", err
		}
		if bound {
			return "", fmt.Errorf("该工作区已设置项目管理插件，请选择其他工作区或新建工作区")
		}
		return in.TargetWorkspaceID, nil
	}

	name := strings.TrimSpace(in.NewWorkspaceName)
	if name == "" {
		name = strings.TrimSpace(in.ExternalProjectName)
	}
	if name == "" {
		name = strings.TrimSpace(in.ExternalProjectKey)
	}
	var dupName bool
	if err := s.pool.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM workspace w JOIN member m ON m.workspace_id = w.id WHERE m.user_id = $1::uuid AND w.name = $2)
	`, userID, name).Scan(&dupName); err == nil && dupName {
		return "", fmt.Errorf("你已存在同名工作区「%s」，请选择已有工作区或修改名称", name)
	}
	u := uuidString(dbid.NewV7())
	slug := "fs-" + strings.ReplaceAll(u[:8], "-", "")
	prefix := "FS" + strings.ToUpper(strings.ReplaceAll(u[9:11], "-", ""))

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	qtx := s.queries.WithTx(tx)
	ws, err := qtx.CreateWorkspace(ctx, db.CreateWorkspaceParams{
		Name:        name,
		Slug:        slug,
		Description: pgtype.Text{String: "从飞书项目空间同步", Valid: true},
		IssuePrefix: prefix,
	})
	if err != nil {
		return "", fmt.Errorf("自动创建工作区失败: %w", err)
	}
	mem, err := qtx.CreateMember(ctx, db.CreateMemberParams{
		WorkspaceID: ws.ID,
		UserID:      parseUUIDMust(userID),
		Role:        "owner",
	})
	if err != nil {
		return "", fmt.Errorf("初始化工作区成员失败: %w", err)
	}
	if err := issuestatus.Ensure(ctx, qtx, ws.ID); err != nil {
		return "", fmt.Errorf("初始化工作区状态失败: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	wsID := uuidString(ws.ID)
	if s.bus != nil {
		s.bus.Publish(events.Event{
			Type:        protocol.EventMemberAdded,
			WorkspaceID: wsID,
			ActorType:   "member",
			ActorID:     userID,
			Payload: map[string]any{
				"member": map[string]any{
					"id":           uuidString(mem.ID),
					"workspace_id": wsID,
					"user_id":      userID,
					"role":         "owner",
				},
				"workspace_name": name,
			},
		})
	}
	return wsID, nil
}

func parseUUIDMust(s string) pgtype.UUID {
	u, err := parseUUID(s)
	if err != nil {
		return pgtype.UUID{}
	}
	return u
}
