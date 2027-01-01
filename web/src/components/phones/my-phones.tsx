"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";
import { useRouter } from "next/navigation";

import { WorkspaceNotice } from "@/components/dashboard/workspace-notice";
import { AppSign, Button, ButtonLink, Device, Phone as Drawn, PLACES, Row, Rows, Section, Sheet, useSay } from "@/design";
import { phoneWindow } from "@/lib/demo/own-window";
import { count } from "@/lib/home/macs";
import { inOrder, isOpen } from "@/lib/home/words";
import { linksAt, showOf, type ShownLinks } from "@/lib/links";
import {
  aboutOf,
  billingOf,
  bringBack,
  enough,
  firstMinutes,
  goToPhone,
  inLine,
  inMinutes,
  isLost,
  keepingOne,
  lasts,
  mostOfDay,
  namesOn,
  needsTokens,
  together,
  usedSoFar,
  warnsOf,
  wasTemporary,
  why,
  type Phone,
  type PhoneCredit,
  type Phones,
  type Sent,
} from "@/lib/phones";
import { useSettled } from "@/lib/use-settled";
import { LIVE_MS, useFresh } from "@/lib/use-while-seen";
import { useWorkspace } from "@/lib/use-workspace";

import { Place, Whose } from "./place";
import { Shown } from "./shown";
import { usePause } from "./use-pause";
import { usePhones } from "./use-phones";

/** So many stand beside each other. More have a field to find one, and on a mobile they are rows. */
const CARDS = 5;

const day = (iso: string) => new Date(iso).toLocaleDateString(undefined, { day: "numeric", month: "long" });
/** "14:05", and the day when that was not today. */
const short = (iso: string) => {
  const at = new Date(iso);
  return at.toDateString() === new Date().toDateString() ? at.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" }) : at.toLocaleDateString(undefined, { day: "numeric", month: "short" });
};

const DID_NOT_OPEN = ["start_failed", "no_machine", "left", "no_room", "app_gone"];

/** What it does now, in one line. The page about it says the rest. */
export function doesNow(phone: Phone, credit?: PhoneCredit): string {
  const { opening, last, state } = phone;
  if (state === "saving") return isLost(phone) ? "Its Mac went away" : "Is being saved";
  if (state !== "running") {
    if (last && DID_NOT_OPEN.includes(last.reason)) return "Did not open the last time";
    // Why it ended is of no use to him once he has bought more: it reads as if they were gone already.
    if (last?.reason === "no_credit" && needsTokens(phone, credit)) return "Paused, your GRID are used up";
    if (last?.reason === "moving") return "Paused, its Mac had to go";
    return last ? `Paused ${short(last.at)}` : "Not opened yet";
  }
  if (opening?.state === "waiting") return opening.none_can ? inLine(opening).replace(/\.$/, "") : "Waits for a Mac";
  if (opening?.state !== "running") return "Is opening";
  const used = usedSoFar(phone, credit)?.minutes ?? (opening.picture_at ? BigInt(Math.max(1, Math.ceil((Date.now() - Date.parse(opening.picture_at)) / 60_000))) : undefined);
  return used ? `Open, ${inMinutes(used)} so far` : "Open";
}

/** Its picture leads where it costs nothing: into a phone that is open, else to the page about it. */
function Picture({ phone, workspace, className, children }: { phone: Phone; workspace: string; className: string; children: React.ReactNode }) {
  const open = isOpen(phone);
  return (
    <Link
      className={className}
      href={aboutOf(workspace, phone.id) as Route}
      tabIndex={-1}
      aria-hidden="true"
      onClick={(e) => {
        if (!open || e.metaKey || e.ctrlKey) return;
        e.preventDefault();
        goToPhone(workspace, phone.id, true, (own) => phoneWindow("", own));
      }}
    >
      {children}
    </Link>
  );
}

export const drawn = (phone: Phone) => ({
  kind: phone.platform,
  form: phone.size,
  state: isOpen(phone) ? ("open" as const) : ("paused" as const),
  apps: namesOn(phone),
});

interface GoInProps {
  phone: Phone;
  workspace: string;
  credit?: PhoneCredit;
  small?: boolean;
  describedBy?: string;
  /** False: something else stood here a moment ago (lib/use-settled.ts). To open a phone costs, so that takes his own press. */
  ready?: boolean;
}

