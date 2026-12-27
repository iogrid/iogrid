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

/** The question before the GRID of a build go back. */
export function RefundSheet({ build, onClose, onDone }: { build: string | null; onClose: () => void; onDone: (says: string) => void }) {
  const [reason, setReason] = React.useState("");
  const { busy, send } = useSend();
  return (
    <Sheet open={build !== null} title="Give the GRID back?" onClose={onClose}>
      <p className="soft">
        All that this build was charged goes back. One that has not ended ends its hold with this, and costs nothing.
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
