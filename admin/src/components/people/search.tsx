"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { Button, ButtonLink, Section, Trouble } from "@/design";
import { ApiError } from "@/lib/api";
import { formatGrid } from "@/lib/grid";
import { isBuild, isUuid } from "@/lib/ids";
import type { Look } from "@/lib/look";
import { count, numberWord, when } from "@/lib/words";

import { invite, writeTo } from "../asked/people";
import { MayComeIn } from "../asked/row";
import { Done, useSend } from "../cases";
import { idOf, type Mac, type MacList, nameOf } from "../macs/macs";
import { macLine } from "../macs/list";
import type { Balances } from "../money/balances";
import { amountOf, type ReceiptPage } from "../money/receipts";
import { RefundSheet } from "../money/refund";
import type { Waiting } from "../money/waiting-money";
import { findPerson, type Found, pageOf, pageOfMac, remember } from "./find";

/** The field at the top of a page. */
export function Find({ start = "", onFind }: { start?: string; onFind: (text: string) => void }) {
  const [text, setText] = React.useState(start);
  const id = React.useId();
  return (
    <form
      role="search"
      className="find"
      onSubmit={(e) => {
        e.preventDefault();
        onFind(text.trim());
      }}
    >
      <label htmlFor={id}>A person, a Mac or a payment</label>
      <div className="row">
        <input
          id={id}
          className="inp"
          type="search"
          autoComplete="off"
          autoCapitalize="none"
          spellCheck={false}
          maxLength={320}
          placeholder="Address, name, number"
          value={text}
          onChange={(e) => {
            setText(e.target.value);
            // The cross of the field takes the answer away too.
            if (e.target.value === "") onFind("");
          }}
        />
        <Button type="submit">Find</Button>
      </div>
    </form>
  );
}

export interface FoundProps {
  /** What was typed. */
  text: string;
  macs: Look<MacList>;
  balances: Look<Balances>;
  receipts: Look<ReceiptPage>;
  money: Look<Waiting>;
}

/** What there is for it: a person by the whole address, everything else by a part of a name or a number. */
export function Results({ text, ...lists }: FoundProps) {
  return text.includes("@") ? <Person key={text} mail={text} /> : <Things text={text.toLowerCase()} {...lists} />;
}

function Person({ mail }: { mail: string }) {
  const [found, setFound] = React.useState<Found | null>(null);
  const [problem, setProblem] = React.useState<{ says: string; again: boolean } | null>(null);
  const [round, again] = React.useReducer((n: number) => n + 1, 0);
  const [invited, setInvited] = React.useState<{ mailed: boolean } | null>(null);
  const { busy, send } = useSend();

  React.useEffect(() => {
    let gone = false;
    setProblem(null);
    findPerson(mail).then(
      (person) => {
        if (gone) return;
        remember(mail, person);
        setFound(person);
      },
      (e: Error) => {
        if (gone) return;
        const wrong = e instanceof ApiError && e.status === 400;
        setProblem(wrong ? { says: "This is not one whole address.", again: false } : { says: `Nobody could be looked for: ${e.message}`, again: true });
      },
    );
    return () => {
      gone = true;
    };
  }, [mail, round]);

  if (problem) {
    return (
      <Trouble>
        {problem.says}{" "}
        {problem.again ? (
          <Button look="word" onClick={again}>
            Try again
          </Button>
        ) : null}
      </Trouble>
    );
  }
  if (!found) return <p className="soft">It is being looked for.</p>;

  const mayComeIn = found.invited || invited !== null;
  return (
    <Section title={found.user ? "One person" : mayComeIn ? "Not here yet" : "Nobody with this address"}>
      <div className="case card" role="status" style={{ marginTop: 16 }}>
        <h3>{mail}</h3>
        <p className="soft">
          {found.user
            ? `Here since ${when(found.since)}. ${mayComeIn ? "Is invited." : "Is not on the list of the invited, so may not sign in while ioGrid is closed."}`
            : found.invited
              ? `Invited ${when(found.since)}, and was not here yet.`
              : invited
                ? "Has no account yet."
                : "Nobody has an account with it, and it is not invited. Invite this person?"}
        </p>
        {invited ? (
          <Done>
            <MayComeIn mail={mail} {...invited} />
          </Done>
        ) : null}
        <div className="row">
          {found.user ? <ButtonLink href={pageOf(found)}>Open</ButtonLink> : null}
          {mayComeIn ? null : (
            <Button look={found.user ? "line" : undefined} busy={busy} onClick={() => void send(async () => setInvited({ mailed: await invite(mail) }))}>
              Invite
            </Button>
          )}
          {found.invited || found.user ? (
            <a className="btn line" href={writeTo(mail)}>
              Write to them
            </a>
          ) : null}
        </div>
      </div>
    </Section>
  );
}

const has = (text: string, ...fields: (string | undefined)[]) => fields.some((f) => f?.toLowerCase().includes(text));

interface Hit {
  key: string;
  title: React.ReactNode;
  more: React.ReactNode;
  /** Where it is. */
  to?: string;
  /** For whoever hears the button only. */
  about: string;
  build?: string;
}

