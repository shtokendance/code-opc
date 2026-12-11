"use client";

import { useEffect, useState } from "react";
import { toast } from "sonner";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { Loader2 } from "@multica/ui/icons";
import {
  useCreatePMConnection,
  useTestPMConnection,
  useUpdatePMConnection,
  type PMConnection,
  type PMProviderDescriptor,
} from "@multica/core/pm-sync";
import { useT } from "../i18n";

export function PMConnectionDialog({
  wsId,
  descriptor,
  connection,
  fieldKeys,
  title,
  description,
  showTest = true,
  open,
  onOpenChange,
}: {
  wsId: string;
  descriptor: PMProviderDescriptor;
  connection?: PMConnection | null;
  /** Optional subset of descriptor credential fields to render (e.g. plugin step vs OAuth app step). */
  fieldKeys?: string[];
  title?: string;
  description?: string;
  showTest?: boolean;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useT("settings");
  const isEdit = Boolean(connection);
  const [values, setValues] = useState<Record<string, string>>({});
  const createMutation = useCreatePMConnection(wsId);
  const updateMutation = useUpdatePMConnection(wsId);
  const testMutation = useTestPMConnection(wsId);

  const fields = fieldKeys
    ? descriptor.credential_fields.filter((f) => fieldKeys.includes(f.key))
    : descriptor.credential_fields;

  useEffect(() => {
    if (!open) return;
    const next: Record<string, string> = {};
    for (const f of descriptor.credential_fields) {
      if (connection) {
        if (f.key === "name") next[f.key] = connection.name ?? "";
        else if (f.key === "base_url") next[f.key] = connection.base_url || f.default || "";
        else if (f.key === "plugin_id") next[f.key] = connection.plugin_id ?? "";
        else if (f.key === "app_id") next[f.key] = connection.app_id ?? "";
        else next[f.key] = "";
      } else {
        next[f.key] = f.default ?? "";
      }
    }
    setValues(next);
  }, [open, connection, descriptor]);

  const pending = createMutation.isPending || updateMutation.isPending;
  const missingRequired = fields.some(
    (f) => f.required && !(values[f.key] ?? "").trim() && !(isEdit && f.key === "plugin_secret"),
  );

  const buildPayload = () => ({
    provider: descriptor.id,
    name: (values.name ?? "").trim(),
    base_url: (values.base_url ?? "").trim() || undefined,
    plugin_id: (values.plugin_id ?? "").trim(),
    plugin_secret: (values.plugin_secret ?? "").trim() || undefined,
    app_id: (values.app_id ?? "").trim() || undefined,
    app_secret: (values.app_secret ?? "").trim() || undefined,
    webhook_secret: (values.webhook_secret ?? "").trim() || undefined,
  });

  const handleSubmit = () => {
    const payload = buildPayload();
    const onSuccess = () => {
      toast.success(isEdit ? t(($) => $.pm_sync.instance_saved) : t(($) => $.pm_sync.instance_created));
      onOpenChange(false);
    };
    const onError = (err: Error) => toast.error(err.message || t(($) => $.pm_sync.save_failed));
    if (isEdit && connection) {
      updateMutation.mutate({ connectionId: connection.id, payload }, { onSuccess, onError });
    } else {
      createMutation.mutate(payload, { onSuccess, onError });
    }
  };

  const handleTest = () => {
    if (!connection) return;
    testMutation.mutate(connection.id, {
      onSuccess: () => toast.success(t(($) => $.pm_sync.test_ok)),
      onError: (err) => toast.error(err instanceof Error ? err.message : t(($) => $.pm_sync.test_failed)),
    });
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>
            {title ??
              (isEdit
                ? t(($) => $.pm_sync.dialog_edit_title, { name: descriptor.name })
                : t(($) => $.pm_sync.dialog_bind_title, { name: descriptor.name }))}
          </DialogTitle>
          <DialogDescription>{description ?? t(($) => $.pm_sync.dialog_desc)}</DialogDescription>
        </DialogHeader>

        <div className="space-y-4 py-2">
          {fields.map((f) => (
            <div key={f.key} className="space-y-1.5">
              <Label htmlFor={`pm-conn-${f.key}`}>{f.label}</Label>
              <Input
                id={`pm-conn-${f.key}`}
                type={f.type === "password" ? "password" : "text"}
                placeholder={
                  isEdit && (f.key === "plugin_secret" || f.key === "app_secret")
                    ? t(($) => $.pm_sync.secret_keep_hint)
                    : f.placeholder
                }
                value={values[f.key] ?? ""}
                onChange={(e) => setValues((prev) => ({ ...prev, [f.key]: e.target.value }))}
                autoComplete="off"
              />
              {f.help ? <p className="text-caption text-muted-foreground">{f.help}</p> : null}
            </div>
          ))}
        </div>

        <DialogFooter className="gap-2 sm:justify-between">
          <div>
            {isEdit && showTest ? (
              <Button type="button" variant="ghost" disabled={testMutation.isPending || pending} onClick={handleTest}>
                {testMutation.isPending ? <Loader2 className="animate-spin" /> : null}
                {t(($) => $.pm_sync.test)}
              </Button>
            ) : null}
          </div>
          <div className="flex gap-2">
            <DialogClose render={<Button type="button" variant="outline" disabled={pending} />}>
              {t(($) => $.pm_sync.cancel)}
            </DialogClose>
            <Button type="button" disabled={missingRequired || pending} onClick={handleSubmit}>
              {pending ? <Loader2 className="animate-spin" /> : null}
              {t(($) => $.pm_sync.save_binding)}
            </Button>
          </div>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
