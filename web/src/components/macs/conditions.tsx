import * as React from "react";
import Link from "next/link";

import { Details, Row, Rows } from "@/design";
import { BEFORE } from "@/content/before-switches";
import {
  CONNECTION,
  CONNECTION_OF_A_MAC,
  MAC_NEEDS,
  MAC_NEEDS_WORDS,
  OWNER_MINUTE,
  OWNER_PHONE,
  OWNER_SHARE,
  PHONES_ALONE,
} from "@/content/products";
import type { SystemId } from "@/lib/pairing";

type Line = [what: string, text: string];

const { memory, memoryInUse, phones, withXcode, withoutXcode, android } = MAC_NEEDS;

// `switches`: see programHasSwitches().
const mac = (switches: boolean): Line[] => [
  [
    "What runs on it",
    "Apps of people whom you do not know: your Mac builds them, or runs them on a phone that somebody uses in the browser. Each one runs in a closed virtual machine, which is deleted afterwards. You are asked first, and a no leaves all of it off.",
  ],
  ["What it needs", switches ? `It needs ${MAC_NEEDS_WORDS}` : BEFORE.macNeeds],
  [
    "What you earn",
    `An app that is built brings you ${OWNER_MINUTE} a minute. A phone brings you ${OWNER_PHONE}. That is ${OWNER_SHARE} of what is paid for the minutes. A phone counts from the moment that somebody sees it: its start, a minute or two, earns nothing. GRID is on a test network and has no value today.`,
  ],
  [
    "When it begins",
    "After your yes the Mac gets ready, for an hour or more. Then it can build apps whose code is public. Private apps and phones come only after ioGrid has looked at your Mac. You ask for that on its page, and we answer within a day.",
  ],
  ["Keep it on the charger", "A Mac that sleeps gets no work. On the charger it stays awake by itself when it takes work, also with its display off; a switch at the Mac turns that off. A MacBook with its lid closed sleeps all the same. After a restart, a Mac with FileVault waits until somebody types the password."],
];

const macDetails = (switches: boolean) => [
  `While an app is built or a phone runs, that takes ${memoryInUse} GB of memory and most of the processors.`,
  ...(switches
    ? [`A Mac with ${phones.memory} GB runs one Android phone at a time and nothing else. That takes ${phones.memoryInUse} GB of memory and up to ${phones.processorsInUse} processors.`]
    : []),
  switches
    ? `It keeps ${withXcode.taken} GB of the disk for good for the iPhone, up to ${withoutXcode.taken} GB if Xcode is not on the Mac, and ${android.taken} GB for Android.`
    : BEFORE.macDisk,
  "The work uses your internet line, but it reaches neither your Mac nor the other devices in your home.",
  switches
    ? "Two tools are installed for it, Tart and Softnet. Softnet, which keeps the work away from your home network, gets administrator rights. For Android, Apple's Rosetta is installed too, under Apple's licence."
    : BEFORE.macTools,
  switches ? CONNECTION_OF_A_MAC : BEFORE.macConnection,
];

const others = (switches: boolean): Line[] => [
  ["What runs on it", switches ? `Nothing yet. ${CONNECTION}` : BEFORE.connection],
  ["What you earn", switches ? `Nothing yet. Today only a Mac earns, with an Apple chip and ${memory} GB of memory, or ${PHONES_ALONE}.` : BEFORE.othersEarn],
];

/**
 * What an owner agrees to, before he gets the line or the file. Once he has the line, the same words fold
 * up, so that the line is the one thing on the page.
 */
export function Conditions({
  system,
  folded,
  download,
  switches,
}: {
  system: SystemId;
  folded: boolean;
  /** Whether there is a file to download too. */
  download: boolean;
  switches: boolean;
}) {
  const words = (
    <>
      <Rows>
        {(system === "mac" ? mac : others)(switches).map(([what, text]) => (
          <Row key={what} title={what} more={text} />
        ))}
      </Rows>
      {system === "mac" ? (
        <div className="mt-4">
          <Details title="Memory, disk and your internet line">
            <ul className="dots">
              {macDetails(switches).map((line) => (
                <li key={line}>{line}</li>
              ))}
            </ul>
          </Details>
        </div>
      ) : null}
      <p className="mt-4">
        With the {download ? "file or the line" : "line"} you accept the <Link href="/terms#owners">terms for owners</Link>.
      </p>
    </>
  );
  return folded ? (
    <Details title="What you agreed to">{words}</Details>
  ) : (
    <section aria-labelledby="conditions-heading">
      <h2 id="conditions-heading">Before you begin</h2>
      {words}
    </section>
  );
}
