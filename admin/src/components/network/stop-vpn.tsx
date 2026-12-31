"use client";

import * as React from "react";

import { Button, Sentence, Sheet } from "@/design";
import { browserApi } from "@/lib/api";
import { read, useLook } from "@/lib/look";

import { sayProblem, useReason } from "../cases";
import { type Account, NEVER } from "./data";

type Stands = { stopped: boolean; reason?: string; stopped_at?: string };

const pathOf = (customer: string) => `/api/v1/admin/vpn/customers/${encodeURIComponent(customer)}/stop`;

/** All that the VPN can know one person by: the account and each of its workspaces, or the number of a phone. */
export const vpnNumbers = (account: Pick<Account, "user" | "workspaces"> | undefined, ...ids: (string | undefined)[]): string[] => [
  ...new Set([account?.user, ...(account?.workspaces ?? []), ...ids].filter((id): id is string => !!id)),
];

/** How the VPN of a customer stands. `ids` are of vpnNumbers; while they are not known yet it does not ask. */
export function useVpnStop(ids: string[] | null) {
  const look = useLook(async () => (ids ? { all: await Promise.all(ids.map((id) => read<Stands>(pathOf(id)))) } : null), NEVER);
  const { again } = look, key = ids?.join(" ");
  React.useEffect(() => {
    if (key) void again();
  }, [key, again]);
  const all = look.data?.all;
  const stop = all?.find((s) => s.stopped);
  return { ids, known: !!all, stop, whole: !!all?.every((s) => s.stopped), error: look.error, again };
}
export type VpnStop = ReturnType<typeof useVpnStop>;

/** Says of the calls that did not all work how far they came. */
export async function stopEach(ids: string[], call: (id: string) => Promise<unknown>): Promise<void> {
  let done = 0;
  try {
    for (const id of ids) {
      await call(id);
      done++;
    }
  } catch (e) {
    const { message } = e as Error;
    throw new Error(`${done ? `Only ${done} of ${ids.length} numbers of this customer are changed for certain` : "It is not certain that anything has changed"}. Try it again: ${message}`, { cause: e });
  }
}

/** What a stop does and what it does not, for whoever is about to do it. */
export const WHAT_IT_STOPS =
  "Their open connections end within two minutes and no new one starts. The VPN over their own computer at home goes on. Somebody without an account is known by the number of their phone only: on another phone they are somebody new.";
export const THEY_READ = { label: "What the customer reads", hint: "It stands in the app, on the website and in the file with their data. Never write here who told us." };

/** The buttons that stop the VPN of a customer and let it go on, with the question before. */
export function StopVpn({ of, onDone }: { of: VpnStop; onDone: (says: string) => void }) {
  const [ask, setAsk] = React.useState<"stop" | "lift" | null>(null);
  if (!of.known) return null;
  const done = (says: string) => {
    setAsk(null);
    onDone(says);
    void of.again();
  };
  return (
    <>
      {of.stop ? (
        <Button look="line" onClick={() => setAsk("lift")}>
          Let the VPN go on
        </Button>
      ) : null}
      {of.whole ? null : (
        <Button look="line" onClick={() => setAsk("stop")}>
          Stop the VPN
        </Button>
      )}
      <Sheet open={ask !== null} title={ask === "lift" ? "Let the VPN go on?" : "Stop the VPN of this customer?"} onClose={() => setAsk(null)}>
        {ask ? <Ask key={ask} stop={ask === "stop"} ids={of.ids!} onDone={done} onNot={() => void of.again()} onClose={() => setAsk(null)} /> : null}
      </Sheet>
    </>
  );
}

function Ask({ stop, ids, onDone, onNot, onClose }: { stop: boolean; ids: string[]; onDone: (says: string) => void; onNot: () => void; onClose: () => void }) {
  const reason = useReason();
  const [busy, setBusy] = React.useState(false);
  const go = async () => {
    setBusy(true);
    try {
      await stopEach(ids, (id) => browserApi().put(pathOf(id), stop ? { stopped: true, reason: reason.text } : { stopped: false }));
      onDone(stop ? "The VPN of the customer is stopped. They read why." : "The VPN of the customer goes on. They can connect again.");
    } catch (e) {
      sayProblem(e);
      onNot();
    } finally {
      setBusy(false);
    }
  };
  return (
    <>
      <p className="soft">{stop ? WHAT_IT_STOPS : "They can connect again, as before."}</p>
      <form
        className="form"
        noValidate
        onSubmit={(e) => {
          e.preventDefault();
          if (!busy && (!stop || reason.there())) void go();
        }}
      >
        {stop ? <Sentence {...reason.field} {...THEY_READ} /> : null}
        <div className="row">
          <Button type="submit" busy={busy}>
            {stop ? "Stop it" : "Let it go on"}
          </Button>
          <Button look="line" onClick={onClose}>
            Not now
          </Button>
        </div>
      </form>
    </>
  );
}
