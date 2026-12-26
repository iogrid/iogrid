"use client";

import * as React from "react";
import Link from "next/link";
import { BadgeCheck } from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { OWNER_TERMS_VERSION } from "@/content/owner-terms";
import { browserApi } from "@/lib/api";
import { formatMoment } from "@/lib/format";
import { isMac, isStopped, paidWork } from "@/lib/machine";
import type { ProviderRef } from "@/lib/types";

const idOf = (p: ProviderRef) => encodeURIComponent(p.id?.value ?? "");

/** One request at a time, and why the last one did not work. */
function useCall(call: () => Promise<unknown>, done: () => void) {
  const [busy, setBusy] = React.useState(false);
  const [failed, setFailed] = React.useState<string | null>(null);
  const run = async () => {
    setBusy(true);
    setFailed(null);
    try {
      await call();
      done();
    } catch (e) {
      setFailed((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  return { busy, run, failed: failed === null ? null : <Failed why={failed} /> };
}

function Failed({ why }: { why: string }) {
  return (
    <p role="alert" className="rounded-md border border-destructive/30 bg-destructive/10 p-3">
      That did not work: {why}
    </p>
  );
}

/**
 * Whether ioGrid has checked the Mac, which private apps and phones wait for, and the way to ask
 * for it (docs/RUNBOOKS.md 7.4). Nothing for a machine that builds no apps.
 */
export function BuildCheck({ provider, onChange }: { provider: ProviderRef; onChange: () => void }) {
  const check = provider.buildCheck;
  const id = idOf(provider);
  const { busy, run, failed } = useCall(
    () => browserApi().post(`/api/v1/provide/machines/${id}/build-check`, { terms: OWNER_TERMS_VERSION }),
    onChange,
  );
  if (!isMac(provider) || isStopped(provider)) return null;
  if (check?.checked) {
    return (
      <p className="flex items-start gap-1.5" data-testid="build-check">
        <BadgeCheck className="mt-0.5 h-4 w-4 shrink-0 text-success" aria-hidden />
        <span>
          <strong className="font-semibold">Checked by ioGrid.</strong> Private apps and phones may
          run on it.
        </span>
      </p>
    );
  }
  if (!check || paidWork(provider).length === 0) return null;
  if (check.askedAt && !check.answeredAt) {
    return (
      <p data-testid="build-check">
        <strong className="font-semibold">Not checked yet.</strong> You asked for the check on{" "}
        {formatMoment(check.askedAt)}. The answer comes here within a day.
      </p>
    );
  }
  const saidNo = !!check.answeredAt;
  return (
    <div className="space-y-2 py-1" data-testid="build-check">
      <p>
        <strong className="font-semibold">{saidNo ? "Not checked." : "Not checked yet."}</strong>{" "}
        {saidNo ? `ioGrid has looked at it and said no: ${check.reason ?? ""} ` : null}
        Private apps and phones come only after ioGrid has checked it.
      </p>
      <p className="text-muted-foreground">
        When you ask, you accept the{" "}
        <Link href="/terms#owners" className="underline">
          terms for owners
        </Link>
        : you do not look into the apps and data of customers, and you keep none of them.
      </p>
      <Button size="sm" onClick={run} disabled={busy}>
        {busy ? "Asking…" : saidNo ? "Ask again" : "Ask for the check"}
      </Button>
      {failed}
    </div>
  );
}

/** Takes the machine out of the account, after one question that says what ends and what stays. */
export function RemoveMachine({
  provider,
  name,
  onChange,
}: {
  provider: ProviderRef;
  name: string;
  onChange: () => void;
}) {
  const [asked, setAsked] = React.useState(false);
  const heading = React.useRef<HTMLHeadingElement>(null);
  const opener = React.useRef<HTMLButtonElement>(null);
  const was = React.useRef(false);
  const id = React.useId();
  const machine = idOf(provider);
  // The focus goes with the question, and back to the button.
  React.useEffect(() => {
    if (asked) heading.current?.focus();
    else if (was.current) opener.current?.focus();
    was.current = asked;
  }, [asked]);
  const { busy, run, failed } = useCall(
    () => browserApi().del(`/api/v1/provide/machines/${machine}`),
    () => {
      toast.success(`${name} is removed from your account. What it has earned stays yours.`);
      onChange();
    },
  );

  if (!asked) {
    return (
      <Button
        ref={opener}
        size="sm"
        variant="outline"
        aria-label={`Remove this machine: ${name}`}
        onClick={() => setAsked(true)}
      >
        Remove this machine
      </Button>
    );
  }
  return (
    <section aria-labelledby={id} className="space-y-3 rounded-md border border-border bg-muted/40 p-4">
      <h3 id={id} ref={heading} tabIndex={-1} className="font-semibold focus:outline-hidden">
        Remove {name} from your account?
      </h3>
      <ul className="list-disc space-y-1 pl-5">
        <li>It gets no more orders. A build or a phone that runs on it ends at once.</li>
        <li>What it has earned stays yours and is paid out as before.</li>
        <li>
          The program stays on the machine until you remove it there:{" "}
          <code className="font-mono text-xs">iogridd uninstall</code>
        </li>
        {isStopped(provider) ? (
          <li>You cannot add it again as long as ioGrid has stopped it.</li>
        ) : (
          <li>
            You can add it again with a new command.
            {provider.buildCheck?.checked ? " ioGrid then checks it anew." : null}
          </li>
        )}
      </ul>
      <div className="flex flex-wrap gap-2">
        <Button size="sm" variant="destructive" onClick={run} disabled={busy}>
          {busy ? "Removing…" : "Remove it"}
        </Button>
        <Button size="sm" variant="outline" onClick={() => setAsked(false)} disabled={busy}>
          Keep it
        </Button>
      </div>
      {failed}
    </section>
  );
}
