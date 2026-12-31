"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";
import { useRouter } from "next/navigation";

import { WorkspaceNotice } from "@/components/dashboard/workspace-notice";
import { AppSign, Button, Input, Device, Phone as Drawn, Row, Rows, Section, Still, useSay } from "@/design";
import { isOpen } from "@/lib/home/words";
import { useOffer } from "@/lib/pay-and-open";
import {
  addApp,
  billingOf,
  bringBack,
  deletePhone,
  namesOn,
  enough,
  inMinutes,
  isLost,
  isPause,
  isUsedUp,
  keepingCosts,
  KIND,
  lasts,
  minutePrice,
  needsTokens,
  nextMinutes,
  goesOnOpen,
  noneCanOpen,
  phonesOf,
  STAYS,
  removeApp,
  renamePhone,
  resizePhone,
  saved,
  stopped,
  usedSoFar,
  wasTemporary,
  when,
  why,
  type AppOnPhone,
  type Phone,
  type PhoneCredit,
  type Phones,
} from "@/lib/phones";
import { ON, SIZE, type PhoneSize } from "@/lib/phone-size";
import { useSettled } from "@/lib/use-settled";
import { useWorkspace } from "@/lib/use-workspace";
import { useWallet } from "@/lib/wallet";
import { formatGrid } from "@/lib/grid";

import { ChooseApp, OnItsWay, useSend, type App } from "./app-form";
import { BuyAndOpen } from "./buy-and-open";
import { drawn, GoIn } from "./my-phones";
import { Place } from "./place";
import { Question } from "./question";
import { Sizes } from "./sizes";
import { usePause } from "./use-pause";
import { usePhones } from "./use-phones";

export function OnePhone({ id, bring }: { id: string; bring?: boolean }) {
  const { id: workspace, error } = useWorkspace();
  if (workspace) return <Look key={workspace} workspace={workspace} id={id} bring={bring} />;
  return <Place>{error ? <div className="head"><h1>A phone</h1><WorkspaceNotice error={error} /></div> : <Says title="A phone" text="One moment." />}</Place>;
}

const Says = ({ title, text, alert, children }: { title: string; text: React.ReactNode; alert?: boolean; children?: React.ReactNode }) => (
  <section className="head field night">
    <div className="in1">
      <h1 tabIndex={-1}>{title}</h1>
      <p role={alert ? "alert" : "status"} className="lead" style={{ marginTop: 14 }}>
        {text}
      </p>
      {children ? (
        <div className="row" style={{ marginTop: 22 }}>
          {children}
        </div>
      ) : null}
    </div>
  </section>
);

function Look({ workspace, id, bring }: { workspace: string; id: string; bring?: boolean }) {
  const { all, failed, again } = usePhones(workspace);
  const [gone, setGone] = React.useState<Phone>();
  const phone = all?.phones.find((p) => p.id === id);
  // Where "Pause" or "Bring it back" stood, "Open" or "Buy" can stand a moment later.
  const ready = useSettled(phone && `${isOpen(phone)} ${phone.state === "deleted"}`);
  const mine = (
    <Link className="btn" href={phonesOf(workspace) as Route}>
      My phones
    </Link>
  );
  if (!all)
    return (
      <Place>
        {failed ? (
          <Says alert title="A phone" text={`It cannot be shown right now. It is not lost. ${failed}`}>
            <Button onClick={again}>Try again</Button>
          </Says>
        ) : (
          <Says title="A phone" text="One moment." />
        )}
      </Place>
    );
  if (gone && !phone)
    return (
      <Place>
        <Says title="It is gone." text={wasTemporary(`“${gone.name}”`, gone)}>
          {mine}
        </Says>
      </Place>
    );
  if (!phone)
    return (
      <Place>
        <Says title="This phone is not there any more." text="Perhaps it was deleted, or it was made for one time.">
          {mine}
        </Says>
      </Place>
    );
  if (phone.state === "deleted")
    return (
      <Place>
        <Deleted workspace={workspace} phone={phone} onBack={again}>
          {mine}
        </Deleted>
      </Place>
    );
  return <About workspace={workspace} all={all} phone={phone} failed={!!failed} ready={ready} again={again} bring={bring} onGone={setGone} />;
}

