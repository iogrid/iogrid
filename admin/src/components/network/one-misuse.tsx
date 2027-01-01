"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { Button, Facts, Head, Row, Rows, Section, Sentence, Sheet, Trouble } from "@/design";
import { browserApi } from "@/lib/api";
import { read, useLook } from "@/lib/look";
import { count, when } from "@/lib/words";

import { writeTo } from "../asked/people";
import { Done, sayProblem, useReason, useSend } from "../cases";
import { dayName } from "../people/requests";
import { kindName, NEVER, pageOfComputer, pageOfCustomer, useAccounts, useComputers, whose } from "./data";
import { canSay, type Exit, type ExitComputer, type Misuse, pathOfMisuse, standingOf, stepOf, usedWords, type User, usersOf } from "./misuse";
import { Again, namesOf } from "./network";
import { saysStopped, stopEach, THEY_READ, type VpnOf, vpnOf, WhatItStops } from "./stop-vpn";

type Question = { computer: string; name: string } | { customer: User; name: string } | { vpn: VpnOf; name: string } | "end" | "forget";

const nameOfUser = (u: User) => (!u.customer ? "Forgotten" : (u.account?.mail ?? `Customer ${u.customer.slice(0, 8)}`));

/** One report: what they say, which computer that was, who used it then, and what we have decided. */
export function OneMisuse({ id }: { id: string }) {
  const path = pathOfMisuse(id);
  const report = useLook(() => read<Misuse>(path), NEVER);
  const [ask, setAsk] = React.useState<Question | null>(null);
  const [said, setSaid] = React.useState("");
  const r = report.data;
  const open = !!r && !r.ended_at;
  const common = {
    path,
    onClose: () => setAsk(null),
    onDone: (says: string) => {
      setAsk(null);
      setSaid(says);
      void report.again();
    },
  };
  return (
    <>
      <Head
        title={r ? `Report of ${dayName(r.arrived_on)}` : "A report of misuse"}
        lead={r ? standingOf(r) : report.error ? id : "It is being looked at."}
        back={{ href: "/network/misuse", word: "Reports of misuse" }}
      >
        {r ? (
          <div className="row">
            {r.mail ? (
              <a className="btn line" href={writeTo(r.mail)}>
                Write to them
              </a>
            ) : null}
            {open ? <Button onClick={() => setAsk("end")}>It has ended</Button> : null}
          </div>
        ) : null}
      </Head>
      <div className="sec end">
        {report.error ? <Trouble>The report could not be loaded: {report.error}</Trouble> : null}
        <div aria-live="polite">{said ? <Done key={said}>{said}</Done> : null}</div>
        {r ? (
          <>
            <Told r={r} onForget={() => setAsk("forget")} />
            {r.address || r.order ? <Which r={r} path={path} open={open} said={said} onAsk={setAsk} /> : null}
            <Section title="What was done">
              <ol className="list" aria-label="What was done">
                {r.steps?.map((s, i) => (
                  <li key={i} data-testid="step">
                    <div className="w">
                      <b>{stepOf(s)}</b>
                      {s.note ? <span>“{s.note}”</span> : null}
                      <span>
                        {when(s.at)}, {s.who ?? "somebody who is not with us any more"}
                        {s.machine ? <>, <Link href={pageOfComputer(s.machine) as Route}>computer {s.machine.slice(0, 8)}</Link></> : null}
                        {s.customer ? <>, <Link href={pageOfCustomer(s.customer) as Route}>customer {s.customer.slice(0, 8)}</Link></> : null}
                      </span>
                    </div>
                  </li>
                ))}
              </ol>
            </Section>
          </>
        ) : null}
      </div>
      <Sheet open={ask !== null} title={titleOf(ask)} onClose={common.onClose}>
        {ask === null ? null : ask === "end" ? <End {...common} /> : ask === "forget" ? <Forget {...common} /> : "computer" in ask ? <StopTheComputer {...ask} {...common} /> : "vpn" in ask ? <StopTheVpn of={ask.vpn} name={ask.name} {...common} /> : <StopTheCustomer of={ask.customer} name={ask.name} {...common} />}
      </Sheet>
    </>
  );
}

const titleOf = (q: Question | null) =>
  q === null ? "" : q === "end" ? "How did it end?" : q === "forget" ? "Forget who told us?" : "computer" in q ? "Stop this computer?" : "vpn" in q ? "Stop the VPN of this customer?" : "Stop the balance?";

