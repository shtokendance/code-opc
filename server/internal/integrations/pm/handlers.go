package pm

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/multica-ai/multica/server/internal/middleware"
)

// RegisterWebhookRoutes mounts public webhook endpoints for external PM providers.
func (s *Service) RegisterWebhookRoutes(r chi.Router) {
	r.Post("/api/webhooks/pm/{provider}/{connectionId}", s.handleWebhook)
	r.Get("/api/pm/feishu-oauth/callback", s.handleFeishuOAuthCallback)
}

// RegisterAccountRoutes mounts user-scoped integration endpoints (no workspace header required).
func (s *Service) RegisterAccountRoutes(r chi.Router) {
	r.Get("/api/pm/providers", s.listProviders)
	r.Get("/api/pm/overview", s.getOverview)
	r.Get("/api/pm/feishu-oauth/start", s.startFeishuOAuth)
	r.Get("/api/pm/target-workspaces", s.listTargetWorkspaces)
	r.Get("/api/pm/target-workspaces/{workspaceId}/statuses", s.listTargetWorkspaceStatuses)

	r.Get("/api/pm/connections", s.listConnections)
	r.Post("/api/pm/connections", s.createConnection)
	r.Patch("/api/pm/connections/{connectionId}", s.updateConnection)
	r.Delete("/api/pm/connections/{connectionId}", s.deleteConnection)
	r.Post("/api/pm/connections/{connectionId}/test", s.testConnection)
	r.Get("/api/pm/connections/{connectionId}/spaces", s.listConnectionSpaces)
	r.Get("/api/pm/connections/{connectionId}/schema", s.getConnectionSchema)
	r.Get("/api/pm/connections/{connectionId}/members", s.getConnectionMembers)
	r.Post("/api/pm/connections/{connectionId}/preview-count", s.previewConnectionCount)

	r.Get("/api/pm/project-syncs", s.listProjectSyncs)
	r.Post("/api/pm/project-syncs", s.createProjectSync)
	r.Patch("/api/pm/project-syncs/{syncId}", s.updateProjectSync)
	r.Delete("/api/pm/project-syncs/{syncId}", s.deleteProjectSync)
	r.Post("/api/pm/project-syncs/{syncId}/sync", s.triggerSync)
	r.Post("/api/pm/project-syncs/{syncId}/backfill", s.backfillProjectSync)
	r.Get("/api/pm/project-syncs/{syncId}/logs", s.listSyncLogs)

	r.Get("/api/pm/imports", s.listImports)
	r.Post("/api/pm/imports", s.createImport)
	r.Get("/api/pm/imports/{jobId}", s.getImport)
	r.Post("/api/pm/imports/{jobId}/cancel", s.cancelImport)

	r.Get("/api/pm/user-binding", s.getUserBinding)
	r.Put("/api/pm/user-binding", s.upsertUserBinding)
	r.Delete("/api/pm/user-binding", s.deleteUserBinding)
}

