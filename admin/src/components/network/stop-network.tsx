"use client";

import * as React from "react";

import { Button, Input, Sheet } from "@/design";
import { browserApi } from "@/lib/api";
import { ago, when } from "@/lib/words";

import { useSend } from "../cases";
import type { NetworkStop } from "./data";
import { Table } from "./table";

const STOPS = "/api/v1/admin/network/stops";

const LASTS = { day: "A day", week: "A week", until_lifted: "Until somebody lifts it" };
const WHY = { many_new: "It looks like one program", misuse: "Misuse was reported from it", trial: "A trial of our own" };

export interface StopNetworkProps {
  /** The network, "" to write one down, or null: no question. */
  ask: string | null;
  onClose: () => void;
  /** What is so now, in one line. */
  onDone: (says: string) => void;
}

/** The question before no new free number comes from a network any more. */
export function StopNetwork({ ask, onClose, onDone }: StopNetworkProps) {
  return (
    <Sheet open={ask !== null} title="Stop new free numbers?" onClose={onClose}>
      {ask !== null ? <Ask network={ask} onClose={onClose} onDone={onDone} /> : null}
    </Sheet>
  );
}

function Ask({ network, onClose, onDone }: { network: string } & Omit<StopNetworkProps, "ask">) {
  const [written, setWritten] = React.useState("");
  const [missing, setMissing] = React.useState(0);
  const [lasts, setLasts] = React.useState<keyof typeof LASTS>("day");
  const [why, setWhy] = React.useState<keyof typeof WHY>("many_new");
  const { busy, send } = useSend();
  const field = React.useRef<HTMLInputElement>(null);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    if (busy) return;
    const of = network || written.trim();
    if (!of) {
      setMissing((n) => n + 1);
      field.current?.focus();
      return;
    }
    if (await send(() => browserApi().put(STOPS, { network: of, stopped: true, for: lasts, why }), "Nothing has changed: ")) {
      onDone(`No new free numbers come from ${of} now.`);
    }
  }

  return (
    <>
      {network ? (
        <p>
          <b>{network}</b>
        </p>
      ) : null}
      <p className="soft">
        A phone or computer that ioGrid does not know yet gets no free share there. Every number that exists goes on, and so does whoever has an account or a paid month. Many
        people can share one address: a mobile network, a school, a hotel.
      </p>
      <form className="form" noValidate onSubmit={submit}>
        {network ? null : (
          <Input
            ref={field}
            label="The address of the network"
            hint="For example 203.0.113.7. An address of IPv6 stands for all that begin with the same /64."
            autoComplete="off"
            value={written}
            onChange={(e) => {
              setWritten(e.target.value);
              setMissing(0);
            }}
            mistake={missing ? "Write the address first." : undefined}
            asked={missing}
          />
        )}
        <Pick title="For how long" all={LASTS} is={lasts} set={setLasts} />
        <Pick title="Why" all={WHY} is={why} set={setWhy} />
        <div className="row">
          <Button type="submit" busy={busy}>
            Stop them
          </Button>
          <Button look="line" onClick={onClose}>
            Not now
          </Button>
        </div>
      </form>
    </>
  );
}

function Pick<T extends string>({ title, all, is, set }: { title: string; all: Record<T, string>; is: T; set: (to: T) => void }) {
  const name = React.useId();
  return (
    <fieldset>
      <legend style={{ fontWeight: 600, marginBottom: 8 }}>{title}</legend>
      {(Object.keys(all) as T[]).map((one) => (
        <label key={one} style={{ display: "flex", gap: 10, alignItems: "center", minHeight: 44 }}>
          <input type="radio" name={name} value={one} checked={is === one} onChange={() => set(one)} />
          {all[one]}
        </label>
      ))}
    </fieldset>
  );
}

/** The networks that are stopped. They are here as long as the stop lasts, also when the service has started again. */
export function Stopped({ all, now, onDone }: { all: NetworkStop[]; now: number; onDone: (says: string) => void }) {
  return (
    <Table label="Networks without new free numbers" heads={["Stopped network", "Since", "Until", "Why", "Lift"]}>
      {all.map((one) => (
        <tr key={one.network} data-testid="stopped-network">
          <th scope="row">{one.network}</th>
          <td>{ago(one.stopped_at, now)}</td>
          <td>{one.until ? when(one.until) : "somebody lifts it"}</td>
          <td>{WHY[one.why as keyof typeof WHY] ?? one.why}</td>
          <td>
            <Lift network={one.network} onDone={onDone} />
          </td>
        </tr>
      ))}
    </Table>
  );
}

function Lift({ network, onDone }: { network: string; onDone: (says: string) => void }) {
  const { busy, send } = useSend();
  const go = async () => {
    if (await send(() => browserApi().put(STOPS, { network, stopped: false }), "It is still stopped: ")) onDone(`New free numbers can come from ${network} again.`);
  };
  return (
    <Button small look="line" busy={busy} onClick={() => void go()} aria-label={`Let new free numbers come from ${network} again`}>
      Let them come
    </Button>
  );
}
