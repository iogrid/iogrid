"use client";

import * as React from "react";
import Link from "next/link";
import { Check, Copy, Loader2 } from "lucide-react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { ApiError, browserApi } from "@/lib/api";
import {
  baseline,
  installCommand,
  SYSTEMS,
  type SystemId,
} from "@/lib/pairing";
import type { GetSchedulingConfigResponse, PairingToken } from "@/lib/types";
import {
  MACHINES_PATH,
  useMachineWatch,
  type IssuedCommand,
  type MachineWatch,
} from "@/lib/use-machine-watch";
import { cn } from "@/lib/utils";

/** The sign-in page, which leads back here. */
const SIGN_IN = "/account?callbackUrl=%2Fonboard";

/**
 * Add a machine: choose the system, get one command, see the machine come
 * online. The command holds a single-use token, so it is made on request only
 * and lives in this component alone.
 */
export function AddMachine({ initialSystem }: { initialSystem: SystemId }) {
  const [system, setSystem] = React.useState<SystemId>(initialSystem);
  const [issued, setIssued] = React.useState<IssuedCommand | null>(null);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<React.ReactNode>(null);
  const watch = useMachineWatch(issued);
  const commandHeading = React.useRef<HTMLHeadingElement>(null);

  React.useEffect(() => {
    if (issued) commandHeading.current?.focus();
  }, [issued]);

  const getCommand = async () => {
    setBusy(true);
    setError(null);
    try {
      const api = browserApi();
      // The list first: a machine that is not in it is the new one.
      const { providers } =
        await api.get<GetSchedulingConfigResponse>(MACHINES_PATH);
      const token = await api.post<PairingToken>(
        "/api/v1/provide/pairing-tokens",
      );
      setIssued({
        token: token.token,
        before: baseline(providers ?? [], token),
        deadline: Date.now() + token.expires_in * 1000,
      });
    } catch (err) {
      setError(errorText(err)); // an earlier command stays usable
    } finally {
      setBusy(false);
    }
  };

  const chosen = SYSTEMS.find((s) => s.id === system)!;
  const usable = watch.end === null || watch.end === "signed-out";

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
        <section aria-labelledby="command-heading" className="space-y-3">
          <h2
            id="command-heading"
            ref={commandHeading}
            tabIndex={-1}
            className="text-lg font-semibold focus:outline-none"
          >
            Run this command on the machine
          </h2>
          <p className="text-sm text-muted-foreground">
            Paste it into {chosen.shell}. {chosen.rights}
          </p>
          <Command text={installCommand(system, issued.token)} />
          <p className="text-sm text-muted-foreground">
            The command contains a secret that adds a machine to your account. It
            works once, until {clock(issued.deadline)}. Do not share it.
          </p>
        </section>
      ) : null}

      {issued ? (
        <section aria-labelledby="machine-heading" className="space-y-3">
          <h2 id="machine-heading" className="text-lg font-semibold">
            Your machine
          </h2>
          <div
            role="status"
            data-testid="machine-status"
            data-state={watch.end ?? (watch.found ? "found" : "waiting")}
            className="rounded-md border border-border bg-card p-4 text-sm"
          >
            <Status watch={watch} />
          </div>
          {watch.end === "online" ? <NextSteps /> : null}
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

function Status({ watch: { found, end, failing } }: { watch: MachineWatch }) {
  if (end === "online" && found) {
    return (
      <p className="flex items-center gap-2 text-base font-semibold">
        <Check className="h-5 w-5 shrink-0 text-accent-700 dark:text-accent-300" aria-hidden />
        <span className="min-w-0 break-words">{found.name} is online.</span>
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
    return found?.isNew ? (
      <p>
        {found.name} belongs to your account now, but the program on it has not
        reported in. Check on the machine that it runs and has a connection.
      </p>
    ) : (
      <p>The command has expired. No new machine has used it.</p>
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
          {found?.isNew
            ? `${found.name} belongs to your account now. Waiting for the program to report in.`
            : "Waiting for your machine. It appears here as soon as it is online."}
        </p>
        {found && !found.isNew ? (
          <p className="text-muted-foreground">
            {found.name}, which you added before, is back online. If you ran the
            command there, you are done.
          </p>
        ) : null}
        {failing ? (
          <p className="text-muted-foreground">
            The list of machines cannot be read at the moment. The page keeps
            trying.
          </p>
        ) : null}
      </div>
    </div>
  );
}

/**
 * What the program does from here on. The values are the defaults of its
 * config.toml; the website has no way to change them on the machine.
 */
function NextSteps() {
  return (
    <div className="rounded-md border border-border bg-card p-4 text-sm">
      <h3 className="font-semibold">What happens now</h3>
      <ul className="mt-2 list-disc space-y-1 pl-5 text-muted-foreground">
        <li>It takes work only when nobody has used the machine for 5 minutes.</li>
        <li>It passes on at most 50 GB a month.</li>
        <li>
          It pauses while 30 % of the processor or 25 % of the memory is in use,
          by any program.
        </li>
      </ul>
      <p className="mt-2 text-muted-foreground">
        These limits are in the file config.toml of the program on the machine.
        The website cannot change them yet.
      </p>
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
