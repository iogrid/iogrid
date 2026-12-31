"use client";

import * as React from "react";
import { useRouter } from "next/navigation";
import type { Route } from "next";

import { Button, ButtonLink, Head, Input, Row, Rows, Section, Sentence, Sheet, Trouble } from "@/design";
import { browserApi } from "@/lib/api";
import { isUuid } from "@/lib/ids";
import { read } from "@/lib/look";

import { useSend } from "../cases";
import { dayName, today } from "../people/requests";
import { MISUSE, type Misuse, nameOfReport, pageOfMisuse, standingOf, useOpenMisuse } from "./misuse";

/** Everything that somebody has told us about a misuse of ioGrid. */
export function AllMisuse() {
  const open = useOpenMisuse();
  const [ended, setEnded] = React.useState<Misuse[] | null>(null);
  const [more, setMore] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);
  const [asks, setAsks] = React.useState(false);
  const [writes, setWrites] = React.useState(false);
  const before = React.useRef("");

  /** The next page of all reports, from the newest back. The open ones among them stand above already. */
  const older = React.useCallback(async () => {
    setAsks(true);
    try {
      const got = await read<{ reports: Misuse[]; more: boolean }>(`${MISUSE}${before.current && `?before=${encodeURIComponent(before.current)}`}`);
      before.current = got.reports.at(-1)?.noted_at ?? before.current;
      setEnded((so) => [...(so ?? []), ...got.reports.filter((r) => r.ended_at)]);
      setMore(got.more);
      setError(null);
    } catch (e) {
      setError((e as Error).message);
    }
    setAsks(false);
  }, []);
  React.useEffect(() => void older(), [older]);

  return (
    <>
      <Head title="Reports of misuse" lead="What people have told us about something bad that was done over ioGrid, from the day it came to the decision." back={{ href: "/network", word: "Network" }}>
        <Button look="line" onClick={() => setWrites(true)}>
          Write one down
        </Button>
      </Head>
      <div className="sec end">
        <Section title="Open">
          {open.error ? <Trouble>The open reports could not be loaded: {open.error}</Trouble> : null}
          {open.data ? <List all={open.data.reports} none="None." /> : open.error ? null : <p className="soft none">It is being looked at.</p>}
          <p className="soft" style={{ marginTop: 16, maxWidth: 760 }}>
            They come by mail. Write each one down on the day it comes: whose a connection was is forgotten after a month.
          </p>
        </Section>
        {error ? <Trouble>The older reports could not be loaded: {error}</Trouble> : null}
        {ended?.length || more ? (
          <Section title="Ended">
            <List all={ended ?? []} none="None of the newest ones." />
            {more ? (
              <p style={{ marginTop: 16 }}>
                <Button look="line" disabled={asks} onClick={() => void older()}>
                  Show older ones
                </Button>
              </p>
            ) : null}
          </Section>
        ) : null}
      </div>
      <Sheet open={writes} title="Write a report down" onClose={() => setWrites(false)}>
        {writes ? <WriteDown onClose={() => setWrites(false)} /> : null}
      </Sheet>
    </>
  );
}

function List({ all, none }: { all: Misuse[]; none: string }) {
  if (!all.length) return <p className="soft none">{none}</p>;
  return (
    <Rows>
      {all.map((r) => (
        <Row key={r.id} title={nameOfReport(r)} more={`Came on ${dayName(r.arrived_on)}. ${standingOf(r)}`}>
          <ButtonLink small look="line" href={pageOfMisuse(r.id)} about={`the report of ${dayName(r.arrived_on)}`}>
            Open
          </ButtonLink>
        </Row>
      ))}
    </Rows>
  );
}

const utc = (iso: string) => `${new Date(iso).toLocaleString("en-GB", { dateStyle: "medium", timeStyle: "short", timeZone: "UTC" })} UTC`;

/** "203.0.113.9:443" is an address and its port, as people copy it out of a log. */
export function exitOf(text: string): { address?: string; port?: string } {
  const t = text.trim();
  const [, address, port] = t.match(/^([\d.]+):(\d{1,5})$/) ?? t.match(/^\[([0-9a-f:.]+)\](?::(\d{1,5}))?$/i) ?? [];
  return address ? { address, port } : { address: t || undefined };
}

function WriteDown({ onClose }: { onClose: () => void }) {
  const router = useRouter();
  const { busy, send } = useSend();
  const [f, setF] = React.useState({ arrived: today(), happened: "", address: "", port: "", order: "", mail: "", says: "" });
  const [asked, setAsked] = React.useState(0);
  const set = (name: keyof typeof f) => (e: React.ChangeEvent<HTMLInputElement | HTMLTextAreaElement>) => setF({ ...f, [name]: e.target.value });
  const happened = f.happened && Number.isFinite(Date.parse(f.happened)) ? new Date(f.happened).toISOString() : "";
  const exit = exitOf(f.address), order = f.order.trim().toLowerCase(), port = Number(f.port || exit.port) || undefined;
  const wrong = {
    happened: !happened ? "Say about when it was." : Date.parse(happened) > Date.now() ? "That is still to come." : undefined,
    where: !exit.address && !order ? "Write down the exit or the order: without one of them nobody can be found." : undefined,
    order: order && !isUuid(order) ? "An order has 36 signs, like 1b4e28ba-2fa1-11d2-883f-0016d3cca427." : undefined,
    says: f.says.trim() ? undefined : "Write down what they say.",
  };

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    if (busy) return;
    if (Object.values(wrong).some(Boolean)) {
      setAsked((n) => n + 1);
      return;
    }
    // An empty field is left out: nothing is not an empty address.
    const body = { arrived: f.arrived, happened, address: exit.address, port, order: order || undefined, mail: f.mail.trim() || undefined, says: f.says.trim() };
    let id = "";
    if (await send(async () => ({ id } = await browserApi().post<{ id: string }>(MISUSE, body)), "It is not written down: ")) router.push(pageOfMisuse(id) as Route);
  }
  const say = (what: keyof typeof wrong) => (asked && wrong[what] ? { asked, mistake: wrong[what] } : {});

  return (
    <form className="form" noValidate onSubmit={submit}>
      <Input label="It came on" type="date" value={f.arrived} max={today()} onChange={set("arrived")} />
      <Input label="It happened about" type="datetime-local" value={f.happened} onChange={set("happened")} hint={happened ? `By the clock of your device. That is ${utc(happened)}.` : "By the clock of your device."} {...say("happened")} />
      <Input label="The exit that they saw" value={f.address} autoComplete="off" placeholder="203.0.113.9" onChange={set("address")} hint="The address that the misuse came from." {...say("where")} />
      <Input label="Its port, if they say it" inputMode="numeric" value={f.port} autoComplete="off" onChange={set("port")} />
      <Input label="Or the number of an order" value={f.order} autoComplete="off" onChange={set("order")} {...say("order")} />
      <Input label="The mail address of who told us" type="email" value={f.mail} autoComplete="off" onChange={set("mail")} hint="Leave it empty when nobody knows it. It is forgotten 90 days after the decision." />
      <Sentence label="What they say" rows={5} maxLength={4000} value={f.says} onChange={set("says")} hint="In a few words. Names of others do not belong here." {...say("says")} />
      <div className="row">
        <Button type="submit" busy={busy} disabled={!f.arrived}>
          Write it down
        </Button>
        <Button look="line" onClick={onClose}>
          Not now
        </Button>
      </div>
    </form>
  );
}
