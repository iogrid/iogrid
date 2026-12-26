"use client";

import * as React from "react";

import { Button } from "@/components/ui/button";
import { Message } from "@/components/visitor-message";
import { demoState, lostOne, recall, remember, type Memory } from "@/lib/demo/calls";
import { follow, front, sayTo, type Here } from "@/lib/demo/own-window";
import { ended, type Words } from "@/lib/demo/words";

import { End, Question } from "./parts";

interface Props {
  buildUrl: string;
  /** The name of the window. */
  name: string;
  isNew: boolean;
  /** Another page has opened it: the browser does not let this one bring it to the front. */
  far?: boolean;
  /** Opens another one, with the demo that is still there or a new one. */
  onOpen(): void;
  /** Ends the demo from here, when there is no window that could. */
  onEnd(id: string, key: string): void;
  onOver(words: Words): void;
  /** Another page of this browser has the phone in another window now. */
  onMoved(there: Memory): void;
  /** There is nothing left of it. */
  onIntro(): void;
}

/** So often it asks again while the window is gone: a Mac can become free, or another page can have opened it. */
const ASKS_EVERY = 5000;

/** On a computer the page that opened the window with the phone: where it is, and the way back to it. */
export function Own({ buildUrl, name, isNew, onOpen, onEnd, onOver, onMoved, onIntro, ...props }: Props) {
  /** Not there in a page that was loaded again, until the window has answered. */
  const [here, setHere] = React.useState<Here | undefined>(isNew ? { at: "open" } : undefined);
  const [gone, setGone] = React.useState(false);
  const [stays, setStays] = React.useState<boolean>();
  const [far, setFar] = React.useState(props.far ?? false);
  const question = React.useRef<HTMLDialogElement>(null);
  const shown = React.useRef(false);
  const lose = React.useRef(() => {});
  lose.current = () => {
    if (here?.at === "over") return; // why it ended is still here to read
    const m = recall();
    const kept = lostOne(m.reference);
    if (kept?.own && kept.own !== name) return onMoved(kept);
    const { id, key, ending } = m.id ? m : { ...kept };
    if (!id || !key) return onIntro();
    remember({ ...m, id, key });
    if (ending) return onEnd(id, key); // he has closed it before that was heard
    setGone(true);
    if (gone && stays) return; // once a Mac works for him, that is so until the end
    void demoState(buildUrl, id, key).then((a) => {
      if (!shown.current) return;
      if (a.ok && a.value.state === "ended") onOver(ended(a.value));
      else if (a.ok) setStays(a.value.away_seconds === undefined);
      else if (a.refused === "not_found") onIntro();
    });
  };

  React.useEffect(() => {
    let last: string | undefined;
    shown.current = true;
    const stop = follow(name, isNew, (h) => {
      const now = h && JSON.stringify(h);
      if (h && now === last) return; // it answers each second
      last = now;
      if (!h) return lose.current();
      const { reference, apart } = recall();
      remember({ reference, apart, own: name, id: h.id, key: h.key, ending: h.ending });
      if (h.mine) sayTo(name, "close");
      setGone(false);
      setStays(h.stays);
      setHere(h);
    });
    return () => {
      shown.current = false;
      stop();
    };
  }, [name, isNew]);

  React.useEffect(() => {
    if (!gone) return;
    const again = setInterval(() => lose.current(), ASKS_EVERY);
    return () => clearInterval(again);
  }, [gone]);

  if (here?.at === "over") {
    const { title, text, again } = here.words!;
    return (
      <Message key="over" title={title} text={text}>
        {again && <Button size="lg" onClick={onOpen}>Start again</Button>}
      </Message>
    );
  }

  const { id, key } = recall();
  const end = id && key && <End onEnd={() => question.current!.showModal()} />;
  const ask = <Question ref={question} onEnd={() => (gone ? onEnd(id!, key!) : sayTo(name, "end"))} onClose={() => {}} />;
  if (gone) {
    const text =
      stays === undefined
        ? "You can open it again and go on, or end the demo."
        : stays
          ? "The phone goes on without it. You can open it again, or end the demo."
          : "You can open it again and go on. If you do not, the demo ends soon, unless a machine becomes free before that.";
    return (
      <>
        <Message key="gone" title="The window with the phone was closed." text={text}>
          <div className="flex flex-wrap gap-3">
            <Button size="lg" onClick={onOpen}>Open it again</Button>
            {end}
          </div>
        </Message>
        {ask}
      </>
    );
  }
  if (!here) return <Message key="look" title="One moment." text="We are looking for the window with the phone." />;

  const closed =
    stays === undefined
      ? ""
      : stays
        ? " If you close that window, the phone goes on, and you can open it again here."
        : " After you close that window, the demo ends soon, unless a machine becomes free before that.";
  const text =
    here.note ??
    `${far ? "You use the app there. This page cannot bring it to the front." : "You use the app there. You can leave this page as it is."}${closed}`;
  return (
    <>
      <Message key="open" title="The phone is open in its own window." tab={here.says} text={text}>
        <div className="flex flex-wrap gap-3">
          {far ? (
            <Button size="lg" onClick={onOpen}>Open it in a new window</Button>
          ) : (
            <Button size="lg" onClick={() => setFar(!front(name))}>Bring it to the front</Button>
          )}
          {end}
        </div>
      </Message>
      {ask}
    </>
  );
}
