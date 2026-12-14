import { queryOptions, useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../api";
import { parseWithFallback } from "../api/schema";
import { workspaceKeys } from "../workspace/queries";
import {
  pmConnectionSchema,
  pmImportJobSchema,
  pmIssueDetailSchema,
  pmOverviewSchema,
  pmPreviewCountSchema,
  pmProjectSyncSchema,
  pmProviderDescriptorSchema,
  pmSprintSchema,
  pmSyncLogSchema,
  pmTargetWorkspaceSchema,
  pmWorkspaceStatusSchema,
  pmRemoteProjectSchema,
  pmSpaceMembersResponseSchema,
  pmSpaceSchemaSchema,
  pmUserBindingResponseSchema,
  pmWorkspaceBindingSchema,
} from "./schemas";
import type {
  PMConnection,
  PMConnectionPayload,
  PMImportJob,
  PMIssueDetail,
  PMOverview,
  PMPreviewCount,
  PMProjectSync,
  PMProjectSyncPayload,
  PMProviderDescriptor,
  PMRemoteProject,
  PMSprint,
  PMSyncLog,
  PMTargetWorkspace,
  PMWorkspaceBinding,
  PMWorkspaceStatus,
  PMSpaceMembersResponse,
  PMSpaceSchema,
  PMUserBindingResponse,
  PMWorkItemFilter,
} from "./types";

export const pmKeys = {
  all: (wsId: string) => ["pm-sync", wsId] as const,
  providers: (wsId: string) => ["pm-sync", wsId, "providers"] as const,
  targetWorkspaces: (userId: string) => ["pm-sync", "account", userId, "target-workspaces"] as const,
  overview: (wsId: string, provider: string) => ["pm-sync", wsId, "overview", provider] as const,
  connections: (wsId: string) => ["pm-sync", wsId, "connections"] as const,
  projectSyncs: (wsId: string) => ["pm-sync", wsId, "project-syncs"] as const,
  userBinding: (wsId: string, provider: string) =>
    ["pm-sync", wsId, "user-binding", provider] as const,
  spaces: (wsId: string, connectionId: string) =>
    ["pm-sync", wsId, "spaces", connectionId] as const,
  spaceSchema: (wsId: string, connectionId: string, projectKey: string, types: string[]) =>
    ["pm-sync", wsId, "schema", connectionId, projectKey, types.join(",")] as const,
  spaceMembers: (wsId: string, connectionId: string, projectKey: string) =>
    ["pm-sync", wsId, "members", connectionId, projectKey] as const,
  imports: (wsId: string) => ["pm-sync", wsId, "imports"] as const,
  workspaceStatuses: (wsId: string, targetWorkspaceId: string) =>
    ["pm-sync", wsId, "target-ws-statuses", targetWorkspaceId] as const,
  sprints: (wsId: string) => ["pm-sync", wsId, "sprints"] as const,
  syncLogs: (wsId: string, syncId: string) => ["pm-sync", wsId, "sync-logs", syncId] as const,
  issueDetail: (wsId: string, issueId: string) =>
    ["pm-sync", wsId, "issue", issueId] as const,
};

function parseList<T>(raw: unknown, schema: Parameters<typeof parseWithFallback<T>>[1], fallback: T[], endpoint: string): T[] {
  return parseWithFallback(raw, schema, fallback, { endpoint });
}

export function pmProvidersOptions(wsId: string) {
  return queryOptions({
    queryKey: pmKeys.providers(wsId),
    queryFn: async () =>
      parseList(
        await api.request("/api/pm/providers"),
        pmProviderDescriptorSchema.array(),
        [],
        "/api/pm/providers",
      ) as PMProviderDescriptor[],
    enabled: Boolean(wsId),
  });
}

export function pmTargetWorkspacesOptions(userId: string) {
  return queryOptions({
    queryKey: pmKeys.targetWorkspaces(userId),
    queryFn: async () =>
      parseList(
        await api.request("/api/pm/target-workspaces"),
        pmTargetWorkspaceSchema.array(),
        [],
        "/api/pm/target-workspaces",
      ) as PMTargetWorkspace[],
    enabled: Boolean(userId),
  });
}

export function pmOverviewOptions(wsId: string, provider = "feishu_project") {
  return queryOptions({
    queryKey: pmKeys.overview(wsId, provider),
    queryFn: async () =>
      parseWithFallback(
        await api.request(`/api/pm/overview?provider=${encodeURIComponent(provider)}`),
        pmOverviewSchema,
        {
          provider,
          oauth_configured: false,
          has_connection: false,
          user_bound: false,
          remote_projects: [],
        },
        { endpoint: "/api/pm/overview" },
      ) as PMOverview,
    enabled: Boolean(wsId),
  });
}

export function pmConnectionsOptions(wsId: string) {
  return queryOptions({
    queryKey: pmKeys.connections(wsId),
    queryFn: async () =>
      parseList(
        await api.request("/api/pm/connections"),
        pmConnectionSchema.array(),
        [],
        "/api/pm/connections",
      ) as PMConnection[],
    enabled: Boolean(wsId),
  });
}

export function pmProjectSyncsOptions(wsId: string, poll = false) {
  return queryOptions({
    queryKey: pmKeys.projectSyncs(wsId),
    queryFn: async () =>
      parseList(
        await api.request("/api/pm/project-syncs"),
        pmProjectSyncSchema.array(),
        [],
        "/api/pm/project-syncs",
      ) as PMProjectSync[],
    enabled: Boolean(wsId),
    refetchInterval: poll ? 2000 : false,
  });
}

export function pmUserBindingOptions(wsId: string, provider = "feishu_project") {
  return queryOptions({
    queryKey: pmKeys.userBinding(wsId, provider),
    queryFn: async () =>
      parseWithFallback(
        await api.request(`/api/pm/user-binding?provider=${encodeURIComponent(provider)}`),
        pmUserBindingResponseSchema,
        { bound: false },
        { endpoint: "/api/pm/user-binding" },
      ) as PMUserBindingResponse,
    enabled: Boolean(wsId),
  });
}

export function pmSpacesOptions(wsId: string, connectionId: string, enabled = true) {
  return queryOptions({
    queryKey: pmKeys.spaces(wsId, connectionId),
    queryFn: async () =>
      parseList(
        await api.request(`/api/pm/connections/${encodeURIComponent(connectionId)}/spaces`),
        pmRemoteProjectSchema.array(),
        [],
        "/api/pm/connections/{id}/spaces",
      ) as PMRemoteProject[],
    enabled: Boolean(wsId && connectionId && enabled),
  });
}

export function pmSpaceSchemaOptions(
  wsId: string,
  connectionId: string,
  projectKey: string,
  types: string[],
  enabled = true,
) {
  return queryOptions({
    queryKey: pmKeys.spaceSchema(wsId, connectionId, projectKey, types),
    queryFn: async () => {
      const params = new URLSearchParams({ project_key: projectKey });
      if (types.length > 0) params.set("work_item_types", types.join(","));
      const raw = await api.request(
        `/api/pm/connections/${encodeURIComponent(connectionId)}/schema?${params.toString()}`,
      );
      return parseWithFallback(
        raw,
        pmSpaceSchemaSchema,
        {
          work_item_types: [],
          statuses_by_type: {},
          stages_by_type: {},
          transitions_by_type: {},
          sprints: [],
          roles_by_type: {},
        },
        { endpoint: "/api/pm/connections/{id}/schema" },
      ) as PMSpaceSchema;
    },
    enabled: Boolean(wsId && connectionId && projectKey && enabled),
  });
}

export function pmSpaceMembersOptions(
  wsId: string,
  connectionId: string,
  projectKey: string,
  provider: string,
  enabled = true,
) {
  return queryOptions({
    queryKey: pmKeys.spaceMembers(wsId, connectionId, projectKey),
    queryFn: async () =>
      parseWithFallback(
        await api.request(
          `/api/pm/connections/${encodeURIComponent(connectionId)}/members?project_key=${encodeURIComponent(projectKey)}&provider=${encodeURIComponent(provider)}`,
        ),
        pmSpaceMembersResponseSchema,
        { members: [], roles_by_type: {}, local_users: [] },
        { endpoint: "/api/pm/connections/{id}/members" },
      ) as PMSpaceMembersResponse,
    enabled: Boolean(wsId && connectionId && projectKey && enabled),
  });
}

export function pmImportsOptions(wsId: string, poll = false) {
  return queryOptions({
    queryKey: pmKeys.imports(wsId),
    queryFn: async () =>
      parseList(
        await api.request("/api/pm/imports"),
        pmImportJobSchema.array(),
        [],
        "/api/pm/imports",
      ) as PMImportJob[],
    enabled: Boolean(wsId),
    refetchInterval: poll ? 2000 : false,
  });
}

export function pmWorkspaceStatusesOptions(wsId: string, targetWorkspaceId: string, enabled = true) {
  return queryOptions({
    queryKey: pmKeys.workspaceStatuses(wsId, targetWorkspaceId),
    queryFn: async () =>
      parseList(
        await api.request(`/api/pm/target-workspaces/${encodeURIComponent(targetWorkspaceId)}/statuses`),
        pmWorkspaceStatusSchema.array(),
        [],
        "/api/pm/target-workspaces/{id}/statuses",
      ) as PMWorkspaceStatus[],
    enabled: Boolean(wsId && targetWorkspaceId && enabled),
  });
}

export function pmWorkspaceBindingOptions(wsId: string) {
  return queryOptions({
    queryKey: ["pm-sync", wsId, "workspace-binding"],
    queryFn: async () =>
      parseWithFallback(
        await api.request(`/api/pm/workspaces/${encodeURIComponent(wsId)}/binding`),
        pmWorkspaceBindingSchema,
        { bound: false, provider: "", sync_direction: "", bidirectional: false },
        { endpoint: "/api/pm/workspaces/{id}/binding" },
      ) as PMWorkspaceBinding,
    enabled: Boolean(wsId),
    staleTime: 30_000,
  });
}

export function pmSprintsOptions(wsId: string) {
  return queryOptions({
    queryKey: pmKeys.sprints(wsId),
    queryFn: async () =>
      parseList(
        await api.request(`/api/pm/workspaces/${encodeURIComponent(wsId)}/sprints`),
        pmSprintSchema.array(),
        [],
        "/api/pm/workspaces/{id}/sprints",
      ) as PMSprint[],
    enabled: Boolean(wsId),
    staleTime: 30_000,
  });
}

export function useCreatePMSprint(wsId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (payload: { name: string; start_at: string; end_at: string }) =>
      api.request(`/api/pm/workspaces/${encodeURIComponent(wsId)}/sprints`, {
        method: "POST",
        body: JSON.stringify(payload),
      }) as Promise<PMSprint>,
    onSuccess: () => qc.invalidateQueries({ queryKey: pmKeys.sprints(wsId) }),
  });
}

