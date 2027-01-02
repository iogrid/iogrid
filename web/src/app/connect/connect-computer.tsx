"use client";

import * as React from "react";
import type { Route } from "next";
import Link from "next/link";
import { useRouter } from "next/navigation";

import { CopyLine } from "@/components/macs/parts";
import { Button, ButtonLink, Device, Head, PLACES } from "@/design";
import { browserApi } from "@/lib/api";
import { door } from "@/lib/door";
import { clock } from "@/lib/phones";
import { type ComputerVisit, doorFor, type ThisComputer } from "@/lib/this-mac";
import type { PairingToken, ProviderDashboard } from "@/lib/types";
import { useAfter } from "@/lib/use-after";
import { type IssuedCommand, PAIRING_PATH, useMachineWatch } from "@/lib/use-machine-watch";
import { type Account, AnotherAccount, errorText, isAnother, isIn, LEAVES_MS, OneMoment, SignInFirst, Status, theAccount } from "./parts";

/** What its owner has switched on there, in the words of the application (vpn/app/panel/index.html). */
const PROGRAMS = [
  "Programs of people whom you do not know run on this computer, each one locked in. Nobody comes to your files.",
  "While one runs, it takes up to three quarters of the processor and the memory, and 60 GB of the disk.",
  "It earns nothing yet: customers cannot order this today.",
] as const;

/** How its owner gets to this page again. */
const AGAIN = (
  <>
    Open ioGrid on this computer, then “Earn with this computer”, and press “Connect”. Without a desktop, run this there: <code>iogridd connect</code>
  </>
);

/**
 * A computer that is no Mac (docs/contracts/earn-computer-v1.md). This page only puts it into an account: its
 * parts are switched in the application on it, which also fetches what they need.
 */
export function ConnectComputer({
  visit: { computer, sent, done },
  account,
  onSent,
  leave,
}: {
  visit: ComputerVisit;
  account: Account | null;
  onSent: (sent: NonNullable<ComputerVisit["sent"]>) => void;
  leave: (address: string) => void;
}) {
  const { machine } = computer;
  const os = computer.system === "windows" ? "win" : "linux";
  const id = account?.id;
  const [has, setHas] = React.useState<"looking" | "yes" | "no" | "unknown">(machine ? "looking" : "no");
  React.useEffect(() => {
    if (!machine || !id || done || has !== "looking") return;
    let here = true;
    // It says only that it was in an account at some time. Its owner may have removed it since.
    browserApi()
      .get<ProviderDashboard>("/api/v1/provide/dashboard")
      .then(
        ({ providers }) => (providers?.some((p) => p.id?.value === machine) ? "yes" : "no"),
        () => "unknown" as const,
      )
      .then((answer) => here && setHas(answer));
    return () => {
      here = false;
    };
  }, [machine, id, done, has]);

  if (done) return <Done computer={computer} sent={sent} os={os} />;
  if (!account) return <SignInFirst name={computer.name} os={os} machine={machine} />;
  if (has === "looking") return <OneMoment />;
  if (has === "unknown") {
    return (
      <Head tone="sun" title="ioGrid does not answer" lead="Try again in a moment.">
        <div className="row acts1">
          <Button onClick={() => setHas("looking")}>Try again</Button>
        </div>
      </Head>
    );
  }
  if (has === "yes") {
    return (
      <Head tone="sun" picture={<Device os={os} />} title={`${computer.name} is connected`} lead={<span className="break-words">{isIn(account.email)}</span>}>
        <p className="what">There is nothing to do here. What it does for others you choose in ioGrid on this computer.</p>
        <div className="row acts1">
          <ButtonLink href={`${PLACES.macs}/${machine}`}>See what it does</ButtonLink>
        </div>
      </Head>
    );
  }
  return <Connect computer={computer} os={os} sent={!!sent} account={account} onSent={onSent} leave={leave} />;
}

function Connect({
  computer,
  os,
  sent,
  account,
  onSent,
  leave,
}: {
  computer: ThisComputer;
  os: "win" | "linux";
  sent: boolean;
  account: Account;
  onSent: (sent: NonNullable<ComputerVisit["sent"]>) => void;
  leave: (address: string) => void;
}) {
  const { issue, busy, setBusy, error } = useToken(account, "/connect");
  const after = useAfter();
  // The browser has left for the computer, and somebody has gone back.
  React.useEffect(() => {
    const back = () => setBusy(false);
    window.addEventListener("pageshow", back);
    return () => window.removeEventListener("pageshow", back);
  }, [setBusy]);

  const go = async () => {
    const issued = await issue();
    if (!issued) return;
    onSent({ id: issued.id, deadline: issued.deadline, account: account.email });
    leave(doorFor(computer, issued.token));
    after(LEAVES_MS, () => setBusy(false));
  };

  return (
    <Head tone="sun" title="Connect this computer?">
      <div className="two mt-3">
        <div>
          <p className="lead break-words">
            “{computer.name}”, at which you sit now, to {theAccount(account)}.
          </p>
          {computer.machine ? <p className="mt-2">It was connected before, but it is not among your computers now.</p> : null}
          <AnotherAccount />
          <div className="hide-m mt-8 text-[9rem] leading-none">
            <Device os={os} />
          </div>
        </div>
        <div>
          {computer.programs ? (
            <section aria-labelledby="yes" className="card">
              <h2 id="yes" className="h3">
                What you have switched on there
              </h2>
              <ul className="dots">
                {PROGRAMS.map((line) => (
                  <li key={line}>{line}</li>
                ))}
              </ul>
            </section>
          ) : (
            <p className="what">Nothing is switched on there, so it does nothing for others. You choose that at the computer itself.</p>
          )}
          <div role="alert">
            {error ? <p className="mistake">{error}</p> : sent && !busy ? <p className="mistake">If this browser did not reach the program on this computer: {AGAIN}</p> : null}
          </div>
          <div className="mt-6">
            <Button wide busy={busy} onClick={go}>
              Connect it
            </Button>
          </div>
          <p className="small soft mt-3">
            With this you accept the <Link href="/terms#owners">terms for owners</Link>. You can switch everything off at any time, in ioGrid on this computer.
          </p>
        </div>
      </div>
    </Head>
  );
}