function Deleted({ workspace, phone, onBack, children }: { workspace: string; phone: Phone; onBack(): void; children: React.ReactNode }) {
  const [busy, setBusy] = React.useState(false);
  const say = useSay();
  const back = async () => {
    setBusy(true);
    await bringBack(workspace, phone.id).then(
      () => say(`${phone.name} is back.`),
      (e: unknown) => say(why(e)),
    );
    setBusy(false);
    onBack();
  };
  return (
    <Says title={`${phone.name} is deleted.`} text={phone.gone_at ? `You can bring it back until ${day(phone.gone_at)}. After that it is gone for good.` : "You can bring it back for 7 days."}>
      <Button busy={busy} onClick={() => void back()}>
        Bring it back
      </Button>
      {children}
    </Says>
  );
}

const day = (iso: string) => new Date(iso).toLocaleDateString(undefined, { day: "numeric", month: "long" });

/** What it does now, or why it does not run, and what that means for what is on it. */
function news(phone: Phone, credit?: PhoneCredit): string {
  const { state, opening, last, stays } = phone;
  if (state === "running") {
    if (opening?.state === "waiting") return `${opening.none_can ? noneCanOpen(opening) : "It waits for a Mac."} It costs nothing until it is open.`;
    if (opening?.state !== "running") return "It is opening. It costs nothing until it is open.";
    const used = usedSoFar(phone, credit);
    if (used) return `Open, ${inMinutes(used.minutes)} so far: ${formatGrid(used.tokens)}.`;
    return "It is open.";
  }
  if (state === "saving") return isLost(phone) ? `The Mac under it went away. ${saved(phone) ?? ""}`.trim() : "Paused. What you did on it is being saved.";
  if (!last) return stays ? "Not opened yet." : "Not opened yet. It is made for one time: it goes for good when you pause it.";
  const words = stopped(last.reason, phone);
  // Why it ended is of no use to him once he has bought more: it reads as if they were gone already.
  if (isPause(words) || (isUsedUp(words) && !needsTokens(phone, credit)))
    return `Paused ${when(last.at)}. ${phone.keeps_data && phone.data && !phone.trouble ? STAYS : (saved(phone) ?? "")}`.trim();
  return `${words.title} ${words.text}`;
}

interface Props {
  workspace: string;
  all: Phones;
  phone: Phone;
  failed: boolean;
  ready: boolean;
  bring?: boolean;
  again(): void;
  onGone(phone: Phone): void;
}

