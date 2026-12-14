package handler

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestHandler_AddSyncedWorkspaceMember(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	suffix := uuid.NewString()[:8]
	wsID := dbfx.Workspace(t, "PM Sync Add "+suffix, "pm-sync-add-"+suffix)
	dbfx.Cleanup(t, `DELETE FROM member WHERE workspace_id = $1`, wsID)

	ownerID := dbfx.User(t, "Sync Owner", "pm-owner-"+suffix+"@codeopc.ai")
	adminID := dbfx.User(t, "Sync Admin", "pm-admin-"+suffix+"@codeopc.ai")
	joinerID := dbfx.User(t, "Sync Joiner", "pm-joiner-"+suffix+"@codeopc.ai")
	dbfx.Member(t, wsID, ownerID, "owner")
	dbfx.Member(t, wsID, adminID, "admin")

	if err := testHandler.AddSyncedWorkspaceMember(ctx, wsID, joinerID, ownerID); err != nil {
		t.Fatalf("AddSyncedWorkspaceMember joiner failed: %v", err)
	}

	var role string
	dbfx.QueryRow(t, `SELECT role FROM member WHERE workspace_id = $1 AND user_id = $2`, wsID, joinerID).Scan(&role)
	if role != "member" {
		t.Fatalf("joined member role = %q, want member", role)
	}

	var onboarded bool
	dbfx.QueryRow(t, `SELECT onboarded_at IS NOT NULL FROM "user" WHERE id = $1`, joinerID).Scan(&onboarded)
	if !onboarded {
		t.Fatal("expected MarkUserOnboarded to set onboarded_at")
	}

	// Idempotent repeat call keeps membership intact.
	if err := testHandler.AddSyncedWorkspaceMember(ctx, wsID, joinerID, ownerID); err != nil {
		t.Fatalf("repeat AddSyncedWorkspaceMember failed: %v", err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM member WHERE workspace_id = $1 AND user_id = $2`, wsID, joinerID); n != 1 {
		t.Fatalf("member count = %d, want 1", n)
	}

	// Must never downgrade existing owner or admin.
	if err := testHandler.AddSyncedWorkspaceMember(ctx, wsID, ownerID, ownerID); err != nil {
		t.Fatalf("AddSyncedWorkspaceMember owner failed: %v", err)
	}
	if err := testHandler.AddSyncedWorkspaceMember(ctx, wsID, adminID, ownerID); err != nil {
		t.Fatalf("AddSyncedWorkspaceMember admin failed: %v", err)
	}
	var ownerRole, adminRole string
	dbfx.QueryRow(t, `SELECT role FROM member WHERE workspace_id = $1 AND user_id = $2`, wsID, ownerID).Scan(&ownerRole)
	dbfx.QueryRow(t, `SELECT role FROM member WHERE workspace_id = $1 AND user_id = $2`, wsID, adminID).Scan(&adminRole)
	if ownerRole != "owner" || adminRole != "admin" {
		t.Fatalf("roles mutated unexpectedly: owner=%q admin=%q", ownerRole, adminRole)
	}
}

func TestHandler_RemoveSyncedWorkspaceMember(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	suffix := uuid.NewString()[:8]
	wsID := dbfx.Workspace(t, "PM Sync Remove "+suffix, "pm-sync-rm-"+suffix)
	dbfx.Cleanup(t, `DELETE FROM project_member WHERE workspace_id = $1`, wsID)
	dbfx.Cleanup(t, `DELETE FROM project WHERE workspace_id = $1`, wsID)
	dbfx.Cleanup(t, `DELETE FROM member WHERE workspace_id = $1`, wsID)

	ownerID := dbfx.User(t, "Sync Owner", "pm-rm-owner-"+suffix+"@codeopc.ai")
	adminID := dbfx.User(t, "Sync Admin", "pm-rm-admin-"+suffix+"@codeopc.ai")
	memberUserID := dbfx.User(t, "Sync Regular", "pm-rm-mem-"+suffix+"@codeopc.ai")
	ownerMemberID := dbfx.Member(t, wsID, ownerID, "owner")
	adminMemberID := dbfx.Member(t, wsID, adminID, "admin")
	regularMemberID := dbfx.Member(t, wsID, memberUserID, "member")

	projectID := dbfx.Project(t, "Sync Project "+suffix, testutil.Cols{"workspace_id": wsID})
	dbfx.Insert(t, "project_member", testutil.Cols{
		"workspace_id": wsID,
		"project_id":   projectID,
		"user_id":      memberUserID,
		"added_by":     ownerID,
	})

	if err := testHandler.RemoveSyncedWorkspaceMember(ctx, wsID, memberUserID, regularMemberID, ownerID); err != nil {
		t.Fatalf("RemoveSyncedWorkspaceMember regular failed: %v", err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM member WHERE workspace_id = $1 AND user_id = $2`, wsID, memberUserID); n != 0 {
		t.Fatalf("regular member still exists after removal (count=%d)", n)
	}
	if pmCount := dbfx.Count(t, `SELECT count(*) FROM project_member WHERE workspace_id = $1 AND user_id = $2`, wsID, memberUserID); pmCount != 0 {
		t.Fatalf("project_member count = %d, want 0 after revocation cleanup", pmCount)
	}

	// Defense in depth: owner and admin cannot be removed even if passed directly.
	if err := testHandler.RemoveSyncedWorkspaceMember(ctx, wsID, ownerID, ownerMemberID, ownerID); err != nil {
		t.Fatalf("RemoveSyncedWorkspaceMember owner returned error: %v", err)
	}
	if err := testHandler.RemoveSyncedWorkspaceMember(ctx, wsID, adminID, adminMemberID, ownerID); err != nil {
		t.Fatalf("RemoveSyncedWorkspaceMember admin returned error: %v", err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM member WHERE workspace_id = $1 AND user_id IN ($2, $3)`, wsID, ownerID, adminID); n != 2 {
		t.Fatalf("owner/admin count = %d, want 2", n)
	}
}
