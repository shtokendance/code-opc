"use client";

import { useEffect, useState } from "react";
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
import { Loader2 } from "@multica/ui/icons";
import type { PMScopeFilter } from "@multica/core/pm-sync";
import { useT } from "../i18n";

export function scopeFromDays(days: string, onlyOpen: boolean): PMScopeFilter {
  const updated_after =
    days === "all" ? undefined : new Date(Date.now() - Number(days) * 86400_000).toISOString();
  return { updated_after, only_open: onlyOpen };
}

export function PMBackfillDialog({
  open,
  pending,
  onOpenChange,
  onSubmit,
}: {
  open: boolean;
  pending: boolean;
  onOpenChange: (open: boolean) => void;
  onSubmit: (scope: PMScopeFilter) => void;
}) {
  const { t } = useT("settings");
  const [days, setDays] = useState("30");
  const [onlyOpen, setOnlyOpen] = useState(true);

  useEffect(() => {
    if (open) {
      setDays("30");
      setOnlyOpen(true);
    }
  }, [open]);

  const rangeOptions = [
    { value: "7", label: t(($) => $.pm_sync.range_7d) },
    { value: "30", label: t(($) => $.pm_sync.range_30d) },
    { value: "90", label: t(($) => $.pm_sync.range_90d) },
    { value: "all", label: t(($) => $.pm_sync.range_all) },
  ];

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{t(($) => $.pm_sync.backfill_title)}</DialogTitle>
          <DialogDescription>{t(($) => $.pm_sync.backfill_desc)}</DialogDescription>
        </DialogHeader>
        <div className="space-y-4 py-2">
          <div className="space-y-1.5">
            <Label>{t(($) => $.pm_sync.time_range)}</Label>
            <Select items={rangeOptions} value={days} onValueChange={(v) => setDays(v ?? "30")}>
              <SelectTrigger className="w-full">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {rangeOptions.map((o) => (
                  <SelectItem key={o.value} value={o.value}>
                    {o.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
          <label className="flex items-center gap-2 text-body">
            <Checkbox checked={onlyOpen} onCheckedChange={(checked) => setOnlyOpen(Boolean(checked))} />
            {t(($) => $.pm_sync.backfill_only_open)}
          </label>
        </div>
        <DialogFooter>
          <DialogClose render={<Button variant="outline" disabled={pending} />}>
            {t(($) => $.pm_sync.cancel)}
          </DialogClose>
          <Button disabled={pending} onClick={() => onSubmit(scopeFromDays(days, onlyOpen))}>
            {pending ? <Loader2 className="animate-spin" /> : null}
            {t(($) => $.pm_sync.start_backfill)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
