"use client";

import * as React from "react";

import { Player } from "@/app/demo/player";
import { FocusedHeading } from "@/components/visitor-message";
import { BuyAndOpen } from "@/components/phones/buy-and-open";
import { Button, Progress } from "@/design";
import { atMost } from "@/design/amount";
import { ApiError } from "@/lib/api";
import { Awake } from "@/lib/demo/awake";
import { isPhone, recall, remember } from "@/lib/demo/calls";
import { goFull, isApple, leaveFull } from "@/lib/demo/full-screen";
import { fit, isOwnWindow } from "@/lib/demo/own-window";
import { usualSeconds } from "@/lib/demo/progress";
import type { DemoState } from "@/lib/demo/protocol";
import { Speaks, type Voice } from "@/lib/demo/voice";
import { door } from "@/lib/door";
import { forgetPaid, goesToPay, paidFor, useArrival, useOffer, type Paid } from "@/lib/pay-and-open";
import {
  billingOf,
  clock,
  DELETED,
  goneOf,
  isGone,
  isLost,
  isMoved,
  isPause,
  isPausedHere,
  isUsedUp,
  ITS_MAC,
  lacksApp,
  losesWork,
  newOf,
  nextMinutes,
  noLonger,
  onePhone,
  openPhone,
  ownerOf,
  refusedToOpen,
  saved,
  stopped,
  takeBegins,
  wasPausedHere,
  wentWithThem,
  when,
  type Choice,
  type Over,
  type Phone,
} from "@/lib/phones";
import { useSettled } from "@/lib/use-settled";

import { aboutIt, AllPhones, Mine, Told, useMine, useOwnWindow, Way, Whole } from "./frame";
import { OWN } from "./own-view";
import { Rise } from "./rise";

type Stage =
  | { at: "looks" }
  /** It is paused, and he has come by its address: nothing happens before he presses "Open it". */
  | { at: "door"; note?: string }
  /** He has paid for it a moment ago. It opens as soon as that has arrived. `unpaid`: it does not look as if. */
  | { at: "pays"; paid: Paid; unpaid?: string | true }
  | { at: "opens" }
  /** A Mac still saves what he did the last time. Then it opens by itself. `moves`: that Mac has to go, and he had it open. */
  | { at: "saves"; long: boolean; moves?: boolean }
  /** It does not start with what was saved last. */
  | { at: "choice"; phone: Phone }
  /** `after`: how the phone is now, once its opening is over. */
  | { at: "message"; words: Over; ended?: boolean; after?: Phone }
  | { at: "elsewhere"; opening: Opening }
  | { at: "open"; opening: Opening; first?: DemoState };

interface Opening {
  id: string;
  key: string;
}

const nothing = () => {};

/** So often the page asks whether all is saved. */
const AGAIN = 3_000;
/**
 * A save takes up to 15 s (an Android phone rests before it, ADR 0008), and then it has to be sent. After this time he may
 * want to go on without it, but not before: that costs him what he did last.
 */
const LONG = 45_000;

/** He has paid, and it went back or was closed by one of us. */
const PAYS_OTHER: Over = {
  title: "The phone did not open.",
  text: "Your balance says what became of your payment.",
  again: false,
  why: "payment",
};
const PAYS_HELP: Over = {
  title: "Your payment needs a look.",
  text: "Ping has said something about it that we do not understand yet. The phone stays as it is. Your balance says what happens next.",
  again: false,
  why: "payment",
};

/**
 * A phone of a customer on the whole screen of a mobile, or in a window of its own on a computer. From
 * the start on it is the player of a demo (app/demo/player.tsx) that speaks to its owner, with his own page around it.
 */
