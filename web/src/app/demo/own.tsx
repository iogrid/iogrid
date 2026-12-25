"use client";

import * as React from "react";

import { Button } from "@/components/ui/button";
import { Message } from "@/components/visitor-message";
import { recall, remember } from "@/lib/demo/calls";
import { follow, front, sayTo, type Here } from "@/lib/demo/own-window";

import { End, Question } from "./parts";

interface Props {
  /** The name of the window. */
  name: string;
  isNew: boolean;
  /** Opens another one, with the demo that is still there or a new one. */
  onOpen(): void;
  /** There is nothing left of it. */
  onIntro(): void;
}

/** On a computer the page that opened the window with the phone: where it is, and the way back to it. */
export function Own({ name, isNew, onOpen, onIntro }: Props) {
  const [here, setHere] = React.useState<Here>({ at: "open" });
  const [gone, setGone] = React.useState(false);
  const question = React.useRef<HTMLDialogElement>(null);
  const lose = React.useRef(() => {});
  lose.current = () => {
    if (here.at === "over") return; // why it ended is still here to read
    if (recall().id) setGone(true);
    else onIntro();
  };

  React.useEffect(() => {
    let last: string | undefined;
    return follow(name, isNew, (h) => {
      const now = h && JSON.stringify(h);
      if (h && now === last) return; // it answers each second
      last = now;
      if (!h) return lose.current();
      const { reference, apart } = recall();
      remember({ reference, apart, own: name, id: h.id, key: h.key });
      if (h.mine) sayTo(name, "close");
      setGone(false);
      setHere(h);
    });
  }, [name, isNew]);

  // Only a service that has said how long it waits ends the demo when the window is closed.
  const soon = (when: string) => (here.away ? ` ${when}, the demo ends soon.` : "");

  if (here.at === "over") {
    const { title, text, again } = here.words!;
    return (
      <Message key="over" title={title} text={text}>
        {again && <Button size="lg" onClick={onOpen}>Start again</Button>}
      </Message>
    );
  }
  if (gone) {
    return (
      <Message key="gone" title="The window with the phone was closed." text={`You can open it again and go on.${soon("If you do not")}`}>
        <Button size="lg" onClick={onOpen}>Open it again</Button>
      </Message>
    );
  }
  return (
    <>
      <Message key="open" title="The phone is open in its own window." tab={here.says} text={`You use the app there. You can leave this page as it is.${soon("After you close that window")}`}>
        <div className="flex flex-wrap gap-3">
          <Button size="lg" onClick={() => front(name) || lose.current()}>Bring it to the front</Button>
          {here.id && <End onEnd={() => question.current!.showModal()} />}
        </div>
      </Message>
      <Question ref={question} onEnd={() => sayTo(name, "end")} onClose={() => {}} />
    </>
  );
}
