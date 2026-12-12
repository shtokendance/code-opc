"use client";

import { useMemo, useState } from "react";
import { ArrowRight, Blocks, Loader2, Plug, Plus, Server } from "@multica/ui/icons";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { paths, useCurrentWorkspace } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { useFeatureEnabled } from "@multica/core/config";
import { PLUGINS_V1_FLAG } from "@multica/core/feature-flags";
import { cn } from "@multica/ui/lib/utils";
import { workspaceMcpServersOptions } from "@multica/core/workspace/queries";
import {
  useCreateWorkspaceMcpServer,
  useDeleteWorkspaceMcpServer,
  useUpdateWorkspaceMcpServer,
} from "@multica/core/workspace/mutations";
import type { WorkspaceMcpServer } from "@multica/core/types";
import { McpServerDialog } from "../../agents/components/tabs/mcp-server-dialog";
import type { ManagedMcpServer } from "../../agents/components/tabs/mcp-config-model";
import { McpServerRow } from "../../common/mcp-server-row";
import { mcpTransportLabel } from "../../common/mcp-transport";
import { useT } from "../../i18n";
import {
  SettingsCard,
  SettingsReadOnlyNotice,
  SettingsSection,
  SettingsTab,
} from "./settings-layout";
import { AppLink, useOptionalNavigation } from "../../navigation";
import { useComposioAvailable } from "../../common/use-composio-available";
import { settingsHref } from "./settings-navigation";

/**
 * The workspace MCP server library (GH #6062).
 *
 * Two things shape this screen and are worth stating up front:
 *
 *  - A server added here is given to NO agent. It is a library entry, exactly
 *    like a workspace skill: an agent owner assigns it on the agent's own MCP
 *    tab, where it also gets a per-agent on/off toggle. Nothing here reaches an
 *    agent implicitly.
 *  - The stored configuration is WRITE-ONLY. The API returns names and
 *    transports, never urls / commands / headers / env, so there is no
 *    "current value" to prefill and replacing a server means supplying its
 *    complete configuration again. Renaming stays separate and never touches
 *    the write-only entry.
 */