function Told({ r, onForget }: { r: Misuse; onForget: () => void }) {
  const last = r.steps?.findLast((s) => s.what === "forgotten");
  return (
    <Section title="What they say">
      {r.says ? <p style={{ whiteSpace: "pre-wrap", overflowWrap: "anywhere", maxWidth: 760, margin: "12px 0 20px" }}>{r.says}</p> : <p className="soft none">{last ? "Forgotten, because they wanted that." : "Forgotten: the decision was more than 90 days ago."}</p>}
      <Facts
        facts={[
          r.mail ? { name: "Who told us", value: r.mail } : r.says ? { name: "Who told us", value: "nobody knows" } : null,
          { name: "It happened about", value: when(r.happened_at) },
          r.address ? { name: "The exit that they saw", value: `${r.address}${r.port ? `, port ${r.port}` : ""}` } : null,
          r.order ? { name: "The order", value: r.order } : null,
        ]}
      />
      {r.mail || r.says ? (
        <p style={{ marginTop: 12 }}>
          <Button look="word" onClick={onForget}>
            Forget who told us
          </Button>
        </p>
      ) : null}
    </Section>
  );
}

interface WhichProps {
  r: Misuse;
  path: string;
  open: boolean;
  /** Changes when something was done: whether a computer is stopped is looked at anew. */
  said: string;
  onAsk: (q: Question) => void;
}

/** Which computer it was, who used it then, and what that says. */
function Which({ r, path, open, said, onAsk }: WhichProps) {
  const exit = useLook(() => read<Exit>(`${path}/exit`), NEVER);
  const accounts = useAccounts();
  const { all, looks } = useComputers();
  const looksNow = React.useRef(looks);
  looksNow.current = looks;
  React.useEffect(() => {
    if (said) void Promise.all(looksNow.current.map((l) => l.again()));
  }, [said]);

  const names = namesOf(all), known = accounts.data?.accounts;
  const name = (id: string) => names.get(id) ?? `Computer ${id.slice(0, 8)}`;
  const vpnOfUser = (u: User): VpnOf => ({ ...vpnOf(accounts, u.customer, ...u.workspaces), others: u.others.map((id) => ({ id, name: whose(known, id)?.mail ?? `a person, ${id.slice(0, 8)}` })) });
  // Before the accounts are there the same person could stand here twice, by the account and by the workspace.
  const ready = exit.data && (accounts.data || accounts.error);
  const e = ready ? exit.data! : null;
  const everybody = e ? usersOf({ connections: e.computers.flatMap((c) => c.connections), orders: e.computers.flatMap((c) => c.orders) }, known) : [];
  const ordered = e?.order && usersOf({ connections: [], orders: [e.order] }, known)[0];
  const again = <Again onClick={() => void exit.again()} />;
  const state = (
    <>
      {exit.error ? <Trouble>It could not be looked up: {exit.error}</Trouble> : null}
      {accounts.error ? <Trouble>The accounts could not be loaded, so customers have only a number here: {accounts.error}</Trouble> : null}
      {!e && !exit.error ? <p className="soft none">It is being looked at.</p> : null}
    </>
  );
  return (
    <>
      {r.order ? (
        <Section title="The order that they name" className="after" more={again}>
          {state}
          {ordered && e?.order ? (
            <Rows>
              <Customer of={ordered} vpn={vpnOfUser(ordered)} name={`${kindName(e.order.kind)}, by ${nameOfUser(ordered)}`} open={open} onAsk={onAsk} />
              {e.order.machine ? <Machine id={e.order.machine} name={name(e.order.machine)} stopped={stoppedAt(all, e.order.machine)} open={open} onAsk={onAsk} more="It had this order." /> : null}
            </Rows>
          ) : e ? <p className="soft none">There is no order with this number.</p> : null}
        </Section>
      ) : null}
      {r.address ? (
        <Section title="Which computer it was, and who used it" className={r.order ? undefined : "after"} more={r.order ? undefined : again}>
          {r.order ? null : state}
          {e ? <p className="soft">From {when(e.from)} to {when(e.to)}, an hour before and after.</p> : null}
          {e?.computers.map((c) => (
            <div key={c.provider_id} data-testid="exit" style={{ marginTop: 20 }}>
              <Rows>
                <Machine id={c.provider_id} name={name(c.provider_id)} stopped={stoppedAt(all, c.provider_id)} open={open} onAsk={onAsk} more={had(c)} />
                {usersOf(c, known).map((u) => (
                  <Customer key={u.key} of={u} vpn={vpnOfUser(u)} name={nameOfUser(u)} open={open} onAsk={onAsk} />
                ))}
              </Rows>
              {c.more ? <p className="soft">There were more than stand here. The page of the computer has them.</p> : null}
            </div>
          ))}
          {e?.more ? <p className="soft">There were more computers with this address than stand here.</p> : null}
        </Section>
      ) : null}
      {e && r.address ? (
        <Section title="What we can say">
          <ul style={{ margin: "12px 0 0", paddingLeft: 18, listStyle: "disc", maxWidth: 760 }}>
            {canSay(e, everybody).map((s) => (
              <li key={s}>{s}</li>
            ))}
            <li>An order of a court or of the police goes to a lawyer before anything is answered.</li>
          </ul>
        </Section>
      ) : null}
    </>
  );
}

