"use client";

import * as React from "react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { browserApi } from "@/lib/api";
import { hostInfoLines } from "@/lib/host-info";
import type { HostInfo } from "@/lib/types";

/** A machine as ListProviders answers it: what is empty is not in it. */
export type Provider = {
  id?: { value: string };
  ownerUserId?: { value: string };
  displayName?: string;
  status?: string;
  registeredAt?: string;
  lastSeenAt?: string;
  hostInfo?: HostInfo;
  /** Whether ioGrid has checked the machine, and what its owner has asked. */
  buildCheck?: {
    checked?: boolean;
    askedAt?: string;
    termsVersion?: string;
    answeredAt?: string;
    reason?: string;
  };
  /** Its owner has removed it from his account. */
  removedAt?: string;
};

export const nameOf = (p: Provider) => p.displayName ?? (p.id?.value ?? "").slice(0, 8);
const when = (iso?: string) => (iso ? new Date(iso).toLocaleString() : "never");
const isOpen = ({ buildCheck: c, removedAt }: Provider) =>
  !!c?.askedAt && !c.answeredAt && !c.checked && !removedAt;

/**
 * The owners who wait for the check of a Mac, the longest first. A yes gives the Mac private
 * apps and secrets of customers, so the rules for it stand beside it (docs/RUNBOOKS.md 7.4).
 */
export function OpenChecks({ providers, onChange }: { providers: Provider[]; onChange: () => void }) {
  const open = providers
    .filter(isOpen)
    .sort((a, b) => Date.parse(a.buildCheck!.askedAt!) - Date.parse(b.buildCheck!.askedAt!));
  if (open.length === 0) {
    return <p className="text-sm text-muted-foreground">Nobody waits for the check of a Mac.</p>;
  }
  return (
    <div className="space-y-3 rounded-md border border-border p-4 text-sm">
      <h3 className="font-semibold">
        {open.length === 1 ? "1 owner waits" : `${open.length} questions wait`} for the check of a
        Mac
      </h3>
      <p>
        We promise an answer within a day. After a yes the Mac gets private apps and secrets of
        customers, and its owner could read them. So say yes only when all of this is true:
      </p>
      <ul className="list-disc space-y-1 pl-5">
        <li>We have invited its owner, and one of us knows him.</li>
        <li>The Mac has 16 GB of memory or more.</li>
        <li>It runs the newest released version of the iogrid program.</li>
      </ul>
      <ul className="divide-y divide-border">
        {open.map((p) => (
          <li key={p.id?.value} className="space-y-1 py-3" data-testid="open-check">
            <p className="font-medium">{nameOf(p)}</p>
            {hostInfoLines(p.hostInfo).map((line) => (
              <p key={line}>{line}</p>
            ))}
            <p>
              Asked {when(p.buildCheck?.askedAt)}, and accepted the terms for owners of{" "}
              {p.buildCheck?.termsVersion}
            </p>
            <p className="text-muted-foreground">
              Paired {when(p.registeredAt)}, last seen {when(p.lastSeenAt)}
            </p>
            <p className="break-all font-mono text-xs text-muted-foreground">
              Owner {p.ownerUserId?.value}, machine {p.id?.value}
            </p>
            <Decide provider={p} onChange={onChange} />
          </li>
        ))}
      </ul>
    </div>
  );
}

/** Yes or no, with the reason that the owner reads. */
function Decide({
  provider,
  onlyNo = false,
  onChange,
}: {
  provider: Provider;
  onlyNo?: boolean;
  onChange: () => void;
}) {
  const [reason, setReason] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  const [missing, setMissing] = React.useState(false);
  const field = React.useRef<HTMLInputElement>(null);
  const id = React.useId();
  const name = nameOf(provider);

  async function answer(trusted: boolean) {
    if (!reason.trim()) {
      setMissing(true);
      field.current?.focus();
      return;
    }
    setBusy(true);
    try {
      const machine = encodeURIComponent(provider.id?.value ?? "");
      await browserApi().put(`/api/v1/admin/providers/${machine}/build-trust`, {
        trusted,
        reason: reason.trim(),
      });
      toast.success(trusted ? `${name} is checked.` : `${name} is not checked.`);
      onChange();
    } catch (e) {
      toast.error(`Nothing has changed: ${(e as Error).message}`);
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="space-y-2 pt-1">
      <label htmlFor={id} className="block font-medium">
        Reason, which its owner reads
      </label>
      <Input
        id={id}
        ref={field}
        value={reason}
        maxLength={300}
        aria-invalid={missing}
        aria-describedby={missing ? `${id}-missing` : undefined}
        onChange={(e) => {
          setReason(e.target.value);
          setMissing(false);
        }}
      />
      {missing ? (
        <p id={`${id}-missing`} role="alert" className="text-red-700 dark:text-red-300">
          Write a reason first.
        </p>
      ) : null}
      <div className="flex flex-wrap gap-2">
        {onlyNo ? null : (
          <Button size="sm" disabled={busy} onClick={() => answer(true)} aria-label={`Yes, ${name} is checked`}>
            Yes, it is checked
          </Button>
        )}
        <Button
          size="sm"
          variant="outline"
          disabled={busy}
          onClick={() => answer(false)}
          aria-label={onlyNo ? `Take the check of ${name} back` : `No to ${name}`}
        >
          {onlyNo ? "Take it back" : "No"}
        </Button>
      </div>
    </div>
  );
}

/** Whether the machine is checked, in the list of all. */
export function CheckCell({ provider, onChange }: { provider: Provider; onChange: () => void }) {
  const c = provider.buildCheck;
  if (c?.checked) {
    return (
      <details>
        <summary className="cursor-pointer">Checked</summary>
        <Decide provider={provider} onlyNo onChange={onChange} />
      </details>
    );
  }
  if (isOpen(provider)) return <>Asked {when(c?.askedAt)}</>;
  return <>{c?.answeredAt && !provider.removedAt ? `No: ${c.reason ?? ""}` : "Not checked"}</>;
}
