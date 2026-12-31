"use client";

import * as React from "react";

import { Button, ButtonLink, Section, useSay } from "@/design";
import type { HomeMac } from "@/lib/home/answer";
import { when } from "@/lib/home/macs";
import { onMachine } from "@/lib/home/use-pauses";
import { useWallet } from "@/lib/wallet";
import { useCall } from "./parts";

/** A name without the number that the second one of that name gets. */
const plain = (name: string) => name.replace(/ \(\d+\)$/, "");

/**
 * A computer that was set up again has a new entry where ioGrid is not sure that it is the same: its program was from
 * before the mark of the hardware, two computers have one mark, or the name is another one. Then its owner is asked
 * once. Nothing happens by the name alone.
 *
 * The other way round, the entry has gone on with the new program, and the one from before still speaks: these are two
 * computers, and he reads what to do.
 */
export function SameComputer({ macs }: { macs: HomeMac[] }) {
  const [answered, setAnswered] = React.useState<string[]>([]);
  const asked = macs.filter((m) => m.about.program?.same_as && !answered.includes(m.id));
  const twice = macs.filter((m) => m.about.program?.old_key_seen_at);
  if (asked.length + twice.length === 0) return null;
  return (
    <Section>
      {asked.map((m) => (
        <Asked key={m.id} mac={m} old={m.about.program!.same_as!} done={() => setAnswered((was) => [...was, m.id])} />
      ))}
      {twice.map((m) => (
        <div key={m.id} className="card" data-testid="second-computer">
          <h2 className="h3">Do you have two of them?</h2>
          <p className="soft">
            <b>{m.name}</b> was set up again, and the program that it had before still speaks to us: the last time{" "}
            {when(m.about.program!.old_key_seen_at!)}. If that is a second computer, set that one up with a new command. Then both stand here.
          </p>
          <div className="row acts1">
            <ButtonLink look="line" href="/macs/new">
              Get a new command
            </ButtonLink>
          </div>
        </div>
      ))}
    </Section>
  );
}

function Asked({ mac, old, done }: { mac: HomeMac; old: { id: string; name: string; seen_at: string }; done: () => void }) {
  const say = useSay();
  const { macs, again } = useWallet();
  // As the page calls it everywhere else.
  const name = macs?.find((m) => m.id === old.id)?.name ?? old.name;
  // What the one that stays is called then. Under another name than before it is the new one.
  const then = plain(name) === plain(mac.name) ? name : mac.name;
  const over = (text: string) => () => {
    say(text);
    done();
    again();
  };
  const yes = useCall(() => onMachine.remove(old.id, mac.id), over(`They are one computer now: ${then}. What it earned stays yours.`));
  const no = useCall(() => onMachine.post(mac.id, "other-computer", {}), over(`${mac.name} and ${name} stay two computers.`));
  const busy = yes.busy || no.busy;
  return (
    <div className="card" data-testid="same-computer">
      <h2 className="h3">Is this the same computer?</h2>
      <p className="soft">
        You added <b>{mac.name}</b>
        {mac.about.added ? ` ${when(mac.about.added)}` : ""}. <b>{name}</b> is silent: its last sign came {when(old.seen_at)}.
      </p>
      <ul className="dots">
        <li>With a yes only the new one stays, and it is called {then}. What the old one earned stays yours.</li>
        <li>With a no both stay, and we do not ask about these two again.</li>
      </ul>
      {yes.failed ?? no.failed}
      <div className="row acts1">
        <Button busy={busy} onClick={yes.run}>
          Yes, it is the same
        </Button>
        <Button look="line" busy={busy} onClick={no.run}>
          No, it is another one
        </Button>
      </div>
    </div>
  );
}
