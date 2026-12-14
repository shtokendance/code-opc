package handler

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// AddSyncedWorkspaceMember ensures userID is a member of workspaceID with at
// least role "member" (preserving any higher existing role such as owner/admin).
func (h *Handler) AddSyncedWorkspaceMember(ctx context.Context, workspaceID, userID, actorUserID string) error {
	if h == nil || h.TxStarter == nil || h.Queries == nil {
		return errors.New("workspace member manager is not initialized")
	}
	wsUUID, err := util.ParseUUID(workspaceID)
	if err != nil {
		return fmt.Errorf("invalid workspace id %q: %w", workspaceID, err)
	}
	userUUID, err := util.ParseUUID(userID)
	if err != nil {
		return fmt.Errorf("invalid user id %q: %w", userID, err)
	}

	user, err := h.Queries.GetUser(ctx, userUUID)
	if err != nil {
		return fmt.Errorf("load user %q: %w", userID, err)
	}
	if user.DeletedAt.Valid {
		return fmt.Errorf("user %q is deleted", userID)
	}

	memberLimit, err := h.memberLimitFor(ctx, wsUUID, "member", false)
	if err != nil {
		return err
	}

	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)

	if err := memberLimit.lock(ctx, qtx); err != nil {
		return err
	}

	if _, err := qtx.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{
		UserID:      userUUID,
		WorkspaceID: wsUUID,
	}); err == nil {
		return nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}

	limitAdmission, err := memberLimit.admit(ctx, qtx)
	if err != nil {
		_ = tx.Rollback(ctx)
		if isLimitReached(err) {
			limitAdmission.record(ctx)
		}
		return err
	}

	member, err := qtx.CreateMember(ctx, db.CreateMemberParams{
		WorkspaceID: wsUUID,
		UserID:      userUUID,
		Role:        "member",
	})
	if err != nil {
		if isUniqueViolation(err) {
			return nil
		}
		if isNotFound(err) {
			return fmt.Errorf("workspace %q is unavailable or pending deletion", workspaceID)
		}
		return err
	}

	if _, err := qtx.MarkUserOnboarded(ctx, user.ID); err != nil {
		return fmt.Errorf("mark user onboarded: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return err
	}
	limitAdmission.record(ctx)

	actorID := strings.TrimSpace(actorUserID)
	if actorID == "" {
		actorID = userID
	}
	if h.Bus != nil {
		payload := map[string]any{"member": h.memberWithUserResponse(member, user)}
		if ws, err := h.Queries.GetWorkspace(ctx, wsUUID); err == nil {
			payload["workspace_name"] = ws.Name
		}
		h.publish(protocol.EventMemberAdded, workspaceID, "member", actorID, payload)
	}
	h.notifyDaemonWorkspacesChanged(userID)
	return nil
}

// RemoveSyncedWorkspaceMember removes a non-owner/non-admin member via the full
// member revocation flow (runtime/agent teardown, project cleanup, cache
// invalidation, and realtime broadcast).
func (h *Handler) RemoveSyncedWorkspaceMember(ctx context.Context, workspaceID, userID, memberID, actorUserID string) error {
	if h == nil || h.TxStarter == nil || h.Queries == nil {
		return errors.New("workspace member manager is not initialized")
	}
	wsUUID, err := util.ParseUUID(workspaceID)
	if err != nil {
		return fmt.Errorf("invalid workspace id %q: %w", workspaceID, err)
	}
	userUUID, err := util.ParseUUID(userID)
	if err != nil {
		return fmt.Errorf("invalid user id %q: %w", userID, err)
	}
	memberUUID, err := util.ParseUUID(memberID)
	if err != nil {
		return fmt.Errorf("invalid member id %q: %w", memberID, err)
	}

	archivedBy := userUUID
	actorID := userID
	if trimmedActor := strings.TrimSpace(actorUserID); trimmedActor != "" {
		if parsedActor, aErr := util.ParseUUID(trimmedActor); aErr == nil && parsedActor.Valid {
			archivedBy = parsedActor
			actorID = trimmedActor
		}
	}

	target, err := h.Queries.GetMember(ctx, memberUUID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if target.WorkspaceID != wsUUID || target.UserID != userUUID {
		return nil
	}
	if target.Role == "owner" || target.Role == "admin" {
		return nil
	}

	result, err := h.revokeAndRemoveMember(ctx, target.WorkspaceID, target.UserID, target.ID, archivedBy)
	if errors.Is(err, errLastOwner) {
		return nil
	}
	if err != nil {
		return err
	}

	if h.Hub != nil {
		h.Hub.DisconnectMember(workspaceID, userID, memberID)
	}
	h.settleMemberCapacityRelease(ctx, uuid.UUID(target.WorkspaceID.Bytes), uuid.UUID(target.ID.Bytes))
	h.MembershipCache.Invalidate(ctx, userID, workspaceID)

	logRevocation(result, workspaceID, userID)
	if h.Bus != nil {
		h.publishRevocation(ctx, result, workspaceID, "member", actorID)
		h.publish(protocol.EventMemberRemoved, workspaceID, "member", actorID, map[string]any{
			"member_id":    uuidToString(target.ID),
			"workspace_id": workspaceID,
			"user_id":      userID,
		})
	}
	h.notifyDaemonWorkspacesChanged(userID)
	return nil
}
