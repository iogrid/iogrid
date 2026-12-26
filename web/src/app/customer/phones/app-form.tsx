"use client";

import * as React from "react";
import { FileUp } from "lucide-react";

import { Button } from "@/components/ui/button";
import { formatBytes } from "@/lib/format";
import { listApps, sendApp, wasStopped, why, type PhoneApp, type Sent } from "@/lib/phones";
import { cn } from "@/lib/utils";

interface Props {
  workspace: string;
  title: string;
  /** It stands on a card that has a title of its own. */
  inCard?: boolean;
  question: string;
  /** Which file is right, in one line. */
  takes: string;
  /** Not every app that is here can be chosen. */
  fits?(app: PhoneApp): boolean;
  /** What to know before he chooses. */
  about?: React.ReactNode;
  /** The button, and what the page does after it: "Making the phone". */
  submit: string;
  doing: string;
  describedBy?: string;
  /** The app is here. What it fails with is shown, and then he can try again without sending the file a second time. */
  onApp(app: Sent): Promise<void>;
  /** Not there while it is all that the page has. */
  onClose?(): void;
  /** More to choose. Nothing of it can be changed while the app is on its way. */
  children?: React.ReactNode;
}

export const choice = "flex min-h-11 cursor-pointer items-start gap-3 rounded-md border border-border p-3 text-sm has-[:checked]:border-primary has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-ring";
const keyOf = (a: Sent) => `${a.build_id}/${a.artifact}`;

/** "Shop.apk, from your device on 26 December" */
function nameOf(a: PhoneApp): string {
  const day = new Date(a.built_at).toLocaleDateString(undefined, { day: "numeric", month: "long" });
  return `${a.artifact}, ${a.sent ? `from your device on ${day}` : `built${a.git_ref ? ` from ${a.git_ref}` : ""} on ${day}`}`;
}

/** Asks for an app, from this device or one that is here already, and brings it here. For a new phone, and for one more app. */
export function AppForm({ workspace, title, inCard, question, takes, fits, about, submit, doing, describedBy, onApp, onClose, children }: Props) {
  const [all, setAll] = React.useState<PhoneApp[]>([]);
  const [most, setMost] = React.useState(Infinity);
  const [from, setFrom] = React.useState<"device" | "here">("device");
  const [file, setFile] = React.useState<File>();
  const [chosen, setChosen] = React.useState("");
  /** From 0 to 1: so much of the file has arrived. Undefined: nothing is on its way. */
  const [share, setShare] = React.useState<number>();
  const [failed, setFailed] = React.useState<string>();
  const stop = React.useRef<AbortController>();
  /** It has arrived, and only the rest has failed: it is not sent a second time. */
  const arrived = React.useRef<{ file: File; sent: Sent }>();
  const id = React.useId();

  React.useEffect(() => {
    let gone = false;
    listApps(workspace).then(
      ({ apps = [], most_bytes }) => {
        if (gone) return;
        setAll(apps);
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

  const apps = fits ? all.filter(fits) : all;
  const here = apps.find((a) => keyOf(a) === chosen) ?? apps[0];
  const sends = from === "device" || !here;
  const go = async () => {
    setFailed(undefined);
    const what = sends ? file : here;
    if (!what) return setFailed("Choose an app first.");
    if (what instanceof File && what.size === 0) return setFailed("This file is empty. Choose another one.");
    if (what instanceof File && what.size > most) {
      return setFailed(`This file is too large: it has ${formatBytes(what.size)}, and an app may have ${formatBytes(most)}.`);
    }
    const control = (stop.current = new AbortController());
    setShare(sends ? 0 : 1);
    try {
      let app: Sent;
      if (what instanceof File) {
        app = arrived.current?.file === what ? arrived.current.sent : await sendApp(workspace, what, setShare, control.signal);
        arrived.current = { file: what, sent: app };
        setShare(1);
      } else {
        app = what;
      }
      await onApp({ build_id: app.build_id, artifact: app.artifact });
    } catch (e) {
      if (!wasStopped(e)) setFailed(why(e));
    }
    setShare(undefined);
  };

  const Heading = inCard ? "h3" : "h2";
  return (
    <section aria-labelledby={id} className={cn(!inCard && "rounded-lg border border-border bg-card p-4 sm:p-6")}>
      <Heading id={id} className={inCard ? "font-medium" : "text-lg font-semibold"}>
        {title}
      </Heading>
      <form
        className={inCard ? "mt-3 space-y-4" : "mt-4 space-y-5"}
        onSubmit={(e) => {
          e.preventDefault();
          void go();
        }}
      >
        <fieldset disabled={busy} className="space-y-3">
          <legend className={inCard ? "sr-only" : "text-sm font-medium"}>{question}</legend>
          {here && (
            <div className="grid gap-2 sm:grid-cols-2">
              <label className={choice}>
                <input type="radio" name={`${id}-from`} className="mt-0.5 h-4 w-4 accent-primary" checked={sends} onChange={() => setFrom("device")} />
                A file from this device
              </label>
              <label className={choice}>
                <input type="radio" name={`${id}-from`} className="mt-0.5 h-4 w-4 accent-primary" checked={!sends} onChange={() => setFrom("here")} />
                An app that is here already
              </label>
            </div>
          )}
          {sends ? (
            <Choose file={file} busy={busy} onFile={setFile} takes={takes} />
          ) : (
            <select
              aria-label="App"
              className="h-11 w-full rounded-md border border-border bg-background px-3 text-base sm:text-sm"
              value={keyOf(here)}
              onChange={(e) => setChosen(e.target.value)}
            >
              {apps.map((a) => (
                <option key={keyOf(a)} value={keyOf(a)}>
                  {nameOf(a)}
                </option>
              ))}
            </select>
          )}
          {about}
        </fieldset>
        {children && (
          <fieldset disabled={busy} className="space-y-5">
            {children}
          </fieldset>
        )}
        {failed && (
          <p role="alert" className="rounded-md border border-warning p-3 text-sm">
            {failed}
          </p>
        )}
        {busy ? (
          <OnItsWay share={share} file={sends ? file : undefined} doing={doing} onStop={() => stop.current?.abort()} />
        ) : (
          <div className="flex flex-wrap gap-2">
            <Button type="submit" size="lg" aria-describedby={describedBy}>
              {submit}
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
function OnItsWay({ share, file, doing, onStop }: { share: number; file?: File; doing: string; onStop(): void }) {
  const percent = Math.floor(share * 100);
  const says = !file ? `${doing}…` : percent < 100 ? `Sending ${file.name}` : "The file is here. Looking into it…";
  return (
    <div>
      <p role="status" className="truncate text-sm font-medium">
        {says}
      </p>
      <div
        role="progressbar"
        aria-label={file ? "Sending the app" : doing}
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
