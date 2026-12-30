"use client";

import * as React from "react";

import { Button, Sentence, Sheet } from "@/design";
import { browserApi } from "@/lib/api";

import { sayProblem } from "../cases";
import { idOf, type Mac, nameOf, readMacs, waits } from "./macs";

/** `yes` and `no` answer its owner, who has asked. `back` takes a yes back. */
export type Kind = "yes" | "no" | "back";

/** Somebody else has answered since the page was read. Then that answer stands, and nothing is sent. */
export function already(kind: Kind, mac: Mac | undefined): string | null {
  if (!mac) return null;
  const check = mac.buildCheck;
  if (kind === "back") return check?.checked ? null : `${nameOf(mac)} may not work any more: somebody has done it already.`;
  if (waits(mac)) return null;
  if (check?.checked) return `${nameOf(mac)} may work: somebody has said yes already.`;
  if (mac.removedAt) return `Its owner has removed ${nameOf(mac)}.`;
  return `Somebody has said no to ${nameOf(mac)} already${check?.reason ? `: ${check.reason}` : "."}`;
}

const WORDS = {
  yes: { title: "Let it work?", button: "Let it work" },
  no: { title: "Not yet, and why?", button: "Tell the owner" },
  back: { title: "Take the yes back?", button: "Take it back" },
} as const;

export interface AnswerSheetProps {
  /** The Mac, and which answer. Null: no question. */
  ask: { mac: Mac; kind: Kind } | null;
  onClose: () => void;
  /** What is so now, in one line. */
  onDone: (says: string) => void;
}

/** The question before a Mac gets apps and secrets of people, or loses the right to. With the words that its owner reads. */
export function AnswerSheet({ ask, onClose, onDone }: AnswerSheetProps) {
  return (
    <Sheet open={ask !== null} title={ask ? WORDS[ask.kind].title : ""} onClose={onClose}>
      {ask ? <Answer key={`${idOf(ask.mac)} ${ask.kind}`} {...ask} onClose={onClose} onDone={onDone} /> : null}
    </Sheet>
  );
}

function Answer({ mac, kind, onClose, onDone }: { mac: Mac; kind: Kind; onClose: () => void; onDone: (says: string) => void }) {
  const words = WORDS[kind];
  const [reason, setReason] = React.useState("");
  const [missing, setMissing] = React.useState(0);
  const [busy, setBusy] = React.useState(false);
  const field = React.useRef<HTMLTextAreaElement>(null);
  const name = nameOf(mac);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    if (busy) return;
    if (!reason.trim()) {
      setMissing((n) => n + 1);
      field.current?.focus();
      return;
    }
    setBusy(true);
    try {
      // The page may be half a minute old, and the service takes the last word of anybody.
      const { macs } = await readMacs();
      const says = already(kind, macs.find((m) => idOf(m) === idOf(mac)));
      if (says) {
        onDone(says);
        return;
      }
      await browserApi().put(`/api/v1/admin/providers/${encodeURIComponent(idOf(mac))}/build-trust`, {
        trusted: kind === "yes",
        reason: reason.trim(),
        // What this page showed. The machine may have been set up again since, and then nobody has looked at it.
        ...(kind === "yes" && mac.buildCheck?.askedAt ? { looked_at: mac.buildCheck.askedAt } : {}),
      });
      onDone(kind === "yes" ? `${name} may work now.` : kind === "no" ? `${name} may not work yet. Its owner reads why.` : `${name} may not work any more.`);
    } catch (e) {
      sayProblem(e, "Nothing has changed: ");
    } finally {
      setBusy(false);
    }
  }

  return (
    <>
      <p>
        <b>{name}</b>
      </p>
      {kind === "yes" ? (
        <>
          <p className="soft">It gets the private apps and the secrets of people, and its owner could read them. So only when all of this is true:</p>
          <ul className="rules">
            <li>One of us knows its owner, and we have invited them.</li>
            <li>It has 16 GB of memory or more, or 8 GB: then it runs Android phones and nothing else.</li>
            <li>It runs the newest version of ioGrid that is released.</li>
          </ul>
        </>
      ) : kind === "back" ? (
        <p className="soft">
          It gets no private app and no secret any more. Links to apps that it has built, and that nobody has used yet, stop working for
          good.
        </p>
      ) : (
        <p className="soft">It stays as it is. Whoever owns it can ask again.</p>
      )}
      <form className="form" noValidate onSubmit={submit}>
        <Sentence
          ref={field}
          label="What its owner reads"
          maxLength={300}
          value={reason}
          onChange={(e) => {
            setReason(e.target.value);
            setMissing(0);
          }}
          mistake={missing ? "Write a reason first." : undefined}
          asked={missing}
        />
        <div className="row">
          <Button type="submit" busy={busy}>
            {words.button}
          </Button>
          <Button look="line" onClick={onClose}>
            Not now
          </Button>
        </div>
      </form>
    </>
  );
}
