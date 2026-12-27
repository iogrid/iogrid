"use client";

import * as React from "react";

import { Button, CodeLine, MacDrawing, Name, Sheet, useSay, type ComputerLook, type MacLook } from "@/design";
import type { HomeMac } from "@/lib/home/answer";
import { earns, macSays, press } from "@/lib/home/macs";
import { whyNot, type Pauses } from "@/lib/home/use-pauses";

/** "Mac mini is earning.", "We look at Mac mini." */
export function Headline({ mac }: { mac: HomeMac }) {
  const { before, is } = macSays(mac);
  return (
    <>
      {before} <Name>{mac.name}</Name>
      {is ? ` ${is}` : "."}
    </>
  );
}

/** Which Mac it looks like. The program does not tell the model, so its name has to. */
export const lookOf = (name: string, chip = ""): MacLook => {
  if (/book/i.test(name)) return "book";
  if (/imac/i.test(name)) return "imac";
  return /studio/i.test(name) || /(Max|Ultra)$/.test(chip) ? "studio" : "mini";
};

/** The same for each computer: with Windows it is a PC, with Linux a screen and its box. */
export const computerLook = (m: HomeMac): ComputerLook =>
  m.mac ? lookOf(m.name, m.about.chip) : /windows/i.test(`${m.about.system ?? ""} ${m.about.program?.platform ?? ""}`) ? "tower" : "linux";

export const Picture = ({ mac, width }: { mac: HomeMac; width: number }) => (
  <MacDrawing look={computerLook(mac)} width={width} lit={earns(mac)} gone={mac.state === "silent"} />
);

/** "Pause", or "Go on" where it is this website that has paused it. */
export function PauseButton({ mac, pauses, look, small }: { mac: HomeMac; pauses: Pauses; look?: "line"; small?: boolean }) {
  const can = press(mac);
  if (!can) return null;
  return (
    <Button look={look} small={small} about={mac.name} busy={pauses.busy.includes(mac.id)} onClick={() => pauses.press([mac], can === "pause")}>
      {can === "pause" ? "Pause" : "Go on"}
    </Button>
  );
}

/** One call at a time, and what stands there when it did not work. */
export function useCall(call: () => Promise<unknown>, done: () => void) {
  const [busy, setBusy] = React.useState(false);
  const [why, setWhy] = React.useState<string | null>(null);
  const run = async () => {
    setBusy(true);
    setWhy(null);
    try {
      await call();
      done();
    } catch (e) {
      setWhy(whyNot(e));
    } finally {
      setBusy(false);
    }
  };
  return { busy, run: () => void run(), failed: why ? <Mistake>{why}</Mistake> : null };
}

export const Mistake = ({ children }: { children: React.ReactNode }) => (
  <p className="mistake" role="alert">
    {children}
  </p>
);

/** One question before something ends: what ends, what stays, and the safe answer as the full button. */
export function Question({
  open,
  title,
  points,
  yes,
  no,
  call,
  done,
  onClose,
}: {
  open: boolean;
  title: string;
  points: React.ReactNode[];
  yes: string;
  no: string;
  call: () => Promise<unknown>;
  done: () => void;
  onClose: () => void;
}) {
  const { busy, run, failed } = useCall(call, () => {
    onClose();
    done();
  });
  return (
    <Sheet open={open} title={title} onClose={onClose}>
      <ul className="dots">
        {points.map((point, i) => (
          <li key={i}>{point}</li>
        ))}
      </ul>
      {failed}
      <div className="row">
        <Button onClick={onClose}>{no}</Button>
        <Button look="line" busy={busy} onClick={run}>
          {yes}
        </Button>
      </div>
    </Sheet>
  );
}

/** A line for the Terminal, with one button that copies it. */
export function CopyLine({ text, small, what = "Copy the line" }: { text: string; small?: boolean; what?: string }) {
  const say = useSay();
  const [copied, setCopied] = React.useState(false);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
      setTimeout(() => setCopied(false), 2_000);
    } catch {
      say("Copying did not work. Select the line and copy it yourself.");
    }
  };
  return (
    <>
      <CodeLine>
        <span data-testid="install-command">{text}</span>
      </CodeLine>
      <Button small={small} onClick={() => void copy()}>
        <span aria-live="polite">{copied ? "Copied" : what}</span>
      </Button>
    </>
  );
}
