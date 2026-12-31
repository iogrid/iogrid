"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { Button, ButtonLink, Choice, Choices, Details, Foot, Head, Device, PLACES, Section } from "@/design";
import { BEFORE } from "@/content/before-switches";
import { CONNECTION, CONNECTION_OF_A_MAC } from "@/content/products";
import { ApiError, browserApi } from "@/lib/api";
import { door } from "@/lib/door";
import { installCommand, type Installation, SYSTEMS, type SystemId } from "@/lib/pairing";
import { clock } from "@/lib/phones";
import type { PairingToken } from "@/lib/types";
import { type IssuedCommand, type MachineWatch, PAIRING_PATH, useMachineWatch } from "@/lib/use-machine-watch";
import { useWallet } from "@/lib/wallet";
import { Conditions } from "./conditions";
import { CopyLine } from "./parts";

/** The sign-in page, which leads back here. */
const SIGN_IN = door("/macs/new/get") as Route;

export interface GetProps {
  initialSystem: SystemId;
  installation: Installation;
  /** The installer for a Mac, see macDownloadUrl(). It connects by /connect, with no line to type. */
  macDownload?: string;
  /** See programHasSwitches(). */
  switches?: boolean;
  /** Something in the account has changed: all that shows it asks again. */
  onOnline?: () => void;
}

/** The same in the frame, whose bar shows a new Mac at once. */
export function GetIoGrid(props: Omit<GetProps, "onOnline">) {
  const { again } = useWallet();
  return <Get {...props} onOnline={again} />;
}

/**
 * /macs/new/get: the program for the machine at which somebody sits, one line or one file, and then it waits until
 * the machine is there. The line holds a code that works once, so it is made on request only and lives in this
 * component alone.
 */
export function Get({ initialSystem, installation, macDownload = "", switches = false, onOnline }: GetProps) {
  const [system, setSystem] = React.useState<SystemId>(initialSystem);
  const [issued, setIssued] = React.useState<IssuedCommand | null>(null);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<React.ReactNode>(null);
  const watch = useMachineWatch(issued);
  const machineHeading = React.useRef<HTMLHeadingElement>(null);
  const focusMachine = React.useCallback(() => machineHeading.current?.focus(), []);

  const online = watch.end === "online";
  React.useEffect(() => {
    if (online) onOnline?.();
  }, [online, onOnline]);

  const getLine = async () => {
    setBusy(true);
    setError(null);
    try {
      const { id, token, expires_in } = await browserApi().post<PairingToken>(PAIRING_PATH);
      setIssued({ id, token, deadline: Date.now() + expires_in * 1000 });
    } catch (err) {
      setError(errorText(err)); // an earlier line stays usable
    } finally {
      setBusy(false);
    }
  };

  const chosen = SYSTEMS.find((s) => s.id === system)!;
  const usable = !watch.machine && !watch.expired && watch.end !== "expired";
  const isMac = system === "mac";
  const download = isMac && !issued ? macDownload : "";
  const it = isMac ? "Mac" : "computer";

  const line = (
    <>
      {!issued ? (
        <p className="mt-3" id="command">
          <Button look={download ? "line" : undefined} busy={busy} onClick={getLine}>
            Get the line
          </Button>
        </p>
      ) : null}
      {/* Always in the page, so that a screen reader announces the change. */}
      <div role="alert">{error ? <p className="mistake">{error}</p> : null}</div>
      {issued && usable ? (
        <LineSection key={issued.id} onFocusLost={focusMachine}>
          <CopyLine text={installCommand(system, installation, issued.token)} />
          <p className="small soft mt-3">
            {chosen.rights} The code in this line is your own: it works once, for 30 minutes (until {clock(new Date(issued.deadline).toISOString())}). Do not pass
            it on.
          </p>
        </LineSection>
      ) : null}
    </>
  );

  return (
    <main id="page" tabIndex={-1} className="io one outline-none">
      <Head tone="sun" title={`Connect this ${it}`} back={{ href: `${PLACES.macs}/new`, word: "Another computer" }}>
        <div className="two mt-7">
          <ol className="ol">
            {download ? (
              <>
                <li>
                  <b>Download ioGrid and open it</b>
                  <p className="soft mt-1">Apple’s window opens and asks for the password of your Mac.</p>
                  <p className="mt-3">
                    <ButtonLink href={download} plain>
                      Download for Mac
                    </ButtonLink>
                  </p>
                </li>
                <li>
                  <b>Your browser opens ioGrid at the end</b>
                  <p className="soft mt-1">
                    It shows the name of your Mac. You choose what it may do, and press “Connect it”. You can do that on another day too: press the ioGrid sign at
                    the top of its screen then.
                  </p>
                </li>
              </>
            ) : (
              <>
                <li>
                  <b>{system === "win" ? "Open PowerShell and paste this line" : `Open the ${isMac ? "program Terminal" : "terminal"} and paste this line`}</b>
                  {line}
                </li>
                {isMac ? (
                  <li>
                    <b>It asks what your Mac may do</b>
                    <p className="soft mt-1">There, in the same window. A no leaves all of it off, and you can change it at any time.</p>
                  </li>
                ) : null}
              </>
            )}
            <li>
              <b>{isMac ? "It gets ready, then we look at it" : "It appears here"}</b>
              <p className="soft mt-1">
                {isMac ? "An hour or more, then a day at most. Its page says how far it is." : "It earns nothing yet. Only a Mac with an Apple chip does today."}
              </p>
            </li>
          </ol>
          {issued ? (
            <section aria-labelledby="its-state" className="card">
              <h2 id="its-state" ref={machineHeading} tabIndex={-1} className="h3 outline-none">
                Your {it}
              </h2>
              <div role="status" data-testid="machine-status" data-state={watch.end ?? (watch.machine ? "paired" : "waiting")}>
                <Status watch={watch} it={it} />
              </div>
              {online ? <NextSteps switches={switches} system={system} /> : null}
              <div className="row acts1">
                {online && watch.machine ? <ButtonLink href={`${PLACES.macs}/${watch.machine.id}`}>See what it does</ButtonLink> : null}
                <Button look="line" onClick={getLine} busy={busy}>
                  {online ? "Connect another one" : "Get a new line"}
                </Button>
              </div>
            </section>
          ) : null}
        </div>
      </Head>
      <Section>
        <Conditions system={system} folded={issued !== null} download={macDownload !== "" && isMac} switches={switches} />
        {download ? (
          <div className="mt-8">
            <Details title="Or with one line in the Terminal">
              <p>For a Mac without a screen, for example. It connects the Mac to this account by itself.</p>
              {line}
            </Details>
          </div>
        ) : null}
        <div className="mt-8">
          <Details title={isMac ? "Is it no Mac?" : "Is it a Mac?"} open={!isMac}>
            <p className="mb-4">A computer with Windows or Linux can be connected too. It earns nothing yet.</p>
            <Choices label="Which system does it have?">
              {SYSTEMS.map((s) => (
                <Choice key={s.id} name="system" value={s.id} picture={<Device os={s.id} />} title={s.label} checked={s.id === system} onChange={() => setSystem(s.id)} />
              ))}
            </Choices>
            {isMac ? null : (
              <p className="soft mt-4">
                No use for a line? Take <Link href={`/install?files#${system}` as Route}>the program as a file</Link>.
              </p>
            )}
          </Details>
        </div>
      </Section>
      <Foot />
    </main>
  );
}

