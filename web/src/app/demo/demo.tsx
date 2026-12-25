"use client";

import * as React from "react";

import { Button } from "@/components/ui/button";
import { Message } from "@/components/visitor-message";
import { Awake } from "@/lib/demo/awake";
import { isPhone, lostOne, recall, remember, startDemo, takeReference } from "@/lib/demo/calls";
import { fromHomeScreen, goFull, isApple, leaveFull } from "@/lib/demo/full-screen";
import type { DemoState } from "@/lib/demo/protocol";
import { REFUSALS, type Words } from "@/lib/demo/words";

import { FullWait, Stage as FullStage, THE_APP } from "./full-view";
import { Player } from "./player";

type Stage =
  | { at: "intro"; asking: boolean }
  | { at: "message"; words: Words }
  | { at: "elsewhere"; id: string; viewerKey: string }
  | { at: "demo"; id: string; viewerKey: string; first?: DemoState };

/**
 * The page of a visitor. It asks our service nothing before he presses "Start": a program
 * that only looks at links, as many chats and mail filters do, must not start a machine. Only
 * whoever has a demo already goes straight back to it.
 */
export function Demo({ buildUrl }: { buildUrl: string }) {
  const [stage, setStage] = React.useState<Stage | null>(null);
  const [held, setHeld] = React.useState(false);
  const [apart, setApart] = React.useState(false);
  const [awake] = React.useState(() => new Awake(setHeld));

  React.useEffect(() => {
    const read = () => {
      const given = takeReference();
      let m = recall();
      if (given !== undefined && given !== m.reference) {
        m = { reference: given, apart: m.apart };
        remember(m);
      }
      const lost = m.id ? undefined : lostOne(m.reference);
      if (lost) remember((m = { ...lost, apart: m.apart ?? lost.apart }));
      setApart(m.apart ?? false);
      if (!m.reference) setStage({ at: "message", words: REFUSALS.link_incomplete! });
      // This tab has a demo and was loaded again, or the phone had thrown it away.
      else if (m.id && m.key) setStage({ at: "demo", id: m.id, viewerKey: m.key });
      else setStage({ at: "intro", asking: false });
    };
    read();
    window.addEventListener("hashchange", read);
    return () => window.removeEventListener("hashchange", read);
  }, []);

  const live = stage?.at === "demo" || (stage?.at === "intro" && stage.asking);
  React.useEffect(() => {
    if (!live) return;
    awake.on();
    return () => awake.off();
  }, [live, awake]);

  // There the website is back.
  const website = stage?.at === "message" || stage?.at === "elsewhere";
  React.useEffect(() => {
    if (website) void leaveFull();
  }, [website]);

  const start = async () => {
    const { reference } = recall();
    if (!reference) {
      setStage({ at: "message", words: REFUSALS.link_incomplete! });
      return;
    }
    // Both still in the click: later no browser allows them.
    awake.on();
    if (isPhone() && !isApple()) void goFull();
    setStage({ at: "intro", asking: true });
    const answer = await startDemo(buildUrl, reference);
    if (recall().reference !== reference) return; // another link was opened meanwhile
    if (!answer.ok) {
      setStage({ at: "message", words: REFUSALS[answer.refused] ?? REFUSALS.failed! });
      return;
    }
    const { id, viewer_key: viewerKey, ...first } = answer.value;
    remember({ ...recall(), id, key: viewerKey, start: undefined });
    setStage({ at: "demo", id, viewerKey, first });
  };

  const over = React.useCallback((words: Words) => {
    const { reference, apart } = recall();
    remember({ reference, apart });
    setStage({ at: "message", words });
  }, []);

  switch (stage?.at) {
    case "message":
      return (
        <Message key={stage.words.title} title={stage.words.title} text={stage.words.text}>
          {stage.words.again && <Button size="lg" onClick={start}>Start again</Button>}
        </Message>
      );
    case "elsewhere":
      return (
        <Message title="This demo is open in another tab." text="Only one tab at a time can show it.">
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
          onOver={over}
          onElsewhere={() => setStage({ at: "elsewhere", id: stage.id, viewerKey: stage.viewerKey })}
        />
      );
    default:
      if (stage?.asking && isPhone()) {
        return (
          <FullStage of="wait">
            <FullWait app={THE_APP} title={`${THE_APP} is starting`} happens="One moment. We are asking for a machine." held={held} />
          </FullStage>
        );
      }
      return (
        <Intro
          ready={stage !== null}
          asking={stage?.asking ?? false}
          onStart={start}
          apart={apart}
          onApart={(on) => {
            setApart(on);
            remember({ ...recall(), apart: on || undefined });
          }}
        />
      );
  }
}

