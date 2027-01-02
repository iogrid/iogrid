"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { WorkspaceNotice } from "@/components/dashboard/workspace-notice";
import { useFirstStep, type FirstStep, type Packages } from "@/components/home/first-step";
import { KINDS } from "@/components/home/kinds";
import { Services } from "@/components/home/services";
import { SIGNS } from "@/components/home/signs";
import { Globe, HowMany, LivePlaces } from "@/outside/world/world";
import { useAdmin, useInSight, useMe } from "@/components/layout/frame";
import { title, whenLine } from "@/components/balance/lines";
import {
  atMost, Button, ButtonLink, Foot, Ledger, Name, News, Device, PhoneCard, PLACES, Plate, Rate, Section, Shelf, signed, TopLine, useSay,
  type LedgerLine,
} from "@/design";
import { PlusSign } from "@/design/icons";
import { phoneWindow } from "@/lib/demo/own-window";
import { Headline, PauseButton, Picture } from "@/components/macs/parts";
import type { HomeMac } from "@/lib/home/answer";
import { addedThisMonth } from "@/lib/home/came";
import { brief, count, earns, inTrouble, macSays, macsSay, shareOf } from "@/lib/home/macs";
import { useRoom } from "@/lib/home/room";
import { usePauses, type Pauses } from "@/lib/home/use-pauses";
import { inOrder, isOpen, phoneSays } from "@/lib/home/words";
import { useApart } from "@/lib/home/apart";
import { goes as earnedGoes, useAsks } from "@/lib/home/keep";
import { aboutOf, clock, goToPhone, howLongSo, needsTokens, pausePhone, pausesHere, why, type Phone as MyPhone } from "@/lib/phones";
import { COMING, SERVICES, type Service } from "@/lib/services";
import { useLate } from "@/lib/use-late";
import { useChosenWorkspace, useWorkspace, useWorkspaceLink } from "@/lib/use-workspace";
import { cn } from "@/lib/utils";
import type { Here } from "@/lib/vpn";
import { isStopped, sumOf, total, useWallet, type Wallet } from "@/lib/wallet";
import type { Told } from "@/outside/actions";

/** Where a new Mac and a new phone begin. */
const NEW_MAC = `${PLACES.macs}/new`;

/** `tellMe`: the step on the server that writes a wish down, which the page passes. */
export type TellMe = (form: FormData) => Promise<Told>;

export interface HomeProps {
  tellMe: TellMe;
  /** Where the places of the network are asked for, for the lights on the globe. */
  api?: string;
  /** What the request said of the device in front of somebody, and for which devices the VPN is there. */
  device?: Here | null;
  packages?: Packages;
}

/** Home: what comes in, what I have, what goes out, and the five services between the two. */
export function Home({ tellMe, api = "", device = null, packages = { mac: false, windows: false, android: false } }: HomeProps) {
  const { id, error } = useWorkspace();
  const chosen = useChosenWorkspace();
  if (!id && error) {
    return (
      <main id="page" tabIndex={-1} className="mx-auto max-w-3xl px-5 pb-32 pt-28 outline-none">
        <h1 className="sr-only">Home</h1>
        <WorkspaceNotice error={error} />
      </main>
    );
  }
  // Another balance begins anew. The answer that says which one is his does not: he may be about to press something.
  return <Mine key={chosen} workspace={id ?? ""} tellMe={tellMe} api={api} device={device} packages={packages} />;
}

