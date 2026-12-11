"use client";

import { useEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { Button } from "@multica/ui/components/ui/button";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Label } from "@multica/ui/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import { Loader2 } from "@multica/ui/icons";
import { useAuthStore } from "@multica/core/auth";
import {
  pmTargetWorkspacesOptions,
  useCreatePMImport,
  usePreviewPMCount,
  type PMProviderDescriptor,
  type PMRemoteProject,
} from "@multica/core/pm-sync";
import { useT } from "../i18n";
import { scopeFromDays } from "./pm-backfill-dialog";

export function PMImportDialog({
  wsId,
  descriptor,
  connectionId,
  spaces,
  open,
  onOpenChange,
}: {
  wsId: string;
  descriptor: PMProviderDescriptor;
  connectionId: string;
  spaces: PMRemoteProject[];
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useT("settings");
  const [spaceKey, setSpaceKey] = useState("");
  const [days, setDays] = useState("30");
  const [onlyOpen, setOnlyOpen] = useState(true);
  const [targetWorkspaceId, setTargetWorkspaceId] = useState("__auto__");
  const [alsoSync, setAlsoSync] = useState(false);
  const [direction, setDirection] = useState("bidirectional");

  const currentUserID = useAuthStore((s) => s.user?.id ?? "");
  const workspacesQuery = useQuery(pmTargetWorkspacesOptions(currentUserID));
  const previewMutation = usePreviewPMCount();
  const importMutation = useCreatePMImport(wsId);

  const availableWorkspaces = (workspacesQuery.data ?? []).filter((w) => !w.has_pm_sync);

  useEffect(() => {
    if (open) {
      setSpaceKey("");
      setDays("30");
      setOnlyOpen(true);
      setTargetWorkspaceId("__auto__");
      setAlsoSync(false);
      previewMutation.reset();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  const types = ["story", "issue"];
  const scope = scopeFromDays(days, onlyOpen);
  const estimate = previewMutation.data;

  const rangeOptions = [
    { value: "7", label: t(($) => $.pm_sync.range_7d) },
    { value: "30", label: t(($) => $.pm_sync.range_30d) },
    { value: "90", label: t(($) => $.pm_sync.range_90d) },
    { value: "all", label: t(($) => $.pm_sync.range_all) },
  ];
  const workspaceOptions = [
    { value: "__auto__", label: t(($) => $.pm_sync.target_auto) },
    ...availableWorkspaces.map((w) => ({ value: w.id, label: w.name })),
  ];
  const directionOptions = [
    { value: "bidirectional", label: t(($) => $.pm_sync.dir_bi) },
    { value: "inbound_only", label: t(($) => $.pm_sync.dir_in) },
  ];

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{t(($) => $.pm_sync.onetime_title)}</DialogTitle>
          <DialogDescription>{t(($) => $.pm_sync.import_dialog_desc)}</DialogDescription>
        </DialogHeader>

        <Tabs defaultValue="api">
          <TabsList>
            <TabsTrigger value="api">{t(($) => $.pm_sync.tab_api)}</TabsTrigger>
            <TabsTrigger value="file" disabled>
              {t(($) => $.pm_sync.tab_file_soon)}
            </TabsTrigger>
          </TabsList>
          <TabsContent value="api" className="space-y-4 pt-4">
            <div className="space-y-1.5">
              <Label>{t(($) => $.pm_sync.source_space)}</Label>
              <Select
                items={spaces.map((sp) => ({ value: sp.key, label: sp.name || sp.key }))}
                value={spaceKey}
                onValueChange={(v) => setSpaceKey(v ?? "")}
              >
                <SelectTrigger className="w-full">
                  <SelectValue placeholder={t(($) => $.pm_sync.select_space)} />
                </SelectTrigger>
                <SelectContent>
                  {spaces.map((sp) => (
                    <SelectItem key={sp.key} value={sp.key}>
                      {sp.name || sp.key}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>

            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1.5">
                <Label>{t(($) => $.pm_sync.time_range)}</Label>
                <Select items={rangeOptions} value={days} onValueChange={(v) => setDays(v ?? "30")}>
                  <SelectTrigger className="w-full"><SelectValue /></SelectTrigger>
                  <SelectContent>
                    {rangeOptions.map((o) => (
                      <SelectItem key={o.value} value={o.value}>{o.label}</SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
              <div className="space-y-1.5">
                <Label>{t(($) => $.pm_sync.target_space)}</Label>
                <Select items={workspaceOptions} value={targetWorkspaceId} onValueChange={(v) => setTargetWorkspaceId(v ?? "__auto__")}>
                  <SelectTrigger className="w-full"><SelectValue /></SelectTrigger>
                  <SelectContent>
                    {workspaceOptions.map((o) => (
                      <SelectItem key={o.value} value={o.value}>{o.label}</SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
            </div>

            <label className="flex items-center gap-2 text-body">
              <Checkbox checked={onlyOpen} onCheckedChange={(c) => setOnlyOpen(Boolean(c))} />
              {t(($) => $.pm_sync.only_open)}
            </label>

            <div className="flex items-center justify-between rounded-md bg-muted/40 px-3 py-2 text-caption">
              <span>
                {estimate
                  ? t(($) => $.pm_sync.estimate_prefix, { count: estimate.total })
                  : t(($) => $.pm_sync.estimate_hint)}
              </span>
              <Button
                variant="outline"
                size="xs"
                disabled={!spaceKey || previewMutation.isPending}
                onClick={() =>
                  previewMutation.mutate({
                    connectionId,
                    projectKey: spaceKey,
                    filter: { work_item_types: types, ...scope },
                  })
                }
              >
                {previewMutation.isPending ? <Loader2 className="animate-spin" /> : null}
                {t(($) => $.pm_sync.estimate_btn)}
              </Button>
            </div>

            <div className="space-y-2 rounded-md border p-3">
              <label className="flex items-center gap-2 text-body font-medium">
                <Checkbox checked={alsoSync} onCheckedChange={(c) => setAlsoSync(Boolean(c))} />
                {t(($) => $.pm_sync.also_sync)}
              </label>
              {alsoSync ? (
                <Select items={directionOptions} value={direction} onValueChange={(v) => setDirection(v ?? "bidirectional")}>
                  <SelectTrigger className="w-full"><SelectValue /></SelectTrigger>
                  <SelectContent>
                    {directionOptions.map((o) => (
                      <SelectItem key={o.value} value={o.value}>{o.label}</SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              ) : null}
            </div>
          </TabsContent>
        </Tabs>

        <DialogFooter>
          <DialogClose render={<Button variant="outline" disabled={importMutation.isPending} />}>
            {t(($) => $.pm_sync.cancel)}
          </DialogClose>
          <Button
            disabled={!spaceKey || importMutation.isPending}
            onClick={() =>
              importMutation.mutate(
                {
                  provider: descriptor.id,
                  connection_id: connectionId,
                  target_workspace_id: targetWorkspaceId,
                  external_project_key: spaceKey,
                  external_project_name: spaces.find((s) => s.key === spaceKey)?.name,
                  sync_direction: alsoSync ? direction : "inbound_only",
                  work_item_types: types,
                  scope_filter: scope,
                  also_create_sync: alsoSync,
                },
                {
                  onSuccess: () => {
                    toast.success(alsoSync ? t(($) => $.pm_sync.sync_and_import_started_toast) : t(($) => $.pm_sync.import_started_toast));
                    onOpenChange(false);
                  },
                  onError: (err) => toast.error(err instanceof Error ? err.message : t(($) => $.pm_sync.import_failed)),
                },
              )
            }
          >
            {importMutation.isPending ? <Loader2 className="animate-spin" /> : null}
            {t(($) => $.pm_sync.start_import)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