/** The one button that opens a phone, or leads into the one that is open. With too little for a minute it leads to more. */
export function GoIn({ phone, workspace, credit, small, describedBy, ready = true }: GoInProps) {
  const open = isOpen(phone);
  if (needsTokens(phone, credit)) {
    return (
      <ButtonLink small={small} href={aboutOf(workspace, phone.id)} about={phone.name} aria-describedby={describedBy}>
        Buy to open
      </ButtonLink>
    );
  }
  return (
    <Button
      small={small}
      about={phone.name}
      aria-describedby={describedBy}
      aria-disabled={!ready || undefined}
      onClick={() => ready && goToPhone(workspace, phone.id, open, (own) => phoneWindow("", own))}
    >
      {open ? "Go in" : "Open"}
    </Button>
  );
}

export function MyPhones() {
  const { id, error } = useWorkspace();
  if (id) return <List key={id} workspace={id} />;
  return <Place>{error ? <div className="head"><h1>My phones</h1><WorkspaceNotice error={error} /></div> : <Looking />}</Place>;
}

const Looking = () => (
  <section className="head field night">
    <div className="in1">
      <h1>My phones</h1>
      <p role="status" className="lead">
        One moment, we look for them.
      </p>
    </div>
  </section>
);

/** "Three phones, one is open." `gone`: he has just closed one that was for one time. */
function news(there: Phone[], open: number, gone: boolean): string {
  if (there.length === 0) return gone ? "No phone any more" : "My phones";
  if (open === 0) return there.length === 1 ? "My phone" : "My phones";
  if (there.length === 1) return "My phone is open.";
  if (open === there.length) return open === 2 ? "Both phones are open." : `All ${count(open).toLowerCase()} phones are open.`;
  return `${count(there.length)} phones, ${open === 1 ? "one is" : `${count(open).toLowerCase()} are`} open.`;
}

