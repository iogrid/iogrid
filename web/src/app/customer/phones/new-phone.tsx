"use client";

import * as React from "react";
import { FileUp } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { formatBytes } from "@/lib/format";
import { formatGrid } from "@/lib/grid";
import { lasts, listApps, makePhone, sendApp, wasStopped, why, type Phone, type PhoneApp, type PhoneCredit, type Sent } from "@/lib/phones";
import type { Platform } from "@/lib/platform";
import { cn } from "@/lib/utils";

interface Props {
  workspace: string;
  /** For which phones there is a machine for this workspace. */
  platforms: Platform[];
  /** What he does in a phone that stays is saved. */
  keeps: boolean;
  credit?: PhoneCredit;
  onMade(phone: Phone): void;
  /** Not there while it is all that the page has. */
  onClose?(): void;
}

const choice = "flex min-h-11 cursor-pointer items-start gap-3 rounded-md border border-border p-3 text-sm has-[:checked]:border-primary has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-ring";
const keyOf = (a: PhoneApp) => `${a.build_id}/${a.artifact}`;

/** "Shop.apk, from your device on 26 December" */
function nameOf(a: PhoneApp): string {
  const day = new Date(a.built_at).toLocaleDateString(undefined, { day: "numeric", month: "long" });
  return `${a.artifact}, ${a.sent ? `from your device on ${day}` : `built${a.git_ref ? ` from ${a.git_ref}` : ""} on ${day}`}`;
}

/** What a workspace may have, and which file that takes. */
const KINDS: Record<Platform | "both", { takes: string; says?: string }> = {
  both: { takes: "An Android app (.apk), or an iPhone app for the simulator (.zip)." },
  android: { takes: "An Android app (.apk).", says: "For now your phones are Android phones." },
  ios: { takes: "An iPhone app for the simulator (.zip).", says: "For now your phones are iPhones." },
};

/** What "trusted" means (docs/adr/0003-ios-build-delivery.md, "What the owner of a Mac could still see"). */
const WHERE =
  "Your phone runs on a Mac that belongs to a member of ioGrid and that we have checked. Its owner could look at your app and at what you do in it, so use no real passwords there.";

/** What the phone will cost, for whoever has none yet. Undefined: nobody can say it right now. */
function costOf(credit: PhoneCredit | undefined, platforms: Platform[]): string | undefined {
  const prices = platforms.map((p) => lasts(credit, p)?.price);
  if (!prices[0] || prices.includes(undefined)) return undefined;
  const costs =
    new Set(prices).size === 1
      ? `it costs ${formatGrid(prices[0])}`
      : platforms.map((p, i) => `${p === "ios" ? "an iPhone" : "an Android phone"}${i ? "" : " costs"} ${formatGrid(prices[i]!)}`).join(" and ");
  return `While it is open, ${costs} for each started minute. Paused, it costs nothing.`;
}

