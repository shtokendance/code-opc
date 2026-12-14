package pm

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"
)

// UnassignedMemberSentinel explicitly marks an external user as manually unassigned in overrides.
const UnassignedMemberSentinel = "__unassigned__"

// WorkspaceMemberManager adds and removes CodeOPC workspace members during PM sync.
type WorkspaceMemberManager interface {
	AddSyncedWorkspaceMember(ctx context.Context, workspaceID, userID, actorUserID string) error
	RemoveSyncedWorkspaceMember(ctx context.Context, workspaceID, userID, memberID, actorUserID string) error
}

type workspaceMemberRecord struct {
	MemberID string
	UserID   string
	Role     string
}

type workspaceMemberSyncDiff struct {
	ToAdd    []string
	ToRemove []workspaceMemberRecord
}

func resolveRemoteMemberUserID(
	m ExternalUser,
	overrides map[string]string,
	validUsers map[string]bool,
	boundMap map[string]string,
	emailMap map[string]string,
) (localUserID string, viaEmail bool) {
	if raw := strings.TrimSpace(overrides[m.ExternalUserID]); raw != "" {
		if raw == UnassignedMemberSentinel {
			return "", false
		}
		if u, err := parseUUID(raw); err == nil && u.Valid {
			canonical := uuidString(u)
			if validUsers[canonical] {
				return canonical, false
			}
		}
	}
	if bound := strings.TrimSpace(boundMap[m.ExternalUserID]); bound != "" {
		return bound, false
	}
	if email := strings.ToLower(strings.TrimSpace(m.Email)); email != "" {
		if uid := strings.TrimSpace(emailMap[email]); uid != "" {
			return uid, true
		}
	}
	return "", false
}

func computeWorkspaceMemberSyncDiff(
	current []workspaceMemberRecord,
	desiredUserIDs, protectedUserIDs map[string]bool,
	allowRemovals bool,
) workspaceMemberSyncDiff {
	existingSet := make(map[string]bool, len(current))
	for _, m := range current {
		if m.UserID != "" {
			existingSet[m.UserID] = true
		}
	}

	var diff workspaceMemberSyncDiff
	for uid, want := range desiredUserIDs {
		if !want || uid == "" || existingSet[uid] {
			continue
		}
		diff.ToAdd = append(diff.ToAdd, uid)
	}
	sort.Strings(diff.ToAdd)

	if !allowRemovals {
		return diff
	}
	for _, m := range current {
		if m.UserID == "" || m.MemberID == "" {
			continue
		}
		if m.Role == "owner" || m.Role == "admin" {
			continue
		}
		if protectedUserIDs[m.UserID] || desiredUserIDs[m.UserID] {
			continue
		}
		diff.ToRemove = append(diff.ToRemove, m)
	}
	sort.Slice(diff.ToRemove, func(i, j int) bool {
		return diff.ToRemove[i].UserID < diff.ToRemove[j].UserID
	})
	return diff
}

