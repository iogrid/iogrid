"use client";

import * as React from "react";

import { Room } from "@/app/demo/demo";
import { Cover, FullWait, NAME, Stage as FullStage } from "@/app/demo/full-view";
import { Waiting } from "@/app/demo/parts";
import { Player } from "@/app/demo/player";
import { Button } from "@/components/ui/button";
import { FocusedHeading, Message } from "@/components/visitor-message";
import { ApiError } from "@/lib/api";
import { Awake } from "@/lib/demo/awake";
import { isPhone, recall, remember } from "@/lib/demo/calls";
import { goFull, isApple, leaveFull } from "@/lib/demo/full-screen";
import { fit, isOwnWindow } from "@/lib/demo/own-window";
import type { DemoState } from "@/lib/demo/protocol";
import { Speaks, type Voice } from "@/lib/demo/voice";
import type { Words } from "@/lib/demo/words";
import {
  billingOf,
  clock,
  DELETED,
  GONE,
  isLost,
  isPause,
  NO_TOKENS,
  noLonger,
  onePhone,
  openPhone,
  ownerOf,
  PAUSED,
  phonesOf,
  saved,
  takeBegins,
  wasPausedHere,
  when,
  why,
  type Choice,
  type Phone,
} from "@/lib/phones";

import { Used } from "./used";

type Stage =
  | { at: "looks" }
  /** It is paused, and he has come by its address: nothing happens before he presses "Open". */
  | { at: "door" }
  | { at: "opens" }
  /** A Mac still saves what he did the last time. Then it opens by itself. */
  | { at: "saves"; long: boolean }
  /** It does not start with what was saved last. */
  | { at: "choice"; phone: Phone }
  /** `after`: how the phone is now, once its opening is over. */
  | { at: "message"; words: Words; ended?: boolean; after?: Phone }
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

/**
 * A phone of a customer on the whole screen of a mobile, or in a window of its own on a computer. From
 * the start on it is the page of a demo (app/demo/player.tsx) that speaks to its owner.
 */
