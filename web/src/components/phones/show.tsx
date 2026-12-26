"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { WorkspaceNotice } from "@/components/dashboard/workspace-notice";
import { AppSign, atMost, Button, ButtonLink, Choice, Choices, Decide, Details, LinkBox, Row, Rows, short, Stepper, Still } from "@/design";
import { listLinks, makeLink, type Allows, type ShownLink } from "@/lib/links";
import { billingOf, inMinutes, KIND, listApps, phonesOf, why, type PhoneApp, type Phones, type Sent } from "@/lib/phones";
import type { Platform } from "@/lib/platform";
import { useLate } from "@/lib/use-late";
import { useSettled } from "@/lib/use-settled";
import { useWorkspace } from "@/lib/use-workspace";

import { Place, Whose } from "./place";
import { usePhones } from "./use-phones";

/** An app that can be shown. */
interface Its extends Sent {
  name: string;
  platform: Platform;
  more: string;
}

const day = (at: string | number) => new Date(at).toLocaleDateString(undefined, { day: "numeric", month: "long" });
const keyOf = ({ build_id, artifact }: Sent) => `${build_id}/${artifact}`;

/** All that he can show, once each: what is on his phones, then what he has shown, then what is only here. */
function appsOf(all: Phones, links: ShownLink[], here: PhoneApp[]): Its[] {
  const apps = new Map<string, Its>();
  const add = (app: Its) => {
    if (all.platforms.includes(app.platform) && !apps.has(keyOf(app))) apps.set(keyOf(app), app);
  };
  for (const p of all.phones) if (p.state !== "deleted") for (const a of p.apps ?? []) if (a.build_id) add({ ...a, name: a.app, platform: p.platform, more: `On ${p.name}` });
  for (const l of links) if (!l.over) add({ ...l, name: l.app, more: "Shown to others already" });
  for (const a of here) add({ ...a, name: a.artifact.replace(/\.(apk|zip)$/i, ""), more: `${a.sent ? "Brought" : "Built"} on ${day(a.built_at)}, for ${KIND[a.platform]}` });
  return [...apps.values()];
}

/** `app`: the one that he has chosen where he comes from. */
export function ShowApp({ app }: { app?: Partial<Sent> }) {
  const { id, error } = useWorkspace();
  if (id) return <Show key={id} workspace={id} first={app} />;
  return <Place>{error ? <div className="head"><h1>Show an app to others</h1><WorkspaceNotice error={error} /></div> : <Before />}</Place>;
}

const WHAT = "You send a link. They press once, and your app opens on a phone in their browser.";

function Before({ workspace, title = "Show an app to others", lead = WHAT, children }: { workspace?: string; title?: string; lead?: string; children?: React.ReactNode }) {
  return (
    <section className="head field night">
      <div className="in1">
        <Link className="back" href={(workspace ? phonesOf(workspace) : "/phones") as Route}>
          My phones
        </Link>
        {workspace ? <Whose workspace={workspace} /> : null}
        <h1 tabIndex={-1}>{title}</h1>
        <p className="lead" style={{ marginTop: 14 }}>
          {lead}
        </p>
        {children}
      </div>
    </section>
  );
}

