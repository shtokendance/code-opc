package pm

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/multica-ai/multica/server/internal/middleware"
)

// RegisterWebhookRoutes mounts public webhook endpoints for external PM providers.
func (s *Service) RegisterWebhookRoutes(r chi.Router) {
	r.Post("/api/webhooks/pm/{provider}/{connectionId}", s.handleWebhook)
	r.Get("/api/pm/feishu-oauth/callback", s.handleFeishuOAuthCallback)
}

// RegisterWorkspaceRoutes mounts authenticated workspace-scoped PM sync endpoints.
func (s *Service) RegisterWorkspaceRoutes(r chi.Router) {
	r.Route("/api/pm", func(r chi.Router) {
		r.Get("/providers", s.listProviders)
		r.Get("/overview", s.getOverview)
		r.Get("/feishu-oauth/start", s.startFeishuOAuth)

		r.Get("/connections", s.listConnections)
		r.Post("/connections", s.createConnection)
		r.Patch("/connections/{connectionId}", s.updateConnection)
		r.Delete("/connections/{connectionId}", s.deleteConnection)
		r.Post("/connections/{connectionId}/test", s.testConnection)
		r.Get("/connections/{connectionId}/spaces", s.listConnectionSpaces)
		r.Get("/connections/{connectionId}/schema", s.getConnectionSchema)
		r.Get("/connections/{connectionId}/members", s.getConnectionMembers)
		r.Post("/connections/{connectionId}/preview-count", s.previewConnectionCount)

		r.Get("/project-syncs", s.listProjectSyncs)
		r.Post("/project-syncs", s.createProjectSync)
		r.Patch("/project-syncs/{syncId}", s.updateProjectSync)
		r.Delete("/project-syncs/{syncId}", s.deleteProjectSync)
		r.Post("/project-syncs/{syncId}/sync", s.triggerSync)
		r.Post("/project-syncs/{syncId}/backfill", s.backfillProjectSync)

		r.Get("/imports", s.listImports)
		r.Post("/imports", s.createImport)
		r.Get("/imports/{jobId}", s.getImport)
		r.Post("/imports/{jobId}/cancel", s.cancelImport)

		r.Get("/user-binding", s.getUserBinding)
		r.Put("/user-binding", s.upsertUserBinding)
		r.Delete("/user-binding", s.deleteUserBinding)

		r.Get("/issues/{issueId}", s.getIssueDetail)
		r.Post("/issues/{issueId}/transition", s.transitionIssue)
	})
}

func writeErr(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func (s *Service) handleWebhook(w http.ResponseWriter, r *http.Request) {
	provider := chi.URLParam(r, "provider")
	connID := chi.URLParam(r, "connectionId")
	count, err := s.HandleWebhook(r.Context(), provider, connID, r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "applied": count})
}

func (s *Service) listProviders(w http.ResponseWriter, r *http.Request) {
	wsID := middleware.WorkspaceIDFromContext(r.Context())
	writeJSON(w, http.StatusOK, s.ListProviders(r.Context(), wsID))
}

