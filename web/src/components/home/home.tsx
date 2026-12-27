"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { WorkspaceNotice } from "@/components/dashboard/workspace-notice";
import { useInSight, useMe } from "@/components/layout/frame";
import { title, whenLine } from "@/components/balance/lines";
import {
  atMost, Button, ButtonLink, Flow, Foot, Ledger, Name, News, Phone, PhoneCard, PLACES, Plate, Rate, Section, Shelf, Stage, TopLine, useSay,
  type LedgerLine, type StageSide,
} from "@/design";
import { phoneWindow } from "@/lib/demo/own-window";
import { Headline, PauseButton, Picture } from "@/components/macs/parts";
import type { HomeMac } from "@/lib/home/answer";
import { allMacs, count, earns, inTrouble, macSays, macsSay, shareOf } from "@/lib/home/macs";
import { usePauses, type Pauses } from "@/lib/home/use-pauses";
import { useShape } from "@/lib/home/shape";
import { inOrder, isOpen, phoneSays } from "@/lib/home/words";
import { useApart } from "@/lib/home/apart";
import { goes as earnedGoes, useAsks } from "@/lib/home/keep";
import { aboutOf, clock, goToPhone, minutePrice, namesOn, needsTokens, pausePhone, pausesHere, why, type Phone as MyPhone } from "@/lib/phones";
import { useLate } from "@/lib/use-late";
import { useWorkspace, useWorkspaceLink } from "@/lib/use-workspace";
import { isStopped, sumOf, total, useWallet, type Wallet } from "@/lib/wallet";

/** Where a new Mac and a new phone begin. */
const NEW_MAC = `${PLACES.macs}/new`;

/** Home: what comes in, what I have, what goes out. */
export function Home() {
  const { id, error } = useWorkspace();
  if (!id && error) {
    return (
      <main id="page" tabIndex={-1} className="mx-auto max-w-3xl px-5 pb-32 pt-28 outline-none">
        <h1 className="sr-only">Home</h1>
        <WorkspaceNotice error={error} />
      </main>
    );
  }
  return <Mine key={id ?? ""} workspace={id ?? ""} />;
}

function Mine({ workspace }: { workspace: string }) {
  const me = useMe();
  const read = useWallet();
  const link = useWorkspaceLink();
  const plate = React.useRef<HTMLElement>(null);
  useInSight(plate);
  const { all } = useWorkspace();
  const phones = usePhones(workspace, read);
  const pauses = usePauses(read);

  const none = read.macs?.length === 0 && phones.list?.length === 0;
  const open = phones.list?.filter(isOpen) ?? [];
  const working = pauses.macs?.filter((m) => m.state === "works") ?? [];
  const on = working.length + open.length;
  const left = comes({ ...read, macs: pauses.macs }, none, on > 1 ? null : pauses);
  const right = goes({ read, phones, workspace, none, link });
  const { stage, last } = useShape(read.macs && phones.list ? (left.folded ? "in" : right.folded ? "out" : null) : undefined);
  const pauseAll = () => {
    if (open.length) phones.pause(open);
    if (working.length) pauses.press(working, true);
  };
  return (
    <main id="page" tabIndex={-1} className="io has-bar outline-none">
      <h1 className="sr-only">Home</h1>
      <TopLine me={me} left={ink(left)} right={ink(right)} />
      <Stage ref={stage} in={left} out={right} busy={read.loading} last={last}>
        <Have
          ref={plate}
          read={read}
          whose={all.length > 1 ? <Whose workspace={workspace} /> : undefined}
          below={
            on > 1 ? (
              <>
                <span>{count(on)} things are on.</span>
                {open.every((p) => p.stays) ? (
                  <Button look="word" busy={phones.busy || pauses.busy.length > 0} onClick={pauseAll}>
                    {working.length ? "Pause all" : "Pause all phones"}
                  </Button>
                ) : null}
              </>
            ) : undefined
          }
        />
      </Stage>
      {none ? <Together /> : null}
      <Last read={read} href={link(PLACES.balance)} />
      <Foot />
    </main>
  );
}

/** What the words of a place are written in: the line at the top stands on it. */
function ink({ tone, on }: StageSide): string | undefined {
  if (!on) return undefined;
  return tone === "sun" ? "#0E1A1E" : "#fff";
}