function Show({ workspace, first }: { workspace: string; first?: Partial<Sent> }) {
  const { all, failed, again } = usePhones(workspace);
  const late = useLate(!all && !failed);
  /** What is not on a phone. Without an answer there is still what is on one. */
  const [rest, setRest] = React.useState<{ here: PhoneApp[]; links: ShownLink[] }>();
  React.useEffect(() => {
    let gone = false;
    const none = () => undefined;
    void Promise.all([listApps(workspace).catch(none), listLinks(workspace).catch(none)]).then(([here, links]) => !gone && setRest({ here: here?.apps ?? [], links: links?.links ?? [] }));
    return () => {
      gone = true;
    };
  }, [workspace]);
  const [chosen, setChosen] = React.useState<string>();
  /** He wants to see all of them. */
  const [looks, setLooks] = React.useState(false);
  /** What he has made. It outlives every later answer: its address comes only once. */
  const [made, setMade] = React.useState<MadeLink>();
  // Under a finger that has just chosen one stands "Make the link".
  const ready = useSettled(rest && `${chosen} ${looks}`);

  if (made) return <Made workspace={workspace} {...made} />;
  if (!all || !rest)
    return (
      <Place>
        <Before workspace={workspace}>
          {failed ? (
            <div role="alert" style={{ marginTop: 22 }}>
              <p>{failed}</p>
              <p style={{ marginTop: 14 }}>
                <Button onClick={again}>Try again</Button>
              </p>
            </div>
          ) : (
            <p role="status" className="soft" style={{ marginTop: 22 }}>
              {late ? "We cannot reach ioGrid. We try again by ourselves." : "One moment, we look for your apps."}
            </p>
          )}
        </Before>
      </Place>
    );

  const apps = appsOf(all, rest.links, rest.here);
  const wanted = first?.build_id ? apps.find((a) => a.build_id === first.build_id && (!first.artifact || a.artifact === first.artifact)) : undefined;
  const one = looks ? undefined : (apps.find((a) => keyOf(a) === chosen) ?? wanted ?? (first?.build_id || apps.length !== 1 ? undefined : apps[0]));

  if (all.platforms.length === 0)
    return (
      <Place>
        <Before workspace={workspace} title="Phones are closed for a moment." lead="So nobody could open your app now. Try again later." />
      </Place>
    );
  if (apps.length === 0)
    return (
      <Place>
        <Before workspace={workspace}>
          <p style={{ marginTop: 22 }}>You have no app here yet. Make a phone with yours, and then you can show it.</p>
          <p style={{ marginTop: 18 }}>
            <ButtonLink href={`/phones/new?${new URLSearchParams({ workspace })}`}>Make a phone</ButtonLink>
          </p>
        </Before>
      </Place>
    );
  if (!one)
    return (
      <Place>
        <Before workspace={workspace}>
          {first?.build_id && !wanted && !looks ? (
            <p role="status" className="refuse" style={{ marginTop: 22 }}>
              That app is not here any more. Take another one.
            </p>
          ) : null}
          <h2 style={{ marginTop: "2rem" }}>Which app?</h2>
          <Rows label="Which app?">
            {apps.map((a) => (
              <Row key={keyOf(a)} picture={<AppSign name={a.name} />} title={a.name} more={a.more}>
                <Button
                  small
                  look="line"
                  about={a.name}
                  onClick={() => {
                    setChosen(keyOf(a));
                    setLooks(false);
                  }}
                >
                  Show this one
                </Button>
              </Row>
            ))}
          </Rows>
        </Before>
      </Place>
    );
  return <Form key={keyOf(one)} workspace={workspace} app={one} all={all} ready={ready} onMade={setMade} onOther={apps.length > 1 ? () => setLooks(true) : undefined} />;
}

/** For how many days a link works. 0: until he ends it. */
const DAYS: [number, string][] = [
  [0, "until I end it"],
  [1, "for one day"],
  [7, "for a week"],
  [30, "for a month"],
];

