"use client";

import * as React from "react";

import { Button, Sheet } from "@/design";
import { browserApi } from "@/lib/api";
import { ago } from "@/lib/words";

import { sayProblem } from "../cases";
import { idOf, type Mac, nameOf, readMacs } from "./macs";

const DAY = 24 * 60 * 60 * 1000;

/** Nobody has heard of it for a day. One that works is not taken out here: its owner would have to add it again. */
export const isGone = (mac: Mac, now: number) => !mac.removedAt && !(now - Date.parse(mac.lastSeenAt ?? "") < DAY);

export interface TakeOutProps {
  /** The computer, or null: no question. */
  mac: Mac | null;
  onClose: () => void;
  /** What is so now, in one line. */
  onDone: (says: string) => void;
}

/** The question before a computer that is gone leaves the list. */
export function TakeOut({ mac, onClose, onDone }: TakeOutProps) {
  const [busy, setBusy] = React.useState(false);

  async function submit(gone: Mac) {
    if (busy) return;
    setBusy(true);
    try {
      // The page may be open for long, and the computer may be back.
      const is = (await readMacs()).macs.find((m) => idOf(m) === idOf(gone)) ?? gone;
      if (!is.removedAt && !isGone(is, Date.now())) {
        onDone(`${nameOf(gone)} is back, so it stays.`);
        return;
      }
      await browserApi().post(`/api/v1/admin/providers/${encodeURIComponent(idOf(gone))}/removal`);
      onDone(`${nameOf(gone)} is taken out.`);
    } catch (e) {
      sayProblem(e, "Nothing has changed: ");
    } finally {
      setBusy(false);
    }
  }

  return (
    <Sheet open={mac !== null} title="Take it out?" onClose={onClose}>
      {mac ? (
        <>
          <p>
            <b>{nameOf(mac)}</b>, last heard of {ago(mac.lastSeenAt)}
          </p>
          <p className="soft">
            It leaves the list of its owner, and nothing lets it in any more. What it has earned stays. Its owner can add it again at any time.
          </p>
          <div className="row">
            <Button busy={busy} onClick={() => void submit(mac)}>
              Take it out
            </Button>
            <Button look="line" onClick={onClose}>
              Not now
            </Button>
          </div>
        </>
      ) : null}
    </Sheet>
  );
}