/** Makes a phone: an app from this device or from a build, a name, and whether it stays. */
export function NewPhone({ workspace, platforms, keeps, credit, onMade, onClose }: Props) {
  const [apps, setApps] = React.useState<PhoneApp[]>();
  const [most, setMost] = React.useState(Infinity);
  const [from, setFrom] = React.useState<"device" | "build">("device");
  const [file, setFile] = React.useState<File>();
  const [app, setApp] = React.useState("");
  const [name, setName] = React.useState("");
  const [temporary, setTemporary] = React.useState(false);
  /** From 0 to 1: so much of the file has arrived. Undefined: nothing is on its way. */
  const [share, setShare] = React.useState<number>();
  const [failed, setFailed] = React.useState<string>();
  const stop = React.useRef<AbortController>();
  /** It has arrived, and only the phone is not made yet: it is not sent a second time. */
  const arrived = React.useRef<{ file: File; sent: Sent }>();
  const id = React.useId();

  React.useEffect(() => {
    let gone = false;
    listApps(workspace).then(
      ({ apps: all = [], most_bytes }) => {
        if (gone) return;
        setApps(all);
        setApp((was) => was || (all[0] ? keyOf(all[0]) : ""));
        if (most_bytes) setMost(most_bytes);
      },
      () => {}, // then there is the other way
    );
    return () => {
      gone = true;
      stop.current?.abort();
    };
  }, [workspace]);

  const busy = share !== undefined;
  // He would lose what has arrived so far.
  React.useEffect(() => {
    if (!busy) return;
    const asks = (e: BeforeUnloadEvent) => e.preventDefault();
    window.addEventListener("beforeunload", asks);
    return () => window.removeEventListener("beforeunload", asks);
  }, [busy]);

  const ofBuild = apps?.find((a) => keyOf(a) === app);
  const sends = from === "device" || !apps?.length;
  const make = async () => {
    setFailed(undefined);
    const chosen = sends ? file : ofBuild;
    if (!chosen) return setFailed("Choose an app first.");
    if (chosen instanceof File && chosen.size === 0) return setFailed("This file is empty. Choose another one.");
    if (chosen instanceof File && chosen.size > most) {
      return setFailed(`This file is too large: it has ${formatBytes(chosen.size)}, and an app may have ${formatBytes(most)}.`);
    }
    const control = (stop.current = new AbortController());
    setShare(sends ? 0 : 1);
    try {
      let from: Sent;
      if (chosen instanceof File) {
        from = arrived.current?.file === chosen ? arrived.current.sent : await sendApp(workspace, chosen, setShare, control.signal);
        arrived.current = { file: chosen, sent: from };
        setShare(1);
      } else {
        from = chosen;
      }
      onMade(await makePhone(workspace, { build_id: from.build_id, artifact: from.artifact, name: name.trim(), temporary }));
    } catch (e) {
      if (!wasStopped(e)) setFailed(why(e));
    }
    setShare(undefined);
  };

  const kinds = KINDS[platforms.length === 1 ? platforms[0] : "both"];
  const cost = costOf(credit, platforms);
  return (
    <section aria-labelledby={id} className="rounded-lg border border-border bg-card p-4 sm:p-6">
      <h2 id={id} className="text-lg font-semibold">
        New phone
      </h2>
      <form
        className="mt-4 space-y-5"
        onSubmit={(e) => {
          e.preventDefault();
          void make();
        }}
      >
        <fieldset disabled={busy} className="space-y-3">
          <legend className="text-sm font-medium">Which app shall it have?</legend>
          {apps && apps.length > 0 && (
            <div className="grid gap-2 sm:grid-cols-2">
              <label className={choice}>
                <input type="radio" name={`${id}-from`} className="mt-0.5 h-4 w-4 accent-primary" checked={sends} onChange={() => setFrom("device")} />
                A file from this device
              </label>
              <label className={choice}>
                <input type="radio" name={`${id}-from`} className="mt-0.5 h-4 w-4 accent-primary" checked={!sends} onChange={() => setFrom("build")} />
                An app that is here already
              </label>
            </div>
          )}
          {sends ? (
            <Choose file={file} busy={busy} onFile={setFile} takes={kinds.takes} />
          ) : (
            <select
              aria-label="App"
              className="h-11 w-full rounded-md border border-border bg-background px-3 text-base sm:text-sm"
              value={app}
              onChange={(e) => setApp(e.target.value)}
            >
              {apps!.map((a) => (
                <option key={keyOf(a)} value={keyOf(a)}>
                  {nameOf(a)}
                </option>
              ))}
            </select>
          )}
          {cost && (
            <p id={`${id}-cost`} className="text-sm">
              {cost}
            </p>
          )}
          {kinds.says && <p className="text-sm text-muted-foreground">{kinds.says}</p>}
          <p className="text-sm text-muted-foreground">{WHERE}</p>
        </fieldset>

        <div>
          <label htmlFor={`${id}-name`} className="text-sm font-medium">
            Name <span className="font-normal text-muted-foreground">(if you like)</span>
          </label>
          <Input
            id={`${id}-name`}
            value={name}
            maxLength={60}
            disabled={busy}
            autoComplete="off"
            placeholder="As the app"
            className="mt-1.5 h-11 max-w-sm text-base sm:text-sm"
            onChange={(e) => setName(e.target.value)}
          />
        </div>

        <fieldset disabled={busy}>
          <legend className="text-sm font-medium">How long shall it be there?</legend>
          <div className="mt-2 grid gap-2 sm:grid-cols-2">
            <label className={choice}>
              <input type="radio" name={`${id}-stays`} className="mt-0.5 h-4 w-4 accent-primary" checked={!temporary} onChange={() => setTemporary(false)} />
              <span>
                <span className="font-medium">It stays</span>
                <span className="block text-muted-foreground">Until you delete it{keeps ? ", with all that you do in it." : ". What you do in it is not saved yet."}</span>
              </span>
            </label>
            <label className={choice}>
              <input type="radio" name={`${id}-stays`} className="mt-0.5 h-4 w-4 accent-primary" checked={temporary} onChange={() => setTemporary(true)} />
              <span>
                <span className="font-medium">Temporary</span>
                <span className="block text-muted-foreground">It is gone when you pause it{keeps && ", with all that is in it"}.</span>
              </span>
            </label>
          </div>
        </fieldset>

        {failed && (
          <p role="alert" className="rounded-md border border-warning p-3 text-sm">
            {failed}
          </p>
        )}
        {busy ? (
          <OnItsWay share={share} file={sends ? file : undefined} onStop={() => stop.current?.abort()} />
        ) : (
          <div className="flex flex-wrap gap-2">
            <Button type="submit" size="lg" aria-describedby={cost && `${id}-cost`}>
              Make the phone
            </Button>
            {onClose && (
              <Button type="button" size="lg" variant="secondary" onClick={onClose}>
                Cancel
              </Button>
            )}
          </div>
        )}
      </form>
    </section>
  );
}

