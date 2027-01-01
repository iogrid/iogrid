"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { WorkspaceNotice } from "@/components/dashboard/workspace-notice";
import { VPN } from "@/content/products";
import { atMost, Button, ButtonLink, CodeLine, Decide, Device, Foot, Input, Row, Rows, Sheet, Still } from "@/design";
import { ApiError, browserApi } from "@/lib/api";
import { inTime } from "@/lib/in-time";
import { qrPath, SIZE } from "@/lib/install/qr";
import { forgetMonth, grouped, keepMonth, MOST, newCode, onMonth, paidWith, pictured, readMonth, typed, type Month } from "@/lib/month";
import { signedOut } from "@/lib/signed-out";
import { useLate } from "@/lib/use-late";
import { useSettled } from "@/lib/use-settled";
import { useWorkspace, useWorkspaceLink } from "@/lib/use-workspace";
import { isStopped, useWallet } from "@/lib/wallet";
import { give } from "./file";
import { useShop } from "./shop";
import { Title } from "./title";

const MONTHS = "/api/v1/customer/billing/vpn-months";
const GRID = 1_000_000_000n;
const TITLE = "A month of the VPN";
/** After so long we ask again when there was no answer. */
const AGAIN = 3_000;

/** The smallest whole number of GRID that is enough. */
const whole = (nano: bigint) => (nano + GRID - 1n) / GRID;

async function isPaid(workspace: string, code: string, month: number): Promise<boolean> {
  const { paid } = await inTime(
    browserApi().post<{ paid: boolean }>(`${MONTHS}/paid`, { workspace_id: workspace, paid: await paidWith(code, month) }),
  );
  return paid;
}

const silent = (e: unknown) => !(e instanceof ApiError) || e.status >= 500;

/** How many months are paid with a code. What is known already never goes back, so it begins there. */
async function count(workspace: string, { code, paid }: Month): Promise<number> {
  while (paid < MOST && (await isPaid(workspace, code, paid + 1))) paid++;
  return paid;
}

/**
 * Buys a month of the VPN from the balance, in steps: what one gets, the code, and only when somebody has it safe the
 * button that pays. The code is in this browser before it is paid, and the same month always has the same fingerprint: so
 * a second press, a closed window or a lost answer stays one month, and its code is there. `mac`: one can get the VPN
 * for a Mac.
 */
export function BuyMonth({ mac }: { mac: boolean }) {
  const { id, error } = useWorkspace();
  return id ? (
    <Mine key={id} workspace={id} mac={mac} />
  ) : (
    <Page>{error ? <WorkspaceNotice error={error} /> : <p className="soft">One moment.</p>}</Page>
  );
}

/** `decides`: a phone shows the button at its lower edge, and nothing else there. */
function Page({ title = TITLE, decides, children }: { title?: string; decides?: boolean; children: React.ReactNode }) {
  const link = useWorkspaceLink();
  return (
    <main id="page" tabIndex={-1} className={`io has-bar outline-none${decides ? " has-decide" : ""}`}>
      <section className="head">
        <div className="in1">
          <Link className="back" href={link("/balance") as Route}>
            Balance
          </Link>
          <Title>{title}</Title>
          <div data-testid="vpn-month" style={{ marginTop: "1.25rem" }}>
            {children}
          </div>
        </div>
      </section>
      <Foot />
    </main>
  );
}

