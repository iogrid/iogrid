"use client";

import * as React from "react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { ApiError, browserApi } from "@/lib/api";

const PATH = "/api/v1/admin/programs";
/** A machine tells us within a minute, so the page need not ask more often. */
const AGAIN_MS = 15_000;

/** A machine, what its program said last, and what we want there (docs/adr/0012). */
export type Machine = {
  provider_id: string;
  name: string;
  platform: string;
  version: string;
  state: string;
  since?: string;
  customers: number;
  why?: string;
  seen_at: string;
  /** Nothing heard for five minutes. */
  silent: boolean;
  always: boolean;
  pressed: boolean;
  wanted?: { version: string; way?: string; by?: string };
  refused: boolean;
};

/** Who has ordered which version, for whom and why. */
export type Order = {
  at: string;
  by: string;
  reason: string;
  version: string;
  way: Way;
  share: number;
  machines: string[] | null;
  every_system: boolean;
  due?: string;
  now?: boolean;
  what: string;
  /** Something was against it. */
  insist?: boolean;
};

export type View = { machines: Machine[]; orders?: Order[]; log?: Order[]; versions?: Record<string, number> };

/** So many machines are meant, or why the order is only taken from somebody who insists. */
type Outcome = { machines?: number; why?: string };
type Send = (body: object) => Promise<Outcome>;

const WAYS = {
  offer: "Tell the owner: he decides",
  self: "By itself, when nobody uses it",
  must: "It must have it, from a time on",
} as const;
type Way = keyof typeof WAYS;

const when = (iso?: string) => (iso ? new Date(iso).toLocaleString() : "");
const count = (n: number) => (n === 1 ? "1 machine" : `${n} machines`);

/** How far a machine is, in the words of `providers-svc versions`. */
export function howFar(m: Machine): string {
  const state =
    m.state === "old" ? "needs the command once" : m.state === "waiting" ? `waits for ${m.customers}` : m.state;
  return [
    m.state === "current" && m.wanted ? "has not heard it yet" : m.state === "current" ? "up to date" : state,
    m.pressed && "owner said yes",
    m.always && "always by itself",
    m.refused && "gets no orders",
    m.silent && `not there since ${when(m.seen_at)}`,
  ]
    .filter(Boolean)
    .join(", ");
}

function forWhom({ share, machines, every_system }: Order): string {
  const named = machines?.length ?? 0;
  const all = [share > 0 && `${share} % of ${every_system ? "all machines" : "the Macs"}`, named > 0 && `${count(named)} by name`];
  return all.filter(Boolean).join(" and ") || "nobody: stopped";
}

