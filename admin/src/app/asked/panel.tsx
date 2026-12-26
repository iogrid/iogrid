"use client";

import * as React from "react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { browserApi } from "@/lib/api";
import { formatRelativeTime } from "@/lib/format";

interface Wish {
  mail: string;
  /** "invitation", or the thing that is not open yet. */
  what: string;
  /** What brings him, with an invitation. */
  wants?: string;
  asked_at: string;
  invited: boolean;
  /** Somebody has signed in with this address before. */
  account?: boolean;
}
interface Person {
  mail: string;
  invited: boolean;
  account: boolean;
  /** The first time that he asked for anything. */
  since: string;
  /** What he asks for, in words. */
  asks: string[];
  /** He asks to come in, and not only to hear when something opens. */
  wantsIn: boolean;
}

const PATH = "/api/v1/admin/wishes";

const WANTS: Record<string, string> = {
  "": "an invitation",
  phone: "an invitation: a phone",
  mac: "an invitation: his Mac",
  both: "an invitation: a phone and his Mac",
  vpn: "an invitation: the VPN",
};
const OPENS: Record<string, string> = {
  vpn: "a mail when the VPN opens",
  small: "a mail when small Macs get work",
  box: "a mail when containers open",
  gpu: "a mail when graphics power opens",
  home: "a mail when internet for companies opens",
};

/** One row for each address, in the order of the list. */
export function people(wishes: Wish[]): Person[] {
  const by = new Map<string, Person>();
  for (const w of wishes) {
    const p = by.get(w.mail) ?? { mail: w.mail, invited: w.invited, account: w.account === true, since: w.asked_at, asks: [], wantsIn: false };
    if (w.asked_at < p.since) p.since = w.asked_at;
    if (w.what === "invitation") p.wantsIn = true;
    p.asks.push((w.what === "invitation" ? WANTS[w.wants ?? ""] : OPENS[w.what]) ?? [w.what, w.wants].filter(Boolean).join(": "));
    by.set(w.mail, p);
  }
  return [...by.values()];
}

/**
 * Who has left an address at the website. Anybody can type any address there, so a row proves
 * nothing. "Invite" puts it on the list of who may sign in, as the command of identity-svc does,
 * and mails nothing.
 */
export function AskedPanel() {
  const [list, setList] = React.useState<{ wishes: Wish[]; all: number } | null>(null);
  const [error, setError] = React.useState<string | null>(null);
  const [busy, setBusy] = React.useState<string | null>(null);

  const load = React.useCallback(async () => {
    try {
      setList(await browserApi().get<{ wishes: Wish[]; all: number }>(PATH));
      setError(null);
    } catch (e) {
      setError((e as Error).message);
    }
  }, []);
  React.useEffect(() => void load(), [load]);

  async function send(call: () => Promise<unknown>, mail: string, done: string) {
    setBusy(mail);
    try {
      await call();
      toast.success(done);
    } catch (e) {
      toast.error((e as Error).message);
    }
    await load();
    setBusy(null);
  }
  const invite = (mail: string) =>
    send(() => browserApi().post("/api/v1/admin/wishes/invite", { mail }), mail, `${mail} may sign in now. No mail has left: write to them.`);
  const forget = (mail: string) =>
    window.confirm(`Delete what ${mail} has asked for? An invitation stays.`) &&
    send(() => browserApi().post("/api/v1/admin/wishes/forget", { mail }), mail, `What ${mail} has asked for is deleted.`);

  const everybody = people(list?.wishes ?? []);
  const groups = [
    { name: "Wait for an invitation", rows: everybody.filter((p) => !p.invited && p.wantsIn) },
    { name: "Want to hear when something opens", rows: everybody.filter((p) => !p.invited && !p.wantsIn) },
    { name: "Are invited", rows: everybody.filter((p) => p.invited) },
  ];

  return (
    <div className="space-y-8">
      {error ? (
        <p
          role="alert"
          className="rounded-md border border-red-300 bg-red-50 p-3 text-sm text-red-800 dark:border-red-700 dark:bg-red-950 dark:text-red-200"
        >
          Could not load who has asked: {error}
        </p>
      ) : null}
      {list === null && !error ? <p className="text-sm text-muted-foreground">Loading…</p> : null}
      {list && list.all > list.wishes.length ? (
        <p className="text-sm text-muted-foreground">
          Only {list.wishes.length} of {list.all} wishes are shown, the newest first.
        </p>
      ) : null}
      {list
        ? groups.map(({ name, rows }) => (
            <section key={name} aria-label={name} className="space-y-3">
              <h2 className="text-sm font-medium uppercase tracking-wide text-muted-foreground">
                {name} ({rows.length})
              </h2>
              {rows.length === 0 ? (
                <p className="text-sm text-muted-foreground">Nobody.</p>
              ) : (
                <ul className="divide-y divide-border rounded-md border border-border">
                  {rows.map((p) => (
                    <li key={p.mail} className="flex flex-wrap items-center justify-between gap-4 p-3 text-sm">
                      <div className="min-w-0">
                        <a href={`mailto:${encodeURIComponent(p.mail)}`} className="break-all font-medium underline-offset-2 hover:underline">
                          {p.mail}
                        </a>
                        <p className="mt-0.5 text-xs text-muted-foreground" title={p.since}>
                          Wants {p.asks.join(", ")}. Asked {formatRelativeTime(p.since)}.
                        </p>
                        {p.account && !p.invited ? (
                          <p className="mt-0.5 text-xs font-medium">
                            Has an account, but may not sign in now: was taken off the list, or was never on it.
                          </p>
                        ) : null}
                      </div>
                      <div className="flex gap-2">
                        {p.invited ? null : (
                          <Button size="sm" aria-label={`Invite ${p.mail}`} disabled={busy !== null} onClick={() => invite(p.mail)}>
                            Invite
                          </Button>
                        )}
                        <Button size="sm" variant="outline" aria-label={`Delete ${p.mail}`} disabled={busy !== null} onClick={() => forget(p.mail)}>
                          Delete
                        </Button>
                      </div>
                    </li>
                  ))}
                </ul>
              )}
            </section>
          ))
        : null}
    </div>
  );
}
