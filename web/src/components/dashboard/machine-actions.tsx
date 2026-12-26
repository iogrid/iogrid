"use client";

import * as React from "react";
import Link from "next/link";
import { BadgeCheck } from "lucide-react";
import { toast } from "sonner";
import { AskFirst, useCall } from "@/components/dashboard/ask-first";
import { Button } from "@/components/ui/button";
import { ownerTermsVersion } from "@/content/owner-terms";
import { browserApi } from "@/lib/api";
import { formatMoment } from "@/lib/format";
import { isMac, isStopped, paidWork } from "@/lib/machine";
import type { ProviderRef } from "@/lib/types";

const idOf = (p: ProviderRef) => encodeURIComponent(p.id?.value ?? "");

/**
 * Whether ioGrid has checked the Mac, which private apps and phones wait for, and the way to ask
 * for it (docs/RUNBOOKS.md 7.4). Nothing for a machine that builds no apps.
 */
export function BuildCheck({
  provider,
  onChange,
  switches,
}: {
  provider: ProviderRef;
  onChange: () => void;
  /** See programHasSwitches(): it says which text of the terms he accepts. */
  switches: boolean;
}) {
  const check = provider.buildCheck;
  const id = idOf(provider);
  const { busy, run, failed } = useCall(
    () => browserApi().post(`/api/v1/provide/machines/${id}/build-check`, { terms: ownerTermsVersion(switches) }),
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
  const machine = idOf(provider);
  return (
    <AskFirst
      button="Remove this machine"
      label={`Remove this machine: ${name}`}
      title={`Remove ${name} from your account?`}
      points={[
        "It gets no more orders. A build or a phone that runs on it ends at once.",
        "What it has earned stays yours and is paid out as before.",
        <React.Fragment key="program">
          The program stays on the machine until you remove it there:{" "}
          <code className="font-mono text-xs">iogridd uninstall</code>
        </React.Fragment>,
        isStopped(provider)
          ? "You cannot add it again as long as ioGrid has stopped it."
          : `You can add it again with a new command.${provider.buildCheck?.checked ? " ioGrid then checks it anew." : ""}`,
      ]}
      yes="Remove it"
      doing="Removing…"
      no="Keep it"
      call={() => browserApi().del(`/api/v1/provide/machines/${machine}`)}
      done={() => {
        toast.success(`${name} is removed from your account. What it has earned stays yours.`);
        onChange();
      }}
    />
  );
}
