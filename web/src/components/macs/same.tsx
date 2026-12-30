"use client";

import * as React from "react";

import { Button, Section, useSay } from "@/design";
import type { HomeMac } from "@/lib/home/answer";
import { when } from "@/lib/home/macs";
import { onMachine } from "@/lib/home/use-pauses";
import { useWallet } from "@/lib/wallet";
import { useCall } from "./parts";

/**
 * A computer that was set up again has a new entry where ioGrid could not tell that it is the same: its program was
 * from before the mark of the hardware, or its system is new. Then its owner is asked once. Nothing happens by the
 * name alone.
 */
export function SameComputer({ macs }: { macs: HomeMac[] }) {
  const [answered, setAnswered] = React.useState<string[]>([]);
  const asked = macs.filter((m) => m.about.program?.same_as && !answered.includes(m.id));
  if (asked.length === 0) return null;
  return (
    <Section>
      {asked.map((m) => (
        <Asked key={m.id} mac={m} old={m.about.program!.same_as!} done={() => setAnswered((was) => [...was, m.id])} />
      ))}
    </Section>
  );
}

function Asked({ mac, old, done }: { mac: HomeMac; old: { id: string; name: string; seen_at: string }; done: () => void }) {
  const say = useSay();
  const { macs, again } = useWallet();
  // As the page calls it everywhere else.
  const name = macs?.find((m) => m.id === old.id)?.name ?? old.name;
  const over = (text: string) => () => {
    say(text);
    done();
    again();
  };
  const yes = useCall(() => onMachine.remove(old.id, mac.id), over(`They are one computer now: ${name}. What it earned stays yours.`));
  const no = useCall(() => onMachine.post(mac.id, "other-computer", {}), over(`${mac.name} and ${name} stay two computers.`));
  const busy = yes.busy || no.busy;
  return (
    <div className="card" data-testid="same-computer">
      <h2 className="h3">Is this the same computer?</h2>
      <p className="soft">
        You added <b>{mac.name}</b>
        {mac.about.added ? ` ${when(mac.about.added)}` : ""}. <b>{name}</b> has been silent since then: its last sign came {when(old.seen_at)}.
      </p>
      <ul className="dots">
        <li>With a yes only the new one stays, and it is called {name}. What the old one earned stays yours.</li>
        <li>With a no both stay. We do not ask again.</li>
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
