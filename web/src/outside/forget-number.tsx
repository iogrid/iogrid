"use client";

import * as React from "react";

import { Button, Input } from "@/design";

const WRONG = "The number has 16 digits. Please look at it again.";
const NOT_NOW = "This does not work just now, so your number may still be there. Try it again in a minute.";

/** The answer of `POST /v1/vpn/forget` (vpn-svc, erase.go): what stays says until when. */
interface Forgotten {
  found: boolean;
  paid_until?: string;
  stopped?: boolean;
}

const day = (iso: string) => new Date(iso).toLocaleDateString("en-GB", { day: "numeric", month: "long", year: "numeric" });

/** The number of a device, and a button that has it deleted. `api`: the address of the server, which is another one for each installation. */
export function ForgetNumber({ api }: { api: string }) {
  const [done, setDone] = React.useState<Forgotten>();
  const [busy, setBusy] = React.useState(false);
  const [problem, setProblem] = React.useState<{ text: string; at: number }>();
  const heading = React.useRef<HTMLHeadingElement>(null);
  React.useEffect(() => {
    if (done) heading.current?.focus();
  }, [done]);

  async function send(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    const say = (text: string) => setProblem({ text, at: Date.now() });
    const number = String(new FormData(event.currentTarget).get("number")).replace(/[\s-]/g, "");
    if (!/^\d{16}$/.test(number)) return say(WRONG);
    setProblem(undefined);
    setBusy(true);
    try {
      const answer = await fetch(`${api}/v1/vpn/forget`, {
        method: "POST",
        credentials: "omit",
        headers: { "content-type": "application/json" },
        body: JSON.stringify({ number }),
      });
      if (!answer.ok) throw new Error(String(answer.status));
      setDone((await answer.json()) as Forgotten);
    } catch {
      say(NOT_NOW);
    }
    setBusy(false);
  }

  return (
    <div>
      <h1 ref={heading} tabIndex={-1}>
        {!done ? "Have your VPN number deleted." : done.found ? "Your number is deleted." : "We do not have this number."}
      </h1>
      <p className="lead" style={{ marginTop: 14 }}>
        {!done
          ? "The app has made up 16 digits for you, and without a sign-in they are all we know you by. You find them in the app under “Protection”, at the very end. You need no account."
          : done.found
            ? "Our books no longer say which connections were yours. What stays for a while stands below."
            : "If you expected something else, look at the 16 digits again."}
      </p>
      {done?.paid_until ? (
        <p className="mt-3">
          The paid month stays with the number until {day(done.paid_until)}. 31 days later it is gone as well.
        </p>
      ) : null}
      {done?.stopped ? <p className="mt-3">We have stopped the VPN for this number. That stays as long as the stop holds, and 31 days longer.</p> : null}
      {done ? (
        <div className="row" style={{ marginTop: 24 }}>
          <Button look="line" onClick={() => setDone(undefined)}>
            Another number
          </Button>
        </div>
      ) : (
        <form onSubmit={send} className="tell" noValidate>
          <Input
            label="Your number"
            name="number"
            inputMode="numeric"
            autoComplete="off"
            maxLength={40}
            aria-invalid={problem ? true : undefined}
            aria-describedby={problem ? "number-problem" : undefined}
          />
          <Button type="submit" busy={busy}>
            Delete the number
          </Button>
          {problem ? (
            <p key={problem.at} id="number-problem" className="mistake" role="alert">
              {problem.text}
            </p>
          ) : null}
        </form>
      )}
    </div>
  );
}