export function OwnPhone({ buildUrl, id, workspace }: { buildUrl: string; id: string; workspace: string }) {
  const [stage, setStage] = React.useState<Stage>({ at: "looks" });
  const [phone, setPhone] = React.useState<Phone>();
  const [paid, setPaid] = React.useState<string>();
  const [held, setHeld] = React.useState(false);
  const [awake] = React.useState(() => new Awake(setHeld));
  const name = phone?.name ?? "Your phone";
  const known = React.useRef<Phone>();
  known.current = phone;

  const no = React.useCallback((e: unknown) => {
    if (e instanceof ApiError && e.status === 401) {
      const { pathname, search } = window.location;
      window.location.assign(door(pathname + search));
      return;
    }
    setStage({ at: "message", words: refusedToOpen(e, known.current) });
  }, []);

  /** `again`: he has it already, and loads its page once more. */
  const open = React.useCallback(async (choice?: Choice, again = false) => {
    awake.on(); // still in the click, if there was one
    if (isPhone() && !isApple()) void goFull();
    setStage({ at: "opens" });
    wasPausedHere(id); // before: this time he has not
    try {
      const { id: opening, viewer_key: key, ...first } = await openPhone(workspace, id, choice);
      forgetPaid(); // it is open: what he has paid for does not open it once more
      const was = recall();
      // After a reload the bar goes on, and so does a pause that nobody has heard yet. A new "Open" is another wish.
      remember({ id: opening, key, ...(was.id === opening && { start: was.start, ending: again ? was.ending : undefined }) });
      setStage({ at: "open", opening: { id: opening, key }, first });
    } catch (e) {
      const code = e instanceof ApiError ? e.code : "";
      if (code === "saving") return setStage({ at: "saves", long: false });
      const bought = code === "no_credit" && paidFor(id); // it is on its way
      if (bought) return setStage({ at: "pays", paid: bought });
      if (code === "data_unreadable") {
        const now = await onePhone(workspace, id).catch(() => undefined);
        if (now?.data) return setStage({ at: "choice", phone: now });
      }
      no(e);
    }
  }, [awake, workspace, id, no]);

  const begun = React.useRef(false);
  React.useEffect(() => {
    if (begun.current) return;
    begun.current = true;
    if (isOwnWindow()) fit();
    const bought = paidFor(id);
    const begins = takeBegins(id);
    // His press counts first: he may have GRID by now. If not, `open` waits for the payment.
    if (begins) void open();
    else if (bought) setStage({ at: "pays", paid: bought });
    onePhone(workspace, id).then(
      (p) => {
        setPhone(p);
        if (begins || bought) return;
        // He has loaded the page again, or comes back to a phone that has gone on without him.
        if (p.state === "running") void open(undefined, true);
        else setStage({ at: "door" });
      },
      (e: unknown) => {
        if (begins) return; // the start says it
        if (!bought || (e instanceof ApiError && [401, 403, 404].includes(e.status))) no(e);
      },
    );
  }, [id, workspace, open, no]);

  useArrival(workspace, stage.at === "pays" ? stage.paid : {}, (is, top) => {
    if (is === "unpaid") return setStage((s) => (s.at === "pays" ? { ...s, unpaid: top?.pay_at ?? true } : s));
    if (is === "signed_out") return no(new ApiError(401, "unauthenticated", "")); // after that it goes on here
    forgetPaid();
    if (is === "help" || is === "other") return setStage({ at: "message", words: is === "help" ? PAYS_HELP : PAYS_OTHER });
    if (is !== "here") return setStage({ at: "door", note: is === "none" ? "You did not pay, and nothing was charged." : undefined });
    setPaid(top && atMost(BigInt(top.added)));
    void open();
  });

  const live = stage.at === "open" || stage.at === "opens" || stage.at === "pays";
  React.useEffect(() => {
    if (!live) return;
    awake.on();
    return () => awake.off();
  }, [live, awake]);
  const website = stage.at === "message" || stage.at === "choice" || stage.at === "elsewhere";
  React.useEffect(() => {
    if (website) void leaveFull();
  }, [website]);

  // While a Mac saves, and after an end: what becomes of the things that he did in the phone.
  const saves = stage.at === "saves";
  const moves = stage.at === "saves" && !!stage.moves;
  const ended = stage.at === "message" && stage.ended && !stage.after;
  React.useEffect(() => {
    if (!saves && !ended) return;
    let gone = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const look = async () => {
      const now = await onePhone(workspace, id).catch(() => undefined); // it asks again
      if (gone) return;
      const stands = now && now.state !== "saving" && now.state !== "running";
      if (now) setPhone(now);
      // It goes on by itself only with all that he did, and only where nobody has opened it meanwhile.
      if (now && moves && (now.state === "running" || (stands && losesWork(now)))) return setStage({ at: "message", words: stopped("moving", now), after: now });
      // It has said that it opens when all is saved. When the last save did not work he hears that first, and opens it himself.
      if (stands && saves) return losesWork(now) ? setStage({ at: "door" }) : void open();
      if (stands) return setStage((s) => (s.at === "message" ? { ...s, after: now } : s));
      timer = setTimeout(look, AGAIN);
    };
    void look();
    const long = setTimeout(() => setStage((s) => (s.at === "saves" ? { ...s, long: true } : s)), LONG);
    return () => {
      gone = true;
      clearTimeout(timer);
      clearTimeout(long);
    };
  }, [saves, moves, ended, workspace, id, open]);

  const over = (words: Over) => {
    remember({});
    setPaid(undefined);
    if (stage.at === "open" && isMoved(words) && phone?.keeps_data) return setStage({ at: "saves", long: false, moves: true });
    // A temporary one is gone then, and nothing of it is saved.
    setStage({ at: "message", words, ended: phone?.stays !== false });
    if (!isPause(words)) return;
    // For the service a phone that somebody deletes is paused first. Only the phone itself knows the difference.
    const instead = (words: Over) => setStage((was) => (was.at === "message" && isPause(was.words) ? { at: "message", words } : was));
    onePhone(workspace, id)
      .then(
        (p) => (p.state === "deleted" ? DELETED : undefined),
        (e: unknown) => (e instanceof ApiError && e.code === "not_found" ? goneOf(phone) : undefined),
      )
      .then((other) => {
        if (other) instead(other);
        // He has paused it at this computer, here or on the page with all phones: a window of its own has nothing
        // more to say. Paused on another device, it stays: a window that goes without a word looks like a fault.
        else if (isOwnWindow() && (wasPausedHere(id) || isPausedHere(words))) window.close();
      });
  };
  // The phone goes on in another tab, or on another device. Once it is paused there, that is not true any more.
  const ends = React.useRef(over);
  ends.current = over;
  const elsewhere = stage.at === "elsewhere";
  React.useEffect(() => {
    if (!elsewhere) return;
    let on = true;
    const tell = (words: Over) => on && ends.current(words);
    const look = () => {
      if (document.visibilityState !== "visible") return;
      onePhone(workspace, id).then(
        (p) => p.state !== "running" && tell(noLonger(p)),
        // Nothing else says how the phone is, and the next look comes soon.
        (e: unknown) => e instanceof ApiError && e.code === "not_found" && tell(goneOf(known.current)),
      );
    };
    look();
    const t = setInterval(look, 5000);
    document.addEventListener("visibilitychange", look);
    return () => {
      on = false;
      clearInterval(t);
      document.removeEventListener("visibilitychange", look);
    };
  }, [elsewhere, workspace, id]);
  const voice = React.useMemo<Voice>(
    () => ({
      ...ownerOf(phone),
      name: phone?.name,
      buy: billingOf(workspace),
      leaves: () => document.querySelector<HTMLElement>("[data-out]")?.focus(),
    }),
    [phone, workspace],
  );
  // What comes in the place of something that he could press waits a moment. The first thing on the page does not.
  const first = stage.at === "looks" || (stage.at === "pays" && !stage.unpaid);
  const ready = useSettled(first ? undefined : stage.at === "message" ? stage.words.title : `${stage.at} ${stage.at === "saves" && stage.long}`);
  const mine = React.useMemo(() => ({ workspace, id, phone, paid, ready }), [workspace, id, phone, paid, ready]);

  const page = () => {
    switch (stage.at) {
      case "looks":
        return (
          <Whole of="wait">
            <div className="rise">
              <div className="rl field night">
                <div className="rt">
                  <Way />
                  <h1 className="rh">{name}</h1>
                  <p role="status" className="note">
                    One moment.
                  </p>
                </div>
              </div>
            </div>
          </Whole>
        );
      case "door":
        return <Door note={stage.note} onOpen={() => void open()} />;
      case "pays":
        if (stage.unpaid)
          return (
            <Told
              title="Your payment is not here yet."
              text="If you have just paid, it takes a moment: then the phone opens by itself. If you have not, nothing was charged."
            >
              {stage.unpaid === true ? null : (
                <a className="btn" href={stage.unpaid} {...goesToPay({ topup: stage.paid.topup, phone: id, workspace })}>
                  Go on paying
                </a>
              )}
              <Button
                look="line"
                onClick={() => {
                  forgetPaid();
                  setStage({ at: "door" });
                }}
              >
                Not now
              </Button>
            </Told>
          );
        return (
          <Whole of="wait">
            <Opening held={held} title={`${name} opens when your GRID are here.`} at={0} first="Your GRID arrive" />
          </Whole>
        );
      case "opens":
        return (
          <Whole of="wait">
            <Opening held={held} at={0} seconds={phone && usualSeconds(phone.platform)} />
          </Whole>
        );
      case "saves":
        return <Saves long={stage.long} moves={stage.moves} onOpen={(choice) => void open(choice)} />;
      case "choice":
        return <Which phone={stage.phone} onOpen={(choice) => void open(choice)} />;
      case "message":
        return <Message words={stage.words} now={stage.ended && phone?.state === "saving" ? phone : stage.after} onOpen={() => void open()} />;
      case "elsewhere":
        return (
          <Told title="You have it open somewhere else." text="It can be in one place at a time. Everything on it stays.">
            <Button
              onClick={() => {
                if (isPhone() && !isApple()) void goFull();
                setStage({ at: "open", opening: stage.opening });
              }}
            >
              Go on here
            </Button>
            <AllPhones />
          </Told>
        );
      case "open":
        return (
          <Speaks value={voice}>
            <Player
              key={stage.opening.id}
              buildUrl={buildUrl}
              id={stage.opening.id}
              viewerKey={stage.opening.key}
              first={stage.first}
              held={held}
              apart={false}
              end={false}
              onOver={over}
              onElsewhere={() => setStage({ at: "elsewhere", opening: stage.opening })}
              onGone={() => over(voice.unknown)}
              onHere={nothing}
              look={OWN}
            />
          </Speaks>
        );
    }
  };
  return <Mine.Provider value={mine}>{page()}</Mine.Provider>;
}

