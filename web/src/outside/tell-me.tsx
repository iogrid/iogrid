"use client";

import * as React from "react";
import Link from "next/link";

import type { SoonKey } from "@/content/products";
import { Button, ButtonLink, Input } from "@/design";
import { useWishes } from "@/lib/use-wishes";
import type { Told } from "./actions";

interface Props {
  thing: SoonKey;
  title: string;
  lead: string;
  mail?: string;
  /** The step on the server, which the page passes. */
  tellMe: (form: FormData) => Promise<Told>;
}

const AWAY = "This does not work just now. Try it again in a minute.";

/** "Tell me when": one address, one mail on the day it opens. Who is signed in types none, and can take it back. */
export const TellMe = (props: Props) => (props.mail ? <Mine {...props} /> : <Ask {...props} />);

function Mine(props: Props) {
  const wishes = useWishes();
  return <Ask {...props} waits={wishes.has(props.thing)} takeBack={() => wishes.takeBack(props.thing)} />;
}

function Ask({ thing, title, lead, mail, tellMe, waits, takeBack }: Props & { waits?: boolean; takeBack?: () => Promise<void> }) {
  const [now, setTold] = React.useState<Told>();
  const told = now ?? (waits ? { mail, at: 0 } : undefined);
  const [busy, setBusy] = React.useState(false);
  const heading = React.useRef<HTMLHeadingElement>(null);
  // Only after a step of his own: what ioGrid knew already takes nobody from where he is.
  React.useEffect(() => {
    if (now && !now.problem) heading.current?.focus();
  }, [now]);
  async function send(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    const form = new FormData(event.currentTarget);
    setBusy(true);
    setTold(await tellMe(form).catch((): Told => ({ problem: AWAY, at: Date.now() })));
    setBusy(false);
  }
  async function back(go: () => Promise<void>) {
    setBusy(true);
    const problem = await go().then(
      () => undefined,
      () => AWAY,
    );
    setTold({ ...(problem ? { mail: told?.mail, problem } : {}), at: Date.now() });
    setBusy(false);
  }
  return (
    <div>
      <h1 ref={heading} tabIndex={-1}>
        {told?.mail ? "We write to you." : title}
      </h1>
      <p className="lead" style={{ marginTop: 14 }}>
        {told?.mail ? (
          <>
            One mail to <b style={{ overflowWrap: "anywhere" }}>{told.mail}</b> on the day it opens. Nothing else.
          </>
        ) : (
          lead
        )}
      </p>
      {told?.mail ? (
        <>
          <div className="row" style={{ marginTop: 24 }}>
            <ButtonLink href="/">Good</ButtonLink>
            <Link className="txt" href="/today">
              What works today
            </Link>
            {takeBack ? (
              <Button look="word" busy={busy} onClick={() => void back(takeBack)}>
                Do not write to me
              </Button>
            ) : null}
          </div>
          <Trouble told={told} />
        </>
      ) : (
        <form action={tellMe as never} onSubmit={send} className="tell">
          <input type="hidden" name="what" value={thing} />
          {mail ? null : <Input label="Your mail address" name="mail" type="email" autoComplete="email" required />}
          <Button type="submit" busy={busy}>
            Tell me when
          </Button>
          <Trouble told={told} />
        </form>
      )}
    </div>
  );
}

const Trouble = ({ told }: { told?: Told }) =>
  told?.problem ? (
    <p key={told.at} className="mistake" role="alert">
      {told.problem}
    </p>
  ) : null;