// ---- the balance -----------------------------------------------------------

const Have = React.forwardRef<HTMLElement, { read: Wallet; whose?: React.ReactNode; below?: React.ReactNode }>(function Have({ read, whose, below }, ref) {
  const link = useWorkspaceLink();
  const sum = sumOf(read);
  const apart = useApart(read, sum);
  const [asks, leave] = useAsks(sum.earned === undefined || read.failed ? undefined : read.earnings?.goes_to);
  const late = useLate(read.loading);
  const lines = read.balance?.books.lines ?? [];
  const given = lines.some((l) => l.kind === "grant");
  const test = lines.some((l) => l.test) || (read.earnings !== null && read.earnings.network !== "mainnet-beta");
  const has = read.balance ? total(read.balance) : null;
  const stopped = !!read.balance && isStopped(read.balance);
  return (
    <Plate
      ref={ref}
      href={link(PLACES.balance)}
      balance={sum.all}
      loading={read.loading}
      whose={whose}
      testMoney={test}
      bought={sum.bought}
      earned={sum.earned}
      boughtWord={given ? "bought or given" : "bought"}
      coming={sum.coming}
      comingTo={read.earnings?.goes_to === "wallet" ? "to your wallet" : undefined}
      actions={
        stopped ? undefined : (
          <>
            <ButtonLink look="line" small href={link("/balance/buy")}>
              Buy
            </ButtonLink>
            <ButtonLink look="line" small href={link("/balance/send")}>
              Send
            </ButtonLink>
          </>
        )
      }
      below={asks ? <Keep macs={read.macs?.length ?? 0} leave={leave} again={read.again} /> : below}
    >
      {stopped ? (
        <p className="eq" role="status">
          Your GRID cannot be used right now. <Link href={PLACES.help as Route}>Write to us</Link>, and we tell you why.
        </p>
      ) : null}
      {read.loading ? (
        late ? <p className="eq">We cannot reach ioGrid. We try again by ourselves.</p> : null
      ) : has === null ? (
        <p className="eq" role="status">
          Your balance does not answer right now. Your GRID are safe, and we ask again.
        </p>
      ) : sum.all === null ? (
        <>
          <p className="eq">
            <b>{atMost(has)}</b> bought
          </p>
          <p className="eq" role="status">
            What your Mac earned does not answer right now, so there is no sum. Nothing of it is lost, and we ask again.
          </p>
        </>
      ) : read.failed && read.at ? (
        <p className="eq" role="status">
          This was so at {clock(read.at)}. We cannot reach ioGrid right now, and try again.
        </p>
      ) : sum.all === 0n ? (
        <p className="eq">Nothing yet.</p>
      ) : apart && !asks ? (
        <p className="eq">What is on its way stands apart from now on, so the number is smaller. Nothing is lost.</p>
      ) : null}
    </Plate>
  );
});

/** Once, for whoever has a wallet: what he earns can stay here, and then it pays for his phones. */
function Keep({ macs, leave, again }: { macs: number; leave: () => void; again: () => void }) {
  const say = useSay();
  const [state, setState] = React.useState<"" | "busy" | "failed">("");
  const keep = async () => {
    setState("busy");
    try {
      await earnedGoes("balance");
      say("From now on they come here. What is in your wallet stays there.");
      again();
    } catch {
      setState("failed");
    }
  };
  return (
    <div className="askp">
      <p>
        <b>{macs > 1 ? "Your Macs’ GRID go to your wallet." : "Your Mac’s GRID go to your wallet."}</b> Keep them here, so that you can use them?
      </p>
      <div className="row">
        <Button small busy={state === "busy"} onClick={keep}>
          Keep them here
        </Button>
        <Button
          look="word"
          onClick={() => {
            leave();
            say("They go on to your wallet. You can change it on the page of your balance.");
          }}
        >
          Leave it
        </Button>
      </div>
      {state === "failed" ? <p role="alert">That did not work. Nothing was changed. Please try again.</p> : null}
    </div>
  );
}

/** After 8 seconds without an answer that is said. */

