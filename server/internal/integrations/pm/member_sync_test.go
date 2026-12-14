package pm

import (
	"reflect"
	"testing"
)

func boolPtr(v bool) *bool { return &v }

func TestSyncOptionsConfig_ShouldSyncMembers(t *testing.T) {
	if !(SyncOptionsConfig{}).ShouldSyncMembers() {
		t.Fatal("nil SyncMembers should default to true")
	}
	if !(SyncOptionsConfig{SyncMembers: boolPtr(true)}).ShouldSyncMembers() {
		t.Fatal("explicit true SyncMembers should return true")
	}
	if (SyncOptionsConfig{SyncMembers: boolPtr(false)}).ShouldSyncMembers() {
		t.Fatal("explicit false SyncMembers should return false")
	}
}

func TestResolveRemoteMemberUserID(t *testing.T) {
	u1 := "01900000-0000-7000-8000-000000000001"
	u2 := "01900000-0000-7000-8000-000000000002"
	u3 := "01900000-0000-7000-8000-000000000003"
	validUsers := map[string]bool{u1: true}
	boundMap := map[string]string{"uk_bound": u2, "uk_both": u2}
	emailMap := map[string]string{"alice@benlai.com": u3, "override@benlai.com": u3}

	t.Run("override takes priority over bound and email", func(t *testing.T) {
		got, viaEmail := resolveRemoteMemberUserID(
			ExternalUser{ExternalUserID: "uk_both", Email: "override@benlai.com"},
			map[string]string{"uk_both": " " + u1 + " "},
			validUsers, boundMap, emailMap,
		)
		if got != u1 || viaEmail {
			t.Fatalf("got (%q, %v), want (%q, false)", got, viaEmail, u1)
		}
	})

	t.Run("bound takes priority over email", func(t *testing.T) {
		got, viaEmail := resolveRemoteMemberUserID(
			ExternalUser{ExternalUserID: "uk_bound", Email: "alice@benlai.com"},
			nil, validUsers, boundMap, emailMap,
		)
		if got != u2 || viaEmail {
			t.Fatalf("got (%q, %v), want (%q, false)", got, viaEmail, u2)
		}
	})

	t.Run("case-insensitive trimmed email match", func(t *testing.T) {
		got, viaEmail := resolveRemoteMemberUserID(
			ExternalUser{ExternalUserID: "uk_email", Email: "  ALICE@Benlai.com "},
			nil, validUsers, boundMap, emailMap,
		)
		if got != u3 || !viaEmail {
			t.Fatalf("got (%q, %v), want (%q, true)", got, viaEmail, u3)
		}
	})

	t.Run("invalid override UUID falls back cleanly", func(t *testing.T) {
		got, viaEmail := resolveRemoteMemberUserID(
			ExternalUser{ExternalUserID: "uk_email", Email: "alice@benlai.com"},
			map[string]string{"uk_email": "not-a-uuid"},
			validUsers, boundMap, emailMap,
		)
		if got != u3 || !viaEmail {
			t.Fatalf("got (%q, %v), want (%q, true)", got, viaEmail, u3)
		}
	})

	t.Run("unassigned sentinel explicitly suppresses bound and email auto-matching", func(t *testing.T) {
		got, viaEmail := resolveRemoteMemberUserID(
			ExternalUser{ExternalUserID: "uk_both", Email: "alice@benlai.com"},
			map[string]string{"uk_both": UnassignedMemberSentinel},
			validUsers, boundMap, emailMap,
		)
		if got != "" || viaEmail {
			t.Fatalf("got (%q, %v), want empty when explicitly unassigned", got, viaEmail)
		}
	})

	t.Run("unmatched remote user skipped", func(t *testing.T) {
		got, viaEmail := resolveRemoteMemberUserID(
			ExternalUser{ExternalUserID: "uk_none", Email: "unknown@benlai.com"},
			map[string]string{"uk_none": u2}, // u2 not in validUsers
			validUsers, boundMap, emailMap,
		)
		if got != "" || viaEmail {
			t.Fatalf("got (%q, %v), want empty", got, viaEmail)
		}
	})
}

func TestComputeWorkspaceMemberSyncDiff(t *testing.T) {
	current := []workspaceMemberRecord{
		{MemberID: "m-owner", UserID: "u-owner", Role: "owner"},
		{MemberID: "m-admin", UserID: "u-admin", Role: "admin"},
		{MemberID: "m-actor", UserID: "u-actor", Role: "member"},
		{MemberID: "m-stay", UserID: "u-stay", Role: "member"},
		{MemberID: "m-drop-member", UserID: "u-drop-member", Role: "member"},
		{MemberID: "m-drop-guest", UserID: "u-drop-guest", Role: "guest"},
	}
	desired := map[string]bool{
		"u-stay":      true,
		"u-new-1":     true,
		"u-new-2":     true,
		"u-owner":     true, // already owner; must not trigger add
		"u-not-there": false,
	}
	protected := map[string]bool{
		"u-actor": true,
	}

	diff := computeWorkspaceMemberSyncDiff(current, desired, protected, true)
	wantAdd := []string{"u-new-1", "u-new-2"}
	if !reflect.DeepEqual(diff.ToAdd, wantAdd) {
		t.Fatalf("ToAdd = %v, want %v", diff.ToAdd, wantAdd)
	}
	wantRemove := []workspaceMemberRecord{
		{MemberID: "m-drop-guest", UserID: "u-drop-guest", Role: "guest"},
		{MemberID: "m-drop-member", UserID: "u-drop-member", Role: "member"},
	}
	if !reflect.DeepEqual(diff.ToRemove, wantRemove) {
		t.Fatalf("ToRemove = %+v, want %+v", diff.ToRemove, wantRemove)
	}

	noRemovals := computeWorkspaceMemberSyncDiff(current, desired, protected, false)
	if !reflect.DeepEqual(noRemovals.ToAdd, wantAdd) {
		t.Fatalf("non-authoritative ToAdd = %v, want %v", noRemovals.ToAdd, wantAdd)
	}
	if len(noRemovals.ToRemove) != 0 {
		t.Fatalf("non-authoritative ToRemove = %+v, want empty", noRemovals.ToRemove)
	}
}
