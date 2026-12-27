"use client";

import { Section, Trouble } from "@/design";
import { asking, people, useWishes } from "@/components/asked/people";
import { DoneRows, PersonRow } from "@/components/asked/row";
import { useDone } from "@/components/cases";
import { useNow } from "@/lib/look";

/**
 * Who has left an address at the website. Anybody can type any address there, so a row proves
 * nothing. "Invite" puts it on the list of who may sign in, as the command of identity-svc does,
 * and mails nothing.
 */
export function AskedPanel() {
  const look = useWishes();
  const now = useNow();
  const done = useDone(look.at);
  const list = look.data;
  const everybody = people(list?.wishes ?? []).filter((p) => !done.hides(p.mail));
  const groups = [
    { name: "They ask to come in", rows: asking(everybody) },
    { name: "Want to hear when something opens", rows: everybody.filter((p) => !p.invited && !p.wantsIn) },
    { name: "Are invited", rows: everybody.filter((p) => p.invited) },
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
      {done.lines.length ? (
        <ul className="list">
          <DoneRows done={done} />
        </ul>
      ) : null}
      {list
        ? groups.map(({ name, rows }) => (
            <Section key={name} title={name} more={<span className="soft">{rows.length}</span>}>
              {rows.length === 0 ? (
                <p className="soft none">Nobody.</p>
              ) : (
                <ul className="list">
                  {rows.map((p) => (
                    <PersonRow key={p.mail} person={p} now={now} done={done} again={look.again} whole />
                  ))}
                </ul>
              )}
            </Section>
          ))
        : null}
    </>
  );
}