function List({ workspace }: { workspace: string }) {
  const { all, failed, again } = usePhones(workspace);
  const [find, setFind] = React.useState("");
  /** A phone for one time that he has just closed. */
  const [gone, setGone] = React.useState<Phone>();
  const pause = usePause(workspace, again, setGone);
  const router = useRouter();
  // After a pause the phones change their places, and after a question the page lies under his finger again.
  const ready = useSettled(all && `${pause.asks} ${all.phones.filter(isOpen).map((p) => p.id)}`);
  const shown = useFresh<ShownLinks>(linksAt(workspace), LIVE_MS);
  // Whoever shows an app and has no phone himself still has something here.
  const none = all?.phones.length === 0 && (shown.value ? shown.value.links.length === 0 : shown.failed);
  React.useEffect(() => {
    if (none && !gone) router.replace(`${PLACES.phones}/new?${new URLSearchParams({ workspace })}` as Route);
  }, [none, gone, router, workspace]);

  if (!all || (all.phones.length === 0 && !gone && !shown.value)) {
    return (
      <Place>
        {failed ? (
          <section className="head field night" role="alert">
            <div className="in1">
              <h1>My phones</h1>
              <p className="lead">They cannot be shown right now. They are not lost. {failed}</p>
              <div className="row" style={{ marginTop: 22 }}>
                <Button onClick={again}>Try again</Button>
              </div>
            </div>
          </section>
        ) : (
          <Looking />
        )}
      </Place>
    );
  }
  const there = inOrder(all.phones);
  const deleted = all.phones.filter((p) => p.state === "deleted");
  const open = there.filter(isOpen);
  const many = there.length > CARDS;
  const list = many ? there.filter((p) => p.name.toLowerCase().includes(find.trim().toLowerCase())) : there;
  const few = there.length > 0 && there.length <= 2;
  const cost = all.new_phone?.[all.platforms[0] ?? "android"] ?? there.find((p) => p.cost)?.cost;
  const make = `${PLACES.phones}/new?${new URLSearchParams({ workspace })}`;

  const card = (p: Phone) => (
    <li key={p.id}>
      <article aria-labelledby={`n-${p.id}`} className="pbig">
        <Picture className="pic" phone={p} workspace={workspace}>
          <Drawn {...drawn(p)} />
        </Picture>
        <h2 id={`n-${p.id}`} className="n">
          {p.name}
        </h2>
        <p className="s">
          {doesNow(p, all.credit)}
          {warnsOf(p, all.credit) ? <b className="low1">{warnsOf(p, all.credit)}</b> : null}
        </p>
        <GoIn small phone={p} workspace={workspace} credit={all.credit} describedBy="price" ready={ready} />
        {isOpen(p) ? (
          <Button look="word" about={p.name} busy={pause.busy === p.id} onClick={() => pause.ask(p)}>
            Pause
          </Button>
        ) : null}
        <Link className="txt" href={aboutOf(workspace, p.id) as Route}>
          About it <span className="vh">{p.name}</span>
        </Link>
      </article>
    </li>
  );
  const row = (p: Phone) => (
    <Row
      key={p.id}
      picture={
        <Picture className="th" phone={p} workspace={workspace}>
          <Device os={p.platform} mark={isOpen(p) ? undefined : "paused"} />
        </Picture>
      }
      title={<Link href={aboutOf(workspace, p.id) as Route}>{p.name}</Link>}
      more={[doesNow(p, all.credit), warnsOf(p, all.credit)].filter(Boolean).join(". ")}
    >
      <GoIn small phone={p} workspace={workspace} credit={all.credit} describedBy="price" ready={ready} />
    </Row>
  );
  const nothing = there.length > 0 && list.length === 0 ? <p className="soft">No phone has this name.</p> : null;
  const apps = <Apps phones={there} all={all} workspace={workspace} make={make} />;
  return (
    <Place>
      <section className={open.length ? "head field night on" : "head field night"}>
        <div className="in1">
          <Whose workspace={workspace} />
          <div className="row between">
            <h1 tabIndex={-1}>{news(there, open.length, !!gone)}</h1>
            {all.platforms.length ? (
              <ButtonLink look="line" href={make}>
                New phone
              </ButtonLink>
            ) : null}
          </div>
          <Money all={all} open={open} workspace={workspace} />
          {all.platforms.length === 0 ? (
            <p className="lead" style={{ marginTop: 12 }}>
              New phones are closed for a moment. {there.length ? "The ones that you have stay here." : "Try again later."}
            </p>
          ) : null}
          <p role="status" className={gone ? "lead" : "vh"} style={{ marginTop: gone ? 12 : 0 }}>
            {gone && wasTemporary(`“${gone.name}”`, gone)}
          </p>
          {many ? (
            <label className="find" style={{ display: "block", marginTop: "1.375rem" }}>
              <span className="vh">Find a phone</span>
              <input className="inp" type="search" placeholder="Find a phone" value={find} onChange={(e) => setFind(e.target.value)} />
            </label>
          ) : null}
          <div className={few ? "few" : undefined}>
            <div>
              {many ? (
                <Rows label="Phones" className="plist only-m">
                  {list.map(row)}
                </Rows>
              ) : null}
              <ul aria-label="Phones" className={many ? "phones many hide-m" : "phones"}>
                {list.map(card)}
              </ul>
              {nothing}
            </div>
            {few ? (
              <div className="apps">
                <h2>Apps</h2>
                {apps}
              </div>
            ) : null}
          </div>
          {cost ? (
            <p id="price" className="small soft" style={{ marginTop: "1.625rem" }}>
              {firstMinutes(cost)} <b>Never more than {mostOfDay(cost)} a day.</b> {keepingOne(cost)}
            </p>
          ) : null}
          <p role="status" className={failed ? "small soft" : "vh"}>
            {failed ? "This is not the newest state: ioGrid does not answer right now. We keep asking." : ""}
          </p>
        </div>
      </section>
      {few || there.length === 0 ? null : <Section title="Apps">{apps}</Section>}
      <Shown workspace={workspace} shown={shown.value} failed={shown.failed} onChanged={shown.ask} />
      {deleted.length > 0 ? (
        <Section title="Deleted">
          <Deleted workspace={workspace} phones={deleted} onChanged={again} />
        </Section>
      ) : null}
      {pause.question}
    </Place>
  );
}