/** Whoever has more than one balance: my own, and the one of each team. */
function Whose({ workspace }: { workspace: string }) {
  const { all } = useWorkspace();
  return (
    <nav aria-label="Workspace" className="flex flex-wrap justify-center gap-x-4">
      {all.map((w) => (
        <Link
          key={w.id}
          href={`${PLACES.home}?${new URLSearchParams({ workspace: w.id })}` as Route}
          aria-current={w.id === workspace ? "true" : undefined}
          className={w.id === workspace ? "py-2 font-semibold no-underline" : "py-2 underline underline-offset-4"}
        >
          {w.own ? "My own" : w.name}
        </Link>
      ))}
    </nav>
  );
}

// ---- what comes in ---------------------------------------------------------

const Fold = ({ href, title, word }: { href: string; title: string; word: string }) => (
  <Link className="foldl" href={href as Route}>
    <b>{title}</b> <u>{word}</u>
  </Link>
);

/** Whole on a computer, one line on a mobile: whoever has neither came for the phone more often. */
const onMobile = (short: React.ReactNode, long: React.ReactNode) => (
  <>
    <div className="only-m">{short}</div>
    <div className="hide-m">{long}</div>
  </>
);

/** `pauses`: null while two things are on, for then all of them are paused at once, in the middle. */
function comes(read: Wallet, none: boolean, pauses: Pauses | null): StageSide {
  const { macs, loading, own } = read;
  if (loading) return { tone: "sun", children: null };
  if (!own && macs?.length) return { tone: "sun", folded: true, children: <Fold href={PLACES.home} title="Macs earn for your own balance." word="See my own" /> };
  if (!macs) {
    return {
      tone: "sun",
      children: (
        <>
          <News href={PLACES.macs}>Your Macs</News>
          <p className="what">They do not answer right now. We ask again.</p>
        </>
      ),
    };
  }
  if (macs.length === 0) {
    if (!none) return { tone: "sun", folded: true, children: <Fold href={NEW_MAC} title="No Mac yet." word="Let one earn" /> };
    return {
      tone: "sun",
      fresh: true,
      children: onMobile(
        <Fold href={NEW_MAC} title="Have a Mac?" word="Let it earn" />,
        <>
          <News>Let a Mac earn.</News>
          <p className="big">A Mac with an Apple chip runs phones and builds apps for others while you do not need it.</p>
          <div className="acts row">
            <ButtonLink href={NEW_MAC}>Connect a Mac</ButtonLink>
          </div>
        </>,
      ),
    };
  }
  return macs.length === 1 ? oneMac(macs[0]!, read, pauses) : manyMacs(macs, read);
}

function oneMac(m: HomeMac, read: Wallet, pauses: Pauses | null): StageSide {
  const says = macSays(m);
  const on = earns(m);
  const brought = shareOf(m.now, read.earnings?.share);
  const page = `${PLACES.macs}/${m.id}`;
  return {
    tone: inTrouble(m) ? "bad" : "sun",
    on,
    children: (
      <>
        <News href={page}>
          <Headline mac={m} />
        </News>
        {m.mac ? (
          <div className="lane">
            <span className="macl">
              <Picture mac={m} width={214} />
            </span>
            <Flow kind="i" on={on} />
          </div>
        ) : null}
        {brought > 0n ? (
          <Rate nano={brought} per="so far">
            {says.text}
          </Rate>
        ) : (
          <p className="what">{says.text}</p>
        )}
        <div className="acts row">
          {says.step ? (
            <ButtonLink look="line" small href={page}>
              {says.step}
            </ButtonLink>
          ) : pauses ? (
            <PauseButton mac={m} pauses={pauses} look="line" small />
          ) : null}
        </div>
      </>
    ),
  };
}