export function pmIssueDetailOptions(wsId: string, issueId: string, refreshWorkflow = false) {
  return queryOptions({
    queryKey: pmKeys.issueDetail(wsId, issueId),
    queryFn: async () =>
      parseWithFallback(
        await api.request(
          `/api/pm/issues/${encodeURIComponent(issueId)}${refreshWorkflow ? "?refresh_workflow=true" : ""}`,
        ),
        pmIssueDetailSchema,
        { issue_id: issueId, linked: false, nodes: [], available_transitions: [] },
        { endpoint: "/api/pm/issues/{id}" },
      ) as PMIssueDetail,
    enabled: Boolean(wsId && issueId),
  });
}

export function pmSyncLogsOptions(wsId: string, syncId: string, enabled = true) {
  return queryOptions({
    queryKey: pmKeys.syncLogs(wsId, syncId),
    queryFn: async () =>
      parseList(
        await api.request(`/api/pm/project-syncs/${encodeURIComponent(syncId)}/logs`),
        pmSyncLogSchema.array(),
        [],
        "/api/pm/project-syncs/{id}/logs",
      ) as PMSyncLog[],
    enabled: Boolean(wsId && syncId && enabled),
  });
}

export function useRefreshPMIssueWorkflow(wsId: string, issueId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async () =>
      parseWithFallback(
        await api.request(`/api/pm/issues/${encodeURIComponent(issueId)}?refresh_workflow=true`),
        pmIssueDetailSchema,
        { issue_id: issueId, linked: false, nodes: [], available_transitions: [] },
        { endpoint: "/api/pm/issues/{id}?refresh_workflow=true" },
      ) as PMIssueDetail,
    onSuccess: (data) => {
      qc.setQueryData(pmKeys.issueDetail(wsId, issueId), data);
    },
  });
}