function Mine({ workspace, mac }: { workspace: string; mac: boolean }) {
  const { shop, failed, again } = useShop(workspace);
  const { balance, own, again: readBalance } = useWallet();
  const link = useWorkspaceLink();
  // Undefined: not read yet.
  const [month, setMonth] = React.useState<Month | null>();
  // The code for which our service has said how many months are paid.
  const [counted, setCounted] = React.useState("");
  const [keepsNothing, setKeepsNothing] = React.useState(false);
  const [enters, setEnters] = React.useState(false);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState("");
  const [news, setNews] = React.useState("");

  React.useEffect(() => {
    const read = () => setMonth(readMonth(workspace));
    read();
    return onMonth(workspace, read);
  }, [workspace]);

  /** Keeps a change of the code that is shown. False: another tab has another one, or this browser keeps nothing. */
  const keep = React.useCallback(
    (next: Month): boolean => {
      const now = keepMonth(workspace, next);
      setKeepsNothing(!now);
      if (now) setMonth(now);
      return now?.code === next.code;
    },
    [workspace],
  );

  const unknown = month && counted !== month.code ? month : null;
  React.useEffect(() => {
    if (!unknown) return;
    let gone = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const look = async () => {
      let paid = unknown.paid;
      try {
        paid = await count(workspace, unknown);
      } catch (e) {
        if (gone) return;
        if (silent(e)) {
          timer = setTimeout(look, AGAIN);
          return;
        }
        if (e instanceof ApiError && e.status === 401) signedOut();
      }
      if (gone) return;
      if (paid > unknown.paid) keep({ ...unknown, kept: true, paid });
      setCounted(unknown.code);
    };
    void look();
    return () => {
      gone = true;
      clearTimeout(timer);
    };
  }, [unknown, workspace, keep]);
  // Perhaps it is paid, and the answer was lost: nobody may be told that it is not before we know.
  const unsure = month === undefined || (!!unknown && !unknown.paid);

  const price = shop?.vpn_month ? BigInt(shop.vpn_month) : null;
  const has = balance ? BigInt((balance.now ?? balance.books).available) : null;
  const late = useLate(unsure || (!shop && !failed));
  const ready = useSettled(unsure || !shop ? undefined : `${month?.code} ${month?.kept} ${price}`);
  const wait = (
    <p role="status" className="soft">
      {late ? "We cannot reach ioGrid. We try again by ourselves." : "One moment."}
    </p>
  );

  function make() {
    const code = newCode();
    setCounted(code); // nobody has paid with it yet
    setNews("");
    setError("");
    keep({ code, kept: false, paid: 0 });
  }

  /** Pays the first month of the code that is not paid yet. */
  async function pay() {
    if (busy || !month || !shop?.vpn_month) return;
    setBusy(true);
    setError("");
    setNews("");
    try {
      if (!keep(month)) {
        setError("This browser does not have this code any more. Nothing was paid. Load the page again.");
        return;
      }
      const paid = await count(workspace, month);
      if (paid > month.paid) {
        // In another tab, or the answer to the press before was lost.
        keep({ ...month, paid });
        readBalance();
        setNews("This was paid already. Nothing was taken a second time.");
        return;
      }
      await inTime(
        browserApi().post(MONTHS, { workspace_id: workspace, paid: await paidWith(month.code, paid + 1), most: shop.vpn_month }),
      );
      keep({ ...month, paid: paid + 1 });
      readBalance();
      if (paid) setNews("One month more is paid.");
    } catch (e) {
      if (e instanceof ApiError && e.status === 401) signedOut();
      setError(why(e));
      if (e instanceof ApiError && e.status < 500) {
        again();
        readBalance();
      }
    } finally {
      setBusy(false);
    }
  }

  function remove() {
    forgetMonth(workspace);
    setMonth(null);
    setNews("");
    setError("");
  }

  if (unsure) return <Page>{wait}</Page>;

  const stopped = !!balance && isStopped(balance);
  const few =
    price !== null && has !== null && has < price ? (
      <TooFew
        price={price}
        has={has}
        longer={!!month?.paid}
        buy={shop?.sells ? link(`/balance/buy?units=${whole(price - has)}`) : undefined}
      />
    ) : null;

  if (month?.paid) {
    return (
      <Page title="Your month is paid.">
        <Paid month={month} news={news} mac={mac} remove={remove}>
          {stopped || price === null || month.paid >= MOST ? null : (
            <Longer paid={month.paid} few={few} price={price} has={has} busy={busy} error={error} pay={pay} reset={() => setError("")} />
          )}
        </Paid>
      </Page>
    );
  }
  if (!shop && !stopped) {
    return <Page>{failed ? <p role="status" className="soft">There is no answer right now. This page keeps trying.</p> : wait}</Page>;
  }
  if (keepsNothing) {
    return (
      <Page>
        <p role="alert" className="lead">
          This browser keeps nothing, so it could lose the code of your month. Open this page in a normal window, not in a
          private one. Nothing was paid.
        </p>
      </Page>
    );
  }
  if (!month && enters) {
    return (
      <Page title="Which code do you have?">
        <Enter
          workspace={workspace}
          back={() => setEnters(false)}
          found={(found) => {
            setCounted(found.code);
            setEnters(false);
            keep(found);
          }}
        />
      </Page>
    );
  }

  // Why no month can be bought here right now.
  const no = stopped ? (
    <p role="status" className="lead">
      Your GRID cannot be used right now, so there is no month to buy until that is over.{" "}
      <Link href={"/help" as Route}>Write to us</Link>, and we tell you why.
    </p>
  ) : price === null ? (
    <p className="lead">
      {own
        ? "No month is sold right now. What is paid already stays good."
        : "No month can be bought from this balance right now. Only whoever looks after it can buy for it."}
    </p>
  ) : (
    few
  );
  const buys = no || price === null ? null : { price, left: has === null ? null : has - price };
  const sum = buys && has !== null ? { has: `You have ${atMost(has)}`, then: `then ${atMost(has - buys.price)} GRID` } : {};
  const costs = buys ? (
    <>
      <p className="h3">{atMost(buys.price)} GRID for 30 days</p>
      {buys.left === null ? null : (
        <p className="soft" style={{ marginTop: 8 }}>
          It comes from your balance. Then you have <b className="num">{atMost(buys.left)} GRID</b>.
        </p>
      )}
    </>
  ) : null;

  if (!month) {
    if (!buys) return <Page>{no}</Page>;
    return (
      <Page decides>
        <div className="two">
          <Offer mac={mac} />
          <div className="card">
            {costs}
            <Decide {...sum}>
              <Button wide onClick={make}>
                Get my code
              </Button>
            </Decide>
            <p className="small" style={{ marginTop: 12 }}>
              First you get the code of your month. Nothing is paid yet.
            </p>
            <p style={{ marginTop: 14 }}>
              <Button look="word" onClick={() => setEnters(true)}>
                I have a code already
              </Button>
            </p>
          </div>
        </div>
      </Page>
    );
  }
  return (
    <Page title={buys ? "Keep this code." : "Your code is not paid yet."} decides={!!buys}>
      <div className="two">
        <div>
          <p className="lead" style={{ marginBottom: 16 }}>
            Your devices get the month with it. We do not have it, so nobody can find it for you again.
          </p>
          <Code code={month.code} kept={month.kept} onKept={() => keep({ ...month, kept: true })} />
          <Away month={month} remove={remove} />
        </div>
        <div className="card">
          {buys ? (
            <>
              {costs}
              <Decide {...sum}>
                {month.kept ? (
                  <Still ready={ready}>
                    <p role="alert" className={error ? "mistake" : "vh"} style={error ? { marginBottom: 12 } : undefined}>
                      {error}
                    </p>
                    <Button wide busy={busy} onClick={() => void pay()}>
                      {busy ? "One moment." : `Pay ${atMost(buys.price)} GRID`}
                    </Button>
                  </Still>
                ) : (
                  <p style={{ marginTop: 8 }}>
                    <b>Copy the code first, or save it.</b> Then you pay here.
                  </p>
                )}
              </Decide>
            </>
          ) : (
            no
          )}
        </div>
      </div>
    </Page>
  );
}