const stoppedAt = (all: ReturnType<typeof useComputers>["all"], id: string) => all?.find((c) => c.id === id)?.program?.stopped_at;

const had = (c: ExitComputer) =>
  `Had this address ${c.since ? `since ${when(c.since)}` : "already when we began to write addresses down"}${c.until ? `, until ${when(c.until)}` : ""}.${c.removed ? " It was taken out of ioGrid." : ""}`;

interface MachineProps {
  id: string;
  name: string;
  more: string;
  stopped?: string;
  open: boolean;
  onAsk: (q: Question) => void;
}

const Machine = ({ id, name, more, stopped, open, onAsk }: MachineProps) => (
  <Row title={<Link href={pageOfComputer(id) as Route}>{name}</Link>} more={`${more}${stopped ? " It is stopped: it gets nothing new." : ""}`}>
    {open && !stopped ? (
      <Button small look="line" about={name} onClick={() => onAsk({ computer: id, name })}>
        Stop the computer
      </Button>
    ) : null}
  </Row>
);

const Customer = ({ of, vpn, name, open, onAsk }: { of: User; vpn: VpnOf; name: string; open: boolean; onAsk: (q: Question) => void }) => (
  <Row title={of.customer ? <Link href={pageOfCustomer(of.customer) as Route}>{name}</Link> : name} more={`${of.used.map(usedWords).join("; ")}.${of.customer && !of.workspaces.length ? " No account is known here for this number, so there is no balance to stop." : ""}`}>
    {open && of.customer ? (
      <Button small look="line" about={name} onClick={() => onAsk({ vpn, name })}>
        Stop the VPN
      </Button>
    ) : null}
    {open && of.workspaces.length ? (
      <Button small look="line" about={name} onClick={() => onAsk({ customer: of, name })}>
        Stop the balance
      </Button>
    ) : null}
  </Row>
);

interface Asks {
  path: string;
  onDone: (says: string) => void;
  onClose: () => void;
}

const NotNow = ({ onClose }: { onClose: () => void }) => (
  <Button look="line" onClick={onClose}>
    Not now
  </Button>
);

/** A sentence and a button. `call` gets the sentence. */
function Why({ label, hint, word, busy, before, children, call, onClose }: { label: string; hint?: string; word: string; busy: boolean; before?: React.ReactNode; children?: React.ReactNode; call: (reason: string) => void; onClose: () => void }) {
  const reason = useReason();
  return (
    <>
      {before}
      <form
        className="form"
        noValidate
        onSubmit={(e) => {
          e.preventDefault();
          if (!busy && reason.there()) call(reason.text);
        }}
      >
        {children}
        <Sentence {...reason.field} label={label} hint={hint} />
        <div className="row">
          <Button type="submit" busy={busy}>
            {word}
          </Button>
          <NotNow onClose={onClose} />
        </div>
      </form>
    </>
  );
}

function StopTheComputer({ computer, name, path, onDone, onClose }: Asks & { computer: string; name: string }) {
  const { busy, send } = useSend();
  const go = async (reason: string) => {
    if (await send(() => browserApi().post(`${path}/computers/${encodeURIComponent(computer)}/stop`, { reason }), "It is not certain that it is stopped. Try it again: ")) onDone(`${name} is stopped and gets nothing new. Its owner reads why.`);
  };
  return (
    <Why
      label="What its owner reads"
      hint="Never write here who told us."
      word="Stop it"
      busy={busy}
      call={(reason) => void go(reason)}
      onClose={onClose}
      before={
        <>
          <p>
            <b>{name}</b>
          </p>
          <p className="soft">It gets no new work and no new VPN connection. What runs there goes to its end. On its own page you can let it work again.</p>
        </>
      }
    />
  );
}