function About({ workspace, all, phone, failed, ready, bring, again, onGone }: Props) {
  const { id, name, platform, cost, stays } = phone;
  const { credit } = all;
  const say = useSay();
  const router = useRouter();
  const wallet = useWallet();
  const pause = usePause(workspace, again, onGone);
  const offer = useOffer(workspace);
  const [deletes, setDeletes] = React.useState(false);
  const [busy, setBusy] = React.useState(false);

  const open = isOpen(phone);
  const buys = needsTokens(phone, credit);
  const has = lasts(credit, platform, cost);
  const others = all.phones.some((p) => p.id !== id && isOpen(p));
  /** Whatever is added is there at the next opening, and a phone for one time has none. */
  const takes = !!all.whole?.includes(platform) && stays;
  const keeping = credit && !credit.frozen && keepingCosts(phone, credit);
  const keeps = saved(phone);
  const count = namesOn(phone).length;
  /** What goes with it. */
  const its = [count > 1 ? "its apps" : count === 1 && "its app", phone.data && "all that is saved on it"].filter(Boolean).join(" and ");

  const remove = async () => {
    setBusy(true);
    try {
      await deletePhone(workspace, id);
      say(stays ? `${name} is deleted. You can bring it back for 7 days.` : `${name} is gone.`);
      wallet.again();
      router.push(phonesOf(workspace) as Route);
    } catch (e) {
      say(`${name} is not deleted. ${why(e)}`);
      setBusy(false);
    }
  };

  return (
    <Place>
      <section className={open ? "head field night on" : "head field night"}>
        <div className="in1">
          <Link className="back" href={phonesOf(workspace) as Route}>
            My phones
          </Link>
          <div className="phd">
            <div className="big">
              <Drawn {...drawn(phone)} />
            </div>
            <div>
              <div className="only-m kindm">
                <Device os={platform} mark={open ? undefined : "paused"} />
              </div>
              <h1 tabIndex={-1}>{name}</h1>
              <p role="status" className="lead" style={{ marginTop: 10 }}>
                {news(phone, credit)}
              </p>
              <Still ready={ready} className="row mt-[22px]">
                {!buys ? (
                  <GoIn phone={phone} workspace={workspace} credit={credit} describedBy="price" />
                ) : credit?.frozen ? (
                  <p>Your GRID cannot be used right now. Write to us, and we tell you why.</p>
                ) : has?.held ? (
                  <p>Your GRID are held for what is open now or has just ended. What is not used comes back when that is counted, and then you can open it.</p>
                ) : offer ? (
                  <BuyAndOpen workspace={workspace} id={id} offer={offer} />
                ) : (
                  <Link className="btn" href={billingOf(workspace) as Route}>
                    Look at my balance
                  </Link>
                )}
                {open ? (
                  <Button look="line" busy={pause.busy === id} onClick={() => pause.ask(phone)}>
                    Pause
                  </Button>
                ) : null}
              </Still>
              <p id="price" className="small soft" style={{ marginTop: 18 }}>
                {cost ? nextMinutes(cost) : has ? `${formatGrid(has.price)} for each started minute.` : "It costs GRID for each started minute, from the moment it is there."}
                {!cost?.free && !buys && !others && credit ? ` ${enough(credit, platform, cost)}` : ""}
                {open ? ` ${goesOnOpen("its page", phone.opening?.idle_seconds)}` : ""}
                {has?.little && !buys && !credit?.frozen ? (
                  <>
                    {" "}
                    <Link className="txt" href={billingOf(workspace) as Route}>
                      Buy GRID
                    </Link>
                  </>
                ) : null}
              </p>
              <h2>On it</h2>
              <OnIt workspace={workspace} phone={phone} takes={takes} lastGoes={!!all.without_app?.includes(platform)} bring={bring} again={again} />
            </div>
          </div>
          <p role="status" className={failed ? "small soft" : "vh"}>
            {failed ? "This is not the newest state: ioGrid does not answer right now. We keep asking." : ""}
          </p>
        </div>
      </section>
      <Section title="What it keeps">
        <Rows>
          <Row title={stays ? (phone.keeps_data || phone.data || !count ? "What you do on it" : "Its apps") : "Nothing"} more={keeps ?? "It is made for one time. When you pause it, it goes for good, with all that is on it."} />
          {keeping ? <Row title="What that costs" more={keeping} /> : null}
          {phone.before ? <Row title="The state before that" more={`From ${when(phone.before.saved_at).replace(/^(at|on) /, "")}. If the last one cannot be opened, we offer you this one.`} /> : null}
        </Rows>
      </Section>
      <Section title="About it">
        <Rows>
          <Name workspace={workspace} phone={phone} again={again} />
          {all.sizes?.[platform] && phone.size && (stays || !open) ? <ItsSize workspace={workspace} phone={phone} now={phone.size} all={all.sizes[platform]} again={again} /> : null}
          <Row title={KIND[platform]} more={stays ? "It stays until you delete it." : "It is made for one time."} />
          <Row title={stays ? "Delete it" : "Throw it away"} more={stays ? "You can bring it back for 7 days." : "It cannot be brought back."}>
            <Button look="line" small about={name} busy={busy} onClick={() => setDeletes(true)}>
              Delete
            </Button>
          </Row>
        </Rows>
      </Section>
      <Question open={deletes} title={`Delete ${name}?`} yes="Delete it" no="Keep it" onClose={() => setDeletes(false)} onYes={() => void remove()}>
        {open ? "It is open, and is closed by that. " : ""}
        {stays
          ? `You can bring it back for 7 days. After that it is gone for good${its && `, with ${its}`}.`
          : "It was made for one time, so you cannot bring it back."}
      </Question>
      {pause.question}
    </Place>
  );
}

