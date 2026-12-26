"use client";

import * as React from "react";
import { Plus } from "lucide-react";

import { Button } from "@/components/ui/button";
import { addApp, TAKES, type AppOnPhone, type Phone } from "@/lib/phones";

import { AppForm } from "./app-form";
import { Question } from "./question";

interface Props {
  workspace: string;
  phone: Phone;
  busy: boolean;
  onChanged(): void;
  onRemove(app: AppOnPhone): void;
}

/** What to know of an app, when it is not simply there. */
function says(app: AppOnPhone, platform: Phone["platform"]): string | undefined {
  if (app.waits) return "There the next time you open the phone.";
  if (app.not_installed) {
    // The machine tells no reason, so this says only what is certain, and then what it often is.
    const why = platform === "android" ? "damaged, gone, made for a newer Android, or signed with another key than the version before" : "damaged, gone, or made for a newer iPhone";
    return `It could not be installed the last time. Nothing that is saved in it is lost, and we try again each time you open the phone. If that does not help, its file may be ${why}: add another version of it.`;
  }
  return undefined;
}

/** The apps of a phone: what is on it, one more, and one less. */
export function Apps({ workspace, phone, busy, onChanged, onRemove }: Props) {
  const { id, name, apps = [], platform, state } = phone;
  const [adds, setAdds] = React.useState(false);
  /** The app that he has just added, in which opening that was, or how the one before had ended. */
  const [added, setAdded] = React.useState<{ app: string; during?: number; after?: string }>();
  const number = phone.opening?.number;
  const ended = phone.last?.at;
  // Once the phone was opened again it is there. This page looks only while somebody sees it, so it may hear of that when it is over.
  React.useEffect(() => {
    setAdded((was) => {
      if (!was) return was;
      if (number !== undefined) return number === was.during ? was : undefined;
      if (was.during !== undefined) return { app: was.app, after: ended }; // that was the opening without it
      return ended === was.after ? was : undefined;
    });
  }, [number, ended]);
  const add = React.useRef<HTMLButtonElement>(null);
  const list = React.useRef<HTMLUListElement>(null);
  const was = React.useRef(false);
  React.useEffect(() => {
    if (was.current && !adds) add.current?.focus();
    was.current = adds;
  }, [adds]);
  return (
    <div className="mt-4 border-t border-border pt-3">
      <p aria-hidden="true" className="text-sm text-muted-foreground">
        Apps
      </p>
      <ul ref={list} tabIndex={-1} aria-label={`Apps of ${name}`} className="divide-y divide-border outline-none">
        {apps.map((app) => (
          <One
            key={app.id}
            app={app}
            phone={phone}
            busy={busy}
            only={apps.length === 1}
            onRemove={() => {
              setAdded(undefined);
              // Its button goes with it, and the keys would begin at the top of the page again.
              (add.current ?? list.current)!.focus();
              onRemove(app);
            }}
          />
        ))}
      </ul>
      {/* Said to a screen reader too. The state of the phone is the one "status" of its card. */}
      <p aria-live="polite" className={added ? "mt-2 text-sm" : "sr-only"}>
        {added && `“${added.app}” is added. It is there the next time you open the phone.`}
      </p>
      {adds ? (
        <div className="mt-3">
          <AppForm
            workspace={workspace}
            title="Add an app"
            inCard
            question="Which app?"
            takes={TAKES[platform]}
            fits={(a) => a.platform === platform && !apps.some((has) => has.build_id === a.build_id && has.artifact === a.artifact)}
            about={
              <p className="text-sm text-muted-foreground">
                {state === "running" && "Your phone is open. The app is there the next time you open it. "}A newer version of an app that you have takes its place, and what is saved in it stays. Together the apps of a
                phone can have 150 MB.
              </p>
            }
            submit="Add it"
            doing="Adding the app"
            onApp={async (app) => {
              const now = await addApp(workspace, id, app);
              const its = now.apps?.find((a) => a.build_id === app.build_id && a.artifact === app.artifact);
              setAdded(its && { app: its.app, during: now.opening?.number, after: now.last?.at });
              setAdds(false);
              onChanged();
            }}
            onClose={() => setAdds(false)}
          />
        </div>
      ) : (
        <Button
          ref={add}
          size="lg"
          variant="ghost"
          className="mt-1 px-3"
          onClick={() => {
            setAdded(undefined);
            setAdds(true);
          }}
        >
          <Plus aria-hidden="true" className="h-4 w-4" /> Add an app
        </Button>
      )}
    </div>
  );
}

function One({ app, phone, busy, only, onRemove }: { app: AppOnPhone; phone: Phone; busy: boolean; only: boolean; onRemove(): void }) {
  const asks = React.useRef<HTMLDialogElement>(null);
  const note = says(app, phone.platform);
  return (
    <li className="flex min-h-11 items-center justify-between gap-4 py-1 text-sm">
      <span className="min-w-0">
        <span className="block truncate font-medium">{app.app}</span>
        {note && <span className="block text-muted-foreground">{note}</span>}
      </span>
      {/* A phone has one app at least: who does not want the last one deletes the phone. */}
      {!only && (
        <>
          <Button variant="ghost" className="h-11 shrink-0" aria-label={`Remove ${app.app}`} disabled={busy} onClick={() => asks.current!.showModal()}>
            Remove
          </Button>
          <Question ref={asks} title={`Remove “${app.app}”?`} yes="Remove it" no="Keep it" onYes={onRemove}>
            It goes from this phone, with all that is saved in it.
            {phone.state === "running" && " The phone is open now: it is gone the next time you open it."}
          </Question>
        </>
      )}
    </li>
  );
}
