import { useEffect, useRef, useSyncExternalStore } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import { getCurrentSlug, subscribeToCurrentSlug } from "@multica/core/platform";
import { runtimeListOptions } from "@multica/core/runtimes/queries";
import { agentListOptions, workspaceListOptions } from "@multica/core/workspace/queries";

/**
 * Automatically provisions a personal companion agent backed by the user's
 * desktop built-in runtime ("builtin") once per (workspace, user) when that
 * runtime comes online and no agent is bound to it yet.
 */
export function PersonalAgentProvisioner() {
  const user = useAuthStore((s) => s.user);
  const slug = useSyncExternalStore(subscribeToCurrentSlug, getCurrentSlug);
  const queryClient = useQueryClient();
  const { data: workspaces = [] } = useQuery(workspaceListOptions());
  const wsId = slug ? (workspaces.find((w) => w.slug === slug)?.id ?? null) : null;

  const runtimesQuery = useQuery({
    ...runtimeListOptions(wsId ?? ""),
    enabled: Boolean(wsId && user),
  });
  const agentsQuery = useQuery({
    ...agentListOptions(wsId ?? ""),
    enabled: Boolean(wsId && user),
  });

  const attemptedRef = useRef<Set<string>>(new Set());

  useEffect(() => {
    if (!user || !wsId || !runtimesQuery.isSuccess || !agentsQuery.isSuccess) {
      return;
    }

    const key = `${wsId}:${user.id}`;
    if (attemptedRef.current.has(key)) {
      return;
    }

    const builtinRuntime = runtimesQuery.data.find(
      (rt) => rt.provider === "builtin" && rt.owner_id === user.id && rt.status === "online",
    );
    if (!builtinRuntime) {
      return;
    }

    const builtinRuntimeIds = new Set(
      runtimesQuery.data
        .filter((rt) => rt.provider === "builtin" && rt.owner_id === user.id)
        .map((rt) => rt.id),
    );
    const alreadyHasPersonalAgent = agentsQuery.data.some(
      (agent) => agent.runtime_id === builtinRuntime.id || (agent.runtime_id ? builtinRuntimeIds.has(agent.runtime_id) : false),
    );
    if (alreadyHasPersonalAgent) {
      attemptedRef.current.add(key);
      return;
    }

    attemptedRef.current.add(key);
    const displayName = user.name?.trim() || "我";
    void api
      .createAgent({
        name: `${displayName}的OPC助手`,
        description: "客户端内置个人随身智能体，直接调用平台模型并在本地工作区协作。",
        runtime_id: builtinRuntime.id,
        visibility: "workspace",
        permission_mode: "public_to",
        invocation_targets: [{ target_type: "workspace" }],
      })
      .then(() => {
        return queryClient.invalidateQueries({ queryKey: agentListOptions(wsId).queryKey });
      })
      .catch(() => {
        attemptedRef.current.delete(key);
      });
  }, [user, wsId, runtimesQuery.isSuccess, runtimesQuery.data, agentsQuery.isSuccess, agentsQuery.data, queryClient]);

  return null;
}
