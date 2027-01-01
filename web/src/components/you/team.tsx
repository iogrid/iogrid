"use client";

import Link from "next/link";
import * as React from "react";

import { whenOf } from "@/components/balance/words";
import { Whose } from "@/components/phones/place";
import { Button, Choice, Choices, Head, Input, Row, Rows, Section, Sheet, useSay } from "@/design";
import { browserApi } from "@/lib/api";
import { above, type Asked, type AskedAnswer, type Invitation, MAY, peopleOf, type Person, runs, type TeamAnswer, type TeamKey, type TeamRole, teamTrouble, WORD } from "@/lib/team";
import { useFresh } from "@/lib/use-while-seen";
import { useWorkspace } from "@/lib/use-workspace";

const Trouble = ({ children }: { children: string }) =>
  children ? (
    <p role="alert" className="needs bad" style={{ marginTop: 16 }}>
      {children}
    </p>
  ) : null;

/** /you/team: who uses one balance with me, who may do what, and how somebody comes in and goes. */
export function TeamPage() {
  const { id, error, all, person } = useWorkspace();
  if (!id) {
    return (
      <>
        <Head title="My team" back={{ href: "/you", word: "You" }} />
        <Section>
          <p role="status" className="soft">
            {error ?? "One moment."}
          </p>
        </Section>
      </>
    );
  }
  const own = all.find((w) => w.id === id);
  return <Team key={id} id={id} name={own?.own ? "" : (own?.name ?? "")} me={person ?? ""} />;
}

/** `name` is empty for the balance that is the reader's own. */
function Team({ id, name, me }: { id: string; name: string; me: string }) {
  const { value, failed, ask } = useFresh<TeamAnswer>(`/api/v1/workspaces/${id}/members`);
  const people = value ? peopleOf(value, me) : [];
  const mine = people.find((p) => p.id === me);
  const [turn, setTurn] = React.useState(0);

  const title = !value ? "My team" : people.length > 1 ? `${people.length} people use ${name ? `the balance of ${name}` : "my balance"}.` : "Only you use your balance.";
  return (
    <>
      <Head title={title} back={{ href: "/you", word: "You" }}>
        <Whose workspace={id} />
      </Head>
      <ToMe />
      <Section id="people" title="Who is in it">
        {!value ? (
          <p role="status" className="soft" style={{ marginTop: 16 }}>
            {failed ? "This list does not answer right now. We ask again by ourselves." : "One moment."}
          </p>
        ) : (
          <People
            id={id}
            name={name}
            people={people}
            mine={mine}
            onChange={() => {
              ask();
              setTurn((n) => n + 1);
            }}
          />
        )}
      </Section>
      {runs(mine?.role) ? <AskIn key={turn} id={id} mine={mine!.role} /> : null}
    </>
  );
}

function People({ id, name, people, mine, onChange }: { id: string; name: string; people: Person[]; mine?: Person; onChange: () => void }) {
  const say = useSay();
  const [out, setOut] = React.useState<Person | null>(null);
  const [open, setOpen] = React.useState(false);
  const [busy, setBusy] = React.useState("");
  const [trouble, setTrouble] = React.useState("");
  const leaving = out !== null && out.id === mine?.id;

  const change = async (person: Person, step: () => Promise<unknown>, done: string) => {
    setBusy(person.id);
    setTrouble("");
    try {
      await step();
      say(done);
      return true;
    } catch (err) {
      setTrouble(teamTrouble(err));
      return false;
    } finally {
      setBusy("");
      setOpen(false);
      onChange();
    }
  };
  const path = (person: Person) => `/api/v1/workspaces/${id}/members/${person.id}`;
  const give = (person: Person, role: TeamRole) =>
    change(person, () => browserApi().patch(path(person), { role }), role === "ADMIN" ? `${person.mail} is an admin now.` : `${person.mail} is a member now.`);
  const takeOut = async (person: Person) => {
    const done = await change(person, () => browserApi().del(path(person)), leaving ? "You have left." : `${person.mail} is out.`);
    // Which balances somebody has is asked once for each page that is loaded.
    if (done && leaving) window.location.assign("/you/team");
  };

  return (
    <>
      <Trouble>{trouble}</Trouble>
      <Rows label="Who is in it">
        {people.map((p) => {
          const me = p.id === mine?.id;
          return (
            <Row key={p.id} title={<span className="break-all">{me ? `You, ${p.mail}` : p.mail}</span>} more={WORD[p.role]}>
              {me && p.role === "OWNER" ? null : me || above(mine?.role, p.role) ? (
                <div className="row" style={{ gap: "8px 18px" }}>
                  {!me && mine?.role === "OWNER" ? (
                    <Button look="word" about={p.mail} busy={busy === p.id && !open} onClick={() => give(p, p.role === "ADMIN" ? "READ_ONLY" : "ADMIN")}>
                      {p.role === "ADMIN" ? "Make a member" : "Make an admin"}
                    </Button>
                  ) : null}
                  <Button
                    look="line"
                    small
                    about={me ? "this team" : p.mail}
                    onClick={() => {
                      setTrouble("");
                      setOut(p);
                      setOpen(true);
                    }}
                  >
                    {me ? "Leave" : "Take out"}
                  </Button>
                </div>
              ) : null}
            </Row>
          );
        })}
      </Rows>
      <Sheet open={open} title={leaving ? `Leave ${name || "this team"}?` : "Take them out?"} onClose={() => setOpen(false)}>
        {out ? (
          <>
            <p className="soft break-words">
              {leaving
                ? "From that moment you see nothing of it any more. The keys that you made there stop, and what works with them stops too. What you have of your own stays."
                : `From that moment ${out.mail} sees and opens nothing here any more. The keys that they made here stop, and what works with them stops too. Everything on the phones stays.`}
            </p>
            <div className="row" style={{ marginTop: 20 }}>
              <Button onClick={() => setOpen(false)}>{leaving ? "Stay" : "Keep them in"}</Button>
              <Button look="line" busy={busy === out.id} onClick={() => takeOut(out)}>
                {leaving ? "Leave" : "Take out"}
              </Button>
            </div>
          </>
        ) : null}
      </Sheet>
      {people.length > 1 && runs(mine?.role) ? <OldKeys id={id} /> : null}
    </>
  );
}