/** A file, by a click or dropped on it. */
function Choose({ file, busy, onFile, takes }: { file?: File; busy: boolean; onFile(f: File): void; takes: string }) {
  const id = React.useId();
  const [over, setOver] = React.useState(false);
  return (
    <div
      onDragOver={(e) => {
        e.preventDefault();
        setOver(true);
      }}
      onDragLeave={() => setOver(false)}
      onDrop={(e) => {
        e.preventDefault();
        setOver(false);
        const dropped = e.dataTransfer.files[0];
        if (dropped && !busy) onFile(dropped);
      }}
      className={cn("relative rounded-md border border-dashed p-4 has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-ring", over ? "border-primary bg-muted" : "border-border-strong")}
    >
      <label htmlFor={id} className={cn("flex min-h-11 items-center gap-3 text-sm after:absolute after:inset-0", !busy && "cursor-pointer")}>
        <FileUp aria-hidden="true" className="h-5 w-5 shrink-0" />
        <span className="min-w-0">
          <span className="block truncate font-medium">{file ? file.name : "Choose a file"}</span>
          <span className="block text-muted-foreground">
            {file ? `${formatBytes(file.size)}${busy ? "" : ". Press to choose another one."}` : takes}
          </span>
        </span>
      </label>
      {/* No `accept`: a file that is not right gets a sentence that says why. */}
      <input
        id={id}
        type="file"
        aria-label="File with the app"
        className="sr-only"
        onChange={(e) => {
          const chosen = e.target.files?.[0];
          if (chosen) onFile(chosen);
        }}
      />
    </div>
  );
}

/** How far it is. At the end of the file the service still looks into it, and nobody knows for how long. */
function OnItsWay({ share, file, onStop }: { share: number; file?: File; onStop(): void }) {
  const percent = Math.floor(share * 100);
  const says = !file ? "Making the phone…" : percent < 100 ? `Sending ${file.name}` : "The file is here. Looking into it…";
  return (
    <div>
      <p role="status" className="truncate text-sm font-medium">
        {says}
      </p>
      <div
        role="progressbar"
        aria-label={file ? "Sending the app" : "Making the phone"}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={percent}
        className="mt-2 h-3 overflow-hidden rounded-full bg-muted ring-1 ring-inset ring-border forced-colors:border"
      >
        <div className={cn("h-full rounded-full bg-primary transition-[width] forced-colors:bg-[Highlight]", percent === 100 && "motion-safe:animate-pulse")} style={{ width: `${percent}%` }} />
      </div>
      {file && percent < 100 && (
        <div className="mt-2 flex items-center justify-between gap-4 text-sm text-muted-foreground">
          <span className="tabular-nums">
            {percent}%: {formatBytes(share * file.size)} of {formatBytes(file.size)}
          </span>
          <Button type="button" variant="secondary" onClick={onStop}>
            Stop
          </Button>
        </div>
      )}
    </div>
  );
}
