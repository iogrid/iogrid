"use client";

import * as React from "react";

import { AppSign, Button, Progress, Row, Rows, Sheet, Still } from "@/design";
import { ApiError } from "@/lib/api";
import { formatBytes } from "@/lib/format";
import { KIND, listApps, sendApp, TAKES, wasStopped, why, type PhoneApp, type Sent } from "@/lib/phones";
import type { Platform } from "@/lib/platform";
import { useSettled } from "@/lib/use-settled";
import { cn } from "@/lib/utils";

/** A file from this device, or an app that is here already. */
export type App = File | PhoneApp;
const isFile = (app: App): app is File => app instanceof File;

/** Why it does not go on the phone. */
export interface No {
  title: string;
  text: string;
  /** Another file helps, and the same one does not. */
  file: boolean;
  /** It is an app for the other kind of phone. */
  other?: Platform;
}

/** What a file is for, as far as its name says it. Our service looks into it. */
export function platformOfFile(name: string): Platform | undefined {
  const end = name.toLowerCase();
  return end.endsWith(".apk") ? "android" : end.endsWith(".zip") ? "ios" : undefined;
}

const NOT_AN_APP = ["wrong_file", "no_app", "package_not_an_app"];
const FILE = /^(app_|package_|too_large$|other_phone$)/;

function noOf(e: unknown, app: App | undefined, kind: Platform): No {
  const code = e instanceof ApiError ? e.code : "";
  if (!app) return { title: "That did not work.", text: why(e), file: false };
  const name = isFile(app) ? app.name : app.artifact;
  if (NOT_AN_APP.includes(code)) return { title: `There is no app for this phone in “${name}”.`, text: `${TAKES[kind]}${kind === "ios" ? " An app from the App Store does not work." : ""}`, file: true };
  if (FILE.test(code) && code !== "app_without_name") return { title: `“${name}” does not go on it.`, text: why(e), file: true };
  return { title: "That did not work.", text: why(e), file: false };
}

/** What can be said before a file is on its way. */
export function noBefore(app: App, kind: Platform, most: number): No | undefined {
  if (!isFile(app)) return undefined;
  const { name, size } = app;
  const end = name.toLowerCase();
  if (end.endsWith(".aab")) return noOf(new ApiError(0, "app_is_bundle", ""), app, kind);
  if (end.endsWith(".ipa")) return noOf(new ApiError(0, "app_for_real_iphone", ""), app, kind);
  const other = platformOfFile(name);
  if (!other) return noOf(new ApiError(0, "wrong_file", ""), app, kind); // our service takes these two endings and no others
  if (other !== kind) return { title: `“${name}” is no app for an ${KIND[kind]}.`, text: `It goes on an ${KIND[other]}. ${TAKES[kind]}`, file: true, other };
  if (size === 0) return { title: `“${name}” is empty.`, text: "Choose another file.", file: true };
  if (size > most) return { title: `“${name}” is too large.`, text: `It has ${formatBytes(size)}, and an app may have ${formatBytes(most)}.`, file: true };
  return undefined;
}

/** Brings an app here, and says how far it is. What has arrived is not sent a second time when only the rest has failed. */
export function useSend(workspace: string, kind: Platform) {
  const [all, setAll] = React.useState<PhoneApp[]>([]);
  const [most, setMost] = React.useState(Infinity);
  /** From 0 to 1: so much of the file has arrived. Undefined: nothing is on its way. */
  const [share, setShare] = React.useState<number>();
  const [no, setNo] = React.useState<No>();
  const stop = React.useRef<AbortController>();
  const arrived = React.useRef<{ file: File; sent: Sent }>();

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
  const ready = useSettled(busy); // "Stop" can stand where he has pressed "Open it"
  // He would lose what has arrived so far.
  React.useEffect(() => {
    if (!busy) return;
    const asks = (e: BeforeUnloadEvent) => e.preventDefault();
    window.addEventListener("beforeunload", asks);
    return () => window.removeEventListener("beforeunload", asks);
  }, [busy]);

  /** `then`: what becomes of it here. What that fails with is said, and he can try again. Without an app only that is done. */
  const send = async <A extends App | undefined>(app: A, then: (sent: A extends App ? Sent : undefined) => Promise<void>) => {
    const wrong = app && noBefore(app, kind, most);
    setNo(wrong);
    if (wrong) return;
    const control = (stop.current = new AbortController());
    setShare(app && isFile(app) ? 0 : 1);
    try {
      let sent: Sent | undefined;
      if (app && isFile(app)) {
        sent = arrived.current?.file === app ? arrived.current.sent : await sendApp(workspace, app, setShare, control.signal);
        arrived.current = { file: app, sent };
        setShare(1);
      } else {
        sent = app;
      }
      await then((sent && { build_id: sent.build_id, artifact: sent.artifact }) as Parameters<typeof then>[0]);
    } catch (e) {
      if (!wasStopped(e)) setNo(noOf(e, app, kind));
    }
    setShare(undefined);
  };
  return { all, most, share, busy, ready, no, setNo, send, stop: () => stop.current?.abort() };
}

const day = (iso: string) => new Date(iso).toLocaleDateString(undefined, { day: "numeric", month: "long" });

