"use client";

import * as React from "react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { browserApi } from "@/lib/api";
import { formatRelativeTime } from "@/lib/format";

type Alarm = { id: number; text: string; created_at: string; mailed_at?: string };

/**
 * The open alarms of billing-svc, on top of the first page. Each stays until
 * somebody closes it, also when no mail about it could be sent.
 */
export function Alarms() {
  const [alarms, setAlarms] = React.useState<Alarm[] | null>(null);
  const [error, setError] = React.useState<string | null>(null);

  const load = React.useCallback(async () => {
    try {
      const got = await browserApi().get<{ alarms: Alarm[] }>("/api/v1/admin/alarms");
      setAlarms(got.alarms);
      setError(null);
    } catch (e) {
      setError((e as Error).message);
    }
  }, []);

  React.useEffect(() => {
    void load();
    const again = setInterval(load, 60_000);
    return () => clearInterval(again);
  }, [load]);

  async function close(alarm: Alarm) {
    try {
      await browserApi().post(`/api/v1/admin/alarms/${alarm.id}/close`, {});
    } catch (e) {
      toast.error((e as Error).message);
    }
    await load();
  }

  return (
    <section aria-label="Alarms" className="mb-6 space-y-3">
      {error ? (
        <p
          role="alert"
          className="rounded-md border border-red-300 bg-red-50 p-3 text-sm text-red-800 dark:border-red-700 dark:bg-red-950 dark:text-red-200"
        >
          Could not load the alarms, so there may be some: {error}
        </p>
      ) : null}
      {alarms === null ? (
        error ? null : <p className="text-sm text-muted-foreground">Loading alarms…</p>
      ) : alarms.length === 0 ? (
        error ? null : <p className="text-sm text-muted-foreground">No open alarms.</p>
      ) : (
        <ul className="divide-y divide-border rounded-md border border-red-300 dark:border-red-700">
          {alarms.map((alarm) => (
            <li key={alarm.id} className="flex items-center justify-between gap-4 p-3 text-sm">
              <div className="min-w-0">
                <p className="break-words">{alarm.text}</p>
                <p className="mt-0.5 text-xs text-muted-foreground" title={alarm.created_at}>
                  {formatRelativeTime(alarm.created_at)}
                  {alarm.mailed_at ? "" : ", not mailed"}
                </p>
              </div>
              <Button size="sm" variant="outline" onClick={() => close(alarm)}>
                Close
              </Button>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}
