"use client";

import * as React from "react";
import Link from "next/link";

import { Button, ButtonLink, Input } from "@/design";
import type { Told } from "./actions";

/** "Tell me when": one address, one mail on the day it opens. Who is signed in types none. */
export function TellMe({
  thing,
  title,
  lead,
  mail,
  tellMe,
}: {
  thing: string;
  title: string;
  lead: string;
  mail?: string;
  /** The step on the server, which the page passes. */
  tellMe: (form: FormData) => Promise<Told>;
}) {
  const [told, setTold] = React.useState<Told>();
  const [busy, setBusy] = React.useState(false);
  const heading = React.useRef<HTMLHeadingElement>(null);
  React.useEffect(() => {
    if (told?.mail) heading.current?.focus();
  }, [told]);
  async function send(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    const form = new FormData(event.currentTarget);
    setBusy(true);
    setTold(await tellMe(form).catch((): Told => ({ problem: "This does not work just now. Try it again in a minute.", at: Date.now() })));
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
        <div className="row" style={{ marginTop: 24 }}>
          <ButtonLink href="/">Good</ButtonLink>
          <Link className="txt" href="/today">
            What works today
          </Link>
        </div>
      ) : (
        <form action={tellMe as never} onSubmit={send} className="tell">
          <input type="hidden" name="what" value={thing} />
          {mail ? null : <Input label="Your mail address" name="mail" type="email" autoComplete="email" required />}
          <Button type="submit" busy={busy}>
            Tell me when
          </Button>
          {told?.problem ? (
            <p key={told.at} className="mistake" role="alert">
              {told.problem}
            </p>
          ) : null}
        </form>
      )}
    </div>
  );
}