/**
 * Takes the focus when a new line appears. When the line goes away with the focus inside, the focus would be
 * lost: onFocusLost, which must not change, puts it elsewhere.
 */
function LineSection({ onFocusLost, children }: { onFocusLost: () => void; children: React.ReactNode }) {
  const section = React.useRef<HTMLElement>(null);
  const heading = React.useRef<HTMLHeadingElement>(null);

  React.useLayoutEffect(() => {
    const element = section.current;
    heading.current?.focus();
    // This runs before the section leaves the page.
    return () => {
      if (element?.contains(document.activeElement)) onFocusLost();
    };
  }, [onFocusLost]);

  return (
    <section ref={section} aria-labelledby="line-heading">
      <h2 id="line-heading" ref={heading} tabIndex={-1} className="vh">
        The line to paste
      </h2>
      {children}
    </section>
  );
}

function Status({ watch: { machine, end, expired, failing }, it }: { watch: MachineWatch; it: string }) {
  if (end === "online" && machine) {
    return (
      <p className="break-words font-semibold">
        {machine.name} is connected.
      </p>
    );
  }
  if (end === "signed-out") {
    return (
      <p>
        You were signed out, so this page cannot look for it. <Link href={SIGN_IN}>Sign in again</Link>
      </p>
    );
  }
  if (end === "expired") {
    if (machine) {
      return (
        <p className="break-words">
          {machine.name} is in your account, but there was no sign of the program on it yet. Look there whether it is awake and has internet.
        </p>
      );
    }
    return failing ? (
      <p>
        The time for this line is over, and we could not find out whether somebody has used it. <Link href="/macs">See your computers</Link>
      </p>
    ) : (
      <p>The time for this line is over, and nobody has used it.</p>
    );
  }
  return (
    <div className="break-words">
      <p>
        {machine
          ? `${machine.name} is in your account. We wait for its first sign.`
          : expired
            ? "The time to start this line is over. If it runs already, it still appears here."
            : `We wait for your ${it}. It appears here by itself.`}
      </p>
      {failing ? <p className="soft">ioGrid does not answer right now. This page goes on asking.</p> : null}
    </div>
  );
}

/** What the program does from here on, and how to stop it. */
function NextSteps({ system, switches }: { system: SystemId; switches: boolean }) {
  const { stop, remove } = SYSTEMS.find((s) => s.id === system)!;
  return (
    <div className="mt-4">
      <h3>What happens now</h3>
      {system === "mac" ? (
        <p className="soft mt-2">If you said yes to phones and apps, the Mac now gets ready. That takes an hour or more. Leave it switched on, a MacBook on its charger and with its lid open. Its page says how far it is.</p>
      ) : null}
      <p className="soft mt-2">{!switches ? BEFORE.connection : system === "mac" ? CONNECTION_OF_A_MAC : CONNECTION}</p>
      <p className="soft mt-2">
        To stop it until it starts again, or to remove it for good, run one of these on it{system === "win" ? ", in PowerShell as administrator" : ""}:
      </p>
      <ul className="mt-2 grid gap-1">
        <li>
          <code className="break-all">{stop}</code>
        </li>
        <li>
          <code className="break-all">{remove}</code>
        </li>
      </ul>
    </div>
  );
}

function errorText(err: unknown): React.ReactNode {
  const status = err instanceof ApiError ? err.status : 0;
  if (status === 401) {
    return (
      <>
        You were signed out. <Link href={SIGN_IN}>Sign in again</Link>
      </>
    );
  }
  if (status === 429) return "You have asked for too many lines. Try again in a few minutes.";
  return "The line could not be made. Try again in a moment.";
}
