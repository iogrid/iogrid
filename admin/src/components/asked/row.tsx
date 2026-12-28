"use client";

import * as React from "react";

import { Button, Sheet } from "@/design";
import { ago } from "@/lib/words";

import { useSend } from "../cases";
import { type About, type Place, PlaceRow, type Standing } from "../standing";
import { asking, forget, invite, people, type Person, type Wishes, writeTo } from "./people";

interface Props {
  place: Place<Person>;
  now: number;
  list: Standing<Wishes, Person>;
  /** Also with "Delete", for a person who wants that. */
  whole?: boolean;
}

interface MayProps {
  mail: string;
  /** Whether a mail tells them. Not known when somebody else has pressed it. */
  mailed?: boolean;
}

/** What is so after an invitation. Where no mail tells them, somebody writes. */
export const MayComeIn = ({ mail, mailed }: MayProps) =>
  mailed ? (
    <>Can sign in now. A mail tells them.</>
  ) : (
    <>
      Can sign in now. {mailed === false ? "No mail has left. " : null}
      <a href={writeTo(mail)}>Write to them</a>
    </>
  );

/** The same as a row, with the form of the one that it takes the place of. */
export const Invited = ({ mail, mailed }: MayProps) => (
  <div className="w">
    <b>{mail}</b>{" "}
    <span>
      <MayComeIn mail={mail} mailed={mailed} />
    </span>
  </div>
);

/** Everybody who has left an address. */
export const EVERYBODY: About<Wishes, Person> = {
  rows: ({ wishes }) => people(wishes),
  key: ({ mail }) => mail,
  gone: ({ mail }) => `${mail} does not stand in the list any more.`,
};

/** Who asks to come in and has no answer. */
export const ASKING: About<Wishes, Person> = {
  rows: ({ wishes }) => asking(people(wishes)),
  key: ({ mail }) => mail,
  gone: (p, data) => (people(data.wishes).some(({ mail, invited }) => mail === p.mail && invited) ? <Invited mail={p.mail} /> : EVERYBODY.gone(p, data)),
};

/** Somebody who has left an address. Anybody can type any address at the website, so a row proves nothing. */
export function PersonRow({ place, now, list: { look, say }, whole }: Props) {
  const p = place.row;
  const { busy, send } = useSend();
  const [asks, setAsks] = React.useState(false);
  const act = async <T,>(call: () => Promise<T>, says: (answer: T) => React.ReactNode) => {
    await send(async () => say(p.mail, says(await call())));
    await look.again();
  };
  return (
    <PlaceRow place={place} className="stk1">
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
          <Button small about={p.mail} busy={busy} onClick={() => void act(() => invite(p.mail), (mailed) => <Invited mail={p.mail} mailed={mailed} />)}>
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
        <Sheet open={asks} title="Delete what was asked for?" onClose={() => setAsks(false)}>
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
                void act(() => forget(p.mail), () => `What ${p.mail} has asked for is deleted.`);
              }}
            >
              Delete it
            </Button>
          </div>
        </Sheet>
      ) : null}
    </PlaceRow>
  );
}