func (s *Service) getOverview(w http.ResponseWriter, r *http.Request) {
	wsID := middleware.WorkspaceIDFromContext(r.Context())
	member, _ := middleware.MemberFromContext(r.Context())
	provider := r.URL.Query().Get("provider")
	if provider == "" {
		provider = "feishu_project"
	}
	view, err := s.GetOverview(r.Context(), wsID, uuidString(member.UserID), provider)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Service) listConnections(w http.ResponseWriter, r *http.Request) {
	wsID := middleware.WorkspaceIDFromContext(r.Context())
	items, err := s.ListConnections(r.Context(), wsID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Service) createConnection(w http.ResponseWriter, r *http.Request) {
	wsID := middleware.WorkspaceIDFromContext(r.Context())
	var req ConnectionConfig
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	item, err := s.CreateConnection(r.Context(), wsID, req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (s *Service) updateConnection(w http.ResponseWriter, r *http.Request) {
	wsID := middleware.WorkspaceIDFromContext(r.Context())
	connID := chi.URLParam(r, "connectionId")
	var req ConnectionConfig
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	item, err := s.UpdateConnection(r.Context(), wsID, connID, req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Service) deleteConnection(w http.ResponseWriter, r *http.Request) {
	wsID := middleware.WorkspaceIDFromContext(r.Context())
	connID := chi.URLParam(r, "connectionId")
	if err := s.DeleteConnection(r.Context(), wsID, connID); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) testConnection(w http.ResponseWriter, r *http.Request) {
	wsID := middleware.WorkspaceIDFromContext(r.Context())
	member, _ := middleware.MemberFromContext(r.Context())
	connID := chi.URLParam(r, "connectionId")
	if err := s.TestConnection(r.Context(), wsID, connID, uuidString(member.UserID)); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Service) listConnectionSpaces(w http.ResponseWriter, r *http.Request) {
	wsID := middleware.WorkspaceIDFromContext(r.Context())
	member, _ := middleware.MemberFromContext(r.Context())
	connID := chi.URLParam(r, "connectionId")
	spaces, err := s.ListSpaces(r.Context(), wsID, connID, uuidString(member.UserID))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, spaces)
}

func (s *Service) getConnectionSchema(w http.ResponseWriter, r *http.Request) {
	wsID := middleware.WorkspaceIDFromContext(r.Context())
	member, _ := middleware.MemberFromContext(r.Context())
	connID := chi.URLParam(r, "connectionId")
	projectKey := r.URL.Query().Get("project_key")
	var types []string
	if raw := r.URL.Query().Get("work_item_types"); raw != "" {
		types = strings.Split(raw, ",")
	}
	schema, err := s.GetSpaceSchema(r.Context(), wsID, connID, uuidString(member.UserID), projectKey, types)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, schema)
}

func (s *Service) getConnectionMembers(w http.ResponseWriter, r *http.Request) {
	wsID := middleware.WorkspaceIDFromContext(r.Context())
	member, _ := middleware.MemberFromContext(r.Context())
	connID := chi.URLParam(r, "connectionId")
	projectKey := r.URL.Query().Get("project_key")
	members, roles, err := s.GetSpaceMembers(r.Context(), wsID, connID, uuidString(member.UserID), projectKey, r.URL.Query().Get("provider"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": members, "roles_by_type": roles})
}

func (s *Service) previewConnectionCount(w http.ResponseWriter, r *http.Request) {
	wsID := middleware.WorkspaceIDFromContext(r.Context())
	member, _ := middleware.MemberFromContext(r.Context())
	connID := chi.URLParam(r, "connectionId")
	var req struct {
		ProjectKey string         `json:"project_key"`
		Filter     WorkItemFilter `json:"filter"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	total, byType, err := s.PreviewCount(r.Context(), wsID, connID, uuidString(member.UserID), req.ProjectKey, req.Filter)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": total, "by_type": byType})
}

func (s *Service) listProjectSyncs(w http.ResponseWriter, r *http.Request) {
	wsID := middleware.WorkspaceIDFromContext(r.Context())
	items, err := s.ListProjectSyncs(r.Context(), wsID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Service) createProjectSync(w http.ResponseWriter, r *http.Request) {
	wsID := middleware.WorkspaceIDFromContext(r.Context())
	member, _ := middleware.MemberFromContext(r.Context())
	var req CreateProjectSyncInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	item, err := s.CreateProjectSync(r.Context(), wsID, uuidString(member.UserID), req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (s *Service) updateProjectSync(w http.ResponseWriter, r *http.Request) {
	wsID := middleware.WorkspaceIDFromContext(r.Context())
	member, _ := middleware.MemberFromContext(r.Context())
	syncID := chi.URLParam(r, "syncId")
	var req CreateProjectSyncInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	item, err := s.UpdateProjectSync(r.Context(), wsID, syncID, uuidString(member.UserID), req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Service) deleteProjectSync(w http.ResponseWriter, r *http.Request) {
	wsID := middleware.WorkspaceIDFromContext(r.Context())
	syncID := chi.URLParam(r, "syncId")
	if err := s.DeleteProjectSync(r.Context(), wsID, syncID); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) triggerSync(w http.ResponseWriter, r *http.Request) {
	wsID := middleware.WorkspaceIDFromContext(r.Context())
	member, _ := middleware.MemberFromContext(r.Context())
	syncID := chi.URLParam(r, "syncId")
	full := r.URL.Query().Get("full") == "true"
	count, err := s.SyncProject(r.Context(), wsID, syncID, uuidString(member.UserID), full)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"synced": count})
}

func (s *Service) backfillProjectSync(w http.ResponseWriter, r *http.Request) {
	wsID := middleware.WorkspaceIDFromContext(r.Context())
	member, _ := middleware.MemberFromContext(r.Context())
	syncID := chi.URLParam(r, "syncId")
	var scope ScopeFilterConfig
	if err := json.NewDecoder(r.Body).Decode(&scope); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	job, err := s.CreateBackfillJob(r.Context(), wsID, syncID, uuidString(member.UserID), scope)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, job)
}

func (s *Service) listImports(w http.ResponseWriter, r *http.Request) {
	wsID := middleware.WorkspaceIDFromContext(r.Context())
	jobs, err := s.ListImportJobs(r.Context(), wsID, r.URL.Query().Get("sync_id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, jobs)
}

func (s *Service) createImport(w http.ResponseWriter, r *http.Request) {
	wsID := middleware.WorkspaceIDFromContext(r.Context())
	member, _ := middleware.MemberFromContext(r.Context())
	var req CreateProjectSyncInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if req.AlsoCreateSync {
		req.ImportHistory = true
		item, err := s.CreateProjectSync(r.Context(), wsID, uuidString(member.UserID), req)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusCreated, item)
		return
	}
	job, err := s.CreateOneTimeImport(r.Context(), wsID, uuidString(member.UserID), req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, job)
}

func (s *Service) getImport(w http.ResponseWriter, r *http.Request) {
	wsID := middleware.WorkspaceIDFromContext(r.Context())
	job, err := s.GetImportJob(r.Context(), wsID, chi.URLParam(r, "jobId"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *Service) cancelImport(w http.ResponseWriter, r *http.Request) {
	wsID := middleware.WorkspaceIDFromContext(r.Context())
	if err := s.CancelImportJob(r.Context(), wsID, chi.URLParam(r, "jobId")); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Service) getUserBinding(w http.ResponseWriter, r *http.Request) {
	wsID := middleware.WorkspaceIDFromContext(r.Context())
	member, ok := middleware.MemberFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	provider := r.URL.Query().Get("provider")
	if provider == "" {
		provider = "feishu_project"
	}
	binding, err := s.GetUserBinding(r.Context(), wsID, uuidString(member.UserID), provider)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if binding == nil {
		writeJSON(w, http.StatusOK, map[string]any{"bound": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bound": true, "binding": binding})
}

func (s *Service) upsertUserBinding(w http.ResponseWriter, r *http.Request) {
	wsID := middleware.WorkspaceIDFromContext(r.Context())
	member, ok := middleware.MemberFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	var req struct {
		Provider string `json:"provider"`
		UserKey  string `json:"user_key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if req.Provider == "" {
		req.Provider = "feishu_project"
	}
	binding, err := s.UpsertUserBinding(r.Context(), wsID, uuidString(member.UserID), req.Provider, req.UserKey)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bound": true, "binding": binding})
}

func (s *Service) deleteUserBinding(w http.ResponseWriter, r *http.Request) {
	wsID := middleware.WorkspaceIDFromContext(r.Context())
	member, ok := middleware.MemberFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	provider := r.URL.Query().Get("provider")
	if provider == "" {
		provider = "feishu_project"
	}
	if err := s.DeleteUserBinding(r.Context(), wsID, uuidString(member.UserID), provider); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) getIssueDetail(w http.ResponseWriter, r *http.Request) {
	wsID := middleware.WorkspaceIDFromContext(r.Context())
	issueID := chi.URLParam(r, "issueId")
	detail, err := s.GetIssueDetail(r.Context(), wsID, issueID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Service) transitionIssue(w http.ResponseWriter, r *http.Request) {
	wsID := middleware.WorkspaceIDFromContext(r.Context())
	member, ok := middleware.MemberFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	issueID := chi.URLParam(r, "issueId")
	var req TransitionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	detail, err := s.TransitionIssue(r.Context(), wsID, uuidString(member.UserID), issueID, req)
	if err != nil {
		var valErr *TransitionValidationError
		if errors.As(err, &valErr) {
			writeJSON(w, http.StatusUnprocessableEntity, valErr)
			return
		}
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
