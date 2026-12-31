"use client";

import * as React from "react";

import { Button, ButtonLink, Head, Input, Row, Rows, Section, Sentence, Sheet, Trouble } from "@/design";
import { ApiError, browserApi } from "@/lib/api";
import { save } from "@/lib/csv";
import { type DataFile, dataPage } from "@/lib/data-file";
import { formatGrid } from "@/lib/grid";
import { useNow } from "@/lib/look";
import { count, when } from "@/lib/words";

import { Done, sayProblem, useSend } from "../cases";
import { pageOf } from "./find";
import { type DataRequest, dayName, pathOf, setByUs, standing, stepWords, today, useRequests, useRequestsOf, WANTS } from "./requests";

/** Everybody who has asked to see or to erase their data. */
export function AllRequests() {
  const look = useRequests();
  const now = useNow();
  const all = look.data?.requests ?? [];
  const open = all.filter((r) => !r.ended_at);
  const list = (some: DataRequest[]) => (
    <Rows>
      {some.map((r) => (
        <Row key={r.id} title={r.mail ?? `Somebody who is erased, number ${r.user.slice(0, 8)}`} more={<Standing of={r} now={now} long />}>
          <ButtonLink small look="line" href={pageOf({ user: r.user })} about={`the request of ${r.mail ?? r.user.slice(0, 8)}`}>
            Open
          </ButtonLink>
        </Row>
      ))}
    </Rows>
  );
  return (
    <>
      <Head
        title="Requests about personal data"
        lead="Who wants to see what we keep about them, or that we erase it. The law gives us one month for the answer."
        back={{ href: "/people", word: "People" }}
      >
        <ButtonLink look="line" href="/people">
          Write one down
        </ButtonLink>
      </Head>
      <div className="sec end">
        {look.error ? <Trouble>The requests could not be loaded: {look.error}</Trouble> : null}
        {!look.data && !look.error ? <p className="soft none">It is being looked at.</p> : null}
        {look.data ? (
          <>
            <Section title="Open">
              {open.length ? list(open) : <p className="soft none">None.</p>}
              <p className="soft" style={{ marginTop: 16 }}>
                A new one came by mail? Search for the address under People and write it down on the page of the person. Whoever deletes their own account on the website is in this list
                too.
              </p>
            </Section>
            {all.length > open.length ? <Section title="Ended">{list(all.filter((r) => r.ended_at))}</Section> : null}
          </>
        ) : null}
      </div>
    </>
  );
}

function Standing({ of, now, long }: { of: DataRequest; now: number; long?: boolean }) {
  const { says, bad } = standing(of, now);
  return (
    <>
      {long ? `${WANTS[of.wants]}. ` : ""}Came on {dayName(of.arrived_on)}. <span style={bad ? { color: "var(--bad)" } : undefined}>{says}</span>
    </>
  );
}

type Question = { wants: DataRequest["wants"] } | { erase: DataRequest } | { end: DataRequest };
const titleOf = (q: Question | null) => (!q ? "" : "wants" in q ? (q.wants === "see" ? "They want to see their data" : "They want us to erase their data") : "erase" in q ? "Delete this account?" : "How did it end?");

/** On the page of a person: what they have asked about their data, what was done about it, and what one of us can do. */
export function TheirData({ user }: { user: string }) {
  const look = useRequestsOf(user);
  const now = useNow();
  const [ask, setAsk] = React.useState<Question | null>(null);
  const [said, setSaid] = React.useState("");
  const all = look.data?.requests ?? [];
  const canAsk = (["see", "erase"] as const).filter((wants) => !all.some((r) => r.wants === wants && !r.ended_at));
  const done = (says: string) => {
    setAsk(null);
    setSaid(says);
    void look.again();
  };
  const common = { user, onDone: done, onClose: () => setAsk(null) };

  return (
    <Section title="Requests about their data" style={{ marginTop: 44 }}>
      {look.error ? <Trouble>What they asked could not be loaded: {look.error}</Trouble> : null}
      {look.data && !all.length ? <p className="soft none">They have asked for nothing.</p> : null}
      <ul className="list" aria-label="Requests about their data">
        {all.map((r) => (
          <li key={r.id} data-testid="request" style={{ flexWrap: "wrap" }}>
            <One of={r} now={now} user={user} onAsk={setAsk} onChange={() => void look.again()} onDone={done} />
          </li>
        ))}
      </ul>
      <div aria-live="polite">{said ? <Done key={said}>{said}</Done> : null}</div>
      {look.data && canAsk.length ? (
        <div className="row" style={{ marginTop: 16 }}>
          {canAsk.map((wants) => (
            <Button key={wants} look="line" onClick={() => setAsk({ wants })}>
              {wants === "see" ? "They want to see it" : "They want it erased"}
            </Button>
          ))}
        </div>
      ) : null}
      <Sheet open={ask !== null} title={titleOf(ask)} onClose={() => setAsk(null)}>
        {!ask ? null : "wants" in ask ? <Came wants={ask.wants} {...common} /> : "erase" in ask ? <Erase of={ask.erase} {...common} /> : <End of={ask.end} {...common} />}
      </Sheet>
    </Section>
  );
}

