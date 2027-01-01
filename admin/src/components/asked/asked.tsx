"use client";

import { Section, Trouble } from "@/design";
import { useNow } from "@/lib/look";

import { type Place, Steady, useStanding } from "../standing";
import { type Person, useWishes } from "./people";
import { EVERYBODY, Invited, PersonRow } from "./row";

/**
 * Who has left an address at the website. Anybody can type any address there, so a row proves
 * nothing. "Invite" puts it on the list of who may sign in, as the command of identity-svc does.
 */
export const AskedPanel = () => (
  <Steady>
    <Panel />
  </Steady>
);

/** Whoever was invited since the list was drawn stays where the button was, and says so. */
const answered = (p: Place<Person>): Place<Person> =>
  p.line === null && p.row.invited && !p.first.invited ? { ...p, line: <Invited mail={p.key} />, mine: false } : p;

function Panel() {
  const standing = useStanding(useWishes(), EVERYBODY);
  const now = useNow();
  const { look } = standing;
  const list = look.data;
  const everybody = standing.places?.map(answered) ?? [];
  const groups: { name: string; how?: string; rows: Place<Person>[] }[] = [
    { name: "They ask to come in", rows: everybody.filter(({ first: p }) => !p.invited && p.wantsIn) },
    {
      name: "Ask for the app on the iPhone",
      how: "Invite them to the app at Apple, then delete the wish here. They can sign in already, and stay invited.",
      rows: everybody.filter(({ first: p }) => p.invited && p.wantsApp),
    },
    { name: "Want to hear when something opens", rows: everybody.filter(({ first: p }) => !p.invited && !p.wantsIn) },
    { name: "Are invited", rows: everybody.filter(({ first: p }) => p.invited && !p.wantsApp) },
  ];

  return (
    <>
      {look.error ? <Trouble>Who has asked could not be loaded: {look.error}</Trouble> : null}
      {list === null && !look.error ? <p className="soft">It is being looked at.</p> : null}
      {list && list.all > list.wishes.length ? (
        <p className="soft">
          Only {list.wishes.length} of {list.all} wishes are shown, the newest first.
        </p>
      ) : null}
      {list
        ? groups.map(({ name, how, rows }) => (
            <Section key={name} title={name} more={<span className="soft">{rows.filter((p) => p.line === null).length}</span>}>
              {how && rows.length > 0 ? <p className="soft">{how}</p> : null}
              {rows.length === 0 ? (
                <p className="soft none">Nobody.</p>
              ) : (
                <ul className="list">
                  {rows.map((p) => (
                    <PersonRow key={p.key} place={p} now={now} list={standing} whole />
                  ))}
                </ul>
              )}
            </Section>
          ))
        : null}
    </>
  );
}
