"use client";

/** What one of us can do with the balance of a person: give GRID, take them back, stop the balance and let it go on. */

import * as React from "react";
import { toast } from "sonner";

import { Button, Input, Sentence, Sheet } from "@/design";
import { ApiError, browserApi } from "@/lib/api";
import { formatGrid, parseGrid } from "@/lib/grid";

import { sayProblem, useSend } from "../cases";
import { refund } from "./refund";
import { NO_AMOUNT } from "./waiting-money";

interface Common {
  /** The number of the balance. */
  balance: string;
  /** It is done, or it did not work: the page looks again. */
  onDone: (says: string) => void;
  onNot: () => void;
}

const GIVE = { path: "/api/v1/admin/credit/grants", button: "Give GRID", said: "given" };
const TAKE = { path: "/api/v1/admin/credit/takebacks", button: "Take GRID back", said: "taken back" };

/**
 * What is typed, and the number that the entry gets. The number is made once and kept until the answer is there: a second
 * press, or one more try after a lost connection, books the same entry once.
 */
function useEntry() {
  const [id, setId] = React.useState(() => crypto.randomUUID());
  const [amount, setAmount] = React.useState("");
  const [reason, setReason] = React.useState("");
  const clear = () => {
    setId(crypto.randomUUID());
    setAmount("");
    setReason("");
  };
  return { id, amount, reason, setId, setAmount, setReason, clear };
}

interface AmountProps extends Common {
  entry: typeof GIVE;
  typed: ReturnType<typeof useEntry>;
  children?: React.ReactNode;
}

function Amount({ entry, typed, balance, onDone, onNot, children }: AmountProps) {
  const { id, amount, reason, setId, setAmount, setReason, clear } = typed;
  const [mistake, setMistake] = React.useState(0);
  const { busy, send } = useSend();

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    const units = parseGrid(amount);
    if (!units) {
      setMistake((n) => n + 1);
      return;
    }
    const worked = await send(async () => {
      try {
        await browserApi().post(entry.path, { id, workspace_id: balance, amount: units, reason });
      } catch (e) {
        if (!(e instanceof ApiError && e.code === "other_content")) throw e;
        setId(crypto.randomUUID());
        throw new Error("Your last try has arrived after all, with what stood here then. Look at the balance before you send this too.");
      }
    });
    if (!worked) {
      onNot();
      return;
    }
    clear();
    onDone(`${formatGrid(units)} ${entry.said}.`);
  }

  return (
    <form className="form" aria-label={entry.button} onSubmit={submit}>
      <Input
        label="How many GRID"
        required
        inputMode="decimal"
        autoComplete="off"
        value={amount}
        onChange={(e) => {
          setAmount(e.target.value);
          setMistake(0);
        }}
        mistake={mistake ? NO_AMOUNT : undefined}
        asked={mistake}
      />
      <Sentence label="Why, for our record" required value={reason} onChange={(e) => setReason(e.target.value)} />
      <div className="row">
        <Button type="submit" busy={busy}>
          {entry.button}
        </Button>
        {children}
      </div>
    </form>
  );
}

export const Give = (props: Common) => <Amount entry={GIVE} typed={useEntry()} {...props} />;

/** It costs somebody something, so it asks on a sheet of its own and says what it means. What was typed outlives the sheet. */
export function TakeBack({ onDone, ...common }: Common) {
  const [open, setOpen] = React.useState(false);
  const typed = useEntry();
  return (
    <>
      <Button look="line" onClick={() => setOpen(true)}>
        Take GRID back
      </Button>
      <Sheet open={open} title="Take GRID back?" onClose={() => setOpen(false)}>
        <p className="soft">
          At most what was given. When it is spent already, the balance goes below zero, and nothing new starts until it is filled up.
        </p>
        <Amount
          entry={TAKE}
          typed={typed}
          {...common}
          onDone={(says) => {
            setOpen(false);
            onDone(says);
          }}
        >
          <Button look="line" onClick={() => setOpen(false)}>
            Not now
          </Button>
        </Amount>
      </Sheet>
    </>
  );
}

/** Stops a balance, or lets one go on. `stopped`: what is so now, by the newest look. */
export function Stop({ balance, stopped, onDone, onNot }: Common & { stopped: boolean }) {
  const [open, setOpen] = React.useState(false);
  const [reason, setReason] = React.useState("");
  const { busy, send } = useSend();
  // What was asked stays the question, also when a new look says that somebody else has done it meanwhile.
  const [stop, setStop] = React.useState(!stopped);
  return (
    <>
      <Button
        look="line"
        onClick={() => {
          setStop(!stopped);
          setOpen(true);
        }}
      >
        {stopped ? "Let it go on" : "Stop the balance"}
      </Button>
      <Sheet open={open} title={stop ? "Stop the balance?" : "Let it go on?"} onClose={() => setOpen(false)}>
        <p className="soft">
          {stop
            ? "Nothing new starts from it. A build that runs goes on and is charged, and a phone that costs GRID ends within about five minutes. Until it goes on, nobody can buy GRID for it or send any from it to a wallet, and what a Mac earns stays outside."
            : "Everything can start from it again."}
        </p>
        <form
          className="form"
          aria-label={stop ? "Stop the balance" : "Let it go on"}
          onSubmit={(e) => {
            e.preventDefault();
            void send(() => browserApi().post(`/api/v1/admin/credit/accounts/${balance}/freeze`, { frozen: stop, reason })).then((worked) => {
              if (!worked) {
                onNot();
                return;
              }
              setReason("");
              setOpen(false);
              onDone(stop ? "The balance is stopped." : "The balance goes on.");
            });
          }}
        >
          <Sentence label="Why, for our record" required value={reason} onChange={(e) => setReason(e.target.value)} />
          <div className="row">
            <Button type="submit" busy={busy}>
              {stop ? "Stop it" : "Let it go on"}
            </Button>
            <Button look="line" onClick={() => setOpen(false)}>
              Not now
            </Button>
          </div>
        </form>
      </Sheet>
    </>
  );
}

/** Gives back what a build was charged, by the number of the build. */
export function RefundForm({ onDone }: { onDone?: () => void }) {
  const [build, setBuild] = React.useState("");
  const [reason, setReason] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  return (
    <form
      className="form"
      aria-label="Give the GRID of any build back"
      onSubmit={async (e) => {
        e.preventDefault();
        if (busy) return;
        setBusy(true);
        try {
          toast.success(await refund(build, reason));
          setBuild("");
          setReason("");
        } catch (e) {
          sayProblem(e);
        } finally {
          setBusy(false);
          onDone?.();
        }
      }}
    >
      <p className="soft">All that it was charged goes back. One that has not ended ends its hold with this, and costs nothing.</p>
      <Input label="The number of the build" required pattern="\s*[0-9a-fA-F]{32}\s*" autoComplete="off" value={build} onChange={(e) => setBuild(e.target.value)} />
      <Sentence label="Why, for our record" required value={reason} onChange={(e) => setReason(e.target.value)} />
      <Button type="submit" busy={busy}>
        Give it back
      </Button>
    </form>
  );
}