function One({ of, now, user, onAsk, onChange, onDone }: { of: DataRequest; now: number; user: string; onAsk: (q: Question) => void; onChange: () => void; onDone: (says: string) => void }) {
  const { busy, send } = useSend();
  const [file, setFile] = React.useState<DataFile | null>(null);
  const open = of.state === "open";

  const make = () =>
    void send(async () => {
      setFile(await browserApi().post<DataFile>(`${pathOf(user)}/${encodeURIComponent(of.id)}/file`, {}));
      onChange();
    }, "There is no file: ");
  const keep = async () => {
    if (await send(() => browserApi().post(`${pathOf(user)}/${encodeURIComponent(of.id)}/keep`, {}), "It is still set to be deleted: ")) onDone("The account stays. The request is open again.");
  };

  return (
    <div style={{ flex: "1 1 260px", minWidth: 0 }}>
      <b>{WANTS[of.wants]}</b>
      <p className="soft">
        <Standing of={of} now={now} />
      </p>
      <ol className="soft small" aria-label="What was done" style={{ margin: "8px 0 0", paddingLeft: 18, listStyle: "disc" }}>
        {of.steps?.map((s, i) => (
          <li key={i}>
            {when(s.at)}: {stepWords(s)}
            {s.note ? `. “${s.note}”` : ""}
          </li>
        ))}
      </ol>
      {open ? (
        <div className="row" style={{ marginTop: 12 }}>
          {of.wants === "erase" ? <Button small onClick={() => onAsk({ erase: of })}>Delete the account</Button> : null}
          <Button small look={of.wants === "see" && !of.files ? undefined : "line"} busy={busy} onClick={make}>
            {of.files ? "Make the file again" : "Make the file"}
          </Button>
          <Button small look="line" onClick={() => onAsk({ end: of })}>
            It has ended
          </Button>
        </div>
      ) : null}
      {setByUs(of) ? (
        <div className="row" style={{ marginTop: 12 }}>
          <Button small look="line" busy={busy} onClick={() => void keep()}>
            Keep the account
          </Button>
        </div>
      ) : null}
      {file ? <Made file={file} /> : null}
    </div>
  );
}

/** The file is in the memory of this page and nowhere else. */
function Made({ file }: { file: DataFile }) {
  const name = `iogrid-data-${file.person.slice(0, 8)}-${file.made_at.slice(0, 10)}`;
  const parts = file.parts.filter((p) => p.rows.length);
  return (
    <div role="status" data-testid="file" style={{ marginTop: 12 }}>
      <p>
        The file is there: {count(parts.reduce((n, p) => n + p.rows.length, 0), "line")} in {count(parts.length, "table")}. It is only for this person: send it to an address that is theirs, and
        delete it here. It is gone when you leave this page.
      </p>
      <div className="row" style={{ marginTop: 8 }}>
        <Button small onClick={() => save(`${name}.html`, dataPage(file), "text/html")}>
          Save it to read
        </Button>
        <Button small look="line" onClick={() => save(`${name}.json`, JSON.stringify(file, null, 2), "application/json")}>
          Save it as JSON
        </Button>
      </div>
    </div>
  );
}

interface Asks {
  user: string;
  onDone: (says: string) => void;
  onClose: () => void;
}

/** A sentence that has to be there, and is asked for when the button is pressed without it. */
function useReason() {
  const [text, setText] = React.useState("");
  const [missing, setMissing] = React.useState(0);
  const ref = React.useRef<HTMLTextAreaElement>(null);
  return {
    text: text.trim(),
    there: () => {
      if (text.trim()) return true;
      setMissing((n) => n + 1);
      ref.current?.focus();
      return false;
    },
    field: {
      ref,
      maxLength: 300,
      value: text,
      onChange: (e: React.ChangeEvent<HTMLTextAreaElement>) => {
        setText(e.target.value);
        setMissing(0);
      },
      asked: missing,
      mistake: missing ? "Write it down first." : undefined,
    },
  };
}

/** The file about a person has the steps of their requests with it. */
const THEY_READ_IT = "The person can read this: it is in the file about them.";

const NotNow = ({ onClose }: { onClose: () => void }) => (
  <Button look="line" onClick={onClose}>
    Not now
  </Button>
);