/** What to know of an app, when it is not simply there. */
function says(app: AppOnPhone, platform: Phone["platform"]): string | undefined {
  if (app.waits) return "On it the next time you open the phone.";
  if (app.not_installed) {
    // The Mac tells no reason, so this says only what is certain, and then what it often is.
    const often = platform === "android" ? "damaged, made for a newer Android, or signed with another key than the version before" : "damaged, or made for a newer iPhone";
    return `It did not go on the phone the last time. What it saved is kept, and we try again each time you open the phone. If that does not help, its file may be ${often}: bring another version of it.`;
  }
  return undefined;
}

/** The apps of a phone: what is on it, one more, and one less. `lastGoes`: it can be without any. */
function OnIt({ workspace, phone, takes, lastGoes, bring, again }: { workspace: string; phone: Phone; takes: boolean; lastGoes: boolean; bring?: boolean; again(): void }) {
  const { id, apps = [], platform, state } = phone;
  const open = state === "running";
  const [adds, setAdds] = React.useState(!!bring && takes);
  const [busy, setBusy] = React.useState(false);
  const [off, setOff] = React.useState<AppOnPhone>();
  const [app, setApp] = React.useState<App>();
  /** The app that he has just added, in which opening that was, or how the one before had ended. */
  const [added, setAdded] = React.useState<{ app: string; during?: number; after?: string }>();
  const send = useSend(workspace, platform);
  const say = useSay();
  const add = React.useRef<HTMLButtonElement>(null);
  const list = React.useRef<HTMLDivElement>(null);
  const number = phone.opening?.number;
  const ended = phone.last?.at;
  // Once the phone was opened again it is there. This page looks only while somebody sees it, so it may hear of that when it is over.
  React.useEffect(() => {
    setAdded((was) => {
      if (!was) return was;
      if (number !== undefined) return number === was.during ? was : undefined;
      if (was.during !== undefined) return { app: was.app, after: ended }; // that was the opening without it
      return ended === was.after ? was : undefined;
    });
  }, [number, ended]);
  // He has come for this from another page.
  React.useEffect(() => {
    if (bring && takes) list.current?.scrollIntoView?.({ block: "center" });
  }, [bring, takes]);
  const had = React.useRef(adds);
  React.useEffect(() => {
    if (had.current && !adds) add.current?.focus();
    had.current = adds;
  }, [adds]);

  const close = () => {
    setApp(undefined);
    send.setNo(undefined);
    setAdds(false);
  };
  const go = (next?: App) => {
    setApp(next);
    send.setNo(undefined);
    if (!next) return;
    void send.send(next, async (sent) => {
      const now = await addApp(workspace, id, sent);
      const its = now.apps?.find((a) => a.build_id === sent.build_id && a.artifact === sent.artifact);
      setAdded(its && { app: its.app, during: now.opening?.number, after: now.last?.at });
      close();
      again();
    });
  };
  const takeOff = async (which: AppOnPhone) => {
    setBusy(true);
    setAdded(undefined);
    await removeApp(workspace, id, which.id).then(
      () => say(open ? `${which.app} is gone the next time you open the phone.` : `${which.app} is off the phone.`),
      (e: unknown) => say(`${which.app} is still on it. ${why(e)}`),
    );
    setBusy(false);
    // Its button goes with it, and the keys would begin at the top of the page again.
    (add.current ?? list.current)?.focus();
    again();
  };

  const shown: AppOnPhone[] = phone.apps ?? [{ id: "", app: phone.app, build_id: "", artifact: "" }];
  return (
    <div ref={list} tabIndex={-1} className="outline-none">
      {shown.length ? (
        <Rows label="Apps on it">
          {shown.map((a) => (
            <Row key={a.id} picture={<AppSign name={a.app} />} title={a.app} more={says(a, platform)}>
              {takes && (shown.length > 1 || (lastGoes && a.id)) ? (
                <Button look="word" about={a.app} disabled={busy} onClick={() => setOff(a)}>
                  Take it off
                </Button>
              ) : null}
            </Row>
          ))}
        </Rows>
      ) : (
        <p className="soft">Its browser, its settings and what else comes with {KIND_OF[platform]}. No app that you brought.</p>
      )}
      {/* Said to a screen reader too. */}
      <p aria-live="polite" className={added ? "small" : "vh"} style={{ marginTop: added ? 10 : 0 }}>
        {added ? `“${added.app}” is there the next time you open the phone.` : ""}
      </p>
      {!takes ? (
        <p className="small soft" style={{ marginTop: 10 }}>
          {stays(phone)
            ? shown.length
              ? "This phone has this one app. Make a new phone for another one."
              : "This phone takes no app at the moment."
            : `A phone for one time takes no ${shown.length ? "other app" : "app later"}.`}
        </p>
      ) : !adds ? (
        <Button
          ref={add}
          look="line"
          small
          className="mt-3.5"
          onClick={() => {
            setAdded(undefined);
            setAdds(true);
          }}
        >
          Bring an app
        </Button>
      ) : (
        <div className="gob" style={{ marginTop: 18 }}>
          {send.busy ? (
            <OnItsWay share={send.share!} app={app} doing="It goes on your phone" ready={send.ready} onStop={send.stop} />
          ) : (
            <>
              <ChooseApp
                word="Choose a file"
                hint=""
                kind={platform}
                then="goes on it"
                here={send.all.filter((a) => a.platform === platform && !apps.some((is) => is.build_id === a.build_id && is.artifact === a.artifact))}
                busy={false}
                no={send.no}
                instead={
                  <Button look="word" onClick={close}>
                    Not now
                  </Button>
                }
                onApp={go}
              />
              {send.no && !send.no.file && app ? (
                <div className="row">
                  <Button small onClick={() => go(app)}>
                    Try again
                  </Button>
                </div>
              ) : null}
              <p className="small soft">
                {open ? "Your phone is open: the app is there the next time you open it. " : ""}A newer version of an app that is on it takes its place, and what it saved stays. All apps of a phone together can have 150 MB.
              </p>
              {send.no?.file ? null : (
                <div>
                  <Button look="word" onClick={close}>
                    Not now
                  </Button>
                </div>
              )}
            </>
          )}
        </div>
      )}
      <Question open={!!off} title={`Take ${off?.app} off?`} yes="Take it off" no="Keep it" onClose={() => setOff(undefined)} onYes={() => void takeOff(off!)}>
        It goes from this phone, with all that it saved.{open ? " The phone is open now: the app is gone the next time you open it." : ""}
      </Question>
    </div>
  );
}
const stays = (phone: Phone) => phone.stays;
const KIND_OF = { android: "an Android", ios: "an iPhone" };

