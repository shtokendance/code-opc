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
import { useQuery } from "@tanstack/react-query";
import { pmUserBindingOptions, useCreatePMSprint, type PMSprint } from "@multica/core/pm-sync";
import { useT } from "../i18n";

function formatLocalDateInput(date: Date): string {
  const year = date.getFullYear();
  const month = String(date.getMonth() + 1).padStart(2, "0");
  const day = String(date.getDate()).padStart(2, "0");
  return `${year}-${month}-${day}`;
}

function defaultSprintDates(): { start: string; end: string } {
  const now = new Date();
  const end = new Date(now.getFullYear(), now.getMonth(), now.getDate() + 14);
  return {
    start: formatLocalDateInput(now),
    end: formatLocalDateInput(end),
  };
}

export function SprintCreateDialog({
  wsId,
  open,
  onOpenChange,
  onCreated,
}: {
  wsId: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onCreated?: (sprint: PMSprint) => void;
}) {
  const { t } = useT("layout");
  const [name, setName] = useState("");
  const [startAt, setStartAt] = useState(() => defaultSprintDates().start);
  const [endAt, setEndAt] = useState(() => defaultSprintDates().end);
  const createMutation = useCreatePMSprint(wsId);
  const bindingQuery = useQuery({ ...pmUserBindingOptions(wsId), enabled: open });
  const unbound = bindingQuery.data ? !bindingQuery.data.bound : false;

  useEffect(() => {
    if (open) {
      const defaults = defaultSprintDates();
      setName("");
      setStartAt(defaults.start);
      setEndAt(defaults.end);
    }
  }, [open]);

  const valid = Boolean(name.trim() && startAt && endAt && startAt <= endAt);

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{t(($) => $.panels.sprints.create_title)}</DialogTitle>
          <DialogDescription>{t(($) => $.panels.sprints.create_desc)}</DialogDescription>
        </DialogHeader>
        <div className="space-y-4 py-2">
          {unbound ? (
            <div className="rounded-md border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-caption text-amber-700 dark:text-amber-300">
              {t(($) => $.panels.sprints.create_unbound_hint)}
            </div>
          ) : null}
          <div className="space-y-1.5">
            <Label htmlFor="pm-sprint-name">{t(($) => $.panels.sprints.field_name)}</Label>
            <Input
              id="pm-sprint-name"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder={t(($) => $.panels.sprints.name_placeholder)}
            />
          </div>
          <div className="grid grid-cols-2 gap-3">
            <div className="space-y-1.5">
              <Label htmlFor="pm-sprint-start">{t(($) => $.panels.sprints.field_start)}</Label>
              <Input id="pm-sprint-start" type="date" value={startAt} onChange={(e) => setStartAt(e.target.value)} />
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="pm-sprint-end">{t(($) => $.panels.sprints.field_end)}</Label>
              <Input id="pm-sprint-end" type="date" value={endAt} onChange={(e) => setEndAt(e.target.value)} />
            </div>
          </div>
        </div>
        <DialogFooter>
          <DialogClose render={<Button variant="outline" disabled={createMutation.isPending} />}>
            {t(($) => $.panels.sprints.cancel)}
          </DialogClose>
          <Button
            disabled={!valid || unbound || createMutation.isPending}
            onClick={() =>
              createMutation.mutate(
                { name: name.trim(), start_at: startAt, end_at: endAt },
                {
                  onSuccess: (sp) => {
                    toast.success(t(($) => $.panels.sprints.create_ok));
                    onOpenChange(false);
                    onCreated?.(sp);
                  },
                  onError: (err) => toast.error(err instanceof Error ? err.message : t(($) => $.panels.sprints.create_failed)),
                },
              )
            }
          >
            {createMutation.isPending ? <Loader2 className="animate-spin" /> : null}
            {t(($) => $.panels.sprints.create_submit)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