/** What to say when nothing was paid. Without an answer nobody knows, and the next press is the same month. */
function why(e: unknown): string {
  if (!(e instanceof ApiError) || silent(e)) return "There is no answer right now. Press again: it stays one month.";
  switch (e.code) {
    case "insufficient_credit":
      return "Your GRID are not enough for it right now. Nothing was taken.";
    case "account_frozen":
      return "Your GRID cannot be used right now. Nothing was taken.";
    case "owner_or_admin_only":
      return "Only whoever looks after this balance can buy for it. Nothing was taken.";
    case "price_changed":
      return "A month has another price now. Nothing was taken. Look at it and press again.";
    case "not_offered":
      return "No month is sold right now. Nothing was taken.";
    case "other_content":
      return "This month was just paid from another balance. Nothing was taken from this one.";
    default:
      return `${e.message}.`.replace(/\.\.$/, ".");
  }
}

const Offer = ({ mac }: { mac: boolean }) => (
  <div>
    <p className="lead">Go online from another country, as much as you like.</p>
    <Rows label="What you get">
      <Row title="Five devices at the same time" more={mac ? "Your iPhones and your Macs, all with one code." : "All with one code."} />
      <Row title="No limit" more={`Without a month each device has ${VPN.freeGB} GB for free.`} />
      <Row title="30 days" more="They begin when the first device uses the code, and not when you pay." />
      <Row title="It does not renew itself" more="When it is over, nothing more is taken. One month more is up to you." />
    </Rows>
  </div>
);

/** `longer`: one is paid, and this is about the next. `buy`: where one buys GRID, when they are sold. */
const TooFew = ({ price, has, longer, buy }: { price: bigint; has: bigint; longer: boolean; buy?: string }) => (
  <>
    <p className={longer ? "soft" : "lead"} style={{ marginTop: longer ? 6 : 0 }}>
      {longer ? "It" : "A month"} costs {atMost(price)} GRID, and you have {atMost(has)} to use.
    </p>
    {buy ? (
      <div className="row" style={{ marginTop: longer ? 14 : 20 }}>
        <ButtonLink href={buy} look={longer ? "line" : "full"}>
          Buy GRID
        </ButtonLink>
        <p className="soft">Then come back here from your balance.</p>
      </div>
    ) : (
      <p className="soft" style={{ marginTop: 12 }}>
        GRID cannot be bought right now.
      </p>
    )}
  </>
);