/** One sentence for all that is open: they use the same GRID. And before it is too late, where there is more. */
function Money({ all, open, workspace }: { all: Phones; open: Phone[]; workspace: string }) {
  const sum = together(all.phones, all.credit, all.together);
  const [one] = open.length === 1 ? open : [];
  const text = sum?.text ?? (one ? enough(all.credit, one.platform, one.cost) : all.credit?.frozen ? "Your GRID cannot be used right now. Write to us, and we tell you why." : undefined);
  const little = sum?.little ?? (one ? lasts(all.credit, one.platform, one.cost)?.little : false);
  if (!text) return null;
  return (
    <p className="lead" style={{ marginTop: 12 }}>
      {text}{" "}
      {little ? (
        <Link className="txt" href={billingOf(workspace) as Route}>
          Buy GRID
        </Link>
      ) : null}
    </p>
  );
}

/** All apps that are on the phones, once each. */
function Apps({ phones, all, workspace, make }: { phones: Phone[]; all: Phones; workspace: string; make: string }) {
  const [asks, setAsks] = React.useState(false);
  const on = new Map<string, { names: string[]; file?: Sent }>();
  for (const p of phones)
    for (const a of p.apps ?? [{ app: p.app }]) {
      const { names = [], file } = on.get(a.app) ?? {};
      on.set(a.app, { names: [...new Set([...names, p.name])], file: file ?? ("build_id" in a && all.platforms.includes(p.platform) ? a : undefined) });
    }
  const where = (names: string[]) => (names.length < 3 ? names.join(" and ") : `${names[0]} and ${names.length - 1} more`);
  // A phone for one time, and one without a home screen, take no other app.
  const takes = phones.filter((p) => p.stays && all.whole?.includes(p.platform));
  return (
    <>
      {on.size ? (
        <Rows label="Apps">
          {[...on].map(([app, { names, file }]) => (
            <Row key={app} picture={<AppSign name={app} />} title={app} more={`On ${where(names)}`}>
              {file ? (
                <ButtonLink look="line" small about={app} href={showOf(workspace, file)}>
                  Show it to others
                </ButtonLink>
              ) : null}
            </Row>
          ))}
        </Rows>
      ) : (
        <p className="soft">No app that you brought is on a phone.</p>
      )}
      <div className="row" style={{ marginTop: 10 }}>
        {takes.length > 1 ? (
          <Button look="word" onClick={() => setAsks(true)}>
            Bring an app
          </Button>
        ) : (
          <Link className="txt" href={(takes[0] ? `${aboutOf(workspace, takes[0].id)}&bring=1` : make) as Route}>
            Bring an app
          </Link>
        )}
        <Link className="txt" href={`/builds?${new URLSearchParams({ workspace })}` as Route}>
          Builds and keys
        </Link>
      </div>
      <Sheet open={asks} title="On which phone?" onClose={() => setAsks(false)}>
        <Rows label="Phones">
          {takes.map((p) => (
            <Row key={p.id} title={p.name}>
              <ButtonLink small look="line" about={p.name} href={`${aboutOf(workspace, p.id)}&bring=1`}>
                On this one
              </ButtonLink>
            </Row>
          ))}
        </Rows>
        <div className="row" style={{ marginTop: 18 }}>
          <Button onClick={() => setAsks(false)}>Not now</Button>
        </div>
      </Sheet>
    </>
  );
}

function Deleted({ workspace, phones, onChanged }: { workspace: string; phones: Phone[]; onChanged(): void }) {
  const [failed, setFailed] = React.useState<string>();
  const [busy, setBusy] = React.useState<string>();
  const say = useSay();
  const back = async ({ id, name }: Phone) => {
    setFailed(undefined);
    setBusy(id);
    await bringBack(workspace, id).then(
      () => say(`${name} is back.`),
      (e: unknown) => setFailed(why(e)),
    );
    setBusy(undefined);
    onChanged();
  };
  return (
    <>
      <Rows label="Deleted">
        {phones.map((p) => (
          <Row
            key={p.id}
            picture={
              <span className="gph">
                <Device os={p.platform} />
              </span>
            }
            title={p.name}
            more={`Deleted.${p.gone_at ? ` You can bring it back until ${day(p.gone_at)}.` : ""}`}
          >
            <Button look="line" small about={p.name} busy={busy === p.id} onClick={() => void back(p)}>
              Bring it back
            </Button>
          </Row>
        ))}
      </Rows>
      {failed ? (
        <p role="alert" className="mistake">
          {failed}
        </p>
      ) : null}
    </>
  );
}