/** Every machine with its version, and which one it should have. */
export function Versions() {
  const [view, setView] = React.useState<View | null>(null);
  const [failed, setFailed] = React.useState("");
  const [named, setNamed] = React.useState<string[]>([]);
  const load = React.useCallback(async () => {
    try {
      setView(await browserApi().get<View>(PATH));
      setFailed("");
    } catch (e) {
      setFailed((e as Error).message);
    }
  }, []);
  React.useEffect(() => {
    void load();
    const again = setInterval(load, AGAIN_MS);
    return () => clearInterval(again);
  }, [load]);

  const order: Send = async (body) => {
    try {
      const outcome = await browserApi().post<{ machines: number }>(`${PATH}/orders`, body);
      await load();
      return outcome;
    } catch (e) {
      if (e instanceof ApiError && e.code === "insist") return { why: e.message };
      toast.error(`Nothing has changed: ${(e as Error).message}`);
      return {};
    }
  };

  const trouble = failed ? (
    <p role="alert" className="text-sm text-red-700 dark:text-red-300">
      Not loaded: {failed}. It tries again by itself.
    </p>
  ) : null;
  if (!view) return trouble ?? <p className="text-sm text-muted-foreground">Loading…</p>;
  const orders = view.orders ?? [];
  return (
    <div className="space-y-8 text-sm">
      {trouble}
      <section aria-labelledby="have" className="space-y-3">
        <h2 id="have" className="font-semibold">
          {Object.entries(view.versions ?? {})
            .sort(([a], [b]) => b.localeCompare(a, undefined, { numeric: true }))
            .map(([version, n]) => `${version || "No version"}: ${count(n)}`)
            .join(", ") || "No machine is paired yet"}
        </h2>
        <div className="overflow-x-auto rounded-md border">
          <table className="w-full">
            <thead className="bg-muted/50">
              <tr>
                {["Name it", "Machine", "Has", "Should have", "How far", "Since", "Why not"].map((title) => (
                  <th key={title} className="px-3 py-2 text-left font-medium">
                    {title}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {view.machines.map((m) => (
                <tr key={m.provider_id} className="border-t align-top" data-testid="machine">
                  <td className="px-3 py-2">
                    <input
                      type="checkbox"
                      aria-label={`Name ${m.name} in the order`}
                      checked={named.includes(m.provider_id)}
                      onChange={(e) =>
                        setNamed((all) =>
                          e.target.checked ? [...all, m.provider_id] : all.filter((id) => id !== m.provider_id),
                        )
                      }
                    />
                  </td>
                  <td className="px-3 py-2">
                    {m.name || "No name"} <span className="text-muted-foreground">{m.platform}</span>
                    <div className="font-mono text-xs text-muted-foreground">{m.provider_id}</div>
                  </td>
                  <td className="px-3 py-2">{m.version || "not known"}</td>
                  <td className="px-3 py-2">
                    {m.wanted ? `${m.wanted.version}${m.wanted.by ? `, at the latest ${when(m.wanted.by)}` : ""}` : "the same"}
                  </td>
                  <td className="px-3 py-2">{howFar(m)}</td>
                  <td className="px-3 py-2">{when(m.since)}</td>
                  <td className="px-3 py-2">{m.why}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>

      <NewOrder named={named} order={order} />

      <section aria-labelledby="orders" className="space-y-3">
        <h2 id="orders" className="font-semibold">
          {orders.length ? "What is ordered now" : "Nothing is ordered now"}
        </h2>
        <ul className="divide-y rounded-md border empty:hidden">
          {orders.map((o) => (
            <li key={`${o.version} ${o.way}`} className="space-y-2 px-3 py-2" data-testid="order">
              <Said order={o} />
              <Stop order={o} send={order} />
            </li>
          ))}
        </ul>
      </section>

      <details>
        <summary className="cursor-pointer font-semibold">All orders so far</summary>
        <ul className="mt-3 divide-y rounded-md border">
          {(view.log ?? []).map((o) => (
            <li key={`${o.at} ${o.version} ${o.way}`} className="px-3 py-2">
              <Said order={o} />
            </li>
          ))}
        </ul>
      </details>
    </div>
  );
}

function Said({ order: o }: { order: Order }) {
  return (
    <>
      <p>
        <span className="font-medium">{o.version}</span> for {forWhom(o)}. {WAYS[o.way]}
        {o.due ? `: ${when(o.due)}${o.now ? ", and then what runs there ends" : ""}` : ""}
        {o.insist ? " (insisted)" : ""}
      </p>
      <p className="text-muted-foreground">
        {o.what ? `${o.what} ` : ""}
        {when(o.at)}, {o.by}: {o.reason}
      </p>
    </>
  );
}

function Stop({ order, send }: { order: Order; send: Send }) {
  const [reason, setReason] = React.useState("");
  return (
    <form
      className="flex flex-wrap gap-2"
      onSubmit={async (e) => {
        e.preventDefault();
        const { machines } = await send({ version: order.version, way: order.way, share: 0, reason });
        if (machines !== undefined) toast.success(`${order.version} is not given out any more in this way.`);
      }}
    >
      <Input
        required
        value={reason}
        onChange={(e) => setReason(e.target.value)}
        placeholder="Why it stops"
        aria-label={`Why ${order.version} stops`}
        className="max-w-sm"
      />
      <Button size="sm" variant="outline" type="submit">
        Stop it
      </Button>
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
  const field = (name: keyof typeof form, label: string, more: React.InputHTMLAttributes<HTMLInputElement> = {}) => (
    <label className="block space-y-1">
      <span className="font-medium">{label}</span>
      <Input
        required
        value={form[name]}
        onChange={(e) => setForm((f) => ({ ...f, [name]: e.target.value }))}
        {...more}
      />
    </label>
  );
  const nobody = Number(form.share) === 0 && named.length === 0;
  const give = async (insist: boolean) => {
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
    if (machines !== undefined)
      toast.success(`${form.version} is meant for ${count(machines)} that ${machines === 1 ? "has" : "have"} an older one.`);
  };

  return (
    <section aria-labelledby="new" className="max-w-xl space-y-3">
      <h2 id="new" className="font-semibold">
        Give out a version
      </h2>
      <form
        className="space-y-3"
        onSubmit={(e) => {
          e.preventDefault();
          void give(false);
        }}
      >
        {field("version", "Version", { placeholder: "0.1.8", pattern: "\\d+\\.\\d+\\.\\d+" })}
        {field("what", "What is new, for the owner", { maxLength: 280 })}
        <label className="block space-y-1">
          <span className="font-medium">How</span>
          <select
            className="block h-9 w-full rounded-md border border-border bg-background px-3"
            value={form.way}
            onChange={(e) => setForm((f) => ({ ...f, way: e.target.value as Way }))}
          >
            {Object.entries(WAYS).map(([way, words]) => (
              <option key={way} value={way}>
                {words}
              </option>
            ))}
          </select>
        </label>
        {must ? (
          <>
            {field("due", "From then on it gets no orders without it", { type: "datetime-local" })}
            <label className="flex items-center gap-2">
              <input type="checkbox" checked={now} onChange={(e) => setNow(e.target.checked)} />
              For a real danger: at that time what runs there ends too
            </label>
          </>
        ) : null}
        {field("share", "Of 100 Macs so many, always the same ones", { type: "number", min: 0, max: 100 })}
        <p className="text-muted-foreground">
          {named.length ? `And ${count(named.length)} that you have named above.` : "Name single machines in the list above."}
        </p>
        {field("reason", "Why, for the log", { maxLength: 500 })}
        <Button type="submit" disabled={busy || nobody}>
          {busy ? "One moment…" : "Give the order"}
        </Button>
        {doubted ? (
          <div role="alert" className="space-y-2 rounded-md border border-border p-3">
            <p>Not ordered yet: {doubt.why}.</p>
            <Button type="button" variant="outline" disabled={busy} onClick={() => void give(true)}>
              Do it all the same
            </Button>
          </div>
        ) : null}
      </form>
    </section>
  );
}
