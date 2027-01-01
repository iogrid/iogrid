"use client";

import * as React from "react";
import Link from "next/link";

import { Button, Section, useSay } from "@/design";
import { ownerTermsVersion, TERMS_FOR_PROGRAMS } from "@/content/owner-terms";
import { browserApi } from "@/lib/api";
import type { HomeMac } from "@/lib/home/answer";
import { never } from "@/lib/home/macs";
import { useWallet } from "@/lib/wallet";
import { useCall } from "./parts";

/** One answer, for all computers of this owner. It switches nothing on: that is said at the computer itself (docs/adr/0011). */
function useAnswer(yes: boolean, version: string, done: () => void) {
  const say = useSay();
  const { again } = useWallet();
  return useCall(
    () => browserApi().post("/api/v1/provide/terms", { version, yes }),
    () => {
      say(yes ? "Thank you. That counts for all of your computers." : "Nothing changes. You can agree later, at the end of the page of a computer.");
      done();
      again();
    },
  );
}

/**
 * Whoever joined before the terms that name AI and programs is asked once for a yes or a no. Without a yes none of
 * them comes to the computers of this owner, and nothing else changes. `switches`: see programHasSwitches().
 */
export function NewTerms({ macs, switches }: { macs: HomeMac[]; switches: boolean }) {
  const { terms } = useWallet();
  const version = ownerTermsVersion(switches);
  const [answered, setAnswered] = React.useState(false);
  const yes = useAnswer(true, version, () => setAnswered(true));
  const no = useAnswer(false, version, () => setAnswered(true));
  // The dates compare as texts. The older text has nothing new in it.
  if (!switches || !terms || terms.answered >= TERMS_FOR_PROGRAMS || answered || !macs.some((m) => m.mac && !never(m))) return null;
  return (
    <Section>
      <div className="card" data-testid="new-terms">
        <h2 className="h3">There are new terms for owners.</h2>
        <p className="soft">
          Your computers may now also work for ioGrid’s own AI, which writes down what people say and reads texts aloud, and later for programs of other people. Say
          once whether you agree.
        </p>
        <ul className="dots">
          <li>It comes only to a Mac where you have switched it on, at the Mac itself. Your answer here switches nothing on.</li>
          <li>It also works while you use the Mac, and it waits while a phone or a build runs.</li>
          <li>macOS locks it in: it cannot open your files, and it has no internet. Nothing of a sound or a text stays on your Mac after the call.</li>
          <li>With a no everything stays as it is.</li>
        </ul>
        <p className="mt-3">
          All of it stands in the <Link href="/terms#owners">terms for owners</Link>.
        </p>
        {yes.failed ?? no.failed}
        <div className="row acts1">
          <Button busy={yes.busy || no.busy} onClick={yes.run}>
            I agree
          </Button>
          <Button look="line" busy={yes.busy || no.busy} onClick={no.run}>
            No, leave it as it is
          </Button>
        </div>
      </div>
    </Section>
  );
}

/** The last line of the page of a computer: what its owner agreed to, and the way to agree later. */
export function Agreed({ mac, switches }: { mac: HomeMac; switches: boolean }) {
  const { terms } = useWallet();
  const version = ownerTermsVersion(switches);
  const yes = useAnswer(true, version, () => {});
  // Before the first answer the card asks, but not for a computer that is no Mac.
  const later = switches && !!terms && terms.accepted < TERMS_FOR_PROGRAMS && (terms.answered >= TERMS_FOR_PROGRAMS || !mac.mac);
  return (
    <div className="small soft mt-4">
      <p>
        What you agreed to stands in the <Link href="/terms#owners">terms for owners</Link>.
        {later ? " You have not agreed to the new ones, so no AI of ioGrid and no programs of other people come to your computers." : null}
      </p>
      {later ? (
        <div className="mt-3">
          {yes.failed}
          <Button look="line" small busy={yes.busy} onClick={yes.run}>
            Agree to the new terms
          </Button>
        </div>
      ) : null}
    </div>
  );
}
