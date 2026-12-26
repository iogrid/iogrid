"use client";

import * as React from "react";

import { Button } from "@/components/ui/button";
import { Message } from "@/components/visitor-message";
import { Awake } from "@/lib/demo/awake";
import { drop, find, isPhone, keep, recall, remember, startDemo, takeReference } from "@/lib/demo/calls";
import { goFull, isApple, leaveFull } from "@/lib/demo/full-screen";
import { fit, isOwnWindow, openOwn, sayTo, useHere, type Here } from "@/lib/demo/own-window";
import type { DemoState } from "@/lib/demo/protocol";
import { REASONS, REFUSALS, THE_APP, type Words } from "@/lib/demo/words";

import { Before } from "./before";
import { Cover, FullWait, NAME, Stage as FullStage } from "./full-view";
import { Own } from "./own";
import { Player } from "./player";

type Stage =
  | { at: "intro"; asking: boolean }
  | { at: "message"; words: Words }
  | { at: "elsewhere"; id: string; viewerKey: string }
  /**
   * On a computer: the phone is in a window of its own, and this page tells about it. `far`: another
   * page has opened that window, so the browser does not let this one bring it to the front.
   */
  | { at: "own"; name: string; isNew: boolean; far?: boolean }
  | { at: "demo"; id: string; viewerKey: string; first?: DemoState };

/**
 * The page of a visitor. It asks our service nothing before he presses "Open": a program that only
 * looks at links, as many chats and mail filters do, must not start a machine. Only whoever has a
 * demo already goes straight back to it.
 *
 * On a computer "Open" opens a window (own-window.ts), and the same page in there has the phone.
 * `own`: our server was asked for that window.
 */