/** Everything of the lists that has the text in its name or in a number. */
function hitsOf(text: string, { macs, balances, receipts, money }: Omit<FoundProps, "text">): Hit[] {
  const uuid = isUuid(text);
  const all: Mac[] = macs.data?.macs ?? [];
  const accounts = balances.data?.accounts.filter((a) => has(text, a.workspace_id)) ?? [];
  const holds = balances.data?.open_holds.filter((h) => has(text, h.build_id, h.phone_id)) ?? [];
  const hits: Hit[] = [
    ...all
      .filter((m) => has(text, m.displayName, idOf(m)))
      .map((m) => ({ key: idOf(m), title: nameOf(m), more: macLine(m), to: pageOfMac(idOf(m)), about: nameOf(m) })),
    ...accounts.map((a) => ({
      key: a.workspace_id,
      title: `A balance with ${formatGrid(a.available)}`,
      more: a.workspace_id,
      to: pageOf({ workspace: a.workspace_id }),
      about: `the balance ${a.workspace_id}`,
    })),
    ...holds.map((h) => ({
      key: h.build_id,
      title: `${h.phone_id ? "A phone" : "A build"} that holds ${formatGrid(h.reserved)}`,
      more: h.build_id,
      to: pageOf({ workspace: h.workspace_id }),
      about: h.build_id,
      build: h.build_id,
    })),
    ...(receipts.data?.receipts ?? [])
      .filter((r) => has(text, r.ping_id, r.payment_id, r.transaction, r.payer, r.reference, r.workspace_id, r.topup_id))
      .map((r) => ({ key: `ping ${r.id}`, title: `${amountOf(r)} through Ping, in no balance yet`, more: r.text, to: "/", about: `payment ${r.id}` })),
    ...(money.data?.money ?? [])
      .filter((m) => has(text, m.transaction, m.sender, m.note))
      .map((m) => ({ key: `money ${m.id}`, title: `${formatGrid(m.amount)} to our wallet, in no balance yet`, more: m.note, to: "/", about: `entry ${m.id}` })),
  ];
  const owners = new Set(all.map((m) => m.ownerUserId?.value).filter((id): id is string => has(text, id)));
  for (const user of owners) {
    const owned = all.filter((m) => m.ownerUserId?.value === user && !m.removedAt);
    hits.push({ key: user, title: "The owner of a Mac", more: `Has ${count(owned.length, "Mac")} here. ${user}`, to: pageOf({ user }), about: `the owner ${user}` });
  }
  // The lists have the newest only. A whole number is opened also when it stands in none.
  if (uuid && !hits.some((h) => h.key === text)) {
    hits.push({ key: text, title: "A balance, if this is the number of one", more: text, to: pageOf({ workspace: text }), about: "it as a balance" });
  }
  if (isBuild(text) && holds.length === 0) {
    hits.push({ key: text, title: "A build, if this is the number of one", more: text, about: text, build: text });
  }
  return hits;
}

function Things({ text, ...lists }: FoundProps) {
  const [build, setBuild] = React.useState<string | null>(null);
  const [said, setSaid] = React.useState<string | null>(null);
  const looks = Object.values(lists);
  const missing = looks.map((look) => look.error).find(Boolean);
  const loading = looks.some((look) => !look.data && !look.error);
  // One letter is in every number.
  if (text.length < 2) return <p className="soft">Type two letters or more.</p>;
  const hits = hitsOf(text, lists);
  const title = hits.length ? `${numberWord(hits.length)} found` : loading ? "It is being looked for" : "Nothing with this name or number";
  return (
    <Section title={title}>
      <p className="vh" role="status">
        {title}
      </p>
      {missing ? <Trouble>Not everything could be looked through: {missing}</Trouble> : null}
      {said ? <Done>{said}</Done> : null}
      <ul className="list">
        {hits.map((hit) => (
          <li key={hit.key} className="stk1" data-testid="hit">
            <div className="w">
              <b>{hit.to ? <Link href={hit.to as Route}>{hit.title}</Link> : hit.title}</b>
              <span>{hit.more}</span>
            </div>
            <div className="row">
              {hit.build ? (
                <Button small look="line" about={`of ${hit.about}`} onClick={() => setBuild(hit.build!)}>
                  Give the GRID back
                </Button>
              ) : null}
              {hit.to ? (
                <ButtonLink small href={hit.to} about={hit.about}>
                  {hit.to === "/" ? "See it on Today" : "Open"}
                </ButtonLink>
              ) : null}
            </div>
          </li>
        ))}
      </ul>
      {hits.length === 0 && !loading ? (
        <p className="soft none">
          A person is found by the whole address, a Mac by a part of its name or number. Payments stand here while they wait for one of us.
        </p>
      ) : null}
      <RefundSheet
        build={build}
        onClose={() => setBuild(null)}
        onDone={(says) => {
          setBuild(null);
          setSaid(says);
          void lists.balances.again();
        }}
      />
    </Section>
  );
}