function Mine({ workspace, tellMe, api, device, packages }: Required<HomeProps> & { workspace: string }) {
  const me = useMe();
  const admin = useAdmin();
  const read = useWallet();
  const link = useWorkspaceLink();
  const plate = React.useRef<HTMLElement>(null);
  useInSight(plate);
  const { all } = useWorkspace();
  const phones = usePhones(workspace, read);
  const pauses = usePauses(read);

  const open = phones.list?.filter(isOpen) ?? [];
  const working = pauses.macs?.filter((m) => m.state === "works") ?? [];
  const on = working.length + open.length;
  // Nothing on either side: this is the invitation, and it has its full colours.
  const first = pauses.macs?.length === 0 && phones.list?.length === 0;
  // And nothing ever was: then one button of the whole page is bright, and it is the first step.
  const isNew = read.own && read.balance?.books.lines.length === 0 && pauses.macs?.length === 0 && !phones.list?.length && sumOf(read).all === 0n;
  const step = useFirstStep(device, packages);
  const left = comes({ ...read, macs: pauses.macs }, on > 1 ? null : pauses, first, isNew);
  const right = goes({ read, phones, workspace, link, first, isNew });
  const { side, room } = useRoom(!!pauses.macs);
  const pauseAll = () => {
    if (open.length) phones.pause(open);
    if (working.length) pauses.press(working, true);
  };
  return (
    <main id="page" tabIndex={-1} className="io dark mine has-bar outline-none">
      <h1 className="sr-only">Home</h1>
      <TopLine me={me} admin={admin} />
      <LivePlaces api={api}>
        <div className="sky" aria-busy={read.loading || undefined}>
          <Globe />
          <HowMany />
          <Have
            ref={plate}
            read={read}
            step={isNew ? step : undefined}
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
        </div>
        <div className="pair">
          <Panel at="in" side={left} box={side} room={room} />
          <Panel at="out" side={right} />
        </div>
        <section className="use5">
          <h2>What I can do here</h2>
          <Services macs={pauses.macs} phones={phones.list} lines={read.balance?.books.lines ?? []} link={link} tellMe={tellMe} />
        </section>
      </LivePlaces>
      {admin ? (
        <section className="admin1" aria-label="Administrator view">
          <div>
            <h2>Administrator view</h2>
            <p>Every computer, every connection and every customer, and what each of us has changed.</p>
          </div>
          <ButtonLink look="line" small href={admin}>
            Go in
          </ButtonLink>
        </section>
      ) : null}
      <Last read={read} href={link(PLACES.balance)} />
      <Foot />
    </main>
  );
}

/** What one of the two plates of glass shows. `on`: it runs now, and only then it has its light. */
interface PanelSide {
  tone: "sun" | "night" | "bad";
  on?: boolean;
  /** Nothing yet, and an offer. */
  fresh?: boolean;
  children: React.ReactNode;
}

/** `room`: so high it is at least, in pixels, before its answer is there. */
const Panel = ({ at, side: { tone, on, fresh, children }, box, room }: { at: "in" | "out"; side: PanelSide; box?: React.Ref<HTMLElement>; room?: number }) => (
  <section
    ref={box}
    style={room ? { minHeight: room } : undefined}
    className={cn("panel", at, tone, on && "on", fresh && "fresh")}
    aria-label={at === "in" ? "What comes in" : "What goes out"}
  >
    {children}
  </section>
);

// ---- the balance -----------------------------------------------------------

interface HaveProps {
  read: Wallet;
  /** Only for whoever has nothing yet. */
  step?: FirstStep;
  whose?: React.ReactNode;
  below?: React.ReactNode;
}