function manyMacs(macs: HomeMac[], read: Wallet): StageSide {
  const on = macs.some(earns);
  const brought = shareOf(macs.flatMap((m) => m.now), read.earnings?.share);
  const trouble = macs.filter(inTrouble);
  const shown = [...macs.filter(earns), ...macs.filter((m) => !earns(m))].slice(0, 3);
  return {
    tone: "sun",
    on,
    children: (
      <>
        <News href={PLACES.macs}>{macsSay(macs)}</News>
        <div className="lane">
          <span className="macl" style={{ display: "flex", gap: 10, alignItems: "end" }}>
            {shown.map((m) => (
              <Picture key={m.id} mac={m} width={86} />
            ))}
          </span>
          <Flow kind="i" on={on} />
        </div>
        {brought > 0n ? <Rate nano={brought} per="so far" /> : null}
        {trouble.slice(0, 2).map((m) => (
          <p key={m.id} className="what">
            <Link href={`${PLACES.macs}/${m.id}` as Route}>
              <b>{m.name}</b> {macSays(m).is}
            </Link>
          </p>
        ))}
        <div className="acts row">
          <ButtonLink look="line" small href={PLACES.macs}>
            All {macs.length} {allMacs(macs) ? "Macs" : "computers"}
          </ButtonLink>
        </div>
      </>
    ),
  };
}

// ---- what goes out ---------------------------------------------------------

interface MyPhones {
  /** Null: not known. */
  list: MyPhone[] | null;
  busy: boolean;
  pause: (phones: MyPhone[]) => void;
}

/** The phones, and "Pause": the phone is paused at once here, and open again when the service says no. */
function usePhones(workspace: string, read: Wallet): MyPhones {
  const say = useSay();
  const [pausing, setPausing] = React.useState<string[]>([]);
  const [busy, setBusy] = React.useState(false);
  const { again } = read;
  const known = read.phones?.phones;
  // The answer has it now: from then on it counts, and not what was pressed here.
  React.useEffect(() => {
    setPausing((ids) => (ids.some((id) => !known?.find((p) => p.id === id && isOpen(p))) ? ids.filter((id) => known?.find((p) => p.id === id && isOpen(p))) : ids));
  }, [known]);
  const list = known ? inOrder(known.map((p) => (pausing.includes(p.id) && isOpen(p) ? { ...p, state: "saving" as const } : p))) : null;
  const pause = async (phones: MyPhone[]) => {
    const ids = phones.map((p) => p.id);
    setBusy(true);
    setPausing((was) => [...was, ...ids]);
    ids.forEach(pausesHere);
    const done = await Promise.allSettled(ids.map((id) => pausePhone(workspace, id)));
    const failed = done.flatMap((d, i) => (d.status === "rejected" ? [{ id: ids[i]!, reason: d.reason as unknown }] : []));
    setPausing((was) => was.filter((id) => !failed.some((f) => f.id === id)));
    setBusy(false);
    say(failed[0] ? why(failed[0].reason) : phones.length === 1 ? `${phones[0]!.name} is paused.` : `${count(phones.length)} phones are paused.`);
    again();
  };
  return { list, busy, pause: (phones) => void pause(phones) };
}

function goes({ read, phones, workspace, none, link }: { read: Wallet; phones: MyPhones; workspace: string; none: boolean; link: (href: string) => string }): StageSide {
  const { list } = phones;
  const all = link(PLACES.phones);
  if (read.loading) return { tone: "night", children: null };
  if (!list) {
    return {
      tone: "night",
      children: (
        <>
          <News href={all}>Your phones</News>
          <p className="what">
            {read.missing.phones === "refused"
              ? "Only an owner or admin of this workspace uses its phones, because they cost GRID."
              : "They do not answer right now. They are not lost, and we ask again."}
          </p>
        </>
      ),
    };
  }
  if (list.length === 0) {
    const has = read.balance !== null && total(read.balance) > 0n;
    if (!none) return { tone: "night", folded: true, children: <Fold href={all} title="No phone yet." word={has ? "Open one with what you have" : "See what one costs"} /> };
    return {
      tone: "night",
      fresh: true,
      children: (
        <>
          <News>Open a phone.</News>
          <p className="big">An iPhone or an Android phone, here in your browser, with your own app on it if you like.</p>
          <div className="acts row">
            <ButtonLink href={all}>{has ? "Open a phone" : "See what one costs"}</ButtonLink>
          </div>
        </>
      ),
    };
  }
  const open = list.filter(isOpen);
  const first = list[0]!;
  const shown = list.slice(0, Math.max(2, Math.min(open.length, 4)));
  const news =
    open.length > 1 ? (
      `${count(open.length)} phones are open.`
    ) : open.length === 1 || list.length === 1 ? (
      <>
        <Name>{first.name}</Name> {isOpen(first) ? (phoneSays(first) === "Open" ? "is open." : "is starting.") : first.state === "saving" ? "is being saved." : "is paused."}
      </>
    ) : (
      "Your phones are paused."
    );
  const cost = open.length === 1 ? first.cost : undefined;
  const price = cost && !cost.free ? BigInt(cost.first_minutes_left > 0 ? cost.price_per_minute : cost.low_price_per_minute) : 0n;
  return {
    tone: "night",
    on: open.length > 0,
    children: (
      <>
        <News href={all}>{news}</News>
        <div className="lane">
          <Flow kind="o" on={open.length > 0} />
          <Shelf label="My phones">
            {shown.map((p, i) => (
              <OnePhone key={p.id} phone={p} apart={i === 0}>
                <GoIn phone={p} workspace={workspace} read={read} />
              </OnePhone>
            ))}
          </Shelf>
        </div>
        {price > 0n && cost ? <Rate nano={-price}>{minutePrice(cost)}.</Rate> : null}
        <div className="acts row under">
          <span className="only-m">
            <GoIn phone={first} workspace={workspace} read={read} />
          </span>
          {open.length === 1 && first.stays ? (
            <Button look="line" small about={first.name} busy={phones.busy} onClick={() => phones.pause([first])}>
              Pause
            </Button>
          ) : null}
          <ButtonLink look="word" href={all}>
            {list.length > shown.length ? `All ${list.length} phones` : "My phones"}
          </ButtonLink>
        </div>
      </>
    ),
  };
}

