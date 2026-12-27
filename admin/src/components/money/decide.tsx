"use client";

/** The two things that a person can do with money that is in no balance: put it into one, or end it without. */

import * as React from "react";

import { Button, Input, Sentence } from "@/design";
import { browserApi } from "@/lib/api";

import { useSend } from "../cases";

/** The number of a balance, as its page shows it. Pasted ones often bring a space along. */
export const BALANCE = "\\s*[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}\\s*";
export const clean = (id: string) => id.trim().toLowerCase();

interface Common {
  /** The address of the entry in the ledger. */
  path: string;
  /** "10 USDC, entry 7 from Ping" */
  name: string;
  onDone: (says: string) => void;
  /** Somebody else was faster, or it did not work: the page looks again. */
  onNot: () => void;
}

function useDecision({ onDone, onNot }: Common) {
  const { busy, send } = useSend();
  const decide = (call: () => Promise<unknown>, says: string) =>
    void send(call).then((worked) => (worked ? onDone(says) : onNot()));
  return { busy, decide };
}

export function Book({ gets, balance: first = "", ...common }: Common & { /** "100 GRID" */ gets: string; balance?: string }) {
  const [balance, setBalance] = React.useState(first);
  const [reason, setReason] = React.useState("");
  const { busy, decide } = useDecision(common);
  return (
    <form
      className="form"
      aria-label={`Put ${gets} into a balance, for ${common.name}`}
      onSubmit={(e) => {
        e.preventDefault();
        const body = { workspace_id: clean(balance), reason };
        decide(() => browserApi().post(`${common.path}/book`, body), `${gets} put into the balance.`);
      }}
    >
      <Input label="The number of the balance" required pattern={BALANCE} autoComplete="off" value={balance} onChange={(e) => setBalance(e.target.value)} />
      <Sentence label="Why, for our record" required value={reason} onChange={(e) => setReason(e.target.value)} />
      <Button type="submit" busy={busy}>
        Put {gets} into it, once
      </Button>
    </form>
  );
}

const ANSWERS = [
  ["yes", "Yes", "Press first. Only after a yes here may it be sent, by hand."],
  ["no", "No", ""],
] as const;

interface EndProps extends Common {
  mayGoBack?: boolean;
  /** What a person sends by hand after a yes, and where to: the entry is gone from the page then. */
  backTo: string;
  /** What the ledger wants to hear with it. */
  more?: object;
}

export function End({ mayGoBack = true, backTo, more, ...common }: EndProps) {
  const [chosen, setChosen] = React.useState("");
  const [reason, setReason] = React.useState("");
  const { busy, decide } = useDecision(common);
  const group = React.useId();
  const back = mayGoBack && chosen === "yes";
  return (
    <form
      className="form"
      aria-label={`End ${common.name} without GRID`}
      onSubmit={(e) => {
        e.preventDefault();
        const body = { sent_back: back, ...more, reason };
        decide(
          () => browserApi().post(`${common.path}/close`, body),
          back ? `Ended. Now send ${backTo}, by hand and once.` : "Ended without GRID.",
        );
      }}
    >
      {mayGoBack ? (
        <fieldset>
          <legend style={{ fontWeight: 600, marginBottom: 8 }}>Does the money go back to who sent it?</legend>
          <div className="pick">
            {ANSWERS.map(([value, title, small]) => (
              <label key={value} className="opt">
                <input type="radio" name={group} value={value} required checked={chosen === value} onChange={() => setChosen(value)} />
                <span>
                  <span>
                    <b>{title}</b>
                    {small ? <small>{small}</small> : null}
                  </span>
                </span>
              </label>
            ))}
          </div>
        </fieldset>
      ) : (
        <p>Nothing goes back to who sent it from here.</p>
      )}
      <Sentence label="Why, for our record" required value={reason} onChange={(e) => setReason(e.target.value)} />
      <Button type="submit" look="line" busy={busy}>
        End it without GRID
      </Button>
    </form>
  );
}
