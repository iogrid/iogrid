"use client";

import * as React from "react";

import { Button, Sentence, Sheet } from "@/design";
import { browserApi } from "@/lib/api";
import { read } from "@/lib/look";

import { sayProblem } from "../cases";
import { type Program, PROGRAMS, type Programs } from "../macs/macs";

export interface StopComputerProps {
  /** The computer, or null: no question. */
  ask: { name: string; program: Program } | null;
  onClose: () => void;
  /** What is so now, in one line. */
  onDone: (says: string) => void;
}

/** The question before a computer gets nothing new, or works again. With the words that its owner reads. */
export function StopComputer({ ask, onClose, onDone }: StopComputerProps) {
  return (
    <Sheet open={ask !== null} title={ask?.program.stopped_at ? "Let it work again?" : "Stop this computer?"} onClose={onClose}>
      {ask ? <Ask {...ask} onClose={onClose} onDone={onDone} /> : null}
    </Sheet>
  );
}

function Ask({ name, program, onClose, onDone }: { name: string; program: Program; onClose: () => void; onDone: (says: string) => void }) {
  const stop = !program.stopped_at;
  const [reason, setReason] = React.useState("");
  const [missing, setMissing] = React.useState(0);
  const [busy, setBusy] = React.useState(false);
  const field = React.useRef<HTMLTextAreaElement>(null);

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
      // The page may be half a minute old, and somebody else may have done it.
      const is = (await read<Programs>(PROGRAMS)).machines.find((m) => m.provider_id === program.provider_id);
      if (is && !!is.stopped_at === stop) {
        onDone(stop ? `${name} is stopped: somebody has done it already.` : `${name} works again: somebody has done it already.`);
        return;
      }
      await browserApi().put(`/api/v1/admin/providers/${encodeURIComponent(program.provider_id)}/stop`, { stopped: stop, reason: reason.trim() });
      onDone(stop ? `${name} is stopped and gets nothing new. Its owner reads why.` : `${name} may work again. It asks for work within a minute.`);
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
      <p className="soft">
        {stop
          ? "It gets no new work and no new VPN connection. A build that runs there is finished, a phone in the browser stays until its user closes it, and a program without an end leaves at once."
          : "It gets work and VPN connections again, as before."}
      </p>
      {stop ? (
        <p className="soft">
          It stays stopped when its owner takes it out and adds it again. But when they first delete all that ioGrid has on it, it comes back as a new computer, and that one is not
          stopped. If it has the same name or the same internet address as this one, the page Network says so.
        </p>
      ) : null}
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
            {stop ? "Stop it" : "Let it work again"}
          </Button>
          <Button look="line" onClick={onClose}>
            Not now
          </Button>
        </div>
      </form>
    </>
  );
}