function StopTheCustomer({ of, name, path, onDone, onClose }: Asks & { of: User; name: string }) {
  const [busy, setBusy] = React.useState(false);
  const n = of.workspaces.length;
  const go = async (reason: string) => {
    setBusy(true);
    let done = 0;
    try {
      for (const workspace of of.workspaces) {
        await browserApi().post(`${path}/customers/${encodeURIComponent(workspace)}/stop`, { reason });
        done++;
      }
      onDone(`${n > 1 ? "The balances of the customer are" : "The balance of the customer is"} stopped. Nothing new starts from ${n > 1 ? "them" : "it"}.`);
    } catch (e) {
      sayProblem(e, `${done ? `Only ${done} of ${n} balances are stopped for certain` : "It is not certain that it is stopped"}. Try it again: `);
    } finally {
      setBusy(false);
    }
  };
  return (
    <Why
      label="Why"
      hint="The customer can read it in the file with their data. Never write here who told us."
      word="Stop it"
      busy={busy}
      call={(reason) => void go(reason)}
      onClose={onClose}
      before={
        <>
          <p>
            <b>{name}</b>
          </p>
          <p className="soft">
            {n > 1 ? `It stops the balances of their ${count(n, "workspace")}: nothing` : "It stops their balance: nothing"} new starts from {n > 1 ? "them" : "it"}. A build that runs goes on. The VPN needs no
            balance: stop it by itself. On the page of the customer you can let the balance go on.
          </p>
        </>
      }
    />
  );
}

function StopTheVpn({ of, name, path, onDone, onClose }: Asks & { of: VpnOf; name: string }) {
  const { busy, send } = useSend();
  const go = async (reason: string) => {
    if (await send(() => stopEach(of.ids, (id) => browserApi().post(`${path}/vpn/${encodeURIComponent(id)}/stop`, { reason })))) onDone(saysStopped(of));
  };
  return (
    <Why
      {...THEY_READ}
      word="Stop it"
      busy={busy}
      call={(reason) => void go(reason)}
      onClose={onClose}
      before={
        <>
          <p>
            <b>{name}</b>
          </p>
          <WhatItStops of={of}>On the page of the customer you can let the VPN go on.</WhatItStops>
        </>
      }
    />
  );
}

const ENDS = { answered: "They have their answer", nothing: "Nothing more has to be done" };

function End({ path, onDone, onClose }: Asks) {
  const { busy, send } = useSend();
  const [how, setHow] = React.useState<keyof typeof ENDS>("answered");
  const name = React.useId();
  const go = async (reason: string) => {
    if (await send(() => browserApi().post(`${path}/end`, { how, reason }), "It is still open: ")) onDone("The report has ended. Who told us is forgotten in 90 days.");
  };
  return (
    <Why label="In a few words" hint={how === "answered" ? "For example: told them that the computer is stopped." : "For example: the address was never one of ours."} word="End it" busy={busy} call={(reason) => void go(reason)} onClose={onClose}>
      <fieldset style={{ border: 0, margin: 0, padding: 0 }}>
        <legend className="vh">How it ended</legend>
        {(Object.keys(ENDS) as (keyof typeof ENDS)[]).map((way) => (
          <label key={way} style={{ display: "flex", gap: 10, alignItems: "center", minHeight: 44 }}>
            <input type="radio" name={name} value={way} checked={how === way} onChange={() => setHow(way)} />
            {ENDS[way]}
          </label>
        ))}
      </fieldset>
    </Why>
  );
}

function Forget({ path, onDone, onClose }: Asks) {
  const { busy, send } = useSend();
  const go = async () => {
    if (await send(() => browserApi().post(`${path}/forget`, {}), "Nothing is forgotten: ")) onDone("Who told us is forgotten.");
  };
  return (
    <>
      <p className="soft">Their address, their words and our notes go out of this report at once, and nobody can bring them back. Do it when they ask for it. When it happened, the exit and what we did stay. By itself it goes 90 days after the end.</p>
      <div className="row" style={{ marginTop: 16 }}>
        <Button busy={busy} onClick={() => void go()}>
          Forget them
        </Button>
        <NotNow onClose={onClose} />
      </div>
    </>
  );
}