/** The keys that do not end with whoever made them, because nobody knows who that was. */
function OldKeys({ id }: { id: string }) {
  const { value } = useFresh<{ keys?: TeamKey[] }>(`/api/v1/customer/api-keys?workspace_id=${id}`);
  const old = (value?.keys ?? []).filter((k) => k.no_maker && !k.revoked_at);
  const last = old.map((k) => k.created_at).sort().at(-1);
  return (
    <p className="soft small" style={{ marginTop: 14, maxWidth: "62ch" }}>
      Whoever goes takes nothing along.{" "}
      {last ? (
        <>
          {old.length === 1 ? "One key here does" : `${old.length} keys here do`} not say who made {old.length === 1 ? "it" : "them"}
          {`, ${old.length === 1 ? "from" : "the last from"} ${dayOf(last)}`}. {old.length === 1 ? "It does" : "They do"} not stop when somebody goes: look at{" "}
          {old.length === 1 ? "it" : "them"} yourself under <Link href="/builds">Builds and keys</Link>.
        </>
      ) : null}
    </p>
  );
}

const dayOf = (at: string) => new Date(at).toLocaleDateString("en-GB", { day: "numeric", month: "long", year: "numeric" });

/** Asks somebody in, and shows who was asked and has not come yet. */
function AskIn({ id, mine }: { id: string; mine: TeamRole }) {
  const path = `/api/v1/workspaces/${id}/invitations`;
  const { value, ask } = useFresh<AskedAnswer>(path);
  const say = useSay();
  const [address, setAddress] = React.useState("");
  const [role, setRole] = React.useState<"ADMIN" | "READ_ONLY">("READ_ONLY");
  const [busy, setBusy] = React.useState("");
  const [mistake, setMistake] = React.useState({ text: "", n: 0 });
  const [trouble, setTrouble] = React.useState("");
  const [told, setTold] = React.useState("");

  const send = async (e: React.FormEvent) => {
    e.preventDefault();
    const to = address.trim();
    if (!/^\S+@\S+\.\S+$/.test(to)) {
      setMistake(({ n }) => ({ text: "Write the whole mail address, for example name@example.org.", n: n + 1 }));
      return;
    }
    setBusy("send");
    setMistake({ text: "", n: 0 });
    try {
      await browserApi().post(path, { user_email: to, role: mine === "OWNER" ? role : "READ_ONLY" });
      setTold(to);
      setAddress("");
    } catch (err) {
      setTold("");
      setMistake(({ n }) => ({ text: teamTrouble(err), n: n + 1 }));
    } finally {
      setBusy("");
      ask();
    }
  };
  const back = async (one: Asked) => {
    setBusy(one.id);
    setTrouble("");
    try {
      await browserApi().del(`${path}/${one.id}`);
      if (told === one.address) setTold("");
      say("Taken back.");
    } catch (err) {
      setTrouble(teamTrouble(err));
    } finally {
      setBusy("");
      ask();
    }
  };

  const open = value?.invitations ?? [];
  // A team whose owner came by a team lets nobody new into ioGrid. Whether this address is new is not said.
  const opens = value?.opens !== false;
  return (
    <>
      {open.length > 0 ? (
        <Section id="asked" title="Asked in, not here yet">
          <Trouble>{trouble}</Trouble>
          <Rows label="Asked in, not here yet">
            {open.map((one) => (
              <Row key={one.id} title={<span className="break-all">{one.address}</span>} more={`${WORD[one.role]}. Asked: ${whenOf(one.asked_at)}`}>
                {above(mine, one.role) ? (
                  <Button look="line" small about={one.address} busy={busy === one.id} onClick={() => back(one)}>
                    Take it back
                  </Button>
                ) : null}
              </Row>
            ))}
          </Rows>
        </Section>
      ) : null}
      <Section id="ask" title="Bring somebody in">
        <form onSubmit={send} noValidate style={{ marginTop: 16, maxWidth: 560 }}>
          <Input
            label="Their mail address"
            type="email"
            autoComplete="off"
            spellCheck={false}
            value={address}
            mistake={mistake.text}
            asked={mistake.n}
            onChange={(e) => setAddress(e.target.value)}
          />
          {mine === "OWNER" ? (
            <Choices label="What they may do" className="mt-3.5">
              {(["READ_ONLY", "ADMIN"] as const).map((r) => (
                <Choice key={r} name="role" value={r} title={WORD[r]} more={MAY[r]} checked={role === r} onChange={() => setRole(r)} />
              ))}
            </Choices>
          ) : (
            <p className="soft" style={{ marginTop: 14 }}>
              They come as a member. {MAY.READ_ONLY}
            </p>
          )}
          <div className="row" style={{ marginTop: 20 }}>
            <Button type="submit" busy={busy === "send"}>
              Ask them in
            </Button>
          </div>
        </form>
        <div role="status">
          {told ? (
            <p className="needs" style={{ marginTop: 18, maxWidth: 560 }}>
              <b className="break-all">{told}</b> is asked in. We do not write to them: tell them yourself to sign in here with exactly this address.
              {opens ? null : " They need an account here, or an invitation to ioGrid of their own. We cannot tell you whether they have one."}
            </p>
          ) : null}
        </div>
        <p className="soft small" style={{ marginTop: 14, maxWidth: "62ch" }}>
          {opens
            ? "Whoever has no account yet is in your team with the first sign-in. Whoever has one says yes first, on this same page."
            : "ioGrid is open by invitation, and the owner of this team came by a team. So you can ask in only people who can sign in here already. They say yes first, on this same page."}{" "}
          Nobody but the owner sends GRID out, and your computers stay yours alone.
        </p>
      </Section>
    </>
  );
}

