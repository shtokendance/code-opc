"use client";

import { useQuery } from "@tanstack/react-query";
import { useAuthStore } from "@multica/core/auth";
import { useCurrentWorkspace } from "@multica/core/paths";
import { pmProvidersOptions } from "@multica/core/pm-sync";
import { memberListOptions } from "@multica/core/workspace/queries";
import { ChevronRight } from "@multica/ui/icons";
import { useT } from "../i18n";
import { useNavigation } from "../navigation";
import { LarkMark } from "../settings/components/lark-mark";
import {
  SettingsCard,
  SettingsSection,
  SettingsTab,
} from "../settings/components/settings-layout";
import { FeishuProjectDetail } from "./feishu-project-detail";
import { PMSyncWizard } from "./pm-sync-wizard";

function ProviderMark({ providerId }: { providerId: string }) {
  if (providerId === "feishu_project") {
    return <LarkMark className="size-6" />;
  }
  return (
    <span className="flex size-6 items-center justify-center rounded-md bg-muted text-caption font-semibold text-muted-foreground">
      {providerId.slice(0, 1).toUpperCase()}
    </span>
  );
}

export function ExternalIntegrationsTab() {
  const ws = useCurrentWorkspace();
  const wsId = ws?.id ?? "";
  const navigation = useNavigation();
  const { t } = useT("settings");
  const providersQuery = useQuery(pmProvidersOptions(wsId));
  const providers = providersQuery.data ?? [];
  const currentUser = useAuthStore((s) => s.user);
  const { data: members = [] } = useQuery({
    ...memberListOptions(wsId),
    enabled: !!wsId,
  });
  const myRole = members.find((m) => m.user_id === currentUser?.id)?.role ?? null;
  const isAdmin = myRole === "owner" || myRole === "admin";

  const providerId = navigation.searchParams.get("provider");
  const view = navigation.searchParams.get("view");
  const syncId = navigation.searchParams.get("syncId");
  const initialSpace = navigation.searchParams.get("space") ?? "";
  const descriptor = providers.find((p) => p.id === providerId);

  const navigateTo = (params: Record<string, string | null>) => {
    const next = new URLSearchParams(navigation.searchParams);
    next.set("tab", "external-integrations");
    for (const [k, v] of Object.entries(params)) {
      if (v == null || v === "") next.delete(k);
      else next.set(k, v);
    }
    navigation.push(`${navigation.pathname}?${next.toString()}`);
  };

  if (providerId && descriptor?.status === "available") {
    if (isAdmin && (view === "new-sync" || view === "edit-sync")) {
      return (
        <PMSyncWizard
          key={`${view}:${syncId ?? ""}:${initialSpace}`}
          wsId={wsId}
          descriptor={descriptor}
          mode={view === "edit-sync" ? "edit" : "create"}
          syncId={syncId ?? undefined}
          initialSpaceKey={initialSpace || undefined}
          onExit={() =>
            navigateTo({ provider: providerId, view: null, syncId: null, space: null })
          }
        />
      );
    }
    return (
      <FeishuProjectDetail
        wsId={wsId}
        descriptor={descriptor}
        onBack={() => navigateTo({ provider: null, view: null, syncId: null, space: null })}
        onConfigureSpace={(spaceKey) =>
          navigateTo({ provider: providerId, view: "new-sync", syncId: null, space: spaceKey })
        }
        onNewSync={() =>
          navigateTo({ provider: providerId, view: "new-sync", syncId: null, space: null })
        }
        onEditSync={(id) =>
          navigateTo({ provider: providerId, view: "edit-sync", syncId: id, space: null })
        }
      />
    );
  }

  return (
    <SettingsTab
      title={t(($) => $.pm_sync.catalog_title)}
      description={t(($) => $.pm_sync.catalog_desc)}
      scope="workspace"
    >
      <SettingsSection
        title={t(($) => $.pm_sync.category_task_mgmt)}
        description={t(($) => $.pm_sync.category_task_mgmt_desc)}
      >
        <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
          {providers.map((p) => {
            const available = p.status === "available";
            return (
              <SettingsCard key={p.id} className={available ? "" : "opacity-60"}>
                <button
                  type="button"
                  disabled={!available}
                  onClick={() => navigateTo({ provider: p.id })}
                  className="flex w-full items-center gap-3 px-4 py-4 text-left transition-colors hover:bg-accent/50 disabled:cursor-default disabled:hover:bg-transparent"
                >
                  <ProviderMark providerId={p.id} />
                  <span className="min-w-0 flex-1">
                    <span className="flex items-center gap-2">
                      <span className="text-body font-semibold">{p.name}</span>
                      {!available ? (
                        <span className="rounded-full bg-muted px-2 py-0.5 text-caption text-muted-foreground">
                          {t(($) => $.pm_sync.coming_soon)}
                        </span>
                      ) : null}
                    </span>
                    <span className="mt-0.5 block truncate text-caption text-muted-foreground">
                      {p.description}
                    </span>
                  </span>
                  <ChevronRight className="size-4 shrink-0 text-muted-foreground" />
                </button>
              </SettingsCard>
            );
          })}
        </div>
      </SettingsSection>
    </SettingsTab>
  );
}