interface ChooseProps {
  /** What the button is called, and what stands beside it. */
  word: string;
  hint: React.ReactNode;
  kind: Platform;
  app?: App;
  /** What becomes of it once it is chosen. */
  then: string;
  /** Those that are here already and can be taken. */
  here: PhoneApp[];
  busy: boolean;
  no?: No;
  /** Beside "Choose another file". */
  instead?: React.ReactNode;
  onApp(app?: App): void;
}

/** Asks for an app: a file from this device, by a press or dropped on it, or one that is here already. */
export function ChooseApp({ word, hint, kind, app, then, here, busy, no, instead, onApp }: ChooseProps) {
  const file = React.useRef<HTMLInputElement>(null);
  const [over, setOver] = React.useState(false);
  const [looks, setLooks] = React.useState(false);
  const pick = () => file.current!.click();
  // On a mobile the button of the page stands over the end of it.
  const says = React.useRef<HTMLDivElement>(null);
  React.useEffect(() => {
    if (no) says.current?.scrollIntoView?.({ block: "nearest" });
  }, [no]);
  const name = app && (isFile(app) ? app.name : app.artifact);
  const more = app && (isFile(app) ? `${formatBytes(app.size)}, ${then}` : `${app.sent ? "Brought" : "Built"} on ${day(app.built_at)}, ${then}`);
  return (
    <div
      ref={says}
      className="scroll-mb-44 scroll-mt-24"
      onDragOver={(e) => {
        e.preventDefault();
        setOver(true);
      }}
      onDragLeave={() => setOver(false)}
      onDrop={(e) => {
        e.preventDefault();
        setOver(false);
        const dropped = e.dataTransfer.files[0];
        if (dropped && !busy) onApp(dropped);
      }}
    >
      {no?.file ? (
        <div className="refuse" role="alert">
          <b>{no.title}</b>
          <p>{no.text}</p>
          <div className="row">
            <Button small look="line" onClick={pick}>
              Choose another file
            </Button>
            {instead}
          </div>
        </div>
      ) : app ? (
        <div className={cn("appl", over && "over")}>
          <AppSign name={name!} />
          <span className="w">
            <b>{name}</b>
            <span>{more}</span>
          </span>
          {busy ? null : (
            <Button look="word" onClick={() => onApp(undefined)}>
              Take it off
            </Button>
          )}
        </div>
      ) : (
        <div className={cn("appl", over && "over")}>
          <Button look="line" onClick={pick}>
            {word}
          </Button>
          <span className="soft small">
            {hint} {TAKES[kind]}{" "}
            {here.length ? (
              <button type="button" className="txt" onClick={() => setLooks(true)}>
                Take one that is here already
              </button>
            ) : null}
          </span>
        </div>
      )}
      {no && !no.file ? (
        <p role="alert" className="refuse" style={{ marginTop: 14 }}>
          <b>{no.title}</b> {no.text}
        </p>
      ) : null}
      {/* No `accept`: a file that is not right gets a sentence that says why. */}
      <input
        ref={file}
        type="file"
        tabIndex={-1}
        aria-label="File with the app"
        className="vh"
        disabled={busy}
        onChange={(e) => {
          const chosen = e.target.files?.[0];
          e.target.value = ""; // the same one can be chosen again, after it was built anew
          if (chosen) onApp(chosen);
        }}
      />
      <Sheet open={looks} title="Which app?" onClose={() => setLooks(false)}>
        <Rows label="Apps that are here">
          {here.map((a) => (
            <Row key={`${a.build_id}/${a.artifact}`} title={a.artifact} more={a.sent ? `Brought on ${day(a.built_at)}` : `Built${a.git_ref ? ` from ${a.git_ref}` : ""} on ${day(a.built_at)}`}>
              <Button
                small
                look="line"
                about={a.artifact}
                onClick={() => {
                  setLooks(false);
                  onApp(a);
                }}
              >
                Take it
              </Button>
            </Row>
          ))}
        </Rows>
        <div className="row" style={{ marginTop: 18 }}>
          <Button onClick={() => setLooks(false)}>Not now</Button>
        </div>
      </Sheet>
    </div>
  );
}

/** How far it is. At the end of the file the service still looks into it, and nobody knows for how long. */
export function OnItsWay({ share, app, doing, ready, onStop }: { share: number; app?: App; doing: string; ready: boolean; onStop(): void }) {
  const percent = Math.floor(share * 100);
  const file = app && isFile(app) ? app : undefined;
  const goes = file && percent < 100;
  return (
    <div>
      <p role="status" style={{ marginBottom: 10 }}>
        <b>{!file ? `${doing}…` : goes ? "Your app goes to ioGrid." : "It is here. We look into it."}</b>
      </p>
      <Progress label={file ? "Your app goes to ioGrid" : doing} value={percent} />
      {goes ? (
        <div className="row between" style={{ marginTop: 8 }}>
          <span className="small soft">
            {percent} %, {formatBytes(share * file.size)} of {formatBytes(file.size)}
          </span>
          <Still ready={ready}>
            <Button look="word" onClick={onStop}>
              Stop
            </Button>
          </Still>
        </div>
      ) : null}
    </div>
  );
}
