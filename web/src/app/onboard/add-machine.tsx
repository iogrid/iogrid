"use client";

import * as React from "react";
import Link from "next/link";
import { Check, Copy, Loader2 } from "lucide-react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { ApiError, browserApi } from "@/lib/api";
import {
  installCommand,
  type Installation,
  SYSTEMS,
  type SystemId,
} from "@/lib/pairing";
import type { PairingToken } from "@/lib/types";
import {
  PAIRING_PATH,
  useMachineWatch,
  type IssuedCommand,
  type MachineWatch,
} from "@/lib/use-machine-watch";
import { cn } from "@/lib/utils";
import { OWNERS_ARE_PAID } from "@/content/products";

/** The sign-in page, which leads back here. */
const SIGN_IN = "/account?callbackUrl=%2Fonboard";

/**
 * Add a machine: choose the system, get one command, see the machine come
 * online. The command holds a single-use token, so it is made on request only
 * and lives in this component alone.
 */
export function AddMachine({
  initialSystem,
  installation,
}: {
  initialSystem: SystemId;
  installation: Installation;
}) {
  const [system, setSystem] = React.useState<SystemId>(initialSystem);
  const [issued, setIssued] = React.useState<IssuedCommand | null>(null);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<React.ReactNode>(null);
  const watch = useMachineWatch(issued);
  const machineHeading = React.useRef<HTMLHeadingElement>(null);
  const focusMachine = React.useCallback(
    () => machineHeading.current?.focus(),
    [],
  );

  const getCommand = async () => {
    setBusy(true);
    setError(null);
    try {
      const { id, token, expires_in } =
        await browserApi().post<PairingToken>(PAIRING_PATH);
      setIssued({ id, token, deadline: Date.now() + expires_in * 1000 });
    } catch (err) {
      setError(errorText(err)); // an earlier command stays usable
    } finally {
      setBusy(false);
    }
  };

  const chosen = SYSTEMS.find((s) => s.id === system)!;
  const usable = !watch.machine && !watch.expired && watch.end !== "expired";

  return (
    <div className="mt-8 space-y-8">
      <fieldset>
        <legend className="text-lg font-semibold">
          Which system does the machine run?
        </legend>
        <div className="mt-3 grid gap-2 sm:grid-cols-3">
          {SYSTEMS.map((s) => (
            <label
              key={s.id}
              className={cn(
                "flex cursor-pointer items-center gap-3 rounded-md border px-4 py-3 text-sm font-medium focus-within:ring-2 focus-within:ring-ring",
                s.id === system
                  ? "border-primary bg-accent text-accent-foreground"
                  : "border-border bg-card hover:bg-muted",
              )}
            >
              <input
                type="radio"
                name="system"
                value={s.id}
                checked={s.id === system}
                onChange={() => setSystem(s.id)}
                className="h-4 w-4 accent-primary-500"
              />
              {s.label}
            </label>
          ))}
        </div>
      </fieldset>

      {!issued ? (
        <Button onClick={getCommand} disabled={busy} size="lg">
          {busy ? "One moment" : "Get the command"}
        </Button>
      ) : null}

      {/* Always in the page, so that a screen reader announces the change. */}
      <div role="alert">
        {error ? (
          <p className="rounded-md border border-destructive/50 bg-destructive/10 p-4 text-sm text-foreground">
            {error}
          </p>
        ) : null}
      </div>

      {issued && usable ? (
        <CommandSection key={issued.id} onFocusLost={focusMachine}>
          <p className="text-sm text-muted-foreground">
            Paste it into {chosen.shell}. {chosen.rights}
          </p>
          <Command text={installCommand(system, installation, issued.token)} />
          <p className="text-sm text-muted-foreground">
            The command contains a secret that adds one machine to your account.
            Start it before {clock(issued.deadline)}. Do not share it.
          </p>
        </CommandSection>
      ) : null}

      {issued ? (
        <section aria-labelledby="machine-heading" className="space-y-3">
          <h2
            id="machine-heading"
            ref={machineHeading}
            tabIndex={-1}
            className="text-lg font-semibold focus:outline-none"
          >
            Your machine
          </h2>
          <div
            role="status"
            data-testid="machine-status"
            data-state={watch.end ?? (watch.machine ? "paired" : "waiting")}
            className="rounded-md border border-border bg-card p-4 text-sm"
          >
            <Status watch={watch} />
          </div>
          {watch.end === "online" ? <NextSteps system={system} /> : null}
          <div className="flex flex-wrap items-center gap-3">
            {watch.end === "online" ? (
              <Button asChild>
                <Link href="/provider">See your machines</Link>
              </Button>
            ) : null}
            <Button variant="secondary" onClick={getCommand} disabled={busy}>
              {watch.end === "online"
                ? "Add another machine"
                : "Get a new command"}
            </Button>
          </div>
        </section>
      ) : null}
    </div>
  );
}

/**
 * Takes the focus when a new command appears. When the command goes away with
 * the focus inside, the focus would be lost: onFocusLost, which must not
 * change, puts it elsewhere.
 */