export function Demo({ buildUrl, own = false }: { buildUrl: string; own?: boolean }) {
  const [stage, setStage] = React.useState<Stage | null>(null);
  const [held, setHeld] = React.useState(false);
  const [apart, setApart] = React.useState(false);
  const [awake] = React.useState(() => new Awake(setHeld));
  /** The page that opened this window wants the end. */
  const [end, setEnd] = React.useState(false);
  const [player, setPlayer] = React.useState<Pick<Here, "says" | "stays" | "note" | "ending">>({});

  const start = React.useCallback(async () => {
    const { reference } = recall();
    if (!reference) {
      setStage({ at: "message", words: REFUSALS.link_incomplete! });
      return;
    }
    // Both still in the click: later no browser allows them.
    awake.on();
    if (isPhone() && !isApple()) void goFull();
    setEnd(false);
    const { id: there, key, apart: aside } = find();
    if (there && key) {
      setApart(aside ?? false);
      setStage({ at: "demo", id: there, viewerKey: key });
      return;
    }
    setStage({ at: "intro", asking: true });
    const answer = await startDemo(buildUrl, reference);
    if (recall().reference !== reference) return; // another link was opened meanwhile
    if (!answer.ok) {
      setStage({ at: "message", words: REFUSALS[answer.refused] ?? REFUSALS.failed! });
      return;
    }
    const { id, viewer_key: viewerKey, ...first } = answer.value;
    remember({ ...recall(), id, key: viewerKey, start: undefined, ending: undefined });
    setStage({ at: "demo", id, viewerKey, first });
  }, [buildUrl, awake]);

  React.useEffect(() => {
    const read = (again?: Event) => {
      const given = takeReference();
      let m = recall();
      // The same link once more in this tab: he stays where he is.
      if (again && (given === undefined || given === m.reference)) return;
      if (given !== undefined && given !== m.reference) {
        m = { reference: given, apart: m.apart };
        remember(m);
      }
      if (isOwnWindow()) {
        const { own: _, begins, ...rest } = m;
        remember((m = rest));
        if (begins) {
          setApart(m.apart ?? false);
          fit();
          return void start();
        }
      }
      const known = m.id;
      m = find();
      setApart(m.apart ?? false);
      if (!m.reference) setStage({ at: "message", words: REFUSALS.link_incomplete! });
      else if (m.own) setStage({ at: "own", name: m.own, isNew: false, far: m.id !== known });
      // This tab has a demo and was loaded again, or he comes back to one that goes on.
      else if (m.id && m.key) setStage({ at: "demo", id: m.id, viewerKey: m.key });
      else setStage({ at: "intro", asking: false });
    };
    read();
    window.addEventListener("hashchange", read);
    return () => window.removeEventListener("hashchange", read);
  }, [start]);

  const live = stage?.at === "demo" || (stage?.at === "intro" && stage.asking);
  React.useEffect(() => {
    if (!live) return;
    awake.on();
    return () => awake.off();
  }, [live, awake]);

  const id = stage?.at === "demo" ? stage.id : undefined;
  React.useEffect(() => {
    if (id) keep({ ...recall(), own: isOwnWindow() ? window.name : undefined });
  }, [id]);

  // There the website is back.
  const website = stage?.at === "message" || stage?.at === "elsewhere";
  React.useEffect(() => {
    if (website) void leaveFull();
  }, [website]);

  /** In the click. The window has a copy of what this tab knows in this moment: so that comes first. */
  const open = () => {
    const { own: before, begins: _, ...m } = find();
    if (!m.reference) return void start();
    setEnd(false);
    if (before) sayTo(before, "close");
    remember({ ...m, begins: m.id ? undefined : true });
    const name = openOwn();
    remember({ ...m, own: name });
    if (name) setStage({ at: "own", name, isNew: true });
    // The browser opens none: then the phone is here, and has all of this page.
    else void start();
  };
  const begin = () => (isPhone() || isOwnWindow() ? void start() : open());

  const forget = () => {
    const { reference, apart, id: ended } = recall();
    if (ended) drop(ended);
    remember({ reference, apart });
    setPlayer({});
  };
  const over = (words: Words) => {
    forget();
    setStage({ at: "message", words });
  };
  const toIntro = () => {
    forget();
    setStage({ at: "intro", asking: false });
  };

  useHere(
    stage === null
      ? undefined
      : stage.at === "message"
      ? { at: "over", words: stage.words, mine: stage.words === REASONS.ended_by_visitor }
      : { at: "open", ...(stage.at === "demo" && { id: stage.id, key: stage.viewerKey, ...player }) },
    React.useCallback(() => setEnd(true), []),
  );

  switch (stage?.at) {
    case "message":
      return (
        <Room>
          <Message key={stage.words.title} title={stage.words.title} text={stage.words.text}>
            {stage.words.again && <Button size="lg" onClick={begin}>Start again</Button>}
          </Message>
        </Room>
      );
    case "elsewhere":
      return (
        <Room>
          <Message title="This demo is open in another tab or window." text="Only one of them at a time can show it.">
            <Button
              size="lg"
              onClick={() => {
                if (isPhone() && !isApple()) void goFull();
                setStage({ at: "demo", id: stage.id, viewerKey: stage.viewerKey });
              }}
            >
              Use it here
            </Button>
          </Message>
        </Room>
      );
    case "own":
      return (
        <Own
          key={stage.name}
          buildUrl={buildUrl}
          name={stage.name}
          isNew={stage.isNew}
          far={stage.far}
          onOpen={open}
          onEnd={(ending, viewerKey) => {
            // Nothing but the connection of a phone can end it. So this page is the phone's, for that moment.
            remember({ ...recall(), own: undefined });
            setEnd(true);
            setStage({ at: "demo", id: ending, viewerKey });
          }}
          onOver={over}
          onMoved={(there) => {
            remember({ ...there, apart: recall().apart ?? there.apart });
            setStage({ at: "own", name: there.own!, isNew: false, far: true });
          }}
          onIntro={toIntro}
        />
      );
    case "demo":
      return (
        <Player
          key={stage.id}
          buildUrl={buildUrl}
          id={stage.id}
          viewerKey={stage.viewerKey}
          first={stage.first}
          held={held}
          apart={apart}
          end={end}
          onOver={over}
          onElsewhere={() => {
            setEnd(false);
            setStage({ at: "elsewhere", id: stage.id, viewerKey: stage.viewerKey });
          }}
          onGone={toIntro}
          onHere={setPlayer}
        />
      );
    default:
      if (stage?.asking) {
        return (
          <FullStage of="wait">
            <FullWait app={THE_APP} title={`${THE_APP} is starting`} happens="One moment. We are asking for a machine." held={held} late={false} />
          </FullStage>
        );
      }
      if (!stage && own) {
        return (
          <FullStage of="wait">
            <Cover app={THE_APP} title={<h1 className={NAME}>{THE_APP} is starting</h1>}>
              {null}
            </Cover>
          </FullStage>
        );
      }
      return (
        <Before
          ready={stage !== null}
          onStart={begin}
          apart={apart}
          onApart={(on) => {
            setApart(on);
            remember({ ...recall(), apart: on || undefined });
          }}
        />
      );
  }
}

/** What the page has to say, also in the window of its own: that has nothing of the website. */
export function Room({ children }: { children: React.ReactNode }) {
  if (!isOwnWindow()) return children;
  return (
    <div data-full="wait" className="h-dvh overflow-y-auto">
      {children}
    </div>
  );
}
