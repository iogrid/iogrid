"use client";

import Link from "next/link";
import type { Route } from "next";
import { type FormEvent, type ReactNode, useEffect, useRef, useState } from "react";

import { Button, ButtonLink, CodeInput, Details, Input, Row, Rows } from "@/design";
import { codeMessage } from "@/lib/code-message";
import { ask, door } from "@/lib/door";
import { START } from "@/lib/landing";

/** How a step has ended, and when. */
export interface Said {
  /** What to say when it did not work. */
  problem?: string;
  /** The page to go to, signed in. */
  to?: string;
  /** Who is on the list now. */
  listed?: string;
  at: number;
}
type Step = (form: FormData) => Promise<Said>;

/** Who asked for a code in this browser, when, and how many seconds ago that was. */
export interface CodeSent {
  email: string;
  at: number;
  ago: number;
  /** The address has a place on the list, for whom it is not invited. */
  listed?: boolean;
}

export interface DoorProps {
  /** `ask`: he came for an invitation. The steps are the same. */
  way: "in" | "ask";
  /** True while only invited people come in. Then the page promises no mail, and says the same to everybody. */
  closed: boolean;
  /** A sentence on what comes after the door. */
  after?: string;
  /** What brings him, when he came by a button that says it. */
  wants?: string;
  sent?: CodeSent;
  /** What went wrong before he came here. `calm`: it is no fault, but something that he can do otherwise. */
  message?: string;
  calm?: boolean;
  /** The steps are actions of the server; the page passes them (`actions.ts`). Undefined: nothing goes by mail here. */
  sendCode?: Step;
  sendLink?: (form: FormData) => Promise<void>;
  joinList: Step;
  signIn: Step;
  anotherAddress: () => Promise<void>;
  /** The other ways to sign in, below the address. */
  children?: ReactNode;
}

/** How long somebody waits before the next code, in seconds. */
const APART = 30;

/**
 * The door: the address, then the code. Which of the two it is, the server says from the cookie,
 * so it is still the second one when a phone has loaded the page again while the person was in
 * the mail app.
 */
export function Door({ sent, ...props }: DoorProps) {
  return sent && props.sendCode ? (
    <EnterCode key={sent.email} sent={sent} {...props} sendCode={props.sendCode} />
  ) : props.way === "ask" ? (
    <Ask {...props} />
  ) : (
    <SignIn {...props} />
  );
}

const Terms = () => (
  <p className="small soft" style={{ marginTop: 18 }}>
    By going on you agree to the <Link href="/terms">terms</Link>.
  </p>
);

const Address = ({ mistake }: { mistake?: ReactNode }) => (
  <Input label="Your mail address" name="email" type="email" autoComplete="email" required mistake={mistake} />
);

/** For those who have an invitation. Whoever has none types his address all the same. */
function SignIn({ closed, after, message, calm, sendCode, sendLink, wants, children }: Omit<DoorProps, "sent">) {
  const send = useStep(sendCode);
  return (
    <>
      <h1>Sign in</h1>
      <p className="soft">
        {after ? `${after} ` : ""}
        {sendCode ? "We send a code by mail. No password." : sendLink ? "We send a link by mail. No password." : ""}
      </p>
      <Message text={message} calm={calm} />
      {sendCode ? (
        <form action={sendCode as never} onSubmit={send.submit}>
          {wants ? <input type="hidden" name="wants" value={wants} /> : null}
          <Address mistake={again(send.said)} />
          <Button type="submit" wide busy={send.busy}>
            Send me the code
          </Button>
        </form>
      ) : sendLink ? (
        <form action={sendLink as never}>
          <Address />
          <Button type="submit" wide>
            Send me the link
          </Button>
        </form>
      ) : null}
      {closed ? (
        <p className="small soft" style={{ marginTop: 16 }}>
          {sendCode ? (
            "No invitation yet? Type your address all the same: then you are on the list, and we write to you."
          ) : (
            <>
              No invitation yet? <Link href={ask() as Route}>Ask for an invitation</Link>
            </>
          )}
        </p>
      ) : null}
      {children}
      {sendCode || sendLink || children ? <Terms /> : <p>Nobody can sign in here just now.</p>}
    </>
  );
}

/** `next`: where "Good" leads. */
const Listed = ({ mail, next, children }: { mail: string; next: string; children?: ReactNode }) => (
  <div role="status">
    <h1>You are on the list.</h1>
    <p className="soft" style={{ marginBottom: 20 }}>
      A person reads it and writes to <Mail>{mail}</Mail>. You need do nothing until then.
    </p>
    {children}
    <ButtonLink href={next} wide>
      Good
    </ButtonLink>
  </div>
);

/** For somebody who is signed in: he asks for the app of the iPhone, with the address of his login. `others`: what has the VPN at once. */
export function AskForApp({ mail, others, askForApp }: { mail: string; others: string; askForApp: Step }) {
  const send = useStep(askForApp);
  const meanwhile = (
    <p className="small soft" style={{ margin: "16px 0" }}>
      {others} can have the VPN at once. <Link href={"/vpn#devices" as Route}>See how</Link>
    </p>
  );
  if (send.said?.listed) {
    return (
      <Listed mail={send.said.listed} next={START}>
        {meanwhile}
      </Listed>
    );
  }
  return (
    <>
      <h1>Ask for the iPhone app</h1>
      <p className="soft">
        Today it is by invitation. Ask with one click, and we write to <Mail>{mail}</Mail>.
      </p>
      <form action={askForApp as never} onSubmit={send.submit}>
        <Button type="submit" wide busy={send.busy}>
          Ask for the app
        </Button>
        {send.said?.problem ? (
          <p key={send.said.at} role="alert" className="mistake" style={{ marginTop: 12 }}>
            {send.said.problem}
          </p>
        ) : null}
      </form>
      {meanwhile}
    </>
  );
}