export function McpTab() {
  const { t } = useT("settings");
  const workspace = useCurrentWorkspace();
  const wsId = workspace?.id ?? "";
  const currentMember = useCurrentMember(wsId);
  const canManage =
    currentMember.role === "owner" || currentMember.role === "admin";

  const serversQuery = useQuery(workspaceMcpServersOptions(wsId));
  const createServer = useCreateWorkspaceMcpServer(wsId);
  const updateServer = useUpdateWorkspaceMcpServer(wsId);
  const deleteServer = useDeleteWorkspaceMcpServer(wsId);

  const servers = useMemo(() => serversQuery.data ?? [], [serversQuery.data]);
  const existingNames = useMemo(
    () => new Set(servers.map((server) => server.name)),
    [servers],
  );

  const [editorOpen, setEditorOpen] = useState(false);
  const [editingServer, setEditingServer] = useState<WorkspaceMcpServer | null>(
    null,
  );
  const [renamingServer, setRenamingServer] =
    useState<WorkspaceMcpServer | null>(null);
  const [renameDraft, setRenameDraft] = useState("");
  const [renameError, setRenameError] = useState("");
  const [renamePending, setRenamePending] = useState(false);
  const [deletingServer, setDeletingServer] = useState<WorkspaceMcpServer | null>(
    null,
  );
  const [viewingEnterpriseServer, setViewingEnterpriseServer] =
    useState<WorkspaceMcpServer | null>(null);

  // The dialog is shared with the agent MCP tab, which hands it the saved
  // entry to prefill. Here there is nothing to prefill — an edit always
  // starts from an empty form and REPLACES the entry. The transport still
  // comes from the safe summary so the form opens on the right one.
  const dialogServer: ManagedMcpServer | null = useMemo(
    () =>
      editingServer
        ? {
            name: editingServer.name,
            config: {},
            container: "mcpServers",
            transport: editingServer.transport,
            // The library has no per-agent toggle; this field only feeds the
            // dialog's shape.
            enabled: true,
          }
        : null,
    [editingServer],
  );

  const handleSaveServer = async (
    name: string,
    config: Record<string, unknown>,
  ) => {
    try {
      if (editingServer) {
        await updateServer.mutateAsync({ serverId: editingServer.id, config });
      } else {
        await createServer.mutateAsync({ name, config });
      }
      toast.success(
        editingServer
          ? t(($) => $.mcp.updated_toast)
          : t(($) => $.mcp.added_toast),
      );
    } catch (error) {
      toast.error(
        error instanceof Error && error.message
          ? error.message
          : t(($) => $.mcp.save_failed_toast),
      );
      throw error;
    }
  };

  const startRename = (server: WorkspaceMcpServer) => {
    if (renamePending) return;
    setRenamingServer(server);
    setRenameDraft(server.name);
    setRenameError("");
  };

  const cancelRename = () => {
    if (renamePending) return;
    setRenamingServer(null);
    setRenameDraft("");
    setRenameError("");
  };

  const handleRename = async () => {
    if (!renamingServer || renamePending) return;
    const name = renameDraft.trim();
    if (name === "") {
      setRenameError(t(($) => $.mcp.rename_required));
      return;
    }
    if (!/^[A-Za-z0-9_-]+$/.test(name)) {
      setRenameError(t(($) => $.mcp.rename_invalid));
      return;
    }
    if (name !== renamingServer.name && existingNames.has(name)) {
      setRenameError(t(($) => $.mcp.rename_duplicate));
      return;
    }
    if (name === renamingServer.name) {
      cancelRename();
      return;
    }

    setRenamePending(true);
    try {
      await updateServer.mutateAsync({ serverId: renamingServer.id, name });
      toast.success(t(($) => $.mcp.renamed_toast));
      setRenamingServer(null);
      setRenameDraft("");
      setRenameError("");
    } catch (error) {
      const message =
        error instanceof Error && error.message
          ? error.message
          : t(($) => $.mcp.rename_failed_toast);
      setRenameError(message);
      toast.error(message);
    } finally {
      setRenamePending(false);
    }
  };

  const handleDelete = async () => {
    if (!deletingServer) return;
    try {
      await deleteServer.mutateAsync(deletingServer.id);
      toast.success(t(($) => $.mcp.removed_toast));
      setDeletingServer(null);
    } catch (error) {
      toast.error(
        error instanceof Error && error.message
          ? error.message
          : t(($) => $.mcp.remove_failed_toast),
      );
    }
  };

  return (
    <SettingsTab
      title={t(($) => $.page.tabs.mcp)}
      description={t(($) => $.mcp.description)}
      scope="workspace"
    >
      {!canManage && !currentMember.isLoading ? (
        <SettingsReadOnlyNotice wsId={wsId} />
      ) : null}
      <ToolSourcesOverview />
      <SettingsSection
        title={t(($) => $.mcp.servers_title)}
        description={t(($) => $.mcp.write_only_note)}
        action={
          canManage ? (
            <Button
              size="sm"
              disabled={renamePending}
              onClick={() => {
                cancelRename();
                setEditingServer(null);
                setEditorOpen(true);
              }}
            >
              <Plus className="h-4 w-4" />
              {t(($) => $.mcp.add_server)}
            </Button>
          ) : null
        }
      >
        <SettingsCard>
          {serversQuery.isLoading ? (
            <div className="flex items-center justify-center py-8 text-muted-foreground">
              <Loader2 className="h-4 w-4 animate-spin motion-reduce:animate-none" />
            </div>
          ) : servers.length === 0 ? (
            <div className="px-4 py-8 text-center">
              <Server className="mx-auto h-5 w-5 text-muted-foreground" />
              <p className="mt-3 text-body font-medium">
                {t(($) => $.mcp.empty_title)}
              </p>
            </div>
          ) : (
            <ul className="divide-y divide-surface-border">
              {servers.map((server) => {
                const isEnterprise = server.source === "enterprise";
                const enterpriseBadge = isEnterprise ? (
                  <Badge variant="secondary">
                    {t(($) => $.mcp.enterprise_badge)}
                  </Badge>
                ) : null;
                const disabledBadge =
                  server.enabled === false ? (
                    <Badge variant="secondary">
                      {t(($) => $.mcp.disabled_badge)}
                    </Badge>
                  ) : null;
                const statusNode =
                  enterpriseBadge || disabledBadge ? (
                    <>
                      {enterpriseBadge}
                      {disabledBadge}
                    </>
                  ) : undefined;

                return (
                  <McpServerRow
                    key={server.id || server.name}
                    name={server.name}
                    transport={server.transport}
                    meta={
                      isEnterprise
                        ? t(($) => $.mcp.tools_count, {
                            count: server.tools?.length ?? 0,
                          })
                        : server.agent_count === undefined
                          ? undefined
                          : server.agent_count > 0
                            ? t(($) => $.mcp_usage.agent_count, {
                                count: server.agent_count,
                              })
                            : t(($) => $.mcp_usage.none)
                    }
                    status={statusNode}
                    canManage={canManage}
                    readOnlyView={isEnterprise}
                    actionsDisabled={renamePending}
                    rename={
                      !isEnterprise && renamingServer?.id === server.id
                        ? {
                            draft: renameDraft,
                            error: renameError,
                            pending: renamePending,
                            onChange: (value) => {
                              setRenameDraft(value);
                              setRenameError("");
                            },
                            onCancel: cancelRename,
                            onSubmit: () => void handleRename(),
                          }
                        : undefined
                    }
                    labels={{
                      rename: t(($) => $.mcp.rename_action),
                      renameAria: t(($) => $.mcp.rename_server),
                      renameSave: t(($) => $.mcp.rename_save),
                      renameCancel: t(($) => $.mcp.rename_cancel),
                      configure: isEnterprise
                        ? t(($) => $.mcp.view_config)
                        : t(($) => $.mcp.replace_config),
                      configureAria: isEnterprise
                        ? t(($) => $.mcp.view_config)
                        : t(($) => $.mcp.replace_config),
                      remove: t(($) => $.mcp.remove_action),
                      removeAria: t(($) => $.mcp.remove_server),
                    }}
                    onRenameStart={() => startRename(server)}
                    onConfigure={() => {
                      cancelRename();
                      if (isEnterprise) {
                        setViewingEnterpriseServer(server);
                        return;
                      }
                      setEditingServer(server);
                      setEditorOpen(true);
                    }}
                    onRemove={() => {
                      cancelRename();
                      setDeletingServer(server);
                    }}
                  />
                );
              })}
            </ul>
          )}
        </SettingsCard>
      </SettingsSection>

      <McpServerDialog
        open={editorOpen}
        server={dialogServer}
        existingNames={existingNames}
        replacementMode={editingServer !== null}
        onOpenChange={setEditorOpen}
        onSave={handleSaveServer}
      />

      <EnterpriseMcpDetailDialog
        server={viewingEnterpriseServer}
        onOpenChange={(open) => {
          if (!open) setViewingEnterpriseServer(null);
        }}
      />

      <AlertDialog
        open={deletingServer !== null}
        onOpenChange={(open) => {
          if (!open) setDeletingServer(null);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t(($) => $.mcp.delete_title)}</AlertDialogTitle>
            <AlertDialogDescription>
              {t(($) => $.mcp.delete_description, { name: deletingServer?.name ?? "" })}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleteServer.isPending}>
              {t(($) => $.mcp.cancel)}
            </AlertDialogCancel>
            <AlertDialogAction
              onClick={(event) => {
                event.preventDefault();
                void handleDelete();
              }}
              disabled={deleteServer.isPending}
            >
              {deleteServer.isPending ? (
                <Loader2 className="h-4 w-4 animate-spin motion-reduce:animate-none" />
              ) : null}
              {t(($) => $.mcp.delete_confirm)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </SettingsTab>
  );
}

function EnterpriseMcpDetailDialog({
  server,
  onOpenChange,
}: {
  server: WorkspaceMcpServer | null;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useT("settings");
  const tools = server?.tools ?? [];

  return (
    <Dialog open={server !== null} onOpenChange={onOpenChange}>
      <DialogContent className="flex max-h-[85vh] flex-col gap-0 overflow-hidden p-0 sm:max-w-2xl">
        <DialogHeader className="shrink-0 gap-1.5 border-b px-5 py-4 pr-12">
          <div className="flex flex-wrap items-center gap-2">
            <DialogTitle className="truncate">{server?.name ?? ""}</DialogTitle>
            <Badge variant="secondary">
              {t(($) => $.mcp.enterprise_badge)}
            </Badge>
          </div>
          <DialogDescription>
            {t(($) => $.mcp.enterprise_readonly_note)}
          </DialogDescription>
        </DialogHeader>

        <div className="min-h-0 flex-1 space-y-5 overflow-y-auto px-5 py-4">
          <dl className="grid gap-3 rounded-lg border border-surface-border bg-muted/30 p-3.5 sm:grid-cols-2">
            <div className="min-w-0">
              <dt className="text-micro font-medium text-muted-foreground">
                {t(($) => $.mcp.enterprise_service_id)}
              </dt>
              <dd className="mt-0.5 truncate font-mono text-caption text-foreground">
                {server?.id ?? ""}
              </dd>
            </div>
            <div className="min-w-0">
              <dt className="text-micro font-medium text-muted-foreground">
                {t(($) => $.mcp.enterprise_transport)}
              </dt>
              <dd className="mt-0.5 text-caption text-foreground">
                {mcpTransportLabel(server?.transport ?? "unknown")}
              </dd>
            </div>
            {server?.description ? (
              <div className="sm:col-span-2">
                <dd className="text-caption leading-5 text-muted-foreground">
                  {server.description}
                </dd>
              </div>
            ) : null}
          </dl>

          <section className="space-y-2.5">
            <div className="flex items-center justify-between">
              <h3 className="text-body font-medium">
                {t(($) => $.mcp.enterprise_tools_title)}
              </h3>
              <span className="text-caption text-muted-foreground">
                {t(($) => $.mcp.tools_count, { count: tools.length })}
              </span>
            </div>

            {tools.length === 0 ? (
              <p className="rounded-lg border border-surface-border px-4 py-6 text-center text-caption text-muted-foreground">
                {t(($) => $.mcp.enterprise_tools_empty)}
              </p>
            ) : (
              <ul className="divide-y divide-surface-border rounded-lg border border-surface-border">
                {tools.map((tool) => (
                  <li key={tool.name} className="space-y-2 px-4 py-3">
                    <div className="font-mono text-caption font-medium text-foreground">
                      {tool.name}
                    </div>
                    {tool.description ? (
                      <p className="text-caption leading-5 text-muted-foreground">
                        {tool.description}
                      </p>
                    ) : null}
                    {tool.input_schema !== undefined ? (
                      <details className="group">
                        <summary className="cursor-pointer select-none text-micro font-medium text-muted-foreground hover:text-foreground">
                          {t(($) => $.mcp.enterprise_schema_label)}
                        </summary>
                        <pre className="mt-2 max-h-60 overflow-auto rounded-md border border-surface-border bg-muted/40 p-2.5 font-mono text-micro leading-5 text-foreground">
                          {JSON.stringify(tool.input_schema, null, 2)}
                        </pre>
                      </details>
                    ) : null}
                  </li>
                ))}
              </ul>
            )}
          </section>
        </div>

        <DialogFooter className="shrink-0 border-t px-5 py-3">
          <Button variant="outline" onClick={() => onOpenChange(false)}>
            {t(($) => $.mcp.close)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/**
 * Three things give agents outside tools, and they differ in who owns the
 * credential and who can use it. Name all three here — the page people look
 * for when they think "MCP" — and link to the other two.
 */
function ToolSourcesOverview() {
  const { t } = useT("settings");
  const { t: tl } = useT("layout");
  const workspaceSlug = useCurrentWorkspace()?.slug;
  const navigation = useOptionalNavigation();
  const appsAvailable = useComposioAvailable();
  const tabHref = (tab: string) =>
    navigation
      ? settingsHref(navigation.pathname, navigation.searchParams, tab)
      : `?tab=${tab}`;
  const pluginsEnabled = useFeatureEnabled(PLUGINS_V1_FLAG, false);
  const sources = [
    {
      key: "mcp",
      icon: Server,
      title: t(($) => $.page.tabs.mcp),
      description: t(($) => $.mcp_sources.mcp),
      href: null,
    },
    ...(appsAvailable && workspaceSlug
      ? [
          {
            key: "apps",
            icon: Plug,
            title: tl(($) => $.nav.apps),
            description: t(($) => $.mcp_sources.apps),
            href: paths.workspace(workspaceSlug).apps(),
          },
        ]
      : []),
    ...(pluginsEnabled
      ? [
          {
            key: "plugins",
            icon: Blocks,
            title: t(($) => $.page.tabs.plugins),
            description: t(($) => $.mcp_sources.plugins),
            href: tabHref("plugins"),
          },
        ]
      : []),
  ];
  // With nothing to compare against, the explainer would only restate the
  // page description.
  if (sources.length < 2) return null;
  return (
    <SettingsSection title={t(($) => $.mcp_sources.title)}>
      <div
        className={cn(
          "grid overflow-hidden rounded-xl border border-surface-border bg-surface",
          sources.length === 3 ? "sm:grid-cols-3" : "sm:grid-cols-2",
        )}
      >
        {sources.map((source, index) => {
          const Icon = source.icon;
          const body = (
            <>
              <span className="flex items-center gap-2 text-body font-medium">
                <Icon className="size-4 text-muted-foreground" aria-hidden="true" />
                {source.title}
                {source.href ? (
                  <ArrowRight
                    className="ml-auto size-3.5 text-muted-foreground"
                    aria-hidden="true"
                  />
                ) : (
                  <span className="ml-auto rounded-full bg-muted px-2 py-0.5 text-micro font-medium text-muted-foreground">
                    {t(($) => $.mcp_sources.current)}
                  </span>
                )}
              </span>
              <span className="mt-1.5 block text-caption leading-5 text-muted-foreground">
                {source.description}
              </span>
            </>
          );
          const className = cn(
            "block px-4 py-3.5",
            index > 0 && "border-t border-surface-border sm:border-l sm:border-t-0",
          );
          return source.href ? (
            <AppLink
              key={source.key}
              href={source.href}
              className={cn(
                className,
                "transition-colors hover:bg-surface-hover focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-ring",
              )}
            >
              {body}
            </AppLink>
          ) : (
            <div key={source.key} className={cn(className, "bg-muted/30")}>
              {body}
            </div>
          );
        })}
      </div>
    </SettingsSection>
  );
}
