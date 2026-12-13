package pm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

func newPermissionTestService(roles map[string]string, anyAdminUsers map[string]bool) *Service {
	s := NewService(nil, nil, nil, "https://example.com")
	s.roleLookupFn = func(_ context.Context, wsID, userID string) (string, bool) {
		role, ok := roles[wsID+":"+userID]
		return role, ok
	}
	s.anyAdminFn = func(_ context.Context, userID string) bool {
		return anyAdminUsers[userID]
	}
	return s
}

func TestAdminOnlyEndpointsRejectNormalMemberAndGuest(t *testing.T) {
	const (
		wsID       = "00000000-0000-0000-0000-000000000001"
		connID     = "00000000-0000-0000-0000-000000000010"
		syncID     = "00000000-0000-0000-0000-000000000020"
		jobID      = "00000000-0000-0000-0000-000000000030"
		memberID   = "00000000-0000-0000-0000-000000000101"
		guestID    = "00000000-0000-0000-0000-000000000102"
		outsiderID = "00000000-0000-0000-0000-000000000103"
	)

	s := newPermissionTestService(
		map[string]string{
			wsID + ":" + memberID: "member",
			wsID + ":" + guestID:  "guest",
		},
		map[string]bool{},
	)
	r := chi.NewRouter()
	s.RegisterAccountRoutes(r)

	cases := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/pm/connections", `{"provider":"feishu_project","name":"Test"}`},
		{http.MethodPatch, "/api/pm/connections/" + connID, `{"name":"Updated"}`},
		{http.MethodDelete, "/api/pm/connections/" + connID, ""},
		{http.MethodPost, "/api/pm/connections/" + connID + "/test", ""},
		{http.MethodGet, "/api/pm/connections/" + connID + "/schema?project_key=pk", ""},
		{http.MethodGet, "/api/pm/connections/" + connID + "/members?project_key=pk", ""},
		{http.MethodPost, "/api/pm/connections/" + connID + "/preview-count", `{"project_key":"pk"}`},
		{http.MethodPost, "/api/pm/project-syncs", `{"provider":"feishu_project","external_project_key":"pk"}`},
		{http.MethodPatch, "/api/pm/project-syncs/" + syncID, `{"provider":"feishu_project","external_project_key":"pk"}`},
		{http.MethodDelete, "/api/pm/project-syncs/" + syncID, ""},
		{http.MethodPost, "/api/pm/project-syncs/" + syncID + "/sync", ""},
		{http.MethodPost, "/api/pm/project-syncs/" + syncID + "/backfill", `{}`},
		{http.MethodPost, "/api/pm/imports", `{"provider":"feishu_project","external_project_key":"pk"}`},
		{http.MethodPost, "/api/pm/imports/" + jobID + "/cancel", ""},
	}

	for _, actor := range []struct {
		name   string
		userID string
	}{
		{"member", memberID},
		{"guest", guestID},
		{"outsider", outsiderID},
	} {
		for _, tc := range cases {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.Header.Set("X-User-ID", actor.userID)
			req.Header.Set("X-Workspace-ID", wsID)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s %s %s: status = %d (body=%s), want 403", actor.name, tc.method, tc.path, rec.Code, rec.Body.String())
			}
		}
	}
}

func TestNonMemberWorkspaceHeaderRejected(t *testing.T) {
	const (
		wsID       = "00000000-0000-0000-0000-000000000001"
		syncID     = "00000000-0000-0000-0000-000000000020"
		jobID      = "00000000-0000-0000-0000-000000000030"
		connID     = "00000000-0000-0000-0000-000000000010"
		outsiderID = "00000000-0000-0000-0000-000000000103"
	)

	s := newPermissionTestService(map[string]string{}, map[string]bool{})
	r := chi.NewRouter()
	s.RegisterAccountRoutes(r)

	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/pm/overview?provider=feishu_project", ""},
		{http.MethodGet, "/api/pm/connections", ""},
		{http.MethodGet, "/api/pm/connections/" + connID + "/spaces", ""},
		{http.MethodGet, "/api/pm/project-syncs", ""},
		{http.MethodGet, "/api/pm/project-syncs/" + syncID + "/logs", ""},
		{http.MethodGet, "/api/pm/imports", ""},
		{http.MethodGet, "/api/pm/imports/" + jobID, ""},
		{http.MethodGet, "/api/pm/feishu-oauth/start", ""},
		{http.MethodPut, "/api/pm/user-binding", `{"provider":"feishu_project","user_key":"123"}`},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("X-User-ID", outsiderID)
		req.Header.Set("X-Workspace-ID", wsID)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("outsider %s %s: status = %d (body=%s), want 403", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestMemberCanStartFeishuOAuth(t *testing.T) {
	t.Setenv("FEISHU_OAUTH_APP_ID", "cli_test_app")
	t.Setenv("FEISHU_OAUTH_APP_SECRET", "secret_test_app")

	const (
		wsID     = "00000000-0000-0000-0000-000000000001"
		memberID = "00000000-0000-0000-0000-000000000101"
	)

	s := newPermissionTestService(
		map[string]string{wsID + ":" + memberID: "member"},
		map[string]bool{},
	)
	r := chi.NewRouter()
	s.RegisterAccountRoutes(r)

	req := httptest.NewRequest(http.MethodGet, "/api/pm/feishu-oauth/start", nil)
	req.Header.Set("X-User-ID", memberID)
	req.Header.Set("X-Workspace-ID", wsID)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/pm/feishu-oauth/start status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}

	var payload struct {
		AuthURL string `json:"auth_url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	parsed, err := url.Parse(payload.AuthURL)
	if err != nil {
		t.Fatalf("parse auth_url: %v", err)
	}
	state := parsed.Query().Get("state")
	if state == "" {
		t.Fatalf("expected non-empty state in auth_url %q", payload.AuthURL)
	}
	t.Cleanup(func() {
		oauthStatesMu.Lock()
		delete(oauthStates, state)
		oauthStatesMu.Unlock()
	})

	oauthStatesMu.Lock()
	pending, ok := oauthStates[state]
	oauthStatesMu.Unlock()
	if !ok {
		t.Fatalf("expected oauth state %q to be recorded", state)
	}
	if pending.wsID != wsID || pending.userID != memberID {
		t.Fatalf("oauth state = %+v, want wsID=%s userID=%s", pending, wsID, memberID)
	}
}

func TestWriteServiceErrStatusCodes(t *testing.T) {
	cases := []struct {
		name          string
		err           error
		defaultStatus int
		wantStatus    int
	}{
		{"forbidden", ErrForbidden, http.StatusBadRequest, http.StatusForbidden},
		{"not found", pgx.ErrNoRows, http.StatusBadRequest, http.StatusNotFound},
		{"default", errors.New("boom"), http.StatusBadRequest, http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			writeServiceErr(rec, tc.defaultStatus, tc.err)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
		})
	}
}