function Form({ workspace, app, all, ready, onMade, onOther }: { workspace: string; app: Its; all: Phones; ready: boolean; onMade(link: MadeLink): void; onOther?(): void }) {
  const [limits, setLimits] = React.useState(false);
  const [times, setTimes] = React.useState(5);
  const [each, setEach] = React.useState(10);
  const [days, setDays] = React.useState(0);
  const [busy, setBusy] = React.useState(false);
  const [mistake, setMistake] = React.useState<string>();
  const names = React.useId();
  const until = React.useId();

  const { credit } = all;
  const price = BigInt(credit?.prices_per_minute?.[app.platform] ?? "0");
  const none = !!credit && !credit.frozen && BigInt(credit.available) < price;

  const make = async () => {
    setBusy(true);
    setMistake(undefined);
    const allows: Allows = limits ? { starts: times, max_minutes: each, ...(days && { expires_at: new Date(Date.now() + days * 24 * 60 * 60_000).toISOString() }) } : {};
    try {
      const { url } = await makeLink(workspace, app, allows);
      onMade({ url, name: app.name, platform: app.platform, limited: limits });
    } catch (e) {
      setMistake(why(e));
      setBusy(false);
    }
  };

  return (
    <Place decides>
      <section className="head field night">
        <div className="in1 two mid">
          <form
            className="npr"
            onSubmit={(e) => {
              e.preventDefault();
              if (!busy && ready) void make();
            }}
          >
            <div>
              <Link className="back" href={phonesOf(workspace) as Route}>
                My phones
              </Link>
              <Whose workspace={workspace} />
              <h1 tabIndex={-1}>Show {app.name} to others</h1>
              <p className="lead" style={{ marginTop: 14 }}>
                {WHAT}
              </p>
            </div>
            {onOther ? (
              <div className="appl">
                <AppSign name={app.name} />
                <span className="w">
                  <b>{app.name}</b>
                  <span>{app.more}</span>
                </span>
                <Button look="word" disabled={busy} onClick={onOther}>
                  Another app
                </Button>
              </div>
            ) : null}
            <Choices label="How much can they use it?">
              <Choice name={names} value="all" title="As long as they like" more="The link works until you end it." checked={!limits} disabled={busy} onChange={() => setLimits(false)} />
              <Choice name={names} value="limit" title="With a limit" more="So many times, so many minutes, until a day." checked={limits} disabled={busy} onChange={() => setLimits(true)} />
            </Choices>
            {limits ? (
              <ul className="list setl">
                <li>
                  <div className="w">
                    <b>How often can it be opened?</b>
                  </div>
                  <Stepper small of="times" value={times} min={1} max={100} onValue={setTimes} />
                  <span className="u">{times === 1 ? "time" : "times"}</span>
                </li>
                <li>
                  <div className="w">
                    <b>How long each time?</b>
                  </div>
                  <Stepper small of="minutes" value={each} min={5} max={120} step={5} onValue={setEach} />
                  <span className="u">minutes</span>
                </li>
                <li>
                  <div className="w">
                    <label htmlFor={until}>
                      <b>How long does the link work?</b>
                    </label>
                  </div>
                  <select id={until} className="inp" value={days} disabled={busy} onChange={(e) => setDays(Number(e.target.value))}>
                    {DAYS.map(([n, words]) => (
                      <option key={n} value={n}>
                        {words}
                      </option>
                    ))}
                  </select>
                </li>
              </ul>
            ) : null}
            <Decide
              has={
                price === 0n ? (
                  "You pay for each minute that they have it open."
                ) : limits ? (
                  <>
                    You pay at most <b>{short(price * BigInt(times * each))} GRID</b>
                  </>
                ) : (
                  <>
                    You pay <b>{short(price)} GRID</b> for each minute that they have it open
                  </>
                )
              }
              then={credit ? `You have ${atMost(BigInt(credit.balance))} GRID` : null}
            >
              <Button type="submit" wide busy={busy} aria-describedby="pays">
                Make the link
              </Button>
              {mistake ? (
                <p role="alert" className="mistake">
                  {mistake}
                </p>
              ) : null}
            </Decide>
            <div className="gob">
              {credit?.frozen ? <p>Your GRID cannot be used right now, so nobody can open it. Write to us, and we tell you why.</p> : null}
              {none ? (
                <p>
                  <b>You have no GRID for this now.</b> Nobody can open the link before you have some.{" "}
                  <Link className="txt" href={billingOf(workspace) as Route}>
                    Buy GRID
                  </Link>
                </p>
              ) : null}
              <p id="pays" className="small soft">
                Their minutes are paid from your balance{price > 0n ? `, ${short(price)} GRID each` : ""}.{" "}
                <b style={{ color: "var(--fg)" }}>If they only close the page, it stays open and goes on costing</b>
                {limits ? `, until the ${each} minutes are over` : ""}. My phones shows it, and you end it there. What nobody opens costs nothing.
              </p>
              <Details title="Good to know">
                <p>One person at a time can use a link. For two at the same time, make two.</p>
                <p style={{ marginTop: 8 }}>Everybody who has the link can open it, also when it is passed on.</p>
                <p style={{ marginTop: 8 }}>{MACS}</p>
              </Details>
            </div>
          </form>
          <Ticket name={app.name} platform={app.platform} more={limits ? `${inMinutes(each)} on an ${KIND[app.platform]}` : undefined} />
        </div>
      </section>
    </Place>
  );
}