interface IntroProps {
  ready: boolean;
  asking: boolean;
  onStart(): void;
  apart: boolean;
  onApart(on: boolean): void;
}

function Intro({ ready, asking, onStart, apart, onApart }: IntroProps) {
  return (
    <div className="container-page max-w-3xl py-10 sm:py-16">
      <h1 className="text-3xl font-bold tracking-tight sm:text-4xl">Try an app in your browser</h1>
      <p className="mt-4 text-lg text-muted-foreground">
        This link opens an app for iPhone or Android. It runs on a simulated phone, on one of our Macs. You see its
        screen here and use it with your finger, your mouse or your keyboard. You do not need such a phone, or an account.
      </p>

      <div className="mt-8">
        {/* Not `disabled`: the focus would be lost while it asks. */}
        <Button size="lg" className="min-w-40 aria-disabled:opacity-60" disabled={!ready} aria-disabled={asking} onClick={asking ? undefined : onStart}>
          {asking ? "One moment …" : "Start"}
        </Button>
      </div>
      <p role="status" className="sr-only">
        {asking ? "One moment. We are asking for a machine." : ""}
      </p>
      <p className="mt-6">
        Where your network allows it, the picture comes straight from the machine, because that is faster. The machine,
        and with it the app, can then see your internet address (IP address).
      </p>
      <label className="mt-1 inline-flex min-h-11 cursor-pointer items-center gap-3">
        <input type="checkbox" className="h-5 w-5 shrink-0 accent-primary" checked={apart} disabled={!ready} onChange={(e) => onApart(e.target.checked)} />
        Send everything through iogrid instead
      </label>

      {ready && isPhone() && isApple() && !fromHomeScreen() && <HomeScreen />}

      <h2 className="mt-10 text-xl font-semibold tracking-tight">What happens</h2>
      <ol className="mt-3 list-decimal space-y-2 pl-6 marker:text-muted-foreground">
        <li>You press Start. Nothing happens before that.</li>
        <li>You wait for a free Mac, and see how many people and other jobs are ahead of you. Then the Mac prepares a fresh machine for you. This can take a few minutes.</li>
        <li>You use the app, and can look up how much time is left. The demo ends earlier if nobody touches the app for a while.</li>
        <li>The machine is deleted, along with everything you typed. We do not store the picture or your touches.</li>
      </ol>

      <h2 className="mt-8 text-xl font-semibold tracking-tight">Good to know</h2>
      <ul className="mt-3 list-disc space-y-2 pl-6 marker:text-muted-foreground">
        <li>A simulated phone has no camera, no push notifications, no VPN and no phone calls.</li>
        <li>The app is not ours. Do not type a real password or card number into it.</li>
      </ul>
    </div>
  );
}

/**
 * Safari on an iPhone gives no page the whole screen, only one that is opened from the Home Screen.
 * That one begins with the address it was put there with, and shares nothing with this tab. So the
 * link stands in the address again for as long as he reads this, behind the # as it came.
 */
function HomeScreen() {
  const address = (hash: string) => window.history.replaceState(window.history.state, "", window.location.pathname + hash);
  React.useEffect(() => () => address(""), []);
  return (
    <details className="mt-6" onToggle={(e) => address(e.currentTarget.open ? `#${recall().reference}` : "")}>
      <summary className="min-h-11 cursor-pointer py-2.5 font-medium">Without the bars of Safari</summary>
      <p className="text-muted-foreground">
        Now tap Share in Safari, then “Add to Home Screen”, and open the app demo from there. It then has the whole
        screen. The link works there for as long as it works here.
      </p>
    </details>
  );
}
