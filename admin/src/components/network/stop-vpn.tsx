"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { Button, Sentence, Sheet } from "@/design";
import { browserApi } from "@/lib/api";
import { read, useLook } from "@/lib/look";
import { when } from "@/lib/words";

import { sayProblem, useReason } from "../cases";
import { pageOf } from "../people/find";
import { type Account, NEVER, type useAccounts, whose } from "./data";

type Stop = { reason: string; stopped_at: string; stopped_by?: string; ended_at?: string; ended_by?: string };
type Stands = { stopped: boolean; earlier?: Stop[] } & Partial<Stop>;

const pathOf = (customer: string) => `/api/v1/admin/vpn/customers/${encodeURIComponent(customer)}/stop`;

/** A phone without an account goes by a number that is made from its own: a UUID of version 5. */
const isPhone = (id: string) => id[14] === "5";

/** Whom a stop hits. */
export type VpnOf = {
  /** All that the VPN can know one person by: the account and each of its workspaces, or the number of a phone. */
  ids: string[];
  account?: Account;
  /** There can be an account that this page does not see, and with it more numbers. */
  unsure: boolean;
  /** Members of a workspace that a report names: it can have been one of them. */
  others?: { id: string; name: string }[];
};
export function vpnOf({ data }: Pick<ReturnType<typeof useAccounts>, "data">, ...ids: (string | undefined)[]): VpnOf {
  const known = ids.filter((id): id is string => !!id);
  const account = known.map((id) => whose(data?.accounts, id)).find((a) => a);
  return {
    ids: [...new Set([...(account ? [account.user, ...(account.workspaces ?? [])] : []), ...known])],
    account,
    unsure: !account && (!data || data.more) && !known.every(isPhone),
  };
}

/** How the VPN of a customer stands. While it is not known who that is it does not ask. */
export function useVpnStop(of: VpnOf | null) {
  const ids = of?.ids;
  const look = useLook(async () => (ids ? { all: await Promise.all(ids.map((id) => read<Stands>(pathOf(id)))) } : null), NEVER);
  const { again } = look, key = ids?.join(" ");
  React.useEffect(() => {
    if (key) void again();
  }, [key, again]);
  const all = look.data?.all;
  const stop = all?.find((s) => s.stopped);
  const earlier = (all ?? []).flatMap((s) => s.earlier ?? []).sort((a, b) => b.stopped_at.localeCompare(a.stopped_at));
  return { of, known: !!all, stop, earlier, whole: !!all?.every((s) => s.stopped), error: look.error, again };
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

const by = (id: string | undefined, accounts?: Account[]) => (id ? `, by ${whose(accounts, id)?.mail ?? `a person, ${id.slice(0, 8)}`}` : "");
export const stoppedWhen = ({ stopped_at, stopped_by }: Partial<Stop>, accounts?: Account[]) => `${when(stopped_at!)}${by(stopped_by, accounts)}`;

/** The stops that have ended, each once: a person has them under every number of theirs. */
export const earlierStops = ({ earlier }: VpnStop, accounts?: Account[]): string[] => [
  ...new Set(earlier.map((s) => `${stoppedWhen(s, accounts)}, until ${when(s.ended_at!)}${by(s.ended_by, accounts)}: “${s.reason}”`)),
];

const numbers = ({ ids }: VpnOf) => (ids.length > 1 ? "these numbers" : "this number");
const short = ({ ids }: VpnOf) => ids.map((id) => id.slice(0, 8)).join(" and ");
export const saysStopped = (of: VpnOf) => `The VPN of ${of.unsure ? numbers(of) : "the customer"} is stopped. They read why.`;
const saysGoesOn = (of: VpnOf) => (of.unsure ? `The VPN of ${numbers(of)} goes on. Other numbers of theirs can still be stopped.` : "The VPN of the customer goes on. They can connect again.");

/** What a stop does and whom it hits, for whoever is about to do it. */
export function WhatItStops({ of, children }: { of: VpnOf; children?: React.ReactNode }) {
  const { account, unsure, others = [] } = of;
  const works = account?.workspaces ?? [];
  return (
    <>
      <p data-testid="whom">
        {account ? (
          <>
            It stops all that this person has: their account
            {works.map((w, i) => (
              <React.Fragment key={w}>
                {i === 0 ? (works.length > 1 ? ` and their ${works.length} workspaces ` : " and their workspace ") : i === works.length - 1 ? " and " : ", "}
                <Link href={pageOf({ user: account.user, workspace: w }) as Route}>{w.slice(0, 8)}</Link>
              </React.Fragment>
            ))}
            .{works.length ? " Whoever else works there loses the VPN there too. It may have been one of them and not this person: whoever that is goes on with an account of their own." : ""}
          </>
        ) : unsure ? (
          <b>It stops only {numbers(of)}, {short(of)}. Their account is not on this page, so they may have others that go on.</b>
        ) : (
          "It stops this number only: no account is known for it."
        )}
        {others.length ? (
          <>
            {" "}
            Something there was ordered by{" "}
            {others.map(({ id, name }, i) => (
              <React.Fragment key={id}>
                {i ? " and " : ""}
                <Link href={pageOf({ user: id }) as Route}>{name}</Link>
              </React.Fragment>
            ))}
            : on the page of a person you can stop the VPN of that person alone.
          </>
        ) : null}
      </p>
      <p className="soft">
        Their open connections end within two minutes and no new one starts, also not with a key that they make for a workspace of somebody else. The VPN over their own computer at home goes on. With a new account, on
        another phone, or in the app without their account they are somebody new. {children}
      </p>
    </>
  );
}
export const THEY_READ = { label: "What the customer reads", hint: "Only they read it: on the website, in the file with their data, and in the app when they have no account. Never write here who told us." };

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
        {ask ? <Ask key={ask} stop={ask === "stop"} of={of.of!} onDone={done} onNot={() => void of.again()} onClose={() => setAsk(null)} /> : null}
      </Sheet>
    </>
  );
}

function Ask({ stop, of, onDone, onNot, onClose }: { stop: boolean; of: VpnOf; onDone: (says: string) => void; onNot: () => void; onClose: () => void }) {
  const reason = useReason();
  const [busy, setBusy] = React.useState(false);
  const go = async () => {
    setBusy(true);
    try {
      await stopEach(of.ids, (id) => browserApi().put(pathOf(id), stop ? { stopped: true, reason: reason.text } : { stopped: false }));
      onDone(stop ? saysStopped(of) : saysGoesOn(of));
    } catch (e) {
      sayProblem(e);
      onNot();
    } finally {
      setBusy(false);
    }
  };
  return (
    <>
      {stop ? (
        <WhatItStops of={of} />
      ) : (
        <>
          {of.unsure ? (
            <p data-testid="whom">
              <b>
                It lets only {numbers(of)}, {short(of)}, go on. Their account is not on this page, so others of theirs can still be stopped. As long as their account is, no key that they made works.
              </b>
            </p>
          ) : null}
          <p className="soft">They can connect again, as before. Who stopped it, when and why stays here.</p>
        </>
      )}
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