export function OwnPhone({ buildUrl, id, workspace }: { buildUrl: string; id: string; workspace: string }) {
  const [stage, setStage] = React.useState<Stage>({ at: "looks" });
  const [phone, setPhone] = React.useState<Phone>();
  const [held, setHeld] = React.useState(false);
  const [awake] = React.useState(() => new Awake(setHeld));
  const name = phone?.name ?? "Your phone";

  const no = React.useCallback((e: unknown) => {
    if (e instanceof ApiError && e.status === 401) {
      const { pathname, search } = window.location;
      window.location.assign(`/account?${new URLSearchParams({ callbackUrl: pathname + search })}`);
      return;
    }
    const gone = e instanceof ApiError && ["not_found", "phone_deleted", "iphone_not_open", "app_gone"].includes(e.code);
    setStage({ at: "message", words: { title: "The phone does not open.", text: why(e), again: !gone } });
  }, []);

  /** `again`: he has it already, and loads its page once more. */
  const open = React.useCallback(async (choice?: Choice, again = false) => {
    awake.on(); // still in the click, if there was one
    if (isPhone() && !isApple()) void goFull();
    setStage({ at: "opens" });
    wasPausedHere(id); // before: this time he has not
    try {
      const { id: opening, viewer_key: key, ...first } = await openPhone(workspace, id, choice);
      const was = recall();
      // After a reload the bar goes on, and so does a pause that nobody has heard yet. A new "Open" is another wish.
      remember({ id: opening, key, ...(was.id === opening && { start: was.start, ending: again ? was.ending : undefined }) });
      setStage({ at: "open", opening: { id: opening, key }, first });
    } catch (e) {
      const code = e instanceof ApiError ? e.code : "";
      if (code === "saving") return setStage({ at: "saves", long: false });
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
    const begins = takeBegins(id);
    if (begins) void open();
    onePhone(workspace, id).then(
      (p) => {
        setPhone(p);
        if (begins) return;
        // He has loaded the page again, or comes back to a phone that has gone on without him.
        if (p.state === "running") void open(undefined, true);
        else setStage({ at: "door" });
      },
      (e: unknown) => {
        if (!begins) no(e); // else the start says it
      },
    );
  }, [id, workspace, open, no]);

  const live = stage.at === "open" || stage.at === "opens";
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
      if (stands && saves) return void open();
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
  }, [saves, ended, workspace, id, open]);

  const over = (words: Words) => {
    remember({});
    // A temporary one is gone then, and nothing of it is saved.
    setStage({ at: "message", words, ended: phone?.stays !== false });
    if (!isPause(words)) return;
    // For the service a phone that somebody deletes is paused first. Only the phone itself knows the difference.
    const instead = (words: Words) => setStage((was) => (was.at === "message" && isPause(was.words) ? { at: "message", words } : was));
    onePhone(workspace, id)
      .then(
        (p) => (p.state === "deleted" ? DELETED : undefined),
        (e: unknown) => (e instanceof ApiError && e.code === "not_found" ? GONE : undefined),
      )
      .then((other) => {
        if (other) instead(other);
        // He has paused it at this computer, here or on the page with all phones: a window of its own has nothing
        // more to say. Paused on another device, it stays: a window that goes without a word looks like a fault.
        else if (isOwnWindow() && (wasPausedHere(id) || words === PAUSED)) window.close();
      });
  };
  // The phone goes on in another tab, or on another device. Once it is paused there, that is not true any more.
  const ends = React.useRef(over);
  ends.current = over;
  const elsewhere = stage.at === "elsewhere";
  React.useEffect(() => {
    if (!elsewhere) return;
    let on = true;
    const tell = (words: Words) => on && ends.current(words);
    const look = () => {
      if (document.visibilityState !== "visible") return;
      onePhone(workspace, id).then(
        (p) => p.state !== "running" && tell(noLonger(p)),
        // Nothing else says how the phone is, and the next look comes soon.
        (e: unknown) => e instanceof ApiError && e.code === "not_found" && tell(GONE),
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
    () => ({ ...ownerOf(phone), name: phone?.name, buy: billingOf(workspace), used: <Used workspace={workspace} id={id} /> }),
    [phone, workspace, id],
  );

  switch (stage.at) {
    case "looks":
      return (
        <FullStage of="wait">
          <Cover app={name} title={<h1 className={NAME}>{name}</h1>}>
            <p role="status" className="text-center text-muted-foreground">
              One moment.
            </p>
          </Cover>
        </FullStage>
      );
    case "door":
      return (
        <FullStage of="wait">
          <Cover app={name} title={<h1 className={NAME}>{name}</h1>}>
            <div className="mt-auto">
              {phone && <p className="mb-2 text-balance text-center text-sm">{saved(phone)}</p>}
              <p id="cost" className="text-balance text-center text-sm text-muted-foreground">
                It uses tokens by the minute, from the moment your phone is there until you pause it.
              </p>
              <Button size="lg" className="mt-4 h-14 w-full rounded-2xl text-lg" aria-describedby="cost" onClick={() => void open()}>
                Open
              </Button>
              <AllPhones workspace={workspace} className="mt-2 w-full" />
            </div>
          </Cover>
        </FullStage>
      );
    case "opens":
      return (
        <FullStage of="wait">
          <FullWait app={name} title={`${name} is starting`} happens="One moment. We are asking for a machine." held={held} late={false} />
        </FullStage>
      );
    case "saves": {
      const at = phone?.data && when(phone.data.saved_at);
      const lost = isLost(phone);
      return (
        <FullStage of="wait">
          <Cover app={name} title={<FocusedHeading className={NAME}>{name}</FocusedHeading>}>
            <Waiting
              happens={lost ? "We lost contact with the machine that had your phone. If it comes back, it saves what you did last." : "What you did last is being saved. Then your phone opens by itself."}
              held={held}
              late={false}
            />
            {(stage.long || lost) && (
              <div className="mt-auto pt-6">
                <p id="now" className="text-balance text-center text-sm text-muted-foreground">
                  {phone?.saves_until && `We wait for the machine at the longest until ${clock(phone.saves_until)}. `}
                  If you open the phone now, everything that the machine has not saved yet is lost.
                </p>
                <Button size="lg" className="mt-4 h-14 w-full rounded-2xl text-lg" aria-describedby="now" onClick={() => void open({ now: true })}>
                  {at ? `Open as it was ${at}` : "Start it fresh"}
                </Button>
                <AllPhones workspace={workspace} className="mt-2 w-full" />
              </div>
            )}
          </Cover>
        </FullStage>
      );
    }
    case "choice": {
      const { data, before } = stage.phone;
      const [last, first] = [when(data!.saved_at), before && when(before.saved_at)];
      return (
        <Room>
          <Message
            title={`${name} does not start with what was saved last.`}
            text={
              first
                ? `That was saved ${last}. You can open the phone as it was ${first}. Anything you did after that is lost then. Or try once more.`
                : `That was saved ${last}, and there is nothing older. Please try once more. If it does not start again, write to us: what is saved stays until then.`
            }
          >
            <div className="flex flex-wrap gap-3">
              {before && (
                <Button size="lg" onClick={() => void open({ version: before.version })}>
                  {`Open as it was ${first}`}
                </Button>
              )}
              <Button size="lg" variant={before ? "secondary" : "default"} onClick={() => void open({ version: data!.version })}>
                Try once more
              </Button>
              <AllPhones workspace={workspace} />
            </div>
          </Message>
        </Room>
      );
    }
    case "message": {
      const { title, text, again } = stage.words;
      const now = stage.ended && phone?.state === "saving" ? phone : stage.after;
      return (
        <Room>
          <Message key={title} title={title} text={text}>
            <p role="status" className="-mt-4 mb-8 text-lg">
              {now && saved(now)}
            </p>
            <div className="flex flex-wrap gap-3">
              {title === NO_TOKENS.title && (
                <Button asChild size="lg">
                  <a href={billingOf(workspace)} target={isOwnWindow() ? "_blank" : undefined} rel="noopener">
                    Buy tokens
                  </a>
                </Button>
              )}
              {(again || stage.words === NO_TOKENS) && (
                <Button size="lg" variant={again ? "default" : "secondary"} onClick={() => void open()}>
                  Open again
                </Button>
              )}
              <AllPhones workspace={workspace} />
            </div>
          </Message>
        </Room>
      );
    }
    case "elsewhere":
      return (
        <Room>
          <Message title="This phone is open in another tab or window." text="Only one of them at a time can show it.">
            <div className="flex flex-wrap gap-3">
              <Button
                size="lg"
                onClick={() => {
                  if (isPhone() && !isApple()) void goFull();
                  setStage({ at: "open", opening: stage.opening });
                }}
              >
                Use it here
              </Button>
              <AllPhones workspace={workspace} />
            </div>
          </Message>
        </Room>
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
          />
        </Speaks>
      );
  }
}

/** The way back. The window of a phone lies over the page with all of them. */
function AllPhones({ workspace, className }: { workspace: string; className?: string }) {
  // Our server does not know in which window it is.
  const [own, setOwn] = React.useState(false);
  React.useEffect(() => setOwn(isOwnWindow()), []);
  return own ? (
    <Button size="lg" variant="secondary" className={className} onClick={() => window.close()}>
      Close this window
    </Button>
  ) : (
    <Button asChild size="lg" variant="secondary" className={className}>
      <a href={phonesOf(workspace)}>All my phones</a>
    </Button>
  );
}