export function useRetryPMIssueSync(wsId: string, issueId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (fields?: Record<string, unknown>) =>
      api.request(`/api/pm/issues/${encodeURIComponent(issueId)}/retry-sync`, {
        method: "POST",
        body: JSON.stringify(fields ? { fields } : {}),
      }) as Promise<PMIssueDetail>,
    onSuccess: (data) => {
      qc.setQueryData(pmKeys.issueDetail(wsId, issueId), data);
    },
  });
}

export function usePreviewPMCount() {
  return useMutation({
    mutationFn: async ({
      connectionId,
      projectKey,
      filter,
    }: {
      connectionId: string;
      projectKey: string;
      filter: PMWorkItemFilter;
    }) =>
      parseWithFallback(
        await api.request(`/api/pm/connections/${encodeURIComponent(connectionId)}/preview-count`, {
          method: "POST",
          body: JSON.stringify({ project_key: projectKey, filter }),
        }),
        pmPreviewCountSchema,
        { total: 0, by_type: {} },
        { endpoint: "/api/pm/connections/{id}/preview-count" },
      ) as PMPreviewCount,
  });
}

export function useCreatePMConnection(wsId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (payload: PMConnectionPayload) =>
      api.request("/api/pm/connections", {
        method: "POST",
        body: JSON.stringify(payload),
      }) as Promise<PMConnection>,
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: pmKeys.connections(wsId) });
      void qc.invalidateQueries({ queryKey: ["pm-sync", wsId, "overview"] });
    },
  });
}