function CommandSection({
  onFocusLost,
  children,
}: {
  onFocusLost: () => void;
  children: React.ReactNode;
}) {
  const section = React.useRef<HTMLElement>(null);
  const heading = React.useRef<HTMLHeadingElement>(null);

  React.useLayoutEffect(() => {
    const element = section.current;
    heading.current?.focus();
    // This runs before the section leaves the page.
    return () => {
      if (element?.contains(document.activeElement)) onFocusLost();
    };
  }, [onFocusLost]);

  return (
    <section ref={section} aria-labelledby="command-heading" className="space-y-3">
      <h2
        id="command-heading"
        ref={heading}
        tabIndex={-1}
        className="text-lg font-semibold focus:outline-none"
      >
        Run this command on the machine
      </h2>
      {children}
    </section>
  );
}

function Command({ text }: { text: string }) {
  const [copied, setCopied] = React.useState(false);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      toast.error("Copying failed. Select the command and copy it yourself.");
    }
  };
  return (
    <div className="rounded-md border border-border bg-muted p-3">
      <pre className="whitespace-pre-wrap break-all font-mono text-sm text-foreground">
        <code data-testid="install-command">{text}</code>
      </pre>
      <Button size="sm" className="mt-3" onClick={copy}>
        {copied ? (
          <Check className="h-4 w-4" aria-hidden />
        ) : (
          <Copy className="h-4 w-4" aria-hidden />
        )}
        <span aria-live="polite">{copied ? "Copied" : "Copy the command"}</span>
      </Button>
    </div>
  );
}

function Status({
  watch: { machine, end, expired, failing },
}: {
  watch: MachineWatch;
}) {
  if (end === "online" && machine) {
    return (
      <p className="flex items-center gap-2 text-base font-semibold">
        <Check className="h-5 w-5 shrink-0 text-accent-700 dark:text-accent-300" aria-hidden />
        <span className="min-w-0 break-words">{machine.name} is online.</span>
      </p>
    );
  }
  if (end === "signed-out") {
    return (
      <p>
        You are signed out, so this page cannot look for the machine.{" "}
        <Link href={SIGN_IN} className="underline">
          Sign in again
        </Link>
        .
      </p>
    );
  }
  if (end === "expired") {
    if (machine) {
      return (
        <p className="break-words">
          {machine.name} is connected to your account, but the program on it has
          not reported in yet. Check on the machine that it runs and has a
          connection.
        </p>
      );
    }
    return failing ? (
      <p>
        The command has expired. This page could not find out whether a machine
        has used it.{" "}
        <Link href="/provider" className="underline">
          See your machines
        </Link>
        .
      </p>
    ) : (
      <p>The command has expired. No machine has used it.</p>
    );
  }
  return (
    <div className="flex items-start gap-2">
      <Loader2
        className="mt-0.5 h-4 w-4 shrink-0 animate-spin motion-reduce:animate-none"
        aria-hidden
      />
      <div className="min-w-0 space-y-1 break-words">
        <p>
          {machine
            ? `${machine.name} is connected to your account. Waiting for the program to report in.`
            : expired
              ? "The time to start the command is over. If it is running already, the machine still appears here."
              : "Waiting for your machine. It appears here as soon as it is online."}
        </p>
        {failing ? (
          <p className="text-muted-foreground">
            The server does not answer at the moment. The page keeps trying.
          </p>
        ) : null}
      </div>
    </div>
  );
}

/** What the program does from here on, and how to stop it. */
function NextSteps({ system }: { system: SystemId }) {
  const { stop, remove } = SYSTEMS.find((s) => s.id === system)!;
  return (
    <div className="rounded-md border border-border bg-card p-4 text-sm">
      <h3 className="font-semibold">What happens now</h3>
      <p className="mt-2 text-muted-foreground">
        The machine passes on internet traffic of iogrid customers as long as the
        program runs, also while you use the machine. There is no limit on the
        amount or the hours yet.
      </p>
      {system === "mac" ? (
        <p className="mt-2 text-muted-foreground">
          The command also asks whether this Mac may build iPhone apps for
          others. {OWNERS_ARE_PAID} Only a yes switches that on. Then programs
          of people whom you do not know run on it, each in a closed virtual
          machine that is deleted afterwards. That needs macOS 15 or newer, 16 GB
          of memory and 90 GB of free space, of which it keeps 50 GB. A Mac
          without Xcode needs 125 GB.
        </p>
      ) : null}
      <p className="mt-2 text-muted-foreground">
        To stop it until the machine starts again, or to remove it for good, run
        one of these on the machine
        {system === "win" ? ", in PowerShell as administrator" : ""}:
      </p>
      <ul className="mt-2 space-y-1 break-all font-mono text-foreground">
        <li>{stop}</li>
        <li>{remove}</li>
      </ul>
    </div>
  );
}

function errorText(err: unknown): React.ReactNode {
  const status = err instanceof ApiError ? err.status : 0;
  if (status === 401) {
    return (
      <>
        You are signed out.{" "}
        <Link href={SIGN_IN} className="underline">
          Sign in again
        </Link>
        .
      </>
    );
  }
  if (status === 429) {
    return "You have asked for too many commands. Try again in a few minutes.";
  }
  return "The command could not be made. Try again in a moment.";
}

function clock(ms: number): string {
  return new Date(ms).toLocaleTimeString([], {
    hour: "2-digit",
    minute: "2-digit",
  });
}