/** What somebody else has asked the reader. */
function ToMe() {
  const { value, ask } = useFresh<{ invitations?: Invitation[] }>("/api/v1/invitations");
  const say = useSay();
  const [busy, setBusy] = React.useState("");
  const [trouble, setTrouble] = React.useState("");
  const all = value?.invitations ?? [];
  if (all.length === 0 && !trouble) return null;

  const answer = async (one: Invitation, yes: boolean) => {
    setBusy(one.id + yes);
    setTrouble("");
    try {
      if (yes) await browserApi().post(`/api/v1/invitations/${one.id}`);
      else await browserApi().del(`/api/v1/invitations/${one.id}`);
      if (yes) {
        window.location.assign("/you/team");
        return;
      }
      say("You have said no. They are not told.");
    } catch (err) {
      setTrouble(teamTrouble(err));
    }
    setBusy("");
    ask();
  };
  return (
    <Section id="to-me" title="You are asked into a team">
      <Trouble>{trouble}</Trouble>
      <Rows label="You are asked into a team">
        {all.map((one) => (
          <Row
            key={one.id}
            title={one.workspace}
            more={
              <>
                <span className="break-all">{one.from}</span> asks you in as {one.role === "ADMIN" ? "an admin" : "a member"}. The others there then see your
                address. What is yours stays yours.
              </>
            }
          >
            <div className="row" style={{ gap: "8px 18px" }}>
              <Button look="word" about={one.workspace} busy={busy === `${one.id}false`} onClick={() => answer(one, false)}>
                No
              </Button>
              <Button small about={one.workspace} busy={busy === `${one.id}true`} onClick={() => answer(one, true)}>
                Join
              </Button>
            </div>
          </Row>
        ))}
      </Rows>
    </Section>
  );
}