function Ask({ sendCode, joinList, wants }: Omit<DoorProps, "sent">) {
  const step = sendCode ?? joinList;
  const send = useStep(step);
  if (send.said?.listed) return <Listed mail={send.said.listed} next="/" />;
  return (
    <>
      <h1>Ask for an invitation</h1>
      <p className="soft">Today ioGrid is open for invited people. Leave your address, and we write to you.</p>
      <form action={step as never} onSubmit={send.submit}>
        {wants ? <input type="hidden" name="wants" value={wants} /> : null}
        <Address mistake={again(send.said)} />
        <Button type="submit" wide busy={send.busy}>
          Ask for an invitation
        </Button>
      </form>
      <p className="small soft" style={{ marginTop: 16 }}>
        Invited already? <Link href={door() as Route}>Sign in</Link>
      </p>
      <Terms />
    </>
  );
}

function EnterCode({
  sent,
  closed,
  message,
  calm,
  sendCode,
  signIn,
  anotherAddress,
}: Omit<DoorProps, "sent" | "sendCode"> & { sent: CodeSent; sendCode: Step }) {
  const enter = useStep(signIn);
  const anew = useStep(sendCode);
  const wait = useSecondsLeft(sent);
  const [code, setCode] = useState("");
  const field = useRef<HTMLInputElement>(null);
  const busy = enter.busy || anew.busy;
  useEffect(() => {
    if (enter.said?.problem) field.current?.select(); // the next figure takes the place of all
  }, [enter.said]);
  return (
    <>
      <h1>Look in your mail.</h1>
      <p key={sent.at} role="status" className="soft">
        {!closed ? (
          <>
            We sent a code to <Mail>{sent.email}</Mail>.
          </>
        ) : (
          <>
            If <Mail>{sent.email}</Mail> is invited, a code is on its way there.{" "}
            {sent.listed
              ? "If not, you are on the list now, and we write to you."
              : "If not: we could not put you on the list just now. Ask once more in an hour."}
          </>
        )}
      </p>
      <Message text={message} calm={calm} />
      <form action={signIn as never} onSubmit={enter.submit}>
        <CodeInput
          ref={field}
          name="code"
          label="Six digits from the mail"
          value={code}
          onValue={setCode}
          onFull={(figures) => {
            const form = new FormData();
            form.set("code", figures);
            void enter.run(form);
          }}
          readOnly={busy}
          required
          autoFocus
          hint={
            <span role="status">
              {enter.busy ? "One moment, we look at it." : "With the sixth digit it goes on by itself. The code is good for 10 minutes."}
            </span>
          }
          // The last of the two steps has the word.
          mistake={again((anew.said?.at ?? 0) >= (enter.said?.at ?? 0) ? anew.said : enter.said)}
        />
        {/* For whoever has no JavaScript, and for the same figures once more when no answer came. */}
        <Button type="submit" wide busy={enter.busy} disabled={anew.busy}>
          Sign in
        </Button>
      </form>
      <Details title="No mail there?">
        <Rows>
          <Row title="Look in the spam folder" more="The sender is ioGrid. With several mails, the newest code counts." />
          <Row title="Is the address right?" more={sent.email}>
            <form action={anotherAddress as never} style={{ margin: 0 }}>
              <Button type="submit" look="word" disabled={busy}>
                Change it
              </Button>
            </form>
          </Row>
        </Rows>
        <form action={sendCode as never} onSubmit={anew.submit}>
          <input type="hidden" name="email" value={sent.email} />
          <Button type="submit" look="line" wide busy={anew.busy} disabled={wait > 0 || enter.busy}>
            {wait > 0 ? `Send a new code in ${wait} s` : "Send a new code"}
          </Button>
        </form>
      </Details>
    </>
  );
}

const Mail = ({ children }: { children: string }) => (
  <b style={{ color: "var(--ink)", overflowWrap: "anywhere" }}>{children}</b>
);

function Message({ text, calm }: { text?: string; calm?: boolean }) {
  if (!text) return null;
  return (
    <p role="alert" className={calm ? "note small" : "note small mistake"} data-calm={calm || undefined}>
      {text}
    </p>
  );
}

/** A new element each time, or a screen reader is silent when it says the same again. */
const again = (said?: Said) => (said?.problem ? <span key={said.at}>{said.problem}</span> : undefined);

/** Runs a step when its form is sent, and says how it ended, also when no answer comes. */
function useStep(step?: Step) {
  const [said, setSaid] = useState<Said>();
  const [busy, setBusy] = useState(false);
  const runs = useRef(false);
  async function run(form: FormData) {
    if (runs.current || !step) return;
    runs.current = true;
    setBusy(true);
    const now = await step(form).catch((): Said => ({ problem: codeMessage("away"), at: Date.now() }));
    if (now.to) return location.assign(now.to); // it stays busy until the next page is there
    runs.current = false;
    setSaid(now);
    setBusy(false);
  }
  const submit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    void run(new FormData(event.currentTarget));
  };
  return { said, busy, submit, run };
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