function Done({ computer, sent, os }: { computer: ThisComputer; sent: ComputerVisit["sent"]; os: "win" | "linux" }) {
  const watch = useMachineWatch(sent ?? null);
  const top = React.useRef<HTMLDivElement>(null);
  React.useEffect(() => top.current?.querySelector("h1")?.focus(), []);
  return (
    <div ref={top}>
      <Head
        tone="sun"
        picture={<Device os={os} />}
        title={`${watch.machine?.name ?? computer.name} is connected`}
        lead={sent?.account === undefined ? undefined : <span className="break-words">{isIn(sent.account)}</span>}
      >
        <div role="status" data-testid="machine-status" data-state={watch.end ?? "waiting"} className="mt-4">
          <Status watch={watch} it="this computer" />
        </div>
        <p className="what">
          {computer.programs
            ? "Go back to ioGrid on this computer: the switch stands on there in a moment. Customers cannot order this yet, so it earns nothing today."
            : "It does nothing for others yet. You choose that at the computer itself."}
        </p>
        <div className="row acts1">
          <ButtonLink href={watch.end === "online" && watch.machine ? `${PLACES.macs}/${watch.machine.id}` : PLACES.macs}>See what it does</ButtonLink>
        </div>
      </Head>
    </div>
  );
}

const CODE = "/connect?code";

/**
 * /connect?code: for a computer without a browser. Its owner is signed in here, on any device, and types the code there
 * (`iogrid-vpn earn programs on`). It is the same permission that a browser on the computer would bring.
 */
export function CodeForComputer({ account }: { account: Account | null }) {
  if (!account) {
    return (
      <Head tone="sun" title="Connect a computer" lead="Sign in, and this page gives you the code that it asks for.">
        <div className="row acts1">
          <ButtonLink href={door(CODE) as Route}>Sign in</ButtonLink>
        </div>
      </Head>
    );
  }
  return <Code account={account} />;
}

function Code({ account }: { account: Account }) {
  const { issue, busy, setBusy, error } = useToken(account, CODE);
  const [issued, setIssued] = React.useState<IssuedCommand | null>(null);
  const watch = useMachineWatch(issued);
  const usable = issued && !watch.machine && !watch.expired && watch.end !== "expired";
  const show = async () => {
    const now = await issue();
    if (now) setIssued(now);
    setBusy(false);
  };
  return (
    <Head tone="sun" title="Connect a computer" lead={<span className="break-words">It goes to {theAccount(account)}.</span>}>
      <AnotherAccount back={door(CODE) as Route} />
      {usable ? (
        <section aria-label="The code" className="mt-4">
          <div className="addr">
            <CopyLine text={issued.token} what="Copy the code" />
          </div>
          <p className="small soft mt-3">
            Paste it at the computer, where it says “The code:”. It works once, for 30 minutes (until {clock(new Date(issued.deadline).toISOString())}). Do not
            pass it on.
          </p>
        </section>
      ) : null}
      <div role="status" data-testid="machine-status" data-state={watch.end ?? (watch.machine ? "paired" : "waiting")} className="mt-4">
        {!issued ? null : watch.machine ? (
          <p>
            <b className="break-words">{watch.machine.name} is in your account now.</b> Go on at the computer.
          </p>
        ) : watch.end === "signed-out" ? (
          <Status watch={watch} it="the computer" />
        ) : usable ? (
          <p>{watch.failing ? "ioGrid does not answer right now. This page goes on asking." : "We wait for the computer. It appears here by itself."}</p>
        ) : watch.end === "expired" ? (
          <p>The time for this code is over, and nobody has used it.</p>
        ) : (
          <p>The time for this code is over. If you have typed it already, the computer still appears here.</p>
        )}
      </div>
      <div role="alert">{error ? <p className="mistake">{error}</p> : null}</div>
      <div className="row acts1">
        {watch.machine ? (
          <ButtonLink href={`${PLACES.macs}/${watch.machine.id}`}>See what it does</ButtonLink>
        ) : usable ? null : (
          <Button busy={busy} onClick={show}>
            {issued ? "Show a new code" : "Show the code"}
          </Button>
        )}
      </div>
    </Head>
  );
}

/** The permission of the account on the page, or why there is none. `back`: where a sign-in leads. */
function useToken(account: Account, back: string) {
  const router = useRouter();
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<React.ReactNode>(null);
  const issue = async (): Promise<IssuedCommand | undefined> => {
    setBusy(true);
    setError(null);
    try {
      const { id, token, expires_in } = await browserApi().post<PairingToken>(PAIRING_PATH, { account_id: account.id });
      return { id, token, deadline: Date.now() + expires_in * 1000 };
    } catch (err) {
      // Somebody has signed in with another account in the meantime.
      if (isAnother(err)) router.refresh();
      setError(
        isAnother(err)
          ? "You are signed in with another account now. Nothing was connected. Look at the account above, and press once more only if the computer is to go there."
          : errorText(err, door(back) as Route),
      );
      setBusy(false);
    }
  };
  return { issue, busy, setBusy, error };
}