// RegisterWorkspaceRoutes mounts workspace-scoped issue workflow endpoints.
func (s *Service) RegisterWorkspaceRoutes(r chi.Router) {
	r.Get("/api/pm/issues/{issueId}", s.getIssueDetail)
	r.Post("/api/pm/issues/{issueId}/transition", s.transitionIssue)
	r.Post("/api/pm/issues/{issueId}/retry-sync", s.retryIssueSync)
	r.Get("/api/pm/workspaces/{workspaceId}/binding", s.getWorkspaceBinding)
	r.Get("/api/pm/workspaces/{workspaceId}/sprints", s.listWorkspaceSprints)
	r.Post("/api/pm/workspaces/{workspaceId}/sprints", s.createWorkspaceSprint)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func writeServiceErr(w http.ResponseWriter, defaultStatus int, err error) {
	if errors.Is(err, ErrForbidden) {
		writeErr(w, http.StatusForbidden, err)
		return
	}
	if errors.Is(err, pgx.ErrNoRows) {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	writeErr(w, defaultStatus, err)
}

func requestUserID(r *http.Request) string {
	return r.Header.Get("X-User-ID")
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
	writeJSON(w, http.StatusOK, s.ListProviders())
}

func (s *Service) getOverview(w http.ResponseWriter, r *http.Request) {
	provider := r.URL.Query().Get("provider")
	if provider == "" {
		provider = "feishu_project"
	}
	view, err := s.GetOverview(r.Context(), s.requestWorkspaceID(r), requestUserID(r), provider)
	if err != nil {
		writeServiceErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Service) listTargetWorkspaces(w http.ResponseWriter, r *http.Request) {
	items, err := s.ListTargetWorkspaces(r.Context(), requestUserID(r))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Service) listTargetWorkspaceStatuses(w http.ResponseWriter, r *http.Request) {
	items, err := s.ListWorkspaceStatuses(r.Context(), requestUserID(r), chi.URLParam(r, "workspaceId"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Service) getWorkspaceBinding(w http.ResponseWriter, r *http.Request) {
	view, err := s.GetWorkspaceBinding(r.Context(), requestUserID(r), chi.URLParam(r, "workspaceId"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Service) listWorkspaceSprints(w http.ResponseWriter, r *http.Request) {
	items, err := s.ListWorkspaceSprints(r.Context(), requestUserID(r), chi.URLParam(r, "workspaceId"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Service) createWorkspaceSprint(w http.ResponseWriter, r *http.Request) {
	var req CreateSprintInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	item, err := s.CreateWorkspaceSprint(r.Context(), requestUserID(r), chi.URLParam(r, "workspaceId"), req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (s *Service) listConnections(w http.ResponseWriter, r *http.Request) {
	items, err := s.ListConnections(r.Context(), s.requestWorkspaceID(r), requestUserID(r))
	if err != nil {
		writeServiceErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Service) createConnection(w http.ResponseWriter, r *http.Request) {
	var req ConnectionConfig
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	item, err := s.CreateConnection(r.Context(), s.requestWorkspaceID(r), requestUserID(r), req)
	if err != nil {
		writeServiceErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (s *Service) updateConnection(w http.ResponseWriter, r *http.Request) {
	var req ConnectionConfig
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	item, err := s.UpdateConnection(r.Context(), s.requestWorkspaceID(r), requestUserID(r), chi.URLParam(r, "connectionId"), req)
	if err != nil {
		writeServiceErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Service) deleteConnection(w http.ResponseWriter, r *http.Request) {
	if err := s.DeleteConnection(r.Context(), s.requestWorkspaceID(r), requestUserID(r), chi.URLParam(r, "connectionId")); err != nil {
		writeServiceErr(w, http.StatusInternalServerError, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) testConnection(w http.ResponseWriter, r *http.Request) {
	if err := s.TestConnection(r.Context(), s.requestWorkspaceID(r), requestUserID(r), chi.URLParam(r, "connectionId")); err != nil {
		writeServiceErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Service) listConnectionSpaces(w http.ResponseWriter, r *http.Request) {
	spaces, err := s.ListSpaces(r.Context(), s.requestWorkspaceID(r), requestUserID(r), chi.URLParam(r, "connectionId"))
	if err != nil {
		writeServiceErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, spaces)
}

func (s *Service) getConnectionSchema(w http.ResponseWriter, r *http.Request) {
	var types []string
	if raw := r.URL.Query().Get("work_item_types"); raw != "" {
		types = strings.Split(raw, ",")
	}
	schema, err := s.GetSpaceSchema(r.Context(), s.requestWorkspaceID(r), requestUserID(r), chi.URLParam(r, "connectionId"), r.URL.Query().Get("project_key"), types)
	if err != nil {
		writeServiceErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, schema)
}

func (s *Service) getConnectionMembers(w http.ResponseWriter, r *http.Request) {
	members, roles, localUsers, err := s.GetSpaceMembers(r.Context(), s.requestWorkspaceID(r), requestUserID(r), chi.URLParam(r, "connectionId"), r.URL.Query().Get("project_key"))
	if err != nil {
		writeServiceErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": members, "roles_by_type": roles, "local_users": localUsers})
}

func (s *Service) previewConnectionCount(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProjectKey string         `json:"project_key"`
		Filter     WorkItemFilter `json:"filter"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	total, byType, err := s.PreviewCount(r.Context(), s.requestWorkspaceID(r), requestUserID(r), chi.URLParam(r, "connectionId"), req.ProjectKey, req.Filter)
	if err != nil {
		writeServiceErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": total, "by_type": byType})
}

func (s *Service) listProjectSyncs(w http.ResponseWriter, r *http.Request) {
	items, err := s.ListProjectSyncs(r.Context(), s.requestWorkspaceID(r), requestUserID(r))
	if err != nil {
		writeServiceErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Service) createProjectSync(w http.ResponseWriter, r *http.Request) {
	var req CreateProjectSyncInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	item, err := s.CreateProjectSync(r.Context(), s.requestWorkspaceID(r), requestUserID(r), req)
	if err != nil {
		writeServiceErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (s *Service) updateProjectSync(w http.ResponseWriter, r *http.Request) {
	var req CreateProjectSyncInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	item, err := s.UpdateProjectSync(r.Context(), s.requestWorkspaceID(r), requestUserID(r), chi.URLParam(r, "syncId"), req)
	if err != nil {
		writeServiceErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Service) deleteProjectSync(w http.ResponseWriter, r *http.Request) {
	if err := s.DeleteProjectSync(r.Context(), s.requestWorkspaceID(r), requestUserID(r), chi.URLParam(r, "syncId")); err != nil {
		writeServiceErr(w, http.StatusInternalServerError, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) triggerSync(w http.ResponseWriter, r *http.Request) {
	if _, err := s.requireWorkspaceAdmin(r.Context(), s.requestWorkspaceID(r), requestUserID(r)); err != nil {
		writeServiceErr(w, http.StatusForbidden, err)
		return
	}
	full := r.URL.Query().Get("full") == "true"
	count, jobID, err := s.SyncProject(r.Context(), chi.URLParam(r, "syncId"), requestUserID(r), full)
	if err != nil {
		writeServiceErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"synced": count, "job_id": jobID})
}

func (s *Service) backfillProjectSync(w http.ResponseWriter, r *http.Request) {
	var scope ScopeFilterConfig
	if err := json.NewDecoder(r.Body).Decode(&scope); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	job, err := s.CreateBackfillJob(r.Context(), s.requestWorkspaceID(r), requestUserID(r), chi.URLParam(r, "syncId"), scope)
	if err != nil {
		writeServiceErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, job)
}

func (s *Service) listSyncLogs(w http.ResponseWriter, r *http.Request) {
	items, err := s.ListSyncLogs(r.Context(), s.requestWorkspaceID(r), requestUserID(r), chi.URLParam(r, "syncId"))
	if err != nil {
		writeServiceErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Service) listImports(w http.ResponseWriter, r *http.Request) {
	jobs, err := s.ListImportJobs(r.Context(), s.requestWorkspaceID(r), requestUserID(r), r.URL.Query().Get("sync_id"))
	if err != nil {
		writeServiceErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, jobs)
}

func (s *Service) createImport(w http.ResponseWriter, r *http.Request) {
	var req CreateProjectSyncInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	wsID := s.requestWorkspaceID(r)
	if req.AlsoCreateSync {
		req.ImportHistory = true
		item, err := s.CreateProjectSync(r.Context(), wsID, requestUserID(r), req)
		if err != nil {
			writeServiceErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusCreated, item)
		return
	}
	job, err := s.CreateOneTimeImport(r.Context(), wsID, requestUserID(r), req)
	if err != nil {
		writeServiceErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, job)
}

func (s *Service) getImport(w http.ResponseWriter, r *http.Request) {
	job, err := s.GetImportJob(r.Context(), s.requestWorkspaceID(r), requestUserID(r), chi.URLParam(r, "jobId"))
	if err != nil {
		writeServiceErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *Service) cancelImport(w http.ResponseWriter, r *http.Request) {
	if err := s.CancelImportJob(r.Context(), s.requestWorkspaceID(r), requestUserID(r), chi.URLParam(r, "jobId")); err != nil {
		writeServiceErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Service) getUserBinding(w http.ResponseWriter, r *http.Request) {
	userID := requestUserID(r)
	if userID == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	provider := r.URL.Query().Get("provider")
	if provider == "" {
		provider = "feishu_project"
	}
	binding, err := s.GetUserBinding(r.Context(), userID, provider)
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
	binding, err := s.UpsertUserBinding(r.Context(), s.requestWorkspaceID(r), requestUserID(r), req.Provider, req.UserKey)
	if err != nil {
		writeServiceErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bound": true, "binding": binding})
}

func (s *Service) deleteUserBinding(w http.ResponseWriter, r *http.Request) {
	provider := r.URL.Query().Get("provider")
	if provider == "" {
		provider = "feishu_project"
	}
	if err := s.DeleteUserBinding(r.Context(), requestUserID(r), provider); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) getIssueDetail(w http.ResponseWriter, r *http.Request) {
	refresh := r.URL.Query().Get("refresh_workflow") == "true"
	detail, err := s.GetIssueDetail(r.Context(), middleware.WorkspaceIDFromContext(r.Context()), requestUserID(r), chi.URLParam(r, "issueId"), refresh)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Service) retryIssueSync(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Fields map[string]any `json:"fields"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	detail, err := s.RetryIssueSync(r.Context(), middleware.WorkspaceIDFromContext(r.Context()), requestUserID(r), chi.URLParam(r, "issueId"), req.Fields)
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

func (s *Service) transitionIssue(w http.ResponseWriter, r *http.Request) {
	var req TransitionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	detail, err := s.TransitionIssue(r.Context(), middleware.WorkspaceIDFromContext(r.Context()), requestUserID(r), chi.URLParam(r, "issueId"), req)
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