/** Until our service has answered: the same picture as from then on. */
function Opening({ held, at, seconds, title, first }: { held: boolean; at: number; seconds?: number; title?: string; first?: string }) {
  const { phone, paid } = useMine();
  const name = phone?.name ?? "Your phone";
  const { machine, phone: starts, install, open } = ownerOf(phone).steps!;
  const before = first ?? (paid && `Your ${paid} GRID are here`);
  return (
    <Rise
      title={title ?? (seconds === undefined ? `${name} is opening.` : `until ${name} opens`)}
      seconds={seconds}
      steps={[...(before ? [before] : []), machine!, starts!, install!, open!]}
      at={paid ? 1 : at}
      note={`It costs nothing until it is open.${isPhone() && !held ? " Touch the page now and then, so that your screen stays on." : ""}`}
      kind={phone?.platform}
      form={phone?.size}
    />
  );
}

/** He has come by its address. Only his press opens it: from then on it costs. */
function Door({ note, onOpen }: { note?: string; onOpen(): void }) {
  const { phone } = useMine();
  const name = phone?.name ?? "Your phone";
  const words = phone?.last && stopped(phone.last.reason, phone);
  const poor = !!phone?.cost && !phone.cost.free && phone.cost.minutes === 0;
  return (
    <Told
      title={!phone ? "Your phone" : phone.last ? `${name} is paused.` : `${name} is ready to open.`}
      tab={name}
      text={
        <>
          {note ? `${note} ` : ""}
          {phone && (saved(phone) ?? "It was made for one time: it goes for good when you pause it.")}
          {words && !isPause(words) && !isUsedUp(words) && !note ? ` The last time: ${words.title}` : ""}
        </>
      }
      after={
        <p id="cost" className="small soft mt-5">
          {phone?.cost ? nextMinutes(phone.cost) : "It uses GRID by the minute, from the moment it is open until you pause it."}
        </p>
      }
    >
      {poor ? (
        <Buys />
      ) : (
        <Button aria-describedby="cost" onClick={onOpen}>
          Open it
        </Button>
      )}
      <AllPhones />
    </Told>
  );
}