/** Another size is there from the next opening on: neither system changes under an app that is open. */
function ItsSize({ workspace, phone: { id, opening, platform }, now, all, again }: { workspace: string; phone: Phone; now: PhoneSize; all: PhoneSize[]; again(): void }) {
  const [to, setTo] = React.useState<PhoneSize>();
  const [busy, setBusy] = React.useState(false);
  const [mistake, setMistake] = React.useState<string>();
  const change = React.useRef<HTMLButtonElement>(null);
  const form = React.useRef<HTMLFormElement>(null);
  const edits = to !== undefined;
  const had = React.useRef(false);
  React.useEffect(() => {
    if (edits) form.current?.querySelector<HTMLInputElement>("input:checked")?.focus();
    else if (had.current) change.current?.focus();
    had.current = edits;
  }, [edits]);
  if (!edits) {
    const waits = opening?.size && opening.size !== now;
    return (
      <Row title="Its size" more={waits ? `${SIZE[now]} from the next time you open it. Now it is open as ${ON[platform][opening.size!]}.` : SIZE[now]}>
        <Button ref={change} look="line" small about="its size" onClick={() => setTo(now)}>
          Change
        </Button>
      </Row>
    );
  }
  const close = () => {
    setTo(undefined);
    setMistake(undefined);
  };
  const save = async () => {
    if (to === now) return close();
    setBusy(true);
    try {
      await resizePhone(workspace, id, to);
      close();
      again();
    } catch (e) {
      setMistake(why(e));
    }
    setBusy(false);
  };
  return (
    <li className="stk1">
      <form
        ref={form}
        className="w"
        onSubmit={(e) => {
          e.preventDefault();
          if (!busy) void save();
        }}
        onKeyDown={(e) => {
          if (e.key === "Escape") close();
        }}
      >
        <Sizes kind={platform} all={all} now={to} label="Its size" disabled={busy} onPick={setTo} />
        <p className="small soft">{opening ? "It is open now, and has the new size the next time you open it. " : ""}All that is on it stays.</p>
        {mistake ? (
          <p role="alert" className="mistake">
            {mistake}
          </p>
        ) : null}
        <div className="row" style={{ marginTop: 12 }}>
          <Button type="submit" small busy={busy}>
            Save
          </Button>
          <Button look="word" onClick={close}>
            Leave it
          </Button>
        </div>
      </form>
    </li>
  );
}

