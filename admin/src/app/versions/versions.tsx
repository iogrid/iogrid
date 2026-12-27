"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";
import { toast } from "sonner";

import { type Order, type Program, PROGRAMS as PATH, type Programs, type Way } from "@/components/macs/macs";
import { forWhom, howFar, machines as count, WAYS } from "@/components/macs/orders";
import { pageOfMac } from "@/components/people/find";
import { Button, Details, Input, Section, Sentence, Trouble } from "@/design";
import { ApiError, browserApi } from "@/lib/api";
import { read, useLook } from "@/lib/look";
import { sentence, when } from "@/lib/words";

/** A machine tells us within a minute, so the page need not ask more often. */
const AGAIN_MS = 15_000;

/** So many machines are meant, or why the order is only taken from somebody who insists. */
type Outcome = { machines?: number; why?: string };
type Send = (body: object) => Promise<Outcome>;

const first = (text: string) => text.charAt(0).toUpperCase() + text.slice(1);

/** Every machine with its version, and which one it should have. */
export function Versions() {
  const look = useLook(() => read<Programs>(PATH), AGAIN_MS);
  const [named, setNamed] = React.useState<string[]>([]);
  const view = look.data;

  const order: Send = async (body) => {
    try {
      const outcome = await browserApi().post<{ machines: number }>(`${PATH}/orders`, body);
      await look.again();
      return outcome;
    } catch (e) {
      if (e instanceof ApiError && e.code === "insist") return { why: e.message };
      toast.error(`Nothing has changed: ${(e as Error).message}`);
      return {};
    }
  };

  const trouble = look.error ? <Trouble>Not loaded: {look.error}. It tries again by itself.</Trouble> : null;
  if (!view) return trouble ?? <p className="soft">They are being looked at.</p>;
  const orders = view.orders ?? [];
  const versions = Object.entries(view.versions ?? {})
    .sort(([a], [b]) => b.localeCompare(a, undefined, { numeric: true }))
    .map(([version, n]) => `${version || "No version"}: ${count(n)}`)
    .join(", ");
  return (
    <>
      {trouble}
      <div className="two rg first">
        <div>
          <Section title={versions || "No machine is here yet"}>
            {view.machines.length ? <p className="soft none">Tick the ones that an order is for by name.</p> : null}
            <ul className="list" aria-label="Machines">
              {view.machines.map((m) => (
                <Machine
                  key={m.provider_id}
                  machine={m}
                  named={named.includes(m.provider_id)}
                  onName={(yes) => setNamed((all) => (yes ? [...all, m.provider_id] : all.filter((id) => id !== m.provider_id)))}
                />
              ))}
            </ul>
          </Section>
        </div>
        <div className="side">
          <NewOrder named={named} order={order} />
        </div>
        <div>
          <Section title={orders.length ? "What is ordered now" : "Nothing is ordered now"}>
            <ul className="list">
              {orders.map((o) => (
                <li key={`${o.version} ${o.way}`} data-testid="order">
                  <div className="w">
                    <Said order={o} />
                    <Stop order={o} send={order} />
                  </div>
                </li>
              ))}
            </ul>
            <Details title="All orders so far">
              <ul className="list">
                {(view.log ?? []).map((o) => (
                  <li key={`${o.at} ${o.version} ${o.way}`}>
                    <div className="w">
                      <Said order={o} />
                    </div>
                  </li>
                ))}
              </ul>
            </Details>
          </Section>
        </div>
      </div>
    </>
  );
}

function Machine({ machine: m, named, onName }: { machine: Program; named: boolean; onName: (yes: boolean) => void }) {
  const bad = m.state === "failed" || m.state === "old" || m.refused;
  return (
    <li className="ticked" data-testid="machine">
      <input type="checkbox" aria-label={`Name ${m.name} in the order`} checked={named} onChange={(e) => onName(e.target.checked)} />
      <div className="w">
        <b>
          <Link href={pageOfMac(m.provider_id) as Route}>{m.name || "No name"}</Link> <span className="soft">{m.platform}</span>
        </b>
        <span>
          Has {m.version || "a version that is not known"}
          {m.wanted ? `, should have ${m.wanted.version}${m.wanted.by ? `, at the latest ${when(m.wanted.by)}` : ""}` : ""}.{" "}
          <b style={{ color: bad ? "var(--bad)" : "var(--ink)" }}>{first(howFar(m))}.</b>
          {m.since ? ` Since ${when(m.since)}.` : ""}
        </span>
        {m.why ? <span style={{ color: "var(--ink)" }}>{sentence(m.why)}</span> : null}
        <span className="small">{m.provider_id}</span>
      </div>
    </li>
  );
}

