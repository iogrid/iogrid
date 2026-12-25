"use client";

import * as React from "react";

import { Button } from "@/components/ui/button";
import { Message } from "@/components/visitor-message";
import { Awake } from "@/lib/demo/awake";
import { isPhone, lostOne, recall, remember, startDemo, takeReference } from "@/lib/demo/calls";
import { goFull, isApple, leaveFull } from "@/lib/demo/full-screen";
import type { DemoState } from "@/lib/demo/protocol";
import { REFUSALS, THE_APP, type Words } from "@/lib/demo/words";

import { Before } from "./before";
import { FullWait, Stage as FullStage } from "./full-view";
import { Player } from "./player";

type Stage =
  | { at: "intro"; asking: boolean }
  | { at: "message"; words: Words }
  | { at: "elsewhere"; id: string; viewerKey: string }
  | { at: "demo"; id: string; viewerKey: string; first?: DemoState };

/**
 * The page of a visitor. It asks our service nothing before he presses "Start" or "Open": a program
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
    remember({ ...recall(), id, key: viewerKey, start: undefined, ending: undefined });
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
        <Before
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
