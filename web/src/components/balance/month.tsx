"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { WorkspaceNotice } from "@/components/dashboard/workspace-notice";
import { VPN } from "@/content/products";
import { atMost, Button, ButtonLink, CodeLine, Decide, Foot, Input, Row, Rows, Sheet, Still } from "@/design";
import { ApiError, browserApi } from "@/lib/api";
import { inTime } from "@/lib/in-time";
import { qrPath, SIZE } from "@/lib/install/qr";
import { changeMonth, forgetMonth, grouped, keepMonth, monthPlace, MOST, newCode, onMonth, paidWith, pictured, readMonth, running, typed, type Month } from "@/lib/month";
import { signedOut } from "@/lib/signed-out";
import { useLate } from "@/lib/use-late";
import { useSettled } from "@/lib/use-settled";
import { useWorkspace, useWorkspaceLink } from "@/lib/use-workspace";
import type { Here } from "@/lib/vpn";
import { isStopped, useWallet } from "@/lib/wallet";
import { give } from "./file";
import { useShop } from "./shop";
import { Title } from "./title";
import { UseIt, useWorks, worksOn, WorksToday, type Open, type Works } from "./works";

const MONTHS = "/api/v1/customer/billing/vpn-months";
const GRID = 1_000_000_000n;
const TITLE = "A month of the VPN";
/** After so long we ask again when there was no answer, and when our service does not want to be asked. */
const AGAIN = 3_000;
const SELDOM = 30_000;
/** So long after it has left a payment cannot arrive any more: the browser gives up after 20 seconds, and our services after ten more. */
const ARRIVES = 30_000;
const WE_ASK = "We ask again by ourselves, and then you see it here.";
const TOO_MANY = "Those were too many tries at once. Wait a minute, then press again.";

/** The smallest whole number of GRID that is enough. */
const whole = (nano: bigint) => (nano + GRID - 1n) / GRID;

async function isPaid(workspace: string, code: string, month: number): Promise<boolean> {
  const { paid } = await inTime(
    browserApi().post<{ paid: boolean }>(`${MONTHS}/paid`, { workspace_id: workspace, paid: await paidWith(code, month) }),
  );
  return paid;
}

const silent = (e: unknown) => !(e instanceof ApiError) || e.status >= 500;
const says = (e: unknown, status: number) => e instanceof ApiError && e.status === status;

/** How many months are paid with a code. What is known already never goes back, so it begins there. */
async function count(workspace: string, { code, paid }: Month): Promise<number> {
  while (paid < MOST && (await isPaid(workspace, code, paid + 1))) paid++;
  return paid;
}

/**
 * Buys a month of the VPN from the balance, in steps: what one gets, the code, and only when somebody has it safe the
 * button that pays. The code is in this browser before it is paid, and the same month always has the same fingerprint: so
 * a second press, a closed window or a lost answer stays one month, and its code is there. `person`: who is signed in.
 * `open`: where a month can be used. `device`: what the request said is in front of him.
 */
export function BuyMonth({ person, open, device }: { person: string; open: Open; device: Here | null }) {
  const { id, all, error } = useWorkspace();
  const works = useWorks(open, device);
  // This page has a policy of its own (src/middleware.ts), and a browser takes one only with a page that it loads. So a link
  // away from here loads the next page too, instead of changing what is in this one.
  React.useEffect(() => {
    const leave = (e: MouseEvent) => {
      if (e.target instanceof Element && e.target.closest("a[href]")) e.stopPropagation();
    };
    window.addEventListener("click", leave, true);
    return () => window.removeEventListener("click", leave, true);
  }, []);
  if (!id) return <Page>{error ? <WorkspaceNotice error={error} /> : <p className="soft">One moment.</p>}</Page>;
  const place = monthPlace(person, id);
  return <Mine key={place} place={place} workspace={id} team={all.find((w) => w.id === id && !w.own)?.name} works={works} />;
}