export function useUpdatePMConnection(wsId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ connectionId, payload }: { connectionId: string; payload: PMConnectionPayload }) =>
      api.request(`/api/pm/connections/${encodeURIComponent(connectionId)}`, {
        method: "PATCH",
        body: JSON.stringify(payload),
      }) as Promise<PMConnection>,
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: pmKeys.connections(wsId) });
      void qc.invalidateQueries({ queryKey: ["pm-sync", wsId, "overview"] });
    },
  });
}

export function useDeletePMConnection(wsId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (connectionId: string) =>
      api.request(`/api/pm/connections/${encodeURIComponent(connectionId)}`, {
        method: "DELETE",
      }),
    onSuccess: () => qc.invalidateQueries({ queryKey: pmKeys.all(wsId) }),
  });
}

export function useTestPMConnection(wsId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (connectionId: string) =>
      api.request(`/api/pm/connections/${encodeURIComponent(connectionId)}/test`, {
        method: "POST",
      }) as Promise<{ ok: boolean }>,
    onSuccess: () => qc.invalidateQueries({ queryKey: pmKeys.all(wsId) }),
  });
}

export function useCreatePMProjectSync(wsId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (payload: PMProjectSyncPayload) =>
      api.request("/api/pm/project-syncs", {
        method: "POST",
        body: JSON.stringify(payload),
      }) as Promise<PMProjectSync>,
    onSuccess: (data) => {
      void qc.invalidateQueries({ queryKey: pmKeys.all(wsId) });
      void qc.invalidateQueries({ queryKey: workspaceKeys.list() });
      if (data?.target_workspace_id) {
        void qc.invalidateQueries({ queryKey: workspaceKeys.members(data.target_workspace_id) });
      }
    },
  });
}

export function useUpdatePMProjectSync(wsId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ syncId, payload }: { syncId: string; payload: PMProjectSyncPayload }) =>
      api.request(`/api/pm/project-syncs/${encodeURIComponent(syncId)}`, {
        method: "PATCH",
        body: JSON.stringify(payload),
      }) as Promise<PMProjectSync>,
    onSuccess: (data) => {
      void qc.invalidateQueries({ queryKey: pmKeys.all(wsId) });
      if (data?.target_workspace_id) {
        void qc.invalidateQueries({ queryKey: workspaceKeys.members(data.target_workspace_id) });
      }
    },
  });
}