const MACS = "It runs on somebody’s Mac. Every server that your app calls can see in which region that Mac stands.";

/** What they get, as a picture. */
const Ticket = ({ name, platform, more }: { name: string; platform: Platform; more?: string }) => (
  <div className="hide-m">
    <div className="ticket" aria-hidden="true">
      <span className="tk">
        <AppSign name={name} />
      </span>
      <span className="tm">
        <b>{name}</b>
        <small>{more ?? `On an ${KIND[platform]}, in the browser`}</small>
      </span>
    </div>
  </div>
);

interface MadeLink {
  /** It is a secret. It is only in the memory of this page: not in its address, and in nothing that the browser keeps. */
  url: string;
  name: string;
  platform: Platform;
  limited: boolean;
}

/** The link is made: its address stands here, once. */
function Made({ workspace, name, url, limited, platform }: MadeLink & { workspace: string }) {
  const title = React.useRef<HTMLHeadingElement>(null);
  const field = React.useRef<HTMLInputElement>(null);
  const [copied, setCopied] = React.useState<"yes" | "no">();
  // The second press of a double one was meant for "Make the link". It leads nowhere.
  const [ready, setReady] = React.useState(false);
  React.useEffect(() => {
    title.current?.focus();
    const timer = setTimeout(() => setReady(true), 1_000);
    return () => clearTimeout(timer);
  }, []);
  React.useEffect(() => {
    if (copied === "no") field.current?.select();
  }, [copied]);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(url);
      setCopied("yes");
    } catch {
      setCopied("no");
    }
  };
  const send = () =>
    navigator.share({ title: name, url }).catch((e: unknown) => {
      // He has closed the sheet of his device: that is no mistake.
      if (!(e instanceof DOMException && e.name === "AbortError")) void copy();
    });
  return (
    <Place>
      <section className="head field night">
        <div className="in1 two mid">
          <div>
            <h1 ref={title} tabIndex={-1} className="outline-none">
              Send this link.
            </h1>
            <p className="lead" style={{ margin: "0.875rem 0 1.5rem" }}>
              Whoever opens it has {name} on a phone in the browser. No account, nothing to install.
            </p>
            <LinkBox address={url.replace(/^https?:\/\//, "")}>
              <Button small onClick={() => void copy()}>
                {copied === "yes" ? "Copied" : "Copy"}
              </Button>
            </LinkBox>
            <p role="status" className={copied ? "small" : "vh"} style={{ marginTop: copied ? 10 : 0 }}>
              {copied === "yes" ? "Copied. Now send it to somebody." : copied === "no" ? "Your browser did not copy it. Mark this line and copy it yourself:" : ""}
            </p>
            {copied === "no" ? <input ref={field} className="inp" readOnly value={url} aria-label="The link" onFocus={(e) => e.target.select()} style={{ marginTop: 8 }} /> : null}
            {typeof navigator.share === "function" ? (
              <p style={{ marginTop: 18 }}>
                <Button wide onClick={() => void send()}>
                  Send
                </Button>
              </p>
            ) : null}
            <p className="small soft" style={{ marginTop: 14 }}>
              <b style={{ color: "var(--fg)" }}>Copy it now: we show it only once.</b> My phones says how often it was opened and what that cost, and ends it{limited ? " before its limit" : ""}.
            </p>
            <Still ready={ready} className="row mt-[14px]">
              <ButtonLink look="word" plain href={url} target="_blank" rel="noopener noreferrer">
                See what they see
              </ButtonLink>
              <ButtonLink look="word" href={phonesOf(workspace)}>
                Done
              </ButtonLink>
            </Still>
          </div>
          <Ticket name={name} platform={platform} />
        </div>
      </section>
    </Place>
  );
}
