"use client";

import Link from "next/link";

import { Button, useSay } from "@/design";
import { ownerTermsVersion } from "@/content/owner-terms";
import type { HomeMac } from "@/lib/home/answer";
import { onMachine } from "@/lib/home/use-pauses";
import { useCall } from "./parts";

/** Whether its owner can ask for the check now (docs/RUNBOOKS.md 7.4): it may do paid work, and no question is open. */
export function canAsk({ about, state }: HomeMac): boolean {
  const { check, does } = about;
  if (state === "stopped" || state === "silent" || !check || check.checked) return false;
  return (does.iphone || does.android) && (!check.askedAt || !!check.answeredAt);
}

/** Asks ioGrid to look at the Mac, which private apps and phones wait for. `switches`: which text of the terms he accepts. */
export function AskUs({ mac, switches, again }: { mac: HomeMac; switches: boolean; again: () => void }) {
  const say = useSay();
  const ask = useCall(
    () => onMachine.post(mac.id, "build-check", { terms: ownerTermsVersion(switches) }),
    () => {
      say(`We look at ${mac.name}. The answer comes here within a day.`);
      again();
    },
  );
  return (
    <div className="acts1" data-testid="ask-us">
      <Button busy={ask.busy} onClick={ask.run} about={`at ${mac.name}`}>
        {mac.about.check?.answeredAt ? "Ask us to look again" : "Ask us to look"}
      </Button>
      {ask.failed}
      <p className="small soft mt-3 max-w-[30rem]">
        When you ask, you accept the <Link href="/terms#owners">terms for owners</Link>: you do not look into the apps and data of the people who use it, and you
        keep none of them.
      </p>
    </div>
  );
}