export function useDeletePMProjectSync(wsId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (syncId: string) =>
      api.request(`/api/pm/project-syncs/${encodeURIComponent(syncId)}`, {
        method: "DELETE",
      }),
    onSuccess: () => qc.invalidateQueries({ queryKey: pmKeys.projectSyncs(wsId) }),
  });
}

export function useTriggerPMSync(wsId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ syncId, full }: { syncId: string; full?: boolean }) =>
      api.request(
        `/api/pm/project-syncs/${encodeURIComponent(syncId)}/sync${full ? "?full=true" : ""}`,
        { method: "POST" },
      ) as Promise<{ synced: number; job_id?: string }>,
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: pmKeys.all(wsId) });
      void qc.invalidateQueries({ queryKey: ["issues", wsId] });
      void qc.invalidateQueries({ queryKey: workspaceKeys.members(wsId) });
    },
  });
}

export function useBackfillPMProjectSync(wsId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ syncId, scope }: { syncId: string; scope: PMProjectSyncPayload["scope_filter"] }) =>
      api.request(`/api/pm/project-syncs/${encodeURIComponent(syncId)}/backfill`, {
        method: "POST",
        body: JSON.stringify(scope ?? {}),
      }) as Promise<PMImportJob>,
    onSuccess: () => qc.invalidateQueries({ queryKey: pmKeys.all(wsId) }),
  });
}

export function useCreatePMImport(wsId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (payload: PMProjectSyncPayload) =>
      api.request("/api/pm/imports", {
        method: "POST",
        body: JSON.stringify(payload),
      }) as Promise<PMImportJob | PMProjectSync>,
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: pmKeys.all(wsId) });
      void qc.invalidateQueries({ queryKey: workspaceKeys.list() });
    },
  });
}

export function useCancelPMImport(wsId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (jobId: string) =>
      api.request(`/api/pm/imports/${encodeURIComponent(jobId)}/cancel`, { method: "POST" }),
    onSuccess: () => qc.invalidateQueries({ queryKey: pmKeys.all(wsId) }),
  });
}

export function useStartFeishuOAuth() {
  return useMutation({
    mutationFn: () =>
      api.request("/api/pm/feishu-oauth/start") as Promise<{ auth_url: string }>,
  });
}

export function useUpsertPMUserBinding(wsId: string, provider = "feishu_project") {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (userKey?: string) =>
      api.request("/api/pm/user-binding", {
        method: "PUT",
        body: JSON.stringify({ provider, user_key: userKey ?? "" }),
      }) as Promise<PMUserBindingResponse>,
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: pmKeys.userBinding(wsId, provider) });
      void qc.invalidateQueries({ queryKey: pmKeys.overview(wsId, provider) });
      void qc.invalidateQueries({ queryKey: ["pm-sync", wsId, "spaces"] });
    },
  });
}

export function useDeletePMUserBinding(wsId: string, provider = "feishu_project") {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () =>
      api.request(`/api/pm/user-binding?provider=${encodeURIComponent(provider)}`, {
        method: "DELETE",
      }),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: pmKeys.userBinding(wsId, provider) });
      void qc.invalidateQueries({ queryKey: pmKeys.overview(wsId, provider) });
      void qc.invalidateQueries({ queryKey: ["pm-sync", wsId, "spaces"] });
    },
  });
}

export function useTransitionPMIssue(wsId: string, issueId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (payload: {
      action: "complete_node" | "transition_state";
      node_key?: string;
      target_state?: string;
      fields?: Record<string, unknown>;
      idempotency_key?: string;
    }) =>
      api.request(`/api/pm/issues/${encodeURIComponent(issueId)}/transition`, {
        method: "POST",
        body: JSON.stringify(payload),
      }) as Promise<PMIssueDetail>,
    onSuccess: () => qc.invalidateQueries({ queryKey: pmKeys.issueDetail(wsId, issueId) }),
  });
}