/** `apart`: on a mobile its button stands below the headline already. */
function OnePhone({ phone, apart, children }: { phone: MyPhone; apart: boolean; children: React.ReactNode }) {
  const { name, platform } = phone;
  return (
    <PhoneCard
      name={name}
      says={phoneSays(phone)}
      picture={<Phone kind={platform === "android" ? "android" : "ios"} size={3} state={isOpen(phone) ? "open" : "paused"} apps={namesOn(phone)} />}
    >
      {apart ? <span className="hide-m grid">{children}</span> : children}
    </PhoneCard>
  );
}

/** The one button that opens a phone, or leads into the one that is open. With too little for a minute it leads to its page, where paying opens it. */
function GoIn({ phone, workspace, read }: { phone: MyPhone; workspace: string; read: Wallet }) {
  const { id, name } = phone;
  const open = isOpen(phone);
  if (!open && needsTokens(phone, read.phones?.credit)) {
    return (
      <ButtonLink small href={aboutOf(workspace, id)} about={name}>
        Buy to open
      </ButtonLink>
    );
  }
  return (
    <Button small about={name} disabled={phone.state === "saving"} onClick={() => goToPhone(workspace, id, open, (own) => phoneWindow("", own))}>
      {open ? "Go in" : "Open"}
    </Button>
  );
}

// ---- below -----------------------------------------------------------------

/** For whoever has nothing yet: the one idea, in three lines. */
const Together = () => (
  <Section title="How it hangs together">
    <ul className="list" aria-label="How it hangs together">
      <li className="stk1">
        <div className="w">
          <b>A Mac earns GRID</b>
          <span>while others open phones on it or build apps on it.</span>
        </div>
      </li>
      <li className="stk1">
        <div className="w">
          <b>You have one balance</b>
          <span>for what you bought and for what you earned. It is test money today, and has no value outside of ioGrid.</span>
        </div>
      </li>
      <li className="stk1">
        <div className="w">
          <b>A phone uses GRID</b>
          <span>while it is open. Paused, it costs nothing for its minutes.</span>
        </div>
      </li>
    </ul>
  </Section>
);

/** The last five lines of the books. What is not in them yet is not here. */
function Last({ read, href }: { read: Wallet; href: string }) {
  const lines = read.balance?.books.lines ?? [];
  if (lines.length === 0) return null;
  const shown: LedgerLine[] = lines.slice(0, 5).map((l) => {
    const [name, more] = title(l);
    return { id: String(l.id), amount: BigInt(l.amount), then: null, title: name, more, when: whenLine(l) };
  });
  return (
    <Section
      title="In and out"
      more={
        <Link className="t" href={href as Route}>
          All of it
        </Link>
      }
    >
      <Ledger lines={shown} />
    </Section>
  );
}
