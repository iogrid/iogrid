"use client";

import * as React from "react";

import { Button, Sentence, Sheet } from "@/design";
import { browserApi } from "@/lib/api";
import { formatGrid } from "@/lib/grid";

import { useSend } from "../cases";

export type Hold = {
  build_id: string;
  workspace_id: string;
  reserved: string;
  charged: string;
  /** Less than was charged, when the owner of the Mac was paid a part of it. */
  refunded_amount?: string;
  created_at: string;
  /** It is a phone of somebody and not the build of an app. */
  phone_id?: string;
};

/** Ends the hold of a build, or gives back what it was charged. However often: the ledger does it once. */
export async function refund(build: string, reason: string): Promise<string> {
  const hold = await browserApi().post<Hold>(`/api/v1/admin/credit/holds/${build.trim().toLowerCase()}/refund`, { reason });
  return hold.charged === "0"
    ? "It costs nothing, and holds no GRID any more."
    : `${formatGrid(hold.refunded_amount ?? hold.charged)} given back, once for this build.`;
}

interface RefundSheetProps {
  /** Null: no question. */
  build: string | null;
  /** What else happens with it. */
  more?: string;
  onClose: () => void;
  onDone: (says: string) => void;
}

/** The question before the GRID of a build go back. It names the build: a list may have moved before the press. */
export function RefundSheet({ build, more, onClose, onDone }: RefundSheetProps) {
  // A reason is about one build. It outlives the sheet, and is not there for another build.
  const [typed, setTyped] = React.useState({ build, reason: "" });
  const reason = typed.build === build ? typed.reason : "";
  const setReason = (reason: string) => setTyped({ build, reason });
  const { busy, send } = useSend();
  return (
    <Sheet open={build !== null} title="Give the GRID back?" onClose={onClose}>
      <p className="soft">
        All that this build was charged goes back. One that has not ended ends its hold with this, and costs nothing.{more ? ` ${more}` : ""}
      </p>
      <p className="soft small" style={{ marginTop: 8, overflowWrap: "anywhere" }}>
        Build {build}
      </p>
      <form
        className="form"
        aria-label="Give the GRID of a build back"
        onSubmit={(e) => {
          e.preventDefault();
          let says = "";
          void send(async () => {
            says = await refund(build!, reason.trim());
          }).then((worked) => {
            if (!worked) return;
            setReason("");
            onDone(says);
          });
        }}
      >
        <Sentence label="Why, for our record" required value={reason} onChange={(e) => setReason(e.target.value)} />
        <div className="row">
          <Button type="submit" busy={busy}>
            Give it back
          </Button>
          <Button look="line" onClick={onClose}>
            Not now
          </Button>
        </div>
      </form>
    </Sheet>
  );
}
