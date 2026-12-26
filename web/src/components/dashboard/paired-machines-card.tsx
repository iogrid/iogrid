"use client";

import * as React from "react";
import Link from "next/link";
import { formatBytes, formatProtoTimestampAbsolute } from "@/lib/format";
import { hostInfoLines } from "@/lib/host-info";
import { BuildCheck, RemoveMachine } from "@/components/dashboard/machine-actions";
import { MachineProgram } from "@/components/dashboard/machine-program";
import { MachineServices } from "@/components/dashboard/machine-services";
import { CommandBox } from "@/components/ui/command-box";
import { isMac, isStopped, machineName, machineNow, traffic, type MachineNow } from "@/lib/machine";
import { inUse, NOTHING_RUNS } from "@/lib/running";
import { cn } from "@/lib/utils";
import type { GetCurrentStateResponse, MacSays, ProviderDashboard, ProviderRef, RunningNow } from "@/lib/types";

/**
 * The machines of the owner (#318): what each can do now, what is missing, what its owner
 * does next, what it does for others and the way to switch that off, whether ioGrid has checked
 * it, the way to remove it, and in small print what it is. Nothing is rendered without a
 * machine: the way to add one stands elsewhere (#313).
 */
export interface PairedMachinesCardProps {
  providers: ProviderRef[] | null | undefined;
  /** What each machine reports, by its id. */
  states?: Record<string, GetCurrentStateResponse | null | undefined>;
  /** What each Mac says about orders, by its id. Nothing: not known. */
  macs?: ProviderDashboard["macs"];
  /** Which version of the program each has, by its id. Nothing: not known. */
  programs?: ProviderDashboard["programs"];
  /** What runs on all of them now. Nothing: not known, or nothing runs. */
  running?: RunningNow[];
  /** The owner has changed something: ask the server again. */
  onChange?: () => void;
  /** See programHasSwitches(). */
  switches?: boolean;
  /** Override "now" for deterministic tests. */
  nowMs?: number;
}

export function PairedMachinesCard({
  providers,
  states = {},
  macs,
  programs,
  running = NOTHING_RUNS,
  onChange = () => {},
  switches = false,
  nowMs,
}: PairedMachinesCardProps) {
  if (!providers || providers.length === 0) return null;
  const title = !providers.every(isMac)
    ? "Your machines"
    : providers.length === 1
      ? "Your Mac"
      : "Your Macs";

  return (
    <section
      data-testid="paired-machines-card"
      aria-label={title}
      className="rounded-lg border border-border bg-card shadow-sm"
    >
      <header className="border-b border-border px-5 py-3">
        <h2 className="text-sm font-semibold text-foreground">{title}</h2>
      </header>
      <ul className="divide-y divide-border">
        {providers.map((p, i) => (
          <Machine
            key={p.id?.value ?? `provider-${i}`}
            provider={p}
            state={states[p.id?.value ?? ""]}
            says={macs ? (macs[p.id?.value ?? ""] ?? null) : undefined}
            program={programs?.[p.id?.value ?? ""]}
            running={running.filter((r) => r.provider_id === p.id?.value)}
            onChange={onChange}
            switches={switches}
            nowMs={nowMs}
          />
        ))}
      </ul>
    </section>
  );
}

function Machine({
  provider,
  state,
  says,
  program,
  running,
  onChange,
  switches,
  nowMs,
}: {
  provider: ProviderRef;
  state?: GetCurrentStateResponse | null;
  says?: MacSays | null;
  program?: NonNullable<ProviderDashboard["programs"]>[string];
  running: RunningNow[];
  onChange: () => void;
  switches: boolean;
  nowMs?: number;
}) {
  const { name, technical } = machineName(provider);
  let now = machineNow(provider, state, nowMs, says);
  if (program?.refused && !now.off && !isStopped(provider)) {
    now = {
      state: "refused",
      label: "Needs its new version",
      tone: "bad",
      why: `It gets no orders until it has version ${program.wanted?.version}.`,
    };
  }
  const used = inUse(running);
  const usage = now.tone === "bad" || now.off ? null : state?.usage;
  const small = [
    ...hostInfoLines(provider.hostInfo),
    `Added ${formatProtoTimestampAbsolute(provider.registeredAt)}`,
    technical && `Name in its network: ${technical}`,
  ];

  return (
    <li className="space-y-1 px-5 py-4 text-sm">
      <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1">
        <p
          className={cn("min-w-0 break-words text-base font-semibold", now.off && "text-muted-foreground")}
          data-testid="paired-machine-name"
        >
          {name}
        </p>
        <NowBadge now={now} />
      </div>
      {used ? <p className="font-medium">{used}</p> : null}
      {now.can ? <p>{now.can}</p> : null}
      {now.why ? <p>{now.why}</p> : null}
      {now.next ? <p>{now.next}</p> : null}
      {now.switchOn ? <SwitchOn /> : null}
      {now.off || isStopped(provider) ? null : (
        <MachineProgram program={program} id={provider.id?.value ?? ""} name={name} onChange={onChange} />
      )}
      {now.off || isStopped(provider) ? null : (
        <MachineServices
          provider={provider}
          name={name}
          says={says}
          running={running.length}
          onChange={onChange}
          switches={switches}
        />
      )}
      {now.off ? null : <BuildCheck provider={provider} onChange={onChange} switches={switches} />}
      {usage ? (
        <p className="text-muted-foreground">
          Its load now: {usage.cpuPercent ?? 0} % of its processors, {usage.memoryPercent ?? 0} % of
          its memory
        </p>
      ) : null}
      {traffic(state) > 0 ? (
        <p className="text-muted-foreground">
          Internet traffic this month: {formatBytes(traffic(state))}
        </p>
      ) : null}
      {small.filter(Boolean).map((line) => (
        <p
          key={String(line)}
          className="break-words text-xs text-muted-foreground"
          data-testid="paired-machine-small"
        >
          {line}
        </p>
      ))}
      <div className="pt-2">
        <RemoveMachine provider={provider} name={name} onChange={onChange} />
      </div>
    </li>
  );
}

/** The installer once more, with a yes: no code is needed on a machine that is in the account. */
function SwitchOn() {
  return (
    <div className="py-1">
      <CommandBox
        text={`curl -fsSL ${window.location.origin}/install/mac | IOGRID_IOS_RUNNER=tart sh`}
      />
      <p className="mt-2 text-muted-foreground">
        <Link href="/macs/new" className="underline">
          What you agree to with it
        </Link>
      </p>
    </div>
  );
}

const DOTS: Record<MachineNow["tone"], string> = {
  good: "bg-success",
  waits: "bg-warning",
  bad: "bg-destructive",
  neutral: "bg-muted-foreground",
};

function NowBadge({ now }: { now: MachineNow }) {
  return (
    <span
      data-testid="paired-machine-status"
      data-status={now.tone}
      className="inline-flex items-center gap-1.5 rounded-full bg-muted px-2.5 py-0.5 text-xs font-semibold text-foreground"
    >
      <span className={cn("h-2 w-2 shrink-0 rounded-full", DOTS[now.tone])} aria-hidden />
      {now.label}
    </span>
  );
}
