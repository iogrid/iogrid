"use client";

import * as React from "react";

import { Room } from "@/app/demo/demo";
import { Cover, FullWait, NAME, Stage as FullStage } from "@/app/demo/full-view";
import { Player } from "@/app/demo/player";
import { Button } from "@/components/ui/button";
import { Message } from "@/components/visitor-message";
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
  DELETED,
  GONE,
  isPause,
  NO_TOKENS,
  noLonger,
  onePhone,
  openPhone,
  ownerOf,
  PAUSED,
  phonesOf,
  takeBegins,
  wasPausedHere,
  why,
  type Phone,
} from "@/lib/phones";

import { Used } from "./used";

type Stage =
  | { at: "looks" }
  /** It is paused, and he has come by its address: nothing happens before he presses "Open". */
  | { at: "door" }
  | { at: "opens" }
  | { at: "message"; words: Words }
  | { at: "elsewhere"; opening: Opening }
  | { at: "open"; opening: Opening; first?: DemoState };

interface Opening {
  id: string;
  key: string;
}

const nothing = () => {};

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

  const open = React.useCallback(async (again = false) => {
    awake.on(); // still in the click, if there was one
    if (isPhone() && !isApple()) void goFull();
    setStage({ at: "opens" });
    wasPausedHere(id); // before: this time he has not
    try {
      const { id: opening, viewer_key: key, ...first } = await openPhone(workspace, id);
      const was = recall();
      // After a reload the bar goes on, and so does a pause that nobody has heard yet. A new "Open" is another wish.
      remember({ id: opening, key, ...(was.id === opening && { start: was.start, ending: again ? was.ending : undefined }) });
      setStage({ at: "open", opening: { id: opening, key }, first });
    } catch (e) {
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
        if (p.state === "running") void open(true);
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
  const website = stage.at === "message" || stage.at === "elsewhere";
  React.useEffect(() => {
    if (website) void leaveFull();
  }, [website]);

  const over = (words: Words) => {
    remember({});
    setStage({ at: "message", words });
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
    case "message": {
      const { title, text, again } = stage.words;
      return (
        <Room>
          <Message key={title} title={title} text={text}>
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