/** A Mac still has what he did last. */
function Saves({ long, moves, onOpen }: { long: boolean; moves?: boolean; onOpen(choice: Choice): void }) {
  const { phone } = useMine();
  const name = phone?.name ?? "Your phone";
  const at = phone?.data && when(phone.data.saved_at);
  const lost = isLost(phone);
  const until = phone?.saves_until && clock(phone.saves_until);
  const text = lost
    ? `Perhaps it comes back and saves what you did last.${until ? ` We wait for it until ${until}.` : ""} If it does not, ${name} opens ${at ? `as it was ${at}` : "fresh"}.`
    : moves
      ? `${ITS_MAC} What you did last is being saved. Then it opens again by itself, and until then it costs nothing.`
      : "What you did last is being saved. Then it opens by itself.";
  return (
    <Told
      title={lost ? "The Mac under it went away." : moves ? `${name} moves to another Mac.` : `${name} is being saved.`}
      text={text}
      after={
        <>
          {long || lost ? (
            <p id="now" className="small soft mt-4">
              If you do not wait, everything that the Mac has not saved yet is lost.
            </p>
          ) : null}
          <StillWaits key={`${lost}`} until={lost ? phone?.saves_until : undefined} />
        </>
      }
    >
      {long || lost ? (
        <Button aria-describedby="now" onClick={() => onOpen({ now: true })}>
          Do not wait, open it {at ? `as ${at}` : "fresh"}
        </Button>
      ) : null}
      <AllPhones />
    </Told>
  );
}