const Have = React.forwardRef<HTMLElement, HaveProps>(function Have({ read, step, whose, below }, ref) {
  const link = useWorkspaceLink();
  const sum = sumOf(read);
  const apart = useApart(read, sum);
  const [asks, leave] = useAsks(sum.earned === undefined || read.failed ? undefined : read.earnings?.goes_to);
  const late = useLate(read.loading);
  const lines = read.balance?.books.lines ?? [];
  // The books have the last 50 of these lines: a present can be older.
  const given = lines.some((l) => l.kind === "grant") || lines.filter((l) => l.kind !== "earned" && l.kind !== "storage" && l.kind !== "vpn_gb").length >= 50;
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
            <ButtonLink look={step ? "line" : "full"} small href={link("/balance/buy")}>
              Buy
            </ButtonLink>
            {step ? (
              <ButtonLink small href={step.href}>
                {step.word}
              </ButtonLink>
            ) : sum.all !== null && sum.all <= 0n ? null : (
              <ButtonLink look="line" small href={link("/balance/send")}>
                Send
              </ButtonLink>
            )}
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
            What you earned does not answer right now, so there is no sum. Nothing of it is lost, and we ask again.
          </p>
        </>
      ) : read.failed && read.at ? (
        <p className="eq" role="status">
          This was so at {clock(read.at)}. We cannot reach ioGrid right now, and try again.
        </p>
      ) : stopped ? null : sum.all === 0n ? (
        <p className="eq">{step ? `Nothing yet. ${step.says}` : `${lines.length ? "Nothing left right now" : "Nothing yet"}. It grows when I share, and I use it here.`}</p>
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
        <b>{macs > 1 ? "Your computers’ GRID go to your wallet." : "Your Mac’s GRID go to your wallet."}</b> Keep them here, so that you can use them?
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

const Give = () => (
  <p className="which">
    <b>I share</b> and earn GRID
  </p>
);

/** So many of his own stand on Home. All of them are one press away. */
const SHOWN = 2;

/** My computers beside each other, lit while they earn, and beside them the place of the next one. */
function Computers({ macs }: { macs: HomeMac[] }) {
  if (macs.length === 0) {
    return (
      <ul className="comps" aria-label="Computers you can share">
        {KINDS.map(({ system, name, says, href }) => (
          <li key={name}>
            <Link href={href as Route}>
              <span className="pic">
                <Device os={system} />
              </span>
              <b>{name}</b> <small>{says}</small>
            </Link>
          </li>
        ))}
      </ul>
    );
  }
  // What needs him comes first: only the first ones are shown.
  const first = [...macs.filter(inTrouble), ...macs.filter(earns), ...macs.filter((m) => !earns(m) && !inTrouble(m))];
  return (
    <ul className="comps" aria-label="My computers">
      {first.slice(0, SHOWN).map((m) => (
        <li key={m.id} className={inTrouble(m) ? "bad" : undefined}>
          <Link href={`${PLACES.macs}/${m.id}` as Route}>
            <span className="pic">
              <Picture mac={m} />
            </span>
            <b>{m.name}</b> <small>{macSays(m).short}</small>
          </Link>
        </li>
      ))}
      <li className="add">
        <Link href={NEW_MAC as Route}>
          <span className="pic">
            {KINDS.map(({ system }) => (
              <Device key={system} os={system} />
            ))}
            <PlusSign />
          </span>
          <b>Add a computer</b> <small>Windows, Linux or Mac</small>
        </Link>
      </li>
    </ul>
  );
}

/**
 * What the orders that run now have brought since they began, and what this month has added to the balance. The two
 * are never added up: of a longer order the first parts are booked already, and stand in the balance or on their
 * way as well. The month is part of "earned" in the middle: where some of that is spent already it would read as a
 * mistake, and is not shown.
 */
function Came({ now, read }: { now: bigint; read: Wallet }) {
  const { earned } = sumOf(read);
  const added = read.own ? addedThisMonth(read.balance?.books.lines ?? []) : undefined;
  const month = added && earned && added <= earned ? added : undefined;
  const name = new Date().toLocaleDateString("en-GB", { month: "long", timeZone: "UTC" });
  const all: [bigint | undefined, string][] = [[now, "so far"], [month, `added in ${name}`]];
  const there = all.filter((one): one is [bigint, string] => !!one[0] && one[0] > 0n);
  if (there.length === 0) return null;
  return (
    <dl className="came">
      {there.map(([nano, when]) => (
        <div key={when}>
          <dt>{when}</dt>
          <dd>{signed(nano)}</dd>
        </div>
      ))}
    </dl>
  );
}

/** `pauses`: null while two things are on, for then all of them are paused at once, in the middle. */
function comes(read: Wallet, pauses: Pauses | null, first: boolean, isNew: boolean): PanelSide {
  const { macs, loading, own } = read;
  if (loading) return { tone: "sun", children: <Give /> };
  if (!own && macs?.length) {
    return {
      tone: "sun",
      children: (
        <>
          <Give />
          <News href={PLACES.home}>My computers earn for my own balance.</News>
          <div className="says">
            <ButtonLink look="line" small href={PLACES.home}>
              See my own
            </ButtonLink>
          </div>
        </>
      ),
    };
  }
  if (!macs) {
    return {
      tone: "sun",
      children: (
        <>
          <Give />
          <News href={PLACES.macs}>My computers</News>
          <p className="what">They do not answer right now. We ask again.</p>
        </>
      ),
    };
  }
  if (macs.length === 0) {
    return {
      tone: "sun",
      on: first,
      fresh: true,
      children: (
        <>
          <Give />
          <News long>Share a computer.</News>
          <Computers macs={macs} />
          <div className="says">
            <p className="what">A Mac earns with an Apple chip, from 8 GB on.</p>
            <ButtonLink look={isNew ? "line" : "full"} small href={NEW_MAC}>
              Add a computer
            </ButtonLink>
          </div>
        </>
      ),
    };
  }
  const one = macs.length === 1 ? macs[0]! : null;
  const on = macs.some(earns);
  const brought = shareOf(macs.flatMap((m) => m.now), read.earnings?.share);
  const says = one && macSays(one);
  const news = one ? "" : macsSay(macs);
  const page = one ? `${PLACES.macs}/${one.id}` : PLACES.macs;
  return {
    tone: one && inTrouble(one) ? "bad" : "sun",
    on,
    children: (
      <>
        <Give />
        <News href={page} long={(one ? one.name + (says?.is ?? says?.before ?? "") : news).length > 25}>{one ? <Headline mac={one} /> : news}</News>
        {says?.text ? <p className="what">{brief(says.text)}</p> : null}
        <Computers macs={macs} />
        <div className="says">
          <div>
            <Came now={brought} read={read} />
          </div>
          <div className="acts row">
            {!one ? (
              macs.length >= SHOWN ? (
                <ButtonLink look="line" small className={macs.length > SHOWN ? "hide-m" : "only-mid"} href={PLACES.macs} about="computers">
                  See all {macs.length}
                </ButtonLink>
              ) : null
            ) : says?.step ? (
              <ButtonLink look="line" small href={page}>
                {says.step}
              </ButtonLink>
            ) : pauses ? (
              <PauseButton mac={one} pauses={pauses} look="line" small />
            ) : null}
          </div>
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

const Take = () => (
  <p className="which">
    <b>I use</b> and pay with GRID
  </p>
);

/** The VPN first, because most come for it. Then what runs, and at the end what is coming. */
const USES = [...SERVICES].sort((a, b) => rank(a) - rank(b));
function rank(s: Service) {
  return s.key === "vpn" ? 0 : s.runs ? 1 : 2;
}

/** Everything that one can use, so that this side says more than phones. What stands above it already is left out. */
const Uses = ({ link, phones }: { link: (href: string) => string; phones?: boolean }) => (
  <ul className="uses" aria-label={phones ? "Also for me" : "What I can use"}>
    {USES.filter((s) => !phones || s.key !== "phones").map((s) => {
      const Sign = SIGNS[s.key];
      return (
        <li key={s.key} className={s.runs ? undefined : "soon"}>
          <Link href={(s.runs ? link(s.page) : s.page) as Route}>
            <Sign />
            <b>{s.name}</b> {s.runs ? null : <small>{COMING}</small>}
          </Link>
        </li>
      );
    })}
  </ul>
);

interface Goes {
  read: Wallet;
  phones: MyPhones;
  workspace: string;
  link: (href: string) => string;
  first: boolean;
  isNew: boolean;
}

function goes({ read, phones, workspace, link, first, isNew }: Goes): PanelSide {
  const { list } = phones;
  const all = link(PLACES.phones);
  if (read.loading) return { tone: "night", children: <Take /> };
  if (!list) {
    return {
      tone: "night",
      children: (
        <>
          <Take />
          <News href={all}>My phones</News>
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
    return {
      tone: "night",
      on: first,
      fresh: true,
      children: (
        <>
          <Take />
          <News long>Use what others share.</News>
          <Uses link={link} />
          <div className="says">
            <p className="what">{isNew ? "A phone is paid by the minute." : "A phone is the first thing to try."}</p>
            <ButtonLink look={isNew ? "line" : "full"} small href={all}>
              {has ? "Open a phone" : "See what one costs"}
            </ButtonLink>
          </div>
        </>
      ),
    };
  }
  const open = list.filter(isOpen);
  const top = list[0]!;
  const shown = list.slice(0, 2);
  const news =
    open.length > 1 ? (
      `${count(open.length)} phones are open.`
    ) : open.length === 1 || list.length === 1 ? (
      <>
        <Name>{top.name}</Name> {isOpen(top) ? (phoneSays(top) === "Open" ? "is open." : "is starting.") : top.state === "saving" ? "is being saved." : "is paused."}
      </>
    ) : (
      "My phones are paused."
    );
  return {
    tone: "night",
    on: open.length > 0,
    children: (
      <>
        <Take />
        <News href={all} long={top.name.length > 14 && open.length < 2}>{news}</News>
        <Shelf label="My phones">
          {shown.map((p) => (
            <OnePhone key={p.id} phone={p}>
              <GoIn phone={p} workspace={workspace} read={read} />
            </OnePhone>
          ))}
        </Shelf>
        <Uses link={link} phones />
        <div className="says">
          <div>
            <Costs phones={list} />
          </div>
          <div className="acts row">
            {open.length === 1 && top.stays ? (
              <>
                {list.length > shown.length ? (
                  <ButtonLink look="word" small href={all} about="phones">
                    All {list.length}
                  </ButtonLink>
                ) : null}
                <Button look="line" small about={top.name} busy={phones.busy} onClick={() => phones.pause([top])}>
                  Pause
                </Button>
              </>
            ) : list.length > shown.length ? (
              <ButtonLink look="line" small href={all}>
                All {list.length} phones
              </ButtonLink>
            ) : null}
          </div>
        </div>
      </>
    ),
  };
}


/** What the open ones cost in this minute, all together. Nothing is said of what is not known. */
function Costs({ phones }: { phones: MyPhone[] }) {
  const open = phones.filter(isOpen);
  if (open.length === 0) {
    if (phones.some((p) => p.state !== "paused")) return null;
    return <p className="what">Paused, {phones.length === 1 ? "its" : "their"} minutes cost nothing.</p>;
  }
  const costs = open.flatMap((p) => p.cost ?? []);
  if (costs.length < open.length) return null;
  const now = costs.reduce((sum, c) => (c.free ? sum : sum + BigInt(c.first_minutes_left > 0 ? c.price_per_minute : c.low_price_per_minute)), 0n);
  const why = open.length > 1 ? `${open.length === 2 ? "Both" : "All of them"} together.` : howLongSo(costs[0]!);
  return now > 0n ? <Rate nano={-now}>{why}</Rate> : <p className="what">{open.length > 1 ? "On my own Macs, so their minutes cost nothing." : why}</p>;
}

function OnePhone({ phone, children }: { phone: MyPhone; children: React.ReactNode }) {
  const { name, platform } = phone;
  return (
    <PhoneCard
      name={name}
      says={phoneSays(phone)}
      picture={<Device os={platform === "android" ? "android" : "ios"} mark={isOpen(phone) ? undefined : "paused"} />}
    >
      {children}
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
