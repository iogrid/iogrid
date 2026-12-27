"use client";

import * as React from "react";

import { Button, Sheet } from "@/design";
import { ago } from "@/lib/words";

import { type DoneList, Done, useSend } from "../cases";
import { forget, invite, type Person, writeTo } from "./people";

interface Props {
  person: Person;
  now: number;
  done: DoneList;
  again: () => Promise<void>;
  /** Also with "Delete", for a person who wants that. */
  whole?: boolean;
}

/** What is so after an invitation: no mail has left, so somebody writes. */
export const Invited = ({ mail }: { mail: string }) => (
  <>
    <b>{mail} can sign in now with this address.</b> No mail has left. <a href={writeTo(mail)}>Write to them</a>
  </>
);

/** Somebody who has left an address. Anybody can type any address at the website, so a row proves nothing. */
export function PersonRow({ person: p, now, done, again, whole }: Props) {
  const { busy, send } = useSend();
  const [asks, setAsks] = React.useState(false);
  const act = async (call: () => Promise<unknown>, says: React.ReactNode) => {
    if (await send(call)) done.say(p.mail, says);
    await again();
  };
  return (
    <li className="stk1">
      <div className="w">
        <b>{whole ? <a href={writeTo(p.mail)}>{p.mail}</a> : p.mail}</b>
        <span>
          Wants {p.asks.join(", ")}. Asked {ago(p.since, now)}.
        </span>
        {p.account && !p.invited ? (
          <span style={{ color: "var(--ink)" }}>Has an account, but may not sign in now: was taken off the list, or was never on it.</span>
        ) : null}
      </div>
      <div className="row">
        {p.invited ? null : (
          <Button small about={p.mail} busy={busy} onClick={() => void act(() => invite(p.mail), <Invited mail={p.mail} />)}>
            Invite
          </Button>
        )}
        {whole ? (
          <Button look="word" about={p.mail} onClick={() => setAsks(true)}>
            Delete
          </Button>
        ) : null}
      </div>
      {whole ? (
        <Sheet open={asks} title="Delete what he has asked for?" onClose={() => setAsks(false)}>
          <p className="soft" style={{ overflowWrap: "anywhere" }}>
            All that was left with {p.mail}. An invitation stays.
          </p>
          <div className="row" style={{ marginTop: 16 }}>
            <Button onClick={() => setAsks(false)}>Keep it</Button>
            <Button
              look="line"
              busy={busy}
              onClick={() => {
                setAsks(false);
                void act(() => forget(p.mail), `What ${p.mail} has asked for is deleted.`);
              }}
            >
              Delete it
            </Button>
          </div>
        </Sheet>
      ) : null}
    </li>
  );
}

/** What was just done here, on top of the list. */
export const DoneRows = ({ done }: { done: DoneList }) => (
  <>
    {done.lines.map((line) => (
      <li key={`done ${line.key}`} className="stk1">
        <Done>{line.says}</Done>
      </li>
    ))}
  </>
);
