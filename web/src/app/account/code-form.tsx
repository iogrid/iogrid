"use client";

import Link from "next/link";
import { type FormEvent, useEffect, useId, useState } from "react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { codeMessage } from "@/lib/code-message";

/** How a step has ended, and when. */
export interface Said {
  /** What to say when it did not work. */
  problem?: string;
  /** The page to go to, signed in. */
  to?: string;
  at: number;
}
type Step = (form: FormData) => Promise<Said>;

/** The steps are actions of the server; the page passes them (`code-actions.ts`). */
interface Steps {
  sendCode: Step;
  signIn: Step;
  anotherAddress: () => Promise<void>;
  /** True while only invited people sign in. Then the page cannot promise a mail, and says the same to everybody. */
  invitedOnly?: boolean;
}

/** Who asked for a code in this browser, when, and how many seconds ago that was. */
export interface CodeSent {
  email: string;
  at: number;
  ago: number;
}

/** How long somebody waits before the next code, in seconds. */
const APART = 30;

/**
 * Sign-in with a code by mail: the address, then the code. Which of the two it is, the
 * server says from the cookie, so it is still the second one when a phone has loaded
 * the page again while the person was in the mail app.
 */
export function CodeForm({ sent, ...steps }: { sent?: CodeSent } & Steps) {
  return sent ? <EnterCode key={sent.email} sent={sent} {...steps} /> : <EnterAddress {...steps} />;
}

function EnterAddress({ sendCode }: Steps) {
  const send = useStep(sendCode);
  const field = useId();
  return (
    <form action={sendCode as never} onSubmit={send.submit} className="space-y-2">
      <label htmlFor={field} className="block text-sm font-medium">
        Your email address
      </label>
      <Input id={field} type="email" name="email" autoComplete="email" placeholder="you@example.com" required className="text-base" />
      <Button type="submit" className="w-full" disabled={send.busy}>
        {send.busy ? "Sending…" : "Send me a code"}
      </Button>
      <Problem said={send.said} />
    </form>
  );
}

function EnterCode({ sent, sendCode, signIn, anotherAddress, invitedOnly }: { sent: CodeSent } & Steps) {
  const enter = useStep(signIn);
  const again = useStep(sendCode);
  const wait = useSecondsLeft(sent);
  const field = useId();
  const busy = enter.busy || again.busy;
  return (
    <div className="space-y-4">
      <p key={sent.at} role="status" className="text-sm [overflow-wrap:anywhere]">
        {invitedOnly ? (
          <>
            If <strong>{sent.email}</strong> is invited, a code is on its way there. It is good for 10 minutes.
          </>
        ) : (
          <>
            We sent a code to <strong>{sent.email}</strong>. It is good for 10 minutes.
          </>
        )}
      </p>
      <form action={signIn as never} onSubmit={enter.submit} className="space-y-2">
        <label htmlFor={field} className="block text-sm font-medium">
          The code from the mail
        </label>
        <Input
          id={field}
          name="code"
          type="text"
          inputMode="numeric"
          autoComplete="one-time-code"
          required
          autoFocus
          className="text-center text-lg tracking-widest"
        />
        <Button type="submit" className="w-full" disabled={busy}>
          {enter.busy ? "Signing in…" : "Sign in"}
        </Button>
        {/* The last of the two steps has the word. */}
        <Problem said={(again.said?.at ?? 0) >= (enter.said?.at ?? 0) ? again.said : enter.said} />
      </form>
      <p className="text-xs text-muted-foreground">
        No mail after a minute? Look in the spam folder and check the address. You can read the mail on another device;
        type the code here.
        {invitedOnly ? (
          <>
            {" "}
            Still nothing? Then this address may not be invited yet.{" "}
            <Link href="/beta" className="font-medium text-foreground underline">
              Ask for an invitation
            </Link>
          </>
        ) : null}
      </p>
      <div className="flex flex-wrap gap-2">
        <form action={sendCode as never} onSubmit={again.submit}>
          <input type="hidden" name="email" value={sent.email} />
          <Button type="submit" variant="outline" size="sm" disabled={busy || wait > 0}>
            {again.busy ? "Sending…" : wait > 0 ? `Send a new one in ${wait} s` : "Send a new one"}
          </Button>
        </form>
        <form action={anotherAddress as never}>
          <Button type="submit" variant="ghost" size="sm" disabled={busy}>
            Another address
          </Button>
        </form>
      </div>
    </div>
  );
}

function Problem({ said }: { said?: Said }) {
  if (!said?.problem) return null;
  return (
    <p
      key={said.at} // a new element each time, or a screen reader is silent when it says the same again
      role="alert"
      className="rounded-md border border-destructive/50 bg-destructive/10 p-3 text-sm text-foreground"
    >
      {said.problem}
    </p>
  );
}

/** Runs a step when its form is sent, and says how it ended, also when no answer comes. */
function useStep(step: Step) {
  const [said, setSaid] = useState<Said>();
  const [busy, setBusy] = useState(false);
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    setBusy(true);
    const now = await step(new FormData(event.currentTarget)).catch((): Said => ({ problem: codeMessage("away"), at: Date.now() }));
    if (now.to) return location.assign(now.to); // it stays busy until the next page is there
    setSaid(now);
    setBusy(false);
  }
  return { said, busy, submit };
}

/**
 * Counts down to the next code. Each one that was sent starts it again. Not with `at`
 * itself: the clock of this device may be wrong.
 */
function useSecondsLeft({ at, ago }: CodeSent): number {
  const [left, setLeft] = useState(APART - ago);
  useEffect(() => {
    const end = Date.now() + (APART - ago) * 1_000;
    const tick = () => setLeft(Math.ceil((end - Date.now()) / 1_000));
    tick();
    const timer = setInterval(tick, 500);
    return () => clearInterval(timer);
  }, [at, ago]);
  return Math.max(0, left);
}