function Came({ user, wants, onDone, onClose }: Asks & { wants: DataRequest["wants"] }) {
  const { busy, send } = useSend();
  const [arrived, setArrived] = React.useState(() => today());
  const reason = useReason();
  async function submit(e: React.FormEvent) {
    e.preventDefault();
    if (busy || !reason.there()) return;
    if (await send(() => browserApi().post(pathOf(user), { kind: wants, arrived, reason: reason.text }), "It is not written down: ")) onDone("It is written down.");
  }
  return (
    <>
      <p className="soft">Write it down on the day it comes. From that day on we have one month for the answer.</p>
      <form className="form" noValidate onSubmit={submit}>
        <Input label="It came on" type="date" value={arrived} max={today()} onChange={(e) => setArrived(e.target.value)} />
        <Sentence {...reason.field} label="How we know that it is them" hint={`For example: they wrote from the address that they sign in with. ${THEY_READ_IT}`} />
        <div className="row">
          <Button type="submit" busy={busy} disabled={!arrived}>
            Write it down
          </Button>
          <NotNow onClose={onClose} />
        </div>
      </form>
    </>
  );
}

/** Nothing is deleted here at once: it is the way of the website, with its seven days. */
function Erase({ user, of, onDone, onClose }: Asks & { of: DataRequest }) {
  const [busy, setBusy] = React.useState(false);
  const [balance, setBalance] = React.useState<string | null>(null);
  async function go() {
    if (busy) return;
    setBusy(true);
    try {
      const { ends_at, mailed } = await browserApi().post<{ ends_at: string; mailed: boolean }>(`${pathOf(user)}/${encodeURIComponent(of.id)}/erase`, { gives_up: balance ?? "0" });
      const told = mailed ? "They get a mail about it." : "No mail leaves here: write to them yourself that they can keep it until then.";
      onDone(`The account is deleted on ${when(ends_at)}. ${told}`);
    } catch (e) {
      const there = e instanceof ApiError && e.code === "balance" ? (e.said as { balance?: string } | undefined)?.balance : undefined;
      if (there && there !== balance) setBalance(there);
      else sayProblem(e, "Nothing is deleted: ");
    } finally {
      setBusy(false);
    }
  }
  return (
    <>
      {of.mail ? (
        <p>
          <b>{of.mail}</b>
        </p>
      ) : null}
      <p className="soft">In seven days everything about this person is erased, in every service. Until then they can sign in and keep the account, and you can take it back here. After that nobody can bring it back.</p>
      <p className="soft">What stays has a number and no name: what was charged, earned and paid, which the law wants, and that this request was there.</p>
      {balance ? (
        <p role="alert" data-testid="balance-left">
          <b>They still have {formatGrid(balance)}.</b> It is lost with the account. Go on only when they have written that they give it up; otherwise ask them first.
        </p>
      ) : null}
      <div className="row" style={{ marginTop: 16 }}>
        <Button busy={busy} onClick={() => void go()}>
          {balance ? "They give it up: delete it" : "Delete it in seven days"}
        </Button>
        <NotNow onClose={onClose} />
      </div>
    </>
  );
}

const ENDS = {
  answered: "They have their answer",
  withdrawn: "They took it back",
  refused: "We refuse it",
};

function End({ user, of, onDone, onClose }: Asks & { of: DataRequest }) {
  const { busy, send } = useSend();
  // An account that is deleted ends its request by itself, so that is no answer here.
  const ways = (Object.keys(ENDS) as (keyof typeof ENDS)[]).filter((how) => how !== "answered" || of.wants === "see");
  const [how, setHow] = React.useState<keyof typeof ENDS>(ways[0]!);
  const reason = useReason();
  const name = React.useId();
  const noFile = how === "answered" && !of.files;
  async function submit(e: React.FormEvent) {
    e.preventDefault();
    if (busy || noFile || !reason.there()) return;
    if (await send(() => browserApi().post(`${pathOf(user)}/${encodeURIComponent(of.id)}/end`, { how, reason: reason.text }), "It is still open: ")) onDone("The request has ended.");
  }
  return (
    <form className="form" noValidate onSubmit={submit}>
      <fieldset style={{ border: 0, margin: 0, padding: 0 }}>
        <legend className="vh">How it ended</legend>
        {ways.map((way) => (
          <label key={way} style={{ display: "flex", gap: 10, alignItems: "center", minHeight: 44 }}>
            <input type="radio" name={name} value={way} checked={how === way} onChange={() => setHow(way)} />
            {ENDS[way]}
          </label>
        ))}
      </fieldset>
      {noFile ? <p className="soft">The answer is the file. Make it first.</p> : null}
      <Sentence
        {...reason.field}
        label={how === "refused" ? "Why we refuse it" : "In a few words"}
        hint={`${how === "answered" ? "For example: the file went to their address by mail. " : how === "refused" ? "They have a right to know why, and may complain about it. " : ""}${THEY_READ_IT}`}
      />
      <div className="row">
        <Button type="submit" busy={busy} disabled={noFile}>
          End it
        </Button>
        <NotNow onClose={onClose} />
      </div>
    </form>
  );
}