function Name({ workspace, phone: { id, name }, again }: { workspace: string; phone: Phone; again(): void }) {
  const [to, setTo] = React.useState<string>();
  const [busy, setBusy] = React.useState(false);
  const [mistake, setMistake] = React.useState<string>();
  const change = React.useRef<HTMLButtonElement>(null);
  const field = React.useRef<HTMLInputElement>(null);
  const edits = to !== undefined;
  const had = React.useRef(false);
  React.useEffect(() => {
    if (edits) field.current?.select();
    else if (had.current) change.current?.focus();
    had.current = edits;
  }, [edits]);
  if (!edits)
    return (
      <Row title="Its name" more={name}>
        <Button ref={change} look="line" small about="its name" onClick={() => setTo(name)}>
          Change
        </Button>
      </Row>
    );
  const close = () => {
    setTo(undefined);
    setMistake(undefined);
  };
  const save = async () => {
    const next = to.trim();
    if (!next || next === name) return close();
    setBusy(true);
    try {
      await renamePhone(workspace, id, next);
      close();
      again();
    } catch (e) {
      setMistake(why(e));
    }
    setBusy(false);
  };
  return (
    <li className="stk1">
      <form
        className="w"
        onSubmit={(e) => {
          e.preventDefault();
          if (!busy) void save();
        }}
        onKeyDown={(e) => {
          if (e.key === "Escape") close();
        }}
      >
        <Input ref={field} label="Its name" value={to} maxLength={60} autoComplete="off" mistake={mistake} onChange={(e) => setTo(e.target.value)} />
        <div className="row" style={{ marginTop: 12 }}>
          <Button type="submit" small busy={busy}>
            Save
          </Button>
          <Button look="word" onClick={close}>
            Leave it
          </Button>
        </div>
      </form>
    </li>
  );
}