func (s *Service) syncWorkspaceMembers(
	ctx context.Context,
	syncID, wsID, connID, actorID, providerID, extProjectKey string,
	memberMap MemberMappingConfig,
	syncOpts SyncOptionsConfig,
	protectedUserIDs ...string,
) (map[string]string, error) {
	if s.pool == nil || wsID == "" || !syncOpts.ShouldSyncMembers() {
		return nil, nil
	}
	started := time.Now()
	cfg, prov, err := s.loadConnectionAndProvider(ctx, "", connID)
	if err != nil {
		s.recordInboundSyncLog(ctx, wsID, syncID, "member:sync", "member", wsID, "", actorID, "failed", err.Error(), started)
		return nil, err
	}
	uk, err := s.requireActorUserKey(ctx, actorID, providerID)
	if err != nil {
		s.recordInboundSyncLog(ctx, wsID, syncID, "member:sync", "member", wsID, "", actorID, "failed", err.Error(), started)
		return nil, err
	}

	dir, err := prov.ListSpaceMemberDirectory(ctx, cfg, uk, extProjectKey)
	if err != nil {
		s.recordInboundSyncLog(ctx, wsID, syncID, "member:sync", "member", wsID, "", actorID, "failed", err.Error(), started)
		return nil, err
	}
	if dir == nil {
		dir = &SpaceMemberDirectory{}
	}

	extKeys := make([]string, 0, len(dir.Members))
	extKeySet := make(map[string]bool, len(dir.Members))
	emails := make([]string, 0, len(dir.Members))
	emailSet := make(map[string]bool, len(dir.Members))
	for _, m := range dir.Members {
		if m.ExternalUserID != "" && !extKeySet[m.ExternalUserID] {
			extKeySet[m.ExternalUserID] = true
			extKeys = append(extKeys, m.ExternalUserID)
		}
		if email := strings.ToLower(strings.TrimSpace(m.Email)); email != "" && !emailSet[email] {
			emailSet[email] = true
			emails = append(emails, email)
		}
	}

	overrideIDs := make([]string, 0, len(memberMap.Overrides))
	overrideIDSet := make(map[string]bool, len(memberMap.Overrides))
	for _, rawUID := range memberMap.Overrides {
		if u, uErr := parseUUID(rawUID); uErr == nil && u.Valid {
			canonical := uuidString(u)
			if !overrideIDSet[canonical] {
				overrideIDSet[canonical] = true
				overrideIDs = append(overrideIDs, canonical)
			}
		}
	}

	boundMap := make(map[string]string)
	if len(extKeys) > 0 {
		rows, qErr := s.pool.Query(ctx, `
			SELECT b.external_user_id, b.user_id::text
			FROM pm_user_binding b
			JOIN "user" u ON u.id = b.user_id
			WHERE b.provider = $1
			  AND b.workspace_id IS NULL
			  AND u.deleted_at IS NULL
			  AND b.external_user_id = ANY($2::text[])
		`, cfg.Provider, extKeys)
		if qErr != nil {
			return nil, qErr
		}
		for rows.Next() {
			var extID, uid string
			if scanErr := rows.Scan(&extID, &uid); scanErr == nil {
				boundMap[extID] = uid
			}
		}
		if rowErr := rows.Err(); rowErr != nil {
			rows.Close()
			return nil, rowErr
		}
		rows.Close()
	}

	emailMap := make(map[string]string)
	if len(emails) > 0 {
		rows, qErr := s.pool.Query(ctx, `
			SELECT lower(trim(u.email)), u.id::text
			FROM "user" u
			WHERE u.deleted_at IS NULL
			  AND COALESCE(trim(u.email), '') <> ''
			  AND lower(trim(u.email)) = ANY($1::text[])
			ORDER BY u.created_at ASC
		`, emails)
		if qErr != nil {
			return nil, qErr
		}
		for rows.Next() {
			var email, uid string
			if scanErr := rows.Scan(&email, &uid); scanErr == nil {
				if _, exists := emailMap[email]; !exists {
					emailMap[email] = uid
				}
			}
		}
		if rowErr := rows.Err(); rowErr != nil {
			rows.Close()
			return nil, rowErr
		}
		rows.Close()
	}

	validUsers := make(map[string]bool)
	if len(overrideIDs) > 0 {
		rows, qErr := s.pool.Query(ctx, `
			SELECT u.id::text
			FROM "user" u
			WHERE u.deleted_at IS NULL
			  AND u.id = ANY($1::uuid[])
		`, overrideIDs)
		if qErr != nil {
			return nil, qErr
		}
		for rows.Next() {
			var uid string
			if scanErr := rows.Scan(&uid); scanErr == nil {
				validUsers[uid] = true
			}
		}
		if rowErr := rows.Err(); rowErr != nil {
			rows.Close()
			return nil, rowErr
		}
		rows.Close()
	}

	desiredUserIDs := make(map[string]bool)
	extIDByUserID := make(map[string]string)
	emailResolved := make(map[string]string)
	for _, m := range dir.Members {
		uid, viaEmail := resolveRemoteMemberUserID(m, memberMap.Overrides, validUsers, boundMap, emailMap)
		if uid == "" {
			continue
		}
		desiredUserIDs[uid] = true
		if _, exists := extIDByUserID[uid]; !exists && m.ExternalUserID != "" {
			extIDByUserID[uid] = m.ExternalUserID
		}
		if viaEmail && m.ExternalUserID != "" {
			emailResolved[m.ExternalUserID] = uid
		}
	}

	// Only include manual overrides missing from dir.Members when the remote list is partial;
	// authoritative directories define exact membership for mirror removals.
	if !dir.Authoritative {
		for extID, rawUID := range memberMap.Overrides {
			if u, uErr := parseUUID(rawUID); uErr == nil && u.Valid {
				canonical := uuidString(u)
				if validUsers[canonical] {
					desiredUserIDs[canonical] = true
					if _, exists := extIDByUserID[canonical]; !exists && extID != "" {
						extIDByUserID[canonical] = extID
					}
				}
			}
		}
	}

	memRows, qErr := s.pool.Query(ctx, `
		SELECT id::text, user_id::text, role
		FROM member
		WHERE workspace_id = $1::uuid
	`, wsID)
	if qErr != nil {
		return nil, qErr
	}
	current := make([]workspaceMemberRecord, 0)
	for memRows.Next() {
		var rec workspaceMemberRecord
		if scanErr := memRows.Scan(&rec.MemberID, &rec.UserID, &rec.Role); scanErr == nil {
			current = append(current, rec)
		}
	}
	if rowErr := memRows.Err(); rowErr != nil {
		memRows.Close()
		return nil, rowErr
	}
	memRows.Close()

	protectedSet := make(map[string]bool)
	for _, pid := range append([]string{actorID}, protectedUserIDs...) {
		if u, uErr := parseUUID(pid); uErr == nil && u.Valid {
			protectedSet[uuidString(u)] = true
		} else if trimmed := strings.TrimSpace(pid); trimmed != "" {
			protectedSet[trimmed] = true
		}
	}

	if !dir.Authoritative {
		slog.Warn("pm: skipping workspace member removals because remote directory is not authoritative",
			"workspace_id", wsID, "project_key", extProjectKey, "remote_count", len(dir.Members))
	}

	diff := computeWorkspaceMemberSyncDiff(current, desiredUserIDs, protectedSet, dir.Authoritative)
	if len(diff.ToAdd) == 0 && len(diff.ToRemove) == 0 {
		return emailResolved, nil
	}
	if s.memberMgr == nil {
		return emailResolved, fmt.Errorf("workspace member manager is not configured")
	}

	for _, uid := range diff.ToAdd {
		opStart := time.Now()
		if addErr := s.memberMgr.AddSyncedWorkspaceMember(ctx, wsID, uid, actorID); addErr != nil {
			slog.Warn("pm: add synced workspace member failed", "workspace_id", wsID, "user_id", uid, "error", addErr)
			s.recordInboundSyncLog(ctx, wsID, syncID, "member:added", "member", uid, extIDByUserID[uid], actorID, "failed", addErr.Error(), opStart)
			continue
		}
		s.recordInboundSyncLog(ctx, wsID, syncID, "member:added", "member", uid, extIDByUserID[uid], actorID, "success", "", opStart)
	}

	for _, m := range diff.ToRemove {
		opStart := time.Now()
		if remErr := s.memberMgr.RemoveSyncedWorkspaceMember(ctx, wsID, m.UserID, m.MemberID, actorID); remErr != nil {
			slog.Warn("pm: remove synced workspace member failed", "workspace_id", wsID, "user_id", m.UserID, "member_id", m.MemberID, "error", remErr)
			s.recordInboundSyncLog(ctx, wsID, syncID, "member:removed", "member", m.UserID, "", actorID, "failed", remErr.Error(), opStart)
			continue
		}
		s.recordInboundSyncLog(ctx, wsID, syncID, "member:removed", "member", m.UserID, "", actorID, "success", "", opStart)
	}

	return emailResolved, nil
}