/** What was saved last cannot be read. Nothing of it is thrown away before he has chosen. */
function Which({ phone: { name, data, before }, onOpen }: { phone: Phone; onOpen(choice: Choice): void }) {
  const [last, first] = [when(data!.saved_at), before && when(before.saved_at)];
  return (
    <Told
      title={`${name} does not start with what was saved last.`}
      text={
        first
          ? `That was saved ${last}. You can open the phone as it was ${first}: anything you did after that is lost then. Or try once more.`
          : `That was saved ${last}, and there is nothing older. Try once more. If it does not start again, write to us: what is saved stays until then.`
      }
    >
      {before ? <Button onClick={() => onOpen({ version: before.version })}>{`Open it as it was ${first}`}</Button> : null}
      <Button look={before ? "line" : "full"} onClick={() => onOpen({ version: data!.version })}>
        Try once more
      </Button>
      <AllPhones />
    </Told>
  );
}

/** Why it does not run, what is safe, and what he can do. `now`: how the phone is since. */
function Message({ words, now, onOpen }: { words: Over; now?: Phone; onOpen(): void }) {
  const mine = useMine();
  const none = isUsedUp(words);
  const own = useOwnWindow();
  return (
    <Told title={words.title} text={isPause(words) && now && losesWork(now) ? "Its minutes cost nothing now." : words.text} now={now && saved(now)}>
      {none ? <Buys goesOn /> : wentWithThem(words) ? <ToBalance>Buy GRID</ToBalance> : null}
      {words.why === "payment" ? <ToBalance>Look at my balance</ToBalance> : null}
      {lacksApp(words) ? (
        <a className="btn" href={aboutIt(mine, true)} target={own ? "_blank" : undefined} rel="noopener">
          Bring the app again
        </a>
      ) : null}
      {isGone(words) ? (
        <a className="btn" href={newOf(mine.workspace, mine.phone)} target={own ? "_blank" : undefined} rel="noopener">
          Make a new phone
        </a>
      ) : null}
      {/* He may have bought in another place. */}
      {words.again || none ? (
        <Button look={none ? "line" : "full"} onClick={onOpen}>
          {isPause(words) || isMoved(words) || none ? "Open it again" : "Try again"}
        </Button>
      ) : null}
      <AllPhones full={!words.again && !none && !words.why} />
    </Told>
  );
}

/** He pays, and it opens or goes on. Who may not buy, and where nothing is sold, is led to the balance, which says why. */
function Buys({ goesOn }: { goesOn?: boolean }) {
  const { workspace, id } = useMine();
  const offer = useOffer(workspace);
  return offer ? <BuyAndOpen workspace={workspace} id={id} offer={offer} goesOn={goesOn} /> : <ToBalance>Buy GRID</ToBalance>;
}

/** Beside a phone that has a window of its own. */
function ToBalance({ children }: { children: string }) {
  const { workspace } = useMine();
  return (
    <a className="btn" href={billingOf(workspace)} target={useOwnWindow() ? "_blank" : undefined} rel="noopener">
      {children}
    </a>
  );
}

/**
 * How long it still takes. Undefined `until`: a save, which is usually over after some 20 seconds and which nobody can follow, so
 * the bar slows down before its end. Else the moment after which we do not wait any more.
 */
function StillWaits({ until }: { until?: string }) {
  const [since] = React.useState(Date.now);
  const [now, setNow] = React.useState(since);
  React.useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, []);
  const gone = now - since;
  const all = until ? Date.parse(until) - since : 0;
  const share = all > 0 ? Math.min(1, gone / all) : 1 - Math.exp(-gone / 15_000);
  return <Progress label={until ? "How long we still wait" : "How far the save is"} value={share * 100} />;
}