/** The code with the ways to keep it. `onKept`: somebody has used one of them. */
function Code({ code, kept, onKept }: { code: string; kept: boolean; onKept?: () => void }) {
  const [said, say] = React.useState("");
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(grouped(code));
    } catch {
      return say("Your browser did not copy it. Save it as a file, or write it down.");
    }
    say("Copied. Put it where you find it again, for example with your passwords.");
    onKept?.();
  };
  const save = () => {
    give(
      "iogrid-vpn-code.txt",
      "text/plain",
      `The code of your month of the ioGrid VPN:\n\n${grouped(code)}\n\nEnter it on up to five devices. Whoever has it can use your month.\nOne month more with the same code: ${window.location.origin}/balance/vpn\n`,
    );
    say("It is among your downloads, as iogrid-vpn-code.txt.");
    onKept?.();
  };
  return (
    <>
      <div data-testid="month-code">
        <CodeLine>
          <span className="text-xl font-semibold tracking-wide">
            {grouped(code)
              .match(/[^-]+-?/g)!
              .map((part, i) => (
                <span key={i} className="inline-block">
                  {part}
                </span>
              ))}
          </span>
        </CodeLine>
      </div>
      <div className="row" style={{ marginTop: 14 }}>
        <Button small look={kept ? "line" : "full"} about="the code" onClick={() => void copy()}>
          Copy
        </Button>
        <Button small look="line" onClick={save}>
          Save as a file
        </Button>
        {kept ? null : (
          <Button
            look="word"
            onClick={() => {
              say("Good. Keep the paper.");
              onKept?.();
            }}
          >
            I wrote it down
          </Button>
        )}
      </div>
      <p role="status" className={said ? "small" : "vh"} style={{ marginTop: said ? 10 : 0 }}>
        {said}
      </p>
      <p className="small soft" style={{ marginTop: 10 }}>
        Show it only to your own devices: whoever has it can use your month.
      </p>
    </>
  );
}

/** What this browser keeps goes away again: for a computer that others use too, and for whoever wants another code. */
function Away({ month, remove }: { month: Month; remove: () => void }) {
  const [asks, setAsks] = React.useState(false);
  return (
    <div className="small soft" style={{ marginTop: 14 }}>
      <p>This browser keeps the code too. Do others use it as well?</p>
      <Button look="word" className="text-sm" onClick={() => setAsks(true)}>
        Take the code out
      </Button>
      <Sheet open={asks} title="Take the code out of this browser?" onClose={() => setAsks(false)}>
        <p style={{ marginBottom: 14 }}>We cannot give it to you again. Do you have it?{month.paid ? " Your devices keep their month." : ""}</p>
        <CodeLine>{grouped(month.code)}</CodeLine>
        <div className="row">
          <Button onClick={() => setAsks(false)}>Leave it here</Button>
          <Button
            look="line"
            onClick={() => {
              setAsks(false);
              remove();
            }}
          >
            Take it out
          </Button>
        </div>
      </Sheet>
    </div>
  );
}

/** A month from the app or from another browser. Only a code with which a month is paid is taken: a made-up one is easy to guess. */
function Enter({ workspace, back, found }: { workspace: string; back: () => void; found: (month: Month) => void }) {
  const [text, setText] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  const [mistake, setMistake] = React.useState("");
  const [asked, ask] = React.useReducer((n: number) => n + 1, 0);
  const wrong = (words: string) => {
    setMistake(words);
    ask();
  };
  async function look(e: React.FormEvent) {
    e.preventDefault();
    if (busy) return;
    const code = typed(text);
    if (!code) return wrong("A code has 20 letters and figures, in five groups.");
    setBusy(true);
    try {
      const paid = await count(workspace, { code, kept: true, paid: 0 });
      if (paid) return found({ code, kept: true, paid });
      wrong("No month is paid with this code. Look at each letter again.");
    } catch (e) {
      if (e instanceof ApiError && e.status === 401) signedOut();
      wrong("There is no answer right now. Try again in a moment.");
    } finally {
      setBusy(false);
    }
  }
  return (
    <form onSubmit={look} noValidate style={{ maxWidth: "30rem" }}>
      <Input
        label="The code of your month"
        hint="In the app you find it in the wallet, under “Use this month on another device”."
        mistake={mistake}
        asked={asked}
        value={text}
        onChange={(e) => {
          setText(e.target.value);
          setMistake("");
        }}
        autoComplete="off"
        autoCapitalize="characters"
        autoCorrect="off"
        spellCheck={false}
      />
      <div className="row" style={{ marginTop: 20 }}>
        <Button type="submit" busy={busy}>
          Use this code
        </Button>
        <Button look="word" onClick={back}>
          Back
        </Button>
      </div>
    </form>
  );
}

