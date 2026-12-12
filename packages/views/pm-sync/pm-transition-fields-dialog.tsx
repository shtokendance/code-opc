"use client";

import { useState } from "react";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import type { PMFieldSchema } from "@multica/core/pm-sync";
import { useT } from "../i18n";

interface PMTransitionFieldsDialogProps {
  open: boolean;
  title: string;
  fields: PMFieldSchema[];
  pending?: boolean;
  onClose: () => void;
  onSubmit: (values: Record<string, unknown>) => void;
}

export function PMTransitionFieldsDialog({
  open,
  title,
  fields,
  pending,
  onClose,
  onSubmit,
}: PMTransitionFieldsDialogProps) {
  const { t } = useT("settings");
  const [values, setValues] = useState<Record<string, string>>({});

  return (
    <Dialog open={open} onOpenChange={(next) => !next && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
        </DialogHeader>
        <div className="flex flex-col gap-3 py-2">
          {fields.map((f) => (
            <div key={f.key} className="flex flex-col gap-1">
              <label className="text-caption font-medium text-foreground">
                {f.label}
                {f.required ? <span className="ml-0.5 text-destructive">*</span> : null}
              </label>
              {f.options && f.options.length > 0 ? (
                <select
                  className="h-9 rounded-md border bg-background px-3 text-body"
                  value={values[f.key] ?? ""}
                  onChange={(e) => setValues((prev) => ({ ...prev, [f.key]: e.target.value }))}
                >
                  <option value="">{t(($) => $.pm_sync.wf_select_ph)}</option>
                  {f.options.map((opt) => (
                    <option key={opt.value} value={opt.value}>
                      {opt.label}
                    </option>
                  ))}
                </select>
              ) : (
                <Input
                  type={f.type === "date" ? "date" : f.type === "number" ? "number" : "text"}
                  value={values[f.key] ?? ""}
                  onChange={(e) => setValues((prev) => ({ ...prev, [f.key]: e.target.value }))}
                  placeholder={t(($) => $.pm_sync.wf_input_ph, { label: f.label })}
                />
              )}
            </div>
          ))}
        </div>
        <DialogFooter>
          <Button variant="ghost" onClick={onClose} disabled={pending}>
            {t(($) => $.pm_sync.cancel)}
          </Button>
          <Button disabled={pending} onClick={() => onSubmit(values)}>
            {t(($) => $.pm_sync.wf_submit)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