/** `news`: what has just happened. `decides`: a phone shows the button at its lower edge, and nothing else there. */
function Page({ title = TITLE, news = "", decides, children }: { title?: string; news?: string; decides?: boolean; children: React.ReactNode }) {
  const link = useWorkspaceLink();
  return (
    <main id="page" tabIndex={-1} className={`io has-bar outline-none${decides ? " has-decide" : ""}`}>
      <section className="head">
        <div className="in1">
          <Link className="back" href={link("/balance") as Route}>
            Balance
          </Link>
          <Title>{title}</Title>
          <div data-testid="vpn-month" className="mt-5">
            <p role="status" className={news ? "key" : "vh"} style={news ? { marginBottom: 16 } : undefined}>
              {news}
            </p>
            {children}
          </div>
        </div>
      </section>
      <Foot />
    </main>
  );
}

/** `team`: whose balance pays, when it is not his own. */
function Mine({ place, workspace, team, works }: { place: string; workspace: string; team?: string; works: Works[] }) {
  const { shop, failed, again } = useShop(workspace);
  const { balance, own, again: readBalance } = useWallet();
  const link = useWorkspaceLink();
  // Undefined: not read yet.
  const [month, setMonth] = React.useState<Month | null>();
  // The code for which our service has said how many months are paid.
  const [counted, setCounted] = React.useState("");
  // Why we do not know it, when we have asked.
  const [doubt, setDoubt] = React.useState("");
  const [keepsNothing, setKeepsNothing] = React.useState(false);
  const [enters, setEnters] = React.useState(false);
  // A payment that is on its way, with what was there before: the balance goes down before we hear that it is paid.
  const [paying, setPaying] = React.useState<{ has: bigint | null } | null>(null);
  const busy = !!paying;
  const [error, setError] = React.useState("");
  const [news, setNews] = React.useState("");

  React.useEffect(() => {
    const read = () => setMonth(readMonth(place));
    read();
    return onMonth(place, read);
  }, [place]);

  /** Keeps a code that is new here. */
  function keep(next: Month) {
    const now = keepMonth(place, next);
    setKeepsNothing(!now);
    setMonth(now);
  }

  /** Writes down what we have heard of a code. When it is not here any more, whoever has paid for it gets to read it once more. */
  const hear = React.useCallback(
    (code: string, to: Partial<Month>, words?: string) => {
      const now = changeMonth(place, code, to);
      setMonth(now);
      if (to.paid && now?.code !== code)
        setNews(`A month is paid with the code ${grouped(code)}. This browser does not keep it any more, so write it down.`);
      else if (words) setNews(words);
    },
    [place],
  );

  // Perhaps it is paid, and the answer was lost: until we know it nobody hears that it is not, and nobody pays or takes another code.
  const unknown = month && !busy && (counted !== month.code || month.sent) ? month : null;
  React.useEffect(() => {
    if (!unknown) return;
    const { code, sent } = unknown;
    let gone = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const look = async () => {
      // A no says nothing while a payment can still arrive. A clock that was put back must not make that longer.
      const sure = !sent || Math.abs(Date.now() - sent) > ARRIVES;
      let next = AGAIN;
      try {
        const paid = await count(workspace, unknown);
        if (gone) return;
        const more = paid > unknown.paid;
        if (more || sure) {
          const words = more ? (unknown.paid ? "One month more is paid." : "") : "The payment did not arrive, and nothing was taken. You can press again.";
          hear(code, { paid, kept: paid > 0, ...(sent && { sent: undefined }) }, sent ? words : "");
          setCounted(code);
          setDoubt("");
          if (sent) readBalance();
          return;
        }
        setDoubt(WE_ASK);
      } catch (e) {
        if (gone) return;
        if (says(e, 401)) return signedOut();
        setDoubt(says(e, 403) ? "Only whoever looks after this balance can see it." : WE_ASK);
        if (!silent(e)) next = SELDOM;
      }
      timer = setTimeout(look, next);
    };
    void look();
    return () => {
      gone = true;
      clearTimeout(timer);
    };
  }, [unknown, workspace, hear, readBalance]);
  const unsure = month === undefined || (!!unknown && !unknown.paid && !doubt);

  const price = shop?.vpn_month ? BigInt(shop.vpn_month) : null;
  const has = paying ? paying.has : balance ? BigInt((balance.now ?? balance.books).available) : null;
  const late = useLate(unsure || (!shop && !failed));
  const ready = useSettled(unsure || unknown || !shop ? undefined : `${month?.code} ${month?.kept} ${price}`);
  const wait = (
    <p role="status" className="soft">
      {late || doubt ? "We cannot reach ioGrid. We try again by ourselves." : "One moment."}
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
    if (busy || unknown || !month || !shop?.vpn_month) return;
    const { code } = month;
    const next = month.paid + 1;
    setPaying({ has });
    setError("");
    setNews("");
    let left = false;
    try {
      const paid = await count(workspace, month);
      if (paid >= next) {
        // In another browser, or in another tab.
        hear(code, { paid, kept: true }, "This was paid already. Nothing was taken a second time.");
        readBalance();
        return;
      }
      const body = { workspace_id: workspace, paid: await paidWith(code, next), most: shop.vpn_month };
      // Another tab pays with it at this moment. This one only asks, for a no to it must not end what the other has written down.
      const there = readMonth(place);
      if (there?.code === code && there.sent) return setMonth(there);
      // Written down before the money goes: then a page that is loaded after a lost answer knows that one may be on its way.
      const now = changeMonth(place, code, { sent: Date.now() });
      setMonth(now);
      if (now?.code !== code || !now.sent) return setNews("This browser does not keep this code any more. Nothing was paid.");
      left = true;
      const call = new AbortController();
      await inTime(browserApi().post(MONTHS, body, { signal: call.signal })).finally(() => call.abort());
      hear(code, { paid: next, kept: true, sent: undefined }, next > 1 ? "One month more is paid." : "");
      readBalance();
    } catch (e) {
      if (!silent(e)) {
        // What stands there when nothing has left here belongs to another tab.
        if (left) hear(code, { sent: undefined });
        if (says(e, 401)) return signedOut();
        if (e instanceof ApiError && e.code === "other_content") {
          // So it is paid: the page asks, and shows it.
          setNews(why(e));
          setCounted("");
        } else setError(why(e));
        again();
        readBalance();
      } else if (!left) {
        setError("There is no answer right now. Nothing was paid. Press again in a moment.");
      } else {
        const now = readMonth(place);
        setMonth(now);
        setDoubt(WE_ASK);
        if (now?.code !== code)
          setNews(`We do not know whether the code ${grouped(code)} is paid, and this browser does not keep it any more. Write it down, and enter it here in a minute.`);
      }
    } finally {
      setPaying(null);
    }
  }

  function remove() {
    const now = readMonth(place);
    // Another tab pays with it at this moment.
    if (now?.sent) return setMonth(now);
    forgetMonth(place);
    setMonth(null);
    setNews("");
    setError("");
  }

  if (unsure) return <Page news={news}>{wait}</Page>;

  const from = team ? `the balance of ${team}` : "your balance";
  const stopped = !!balance && isStopped(balance);
  const few =
    price !== null && has !== null && has < price ? (
      <TooFew
        price={price}
        has={has}
        team={team}
        longer={!!month?.paid}
        buy={shop?.sells ? link(`/balance/buy?units=${whole(price - has)}`) : undefined}
      />
    ) : null;
  const onItsWay = busy || !!month?.sent;

  if (month?.paid) {
    return (
      <Page title={isOver(month) ? "Your month may be over." : "Your month is paid."} news={news}>
        <Paid month={month} works={works} remove={onItsWay ? undefined : remove}>
          {unknown?.sent ? (
            <>
              <h2 className="h3">One month more</h2>
              <p role="status" className="soft" style={{ marginTop: 6 }}>
                There was no answer, so we do not know yet whether it is paid. {doubt || WE_ASK}
              </p>
            </>
          ) : stopped || price === null || month.paid >= MOST ? null : unknown ? (
            wait
          ) : (
            <Longer
              key={month.paid} // the question was about this month, and not about the one after it
              team={team}
              few={few}
              price={price}
              has={has}
              busy={busy}
              error={error}
              pay={pay}
              reset={() => setError("")}
            />
          )}
        </Paid>
      </Page>
    );
  }
  const code = month ? (
    <div>
      <p className="lead" style={{ marginBottom: 16 }}>
        Your devices get the month with it. We do not have it, so nobody can find it for you again.
      </p>
      <Code code={month.code} kept={month.kept} onKept={() => hear(month.code, { kept: true })} />
      {onItsWay || unknown ? null : <Away month={month} remove={remove} />}
    </div>
  ) : null;
  if (unknown) {
    return (
      <Page title="Keep this code." news={news}>
        <div className="two">
          {code}
          <div className="card">
            <h2 className="h3">We do not know yet whether this code is paid.</h2>
            <p role="status" className="soft" style={{ marginTop: 8 }}>
              {unknown.sent ? "There was no answer to your payment. " : ""}
              {doubt}
            </p>
          </div>
        </div>
      </Page>
    );
  }
  if (!shop && !stopped) {
    return <Page news={news}>{failed ? <p role="status" className="soft">There is no answer right now. This page keeps trying.</p> : wait}</Page>;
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
      <Page title="Which code do you have?" news={news}>
        <Enter
          workspace={workspace}
          back={() => setEnters(false)}
          found={(found) => {
            setCounted(found.code);
            setNews("");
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
      {team ? `The GRID of ${team}` : "Your GRID"} cannot be used right now, so there is no month to buy until that is over.{" "}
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
  const sum = buys && has !== null ? { has: `${team ? `${team} has` : "You have"} ${atMost(has)}`, then: `then ${atMost(has - buys.price)} GRID` } : {};
  const costs = buys ? (
    <>
      <p className="h3">{atMost(buys.price)} GRID for 30 days</p>
      <p className="soft" style={{ marginTop: 8 }}>
        {/* Only whoever shares their internet gets a month for nothing (docs/adr/0033). */}
        {buys.price === 0n ? "You share your internet, so this month costs you nothing." : `It comes from ${from}.`}
        {buys.left === null || buys.price === 0n ? null : (
          <>
            {" "}
            Then {team ? "it has" : "you have"} <b className="num">{atMost(buys.left)} GRID</b>.
          </>
        )}
      </p>
    </>
  ) : null;

  if (!month) {
    // Paid from this balance with a code that is not in this browser: nobody shall pay a second one because of that.
    const elsewhere = running(null, balance?.books.lines ?? []) ? (
      <p data-testid="elsewhere">
        <b>A month is paid from {from} already.</b> Its code is in the browser that paid it. Open this page there, or enter the code here.
      </p>
    ) : null;
    const enter = (
      <Button look={buys ? "full" : "word"} busy={busy} onClick={() => setEnters(true)}>
        I have a code already
      </Button>
    );
    if (!buys) {
      return (
        <Page news={news}>
          {elsewhere ? (
            <div style={{ marginBottom: 28 }}>
              {elsewhere}
              {enter}
            </div>
          ) : null}
          {few && !stopped ? <WorksToday works={works} /> : null}
          {no}
          {price === null && !stopped ? (
            <>
              <p className="soft" style={{ margin: "10px 0 20px" }}>
                {VPN.freeGB} GB a month are free on each of your devices.
              </p>
              <ButtonLink href={VPN.page}>See the VPN</ButtonLink>
            </>
          ) : null}
        </Page>
      );
    }
    return (
      <Page decides news={news}>
        <div className="two">
          <Offer works={works} />
          <div className="card">
            {elsewhere ? <div style={{ marginBottom: 20 }}>{elsewhere}</div> : null}
            {costs}
            <Decide {...sum}>
              {/* Whoever has a code must not buy a second one, because that button is the bright one. */}
              <div className="either">
                <Button busy={busy} onClick={make}>
                  Get my code
                </Button>
                {enter}
              </div>
            </Decide>
            <p className="small" style={{ marginTop: 12 }}>
              First you get the code of your month. Nothing is paid yet.
            </p>
          </div>
        </div>
      </Page>
    );
  }
  return (
    <Page title={buys || busy ? "Keep this code." : "Your code is not paid yet."} news={news} decides={!!buys}>
      <div className="two">
        {code}
        <div className="card">
          {buys ? (
            <>
              {costs}
              <p className="soft" style={{ marginTop: 8 }} data-testid="works">
                {worksOn(works)}
              </p>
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
          ) : busy ? (
            <p role="status" className="soft">
              One moment.
            </p>
          ) : (
            no
          )}
        </div>
      </div>
    </Page>
  );
}

/** From then on all that is paid here can be over. Only a device knows when it really is. */
const isOver = (month: Month) => !!month.until && month.until < Date.now();

/** What to say when our service has refused, so that nothing was paid. */
function why(e: unknown): string {
  if (!(e instanceof ApiError)) return "";
  if (e.status === 429) return `${TOO_MANY} Nothing was taken.`;
  switch (e.code) {
    case "insufficient_credit":
      return "The GRID are not enough for it right now. Nothing was taken.";
    case "account_frozen":
      return "These GRID cannot be used right now. Nothing was taken.";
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

const Offer = ({ works }: { works: Works[] }) => (
  <div>
    <p className="lead mb-5">Go online from another country, as much as you like.</p>
    <WorksToday works={works} />
    <h2 className="h3 mt-6">What you get</h2>
    <Rows label="What you get">
      <Row title="Five devices at the same time" more="All with one code." />
      <Row title="No limit" more={`Without a month each device has ${VPN.freeGB} GB for free.`} />
      <Row title="30 days" more="They begin when the first device uses the code, and not when you pay." />
      <Row title="It does not renew itself" more="When it is over, nothing more is taken. One month more is up to you." />
    </Rows>
  </div>
);

/** `longer`: one is paid, and this is about the next. `buy`: where one buys GRID, when they are sold. */
const TooFew = ({ price, has, team, longer, buy }: { price: bigint; has: bigint; team?: string; longer: boolean; buy?: string }) => (
  <>
    <p className={longer ? "soft" : "lead"} style={{ marginTop: longer ? 6 : 0 }}>
      {longer ? "It" : "A month"} costs {atMost(price)} GRID, and {team ? `${team} has` : "you have"} {atMost(has)} to use.
    </p>
    {buy ? (
      <div className="row" style={{ marginTop: longer ? 14 : 20 }}>
        <ButtonLink href={buy} look={longer ? "line" : "full"}>
          Buy GRID
        </ButtonLink>
        <p className="soft">Then come back here from {team ? "its" : "your"} balance.</p>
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
  const [saved, setSaved] = React.useState(false);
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
    // A browser inside an app can drop a file without a word, so only whoever has seen it says that it is there.
    setSaved(true);
    say("Look among your downloads for iogrid-vpn-code.txt.");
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
              say(saved ? "Good. Keep the file." : "Good. Keep the paper.");
              onKept?.();
            }}
          >
            {saved ? "The file is there" : "I wrote it down"}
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
      wrong(says(e, 429) ? TOO_MANY : "There is no answer right now. Try again in a moment.");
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

/** `remove`: not there while nobody may take the code out. */
function Paid({ month, works, remove, children }: { month: Month; works: Works[]; remove?: () => void; children: React.ReactNode }) {
  const picture = qrPath(pictured(month.code));
  const one = month.paid === 1;
  return (
    <>
      <div className="two">
        <div>
          <p className="lead" style={{ marginBottom: 16 }} data-testid="months">
            {one ? "The 30 days begin when your first device uses this code." : `${month.paid} months are paid with this code, one after the other.`}
            {isOver(month) ? ` ${one ? "It was paid more than 30 days ago." : "The last one may have ended."} Your devices show until when it runs.` : null}
          </p>
          <Code code={month.code} kept />
          {picture ? (
            // Black on white in the dark too: not every camera reads it the other way round.
            <svg viewBox={`-4 -4 ${SIZE + 8} ${SIZE + 8}`} className="mt-5 size-44 max-w-full rounded" role="img" aria-label="QR code with the code of your month">
              <path d={`M-4-4h${SIZE + 8}v${SIZE + 8}h-${SIZE + 8}z`} fill="#fff" />
              <path d={picture} fill="#000" shapeRendering="crispEdges" />
            </svg>
          ) : null}
          {remove ? <Away month={month} remove={remove} /> : null}
        </div>
        <div>
          <h2 className="h3">Now use it on up to five devices</h2>
          <UseIt works={works} />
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
  team,
  few,
  price,
  has,
  busy,
  error,
  pay,
  reset,
}: {
  team?: string;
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
        If the last one still runs, it goes on after that. The code stays the same, so nothing changes on your devices.
      </p>
      <p style={{ marginTop: 14 }}>
        <Button look="line" onClick={() => setAsks(true)}>
          Add a month
        </Button>
      </p>
      <Sheet open={asks} title={`Pay ${atMost(price)} GRID for one month more?`} onClose={close}>
        <p>
          {team ? `It comes from the balance of ${team}. ` : has === null ? "It comes from your balance. " : ""}
          {has === null ? "" : `${team ? "It has" : "You have"} ${atMost(has)} GRID, and then ${atMost(has - price)}. `}
          The code stays the same.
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