function Paid({ month, news, mac, remove, children }: { month: Month; news: string; mac: boolean; remove: () => void; children: React.ReactNode }) {
  const picture = qrPath(pictured(month.code));
  return (
    <>
      <p role="status" className={news ? "key" : "vh"} style={news ? { marginBottom: 16 } : undefined}>
        {news}
      </p>
      <div className="two">
        <div>
          <p className="lead" style={{ marginBottom: 16 }} data-testid="months">
            {month.paid === 1
              ? "The 30 days begin when your first device uses this code."
              : `${month.paid} months are paid with this code, one after the other.`}
          </p>
          <Code code={month.code} kept />
          {picture ? (
            // Black on white in the dark too: not every camera reads it the other way round.
            <svg viewBox={`-4 -4 ${SIZE + 8} ${SIZE + 8}`} className="mt-5 size-44 max-w-full rounded" role="img" aria-label="QR code with the code of your month">
              <path d={`M-4-4h${SIZE + 8}v${SIZE + 8}h-${SIZE + 8}z`} fill="#fff" />
              <path d={picture} fill="#000" shapeRendering="crispEdges" />
            </svg>
          ) : null}
          <Away month={month} remove={remove} />
        </div>
        <div>
          <h2 className="h3">Now use it on up to five devices</h2>
          <Rows>
            <Row
              picture={<Device os="ios" />}
              title="iPhone"
              more="Open ioGrid, then the wallet, and choose “I have a month on another device”. Scan the picture, or paste the code."
            >
              <ButtonLink look="word" href="/vpn#devices" about="for the iPhone">
                Get the app
              </ButtonLink>
            </Row>
            {mac ? (
              <Row
                picture={<Device os="mac" />}
                title="Mac"
                more="Click the sign of ioGrid at the top of the screen, and choose “I have a month on another device”. Paste the code."
              >
                <ButtonLink look="word" href="/vpn#mac" about="for the Mac">
                  Get the app
                </ButtonLink>
              </Row>
            ) : null}
          </Rows>
          <p className="soft" style={{ marginTop: 14 }}>
            Each device then shows until when your month runs.
          </p>
          <div style={{ marginTop: 28 }}>{children}</div>
        </div>
      </div>
    </>
  );
}

/** One month more with the same code. It asks once, so that nobody pays two by pressing twice. `few`: the GRID are not enough. */
function Longer({
  paid,
  few,
  price,
  has,
  busy,
  error,
  pay,
  reset,
}: {
  paid: number;
  few: React.ReactNode;
  price: bigint;
  has: bigint | null;
  busy: boolean;
  error: string;
  pay: () => Promise<void>;
  reset: () => void;
}) {
  const [asks, setAsks] = React.useState(false);
  const close = () => {
    setAsks(false);
    reset();
  };
  // That month is paid now, here or in another tab: the question was about it, and not about the one after it.
  React.useEffect(() => setAsks(false), [paid]);
  if (few) {
    return (
      <>
        <h2 className="h3">One month more</h2>
        {few}
      </>
    );
  }
  return (
    <>
      <h2 className="h3">One month more</h2>
      <p className="soft" style={{ marginTop: 6 }}>
        It goes on after the last one, with the same code. Nothing changes on your devices.
      </p>
      <p style={{ marginTop: 14 }}>
        <Button look="line" onClick={() => setAsks(true)}>
          Add a month
        </Button>
      </p>
      <Sheet open={asks} title={`Pay ${atMost(price)} GRID for one month more?`} onClose={close}>
        <p>
          {has === null ? "It comes from your balance." : `You have ${atMost(has)} GRID, and then ${atMost(has - price)}.`} It keeps the
          same code.
        </p>
        <p role="alert" className={error ? "mistake" : "vh"}>
          {error}
        </p>
        <div className="row">
          <Button onClick={close}>Not now</Button>
          <Button look="line" busy={busy} onClick={() => void pay()}>
            Pay {atMost(price)} GRID
          </Button>
        </div>
      </Sheet>
    </>
  );
}