function Said({ order: o }: { order: Order }) {
  return (
    <>
      <b>
        {o.version} for {forWhom(o)}.
      </b>
      <span style={{ color: "var(--ink)" }}>
        {WAYS[o.way]}
        {o.due ? `: ${when(o.due)}${o.now ? ", and then what runs there ends" : ""}` : ""}.{o.insist ? " Somebody insisted." : ""}
      </span>
      <span>
        {o.what ? `${o.what} ` : ""}
        {when(o.at)}, {o.by}: {o.reason}
      </span>
    </>
  );
}

function Stop({ order, send }: { order: Order; send: Send }) {
  const [reason, setReason] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  return (
    <form
      className="form"
      aria-label={`Stop ${order.version}`}
      onSubmit={async (e) => {
        e.preventDefault();
        if (busy) return;
        setBusy(true);
        const { machines } = await send({ version: order.version, way: order.way, share: 0, reason });
        setBusy(false);
        if (machines !== undefined) toast.success(`${order.version} is not given out any more in this way.`);
      }}
    >
      <Input required label="Why it stops" value={reason} onChange={(e) => setReason(e.target.value)} />
      <div>
        <Button small look="line" type="submit" busy={busy}>
          Stop it
        </Button>
      </div>
    </form>
  );
}

/** The order for a version. The server refuses one that is not released and signed. */
function NewOrder({ named, order }: { named: string[]; order: Send }) {
  const [form, setForm] = React.useState({ version: "", what: "", way: "offer" as Way, share: "0", due: "", reason: "" });
  const [now, setNow] = React.useState(false);
  const [busy, setBusy] = React.useState(false);
  /** What is against the order as it stands there. */
  const [doubt, setDoubt] = React.useState<{ why: string; form: object; now: boolean; named: string[] } | null>(null);
  const doubted = doubt?.form === form && doubt.now === now && doubt.named === named;
  const must = form.way === "must";
  const way = React.useId();
  const set = (name: keyof typeof form) => (e: React.ChangeEvent<HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement>) => {
    const { value } = e.target;
    setForm((f) => ({ ...f, [name]: value }));
  };
  const nobody = Number(form.share) === 0 && named.length === 0;
  const give = async (insist: boolean) => {
    if (busy) return;
    setBusy(true);
    const { due, share, ...rest } = form;
    const { machines, why } = await order({
      ...rest,
      share: Number(share),
      machines: named,
      ...(must ? { due: new Date(due).toISOString(), now } : {}),
      ...(insist ? { insist } : {}),
    });
    setBusy(false);
    setDoubt(why ? { why, form, now, named } : null);
    if (machines !== undefined) toast.success(`${form.version} is meant for ${count(machines)} that ${machines === 1 ? "has" : "have"} an older one.`);
  };

  return (
    <Section title="Give out a version">
      <form
        className="form"
        aria-label="Give out a version"
        onSubmit={(e) => {
          e.preventDefault();
          void give(false);
        }}
      >
        <Input required label="Version" placeholder="0.1.8" pattern="\d+\.\d+\.\d+" autoComplete="off" value={form.version} onChange={set("version")} />
        <Sentence required label="What is new, for the owner" maxLength={280} value={form.what} onChange={set("what")} />
        <label className="lab" htmlFor={way}>
          <span>How</span>
          <select id={way} className="inp" value={form.way} onChange={set("way")}>
            {Object.entries(WAYS).map(([value, words]) => (
              <option key={value} value={value}>
                {words}
              </option>
            ))}
          </select>
        </label>
        {must ? (
          <>
            <Input required label="From then on it gets no orders without it" type="datetime-local" value={form.due} onChange={set("due")} />
            <label className="tick">
              <input type="checkbox" checked={now} onChange={(e) => setNow(e.target.checked)} />
              <span>For a real danger: at that time what runs there ends too</span>
            </label>
          </>
        ) : null}
        <Input
          required
          label="Of 100 Macs so many, always the same ones"
          type="number"
          min={0}
          max={100}
          value={form.share}
          onChange={set("share")}
          hint={named.length ? `And ${count(named.length)} that you have ticked in the list.` : "Tick single machines in the list."}
        />
        <Sentence required label="Why, for our record" maxLength={500} value={form.reason} onChange={set("reason")} />
        <div>
          <Button type="submit" disabled={nobody} busy={busy}>
            Give the order
          </Button>
        </div>
        {doubted ? (
          <Trouble>
            Not ordered yet: {sentence(doubt.why)}
            <span className="row" style={{ marginTop: 12 }}>
              <Button small look="line" busy={busy} onClick={() => void give(true)}>
                Do it all the same
              </Button>
            </span>
          </Trouble>
        ) : null}
      </form>
    </Section>
  );
}
