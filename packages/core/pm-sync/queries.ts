import { queryOptions, useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../api";
import type {
  PMConnection,
  PMIssueDetail,
  PMOverview,
  PMProjectSync,
  PMRemoteSchema,
  PMUserBindingResponse,
} from "./types";

export const pmKeys = {
  all: (wsId: string) => ["pm-sync", wsId] as const,
  overview: (wsId: string) => ["pm-sync", wsId, "overview"] as const,
  connections: (wsId: string) => ["pm-sync", wsId, "connections"] as const,
  projectSyncs: (wsId: string) => ["pm-sync", wsId, "project-syncs"] as const,
  userBinding: (wsId: string, provider = "feishu_project") =>
    ["pm-sync", wsId, "user-binding", provider] as const,
  issueDetail: (wsId: string, issueId: string) =>
    ["pm-sync", wsId, "issue", issueId] as const,
};

export function pmOverviewOptions(wsId: string) {
  return queryOptions({
    queryKey: pmKeys.overview(wsId),
    queryFn: () => api.request("/api/pm/overview") as Promise<PMOverview>,
    enabled: Boolean(wsId),
  });
}

export function pmConnectionsOptions(wsId: string) {
  return queryOptions({
    queryKey: pmKeys.connections(wsId),
    queryFn: () => api.request("/api/pm/connections") as Promise<PMConnection[]>,
    enabled: Boolean(wsId),
  });
}

export function pmProjectSyncsOptions(wsId: string) {
  return queryOptions({
    queryKey: pmKeys.projectSyncs(wsId),
    queryFn: () => api.request("/api/pm/project-syncs") as Promise<PMProjectSync[]>,
    enabled: Boolean(wsId),
  });
}

export function pmUserBindingOptions(wsId: string, provider = "feishu_project") {
  return queryOptions({
    queryKey: pmKeys.userBinding(wsId, provider),
    queryFn: () =>
      api.request(`/api/pm/user-binding?provider=${encodeURIComponent(provider)}`) as Promise<PMUserBindingResponse>,
    enabled: Boolean(wsId),
  });
}

export function pmIssueDetailOptions(wsId: string, issueId: string) {
  return queryOptions({
    queryKey: pmKeys.issueDetail(wsId, issueId),
    queryFn: () => api.request(`/api/pm/issues/${encodeURIComponent(issueId)}`) as Promise<PMIssueDetail>,
    enabled: Boolean(wsId && issueId),
  });
}

export function useCreatePMConnection(wsId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (payload: {
      provider: string;
      name: string;
      base_url?: string;
      plugin_id: string;
      plugin_secret: string;
      webhook_secret?: string;
    }) =>
      api.request("/api/pm/connections", {
        method: "POST",
        body: JSON.stringify(payload),
      }) as Promise<PMConnection>,
    onSuccess: () => qc.invalidateQueries({ queryKey: pmKeys.connections(wsId) }),
  });
}

export function useDeletePMConnection(wsId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (connectionId: string) =>
      api.request(`/api/pm/connections/${encodeURIComponent(connectionId)}`, {
        method: "DELETE",
      }),
    onSuccess: () => qc.invalidateQueries({ queryKey: pmKeys.connections(wsId) }),
  });
}

export function useTestPMConnection() {
  return useMutation({
    mutationFn: (connectionId: string) =>
      api.request(`/api/pm/connections/${encodeURIComponent(connectionId)}/test`, {
        method: "POST",
      }) as Promise<{ ok: boolean }>,
  });
}

export function usePullPMSchema() {
  return useMutation({
    mutationFn: ({ connectionId, projectKey }: { connectionId: string; projectKey?: string }) =>
      api.request(
        `/api/pm/connections/${encodeURIComponent(connectionId)}/schema${
          projectKey ? `?project_key=${encodeURIComponent(projectKey)}` : ""
        }`,
      ) as Promise<PMRemoteSchema>,
  });
}

export function useCreatePMProjectSync(wsId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (payload: {
      connection_id?: string;
      project_id?: string;
      external_project_key: string;
      external_project_name?: string;
      workflow_mode_by_type?: Record<string, string>;
      status_mapping?: Record<string, string>;
    }) =>
      api.request("/api/pm/project-syncs", {
        method: "POST",
        body: JSON.stringify(payload),
      }) as Promise<PMProjectSync>,
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: pmKeys.projectSyncs(wsId) });
      void qc.invalidateQueries({ queryKey: ["projects", wsId] });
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
      ) as Promise<{ synced: number }>,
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
      void qc.invalidateQueries({ queryKey: pmKeys.overview(wsId) });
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
      void qc.invalidateQueries({ queryKey: pmKeys.overview(wsId) });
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
