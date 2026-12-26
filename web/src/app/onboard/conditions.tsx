import * as React from "react";
import Link from "next/link";

import { BEFORE } from "@/content/before-switches";
import {
  CONNECTION,
  CONNECTION_OF_A_MAC,
  MAC_NEEDS,
  MAC_NEEDS_WORDS,
  OWNER_MINUTE,
  OWNER_PHONE,
  OWNER_SHARE,
} from "@/content/products";
import type { SystemId } from "@/lib/pairing";

type Row = [what: string, text: string];

const { memory, memoryInUse, withXcode, withoutXcode, android } = MAC_NEEDS;

// `switches`: see programHasSwitches().
const mac = (switches: boolean): Row[] => [
  [
    "What runs on it",
    "Apps of people whom you do not know: your Mac builds them, or runs them on a phone that a customer uses in the browser. Each one runs in a closed virtual machine, which is deleted afterwards. You are asked first, and a no leaves all of it off.",
  ],
  ["What it needs", switches ? `It needs ${MAC_NEEDS_WORDS}` : BEFORE.macNeeds],
  [
    "What you earn",
    `A build brings you ${OWNER_MINUTE} a minute. A phone brings you ${OWNER_PHONE}. That is ${OWNER_SHARE} of what its customer pays for the minutes. A phone counts from the moment its customer sees it: its start, a minute or two, earns nothing. GRID is on a test network and has no value today.`,
  ],
  [
    "When it begins",
    "After your yes the Mac prepares itself for an hour or more. Then it can get builds whose code is public. Private apps and phones come only after ioGrid has checked your Mac. You ask for that on your overview page, and we answer within a day.",
  ],
  [
    "Keep it awake",
    "A Mac that sleeps gets no orders. After a restart, a Mac with FileVault waits until somebody types the password.",
  ],
];

const macDetails = (switches: boolean) => [
  `While a build or a phone runs, it takes ${memoryInUse} GB of memory and most of the processors.`,
  switches
    ? `It keeps ${withXcode.taken} GB of the disk for good for the iPhone, up to ${withoutXcode.taken} GB if Xcode is not on the Mac, and ${android.taken} GB for Android.`
    : BEFORE.macDisk,
  "The work uses your internet line, but it reaches neither your Mac nor the other devices in your home.",
  switches
    ? "Two tools are installed for it, Tart and Softnet. Softnet, which keeps the work away from your home network, gets administrator rights. For Android, Apple's Rosetta is installed too, under Apple's licence."
    : BEFORE.macTools,
  switches ? CONNECTION_OF_A_MAC : BEFORE.macConnection,
];

const others = (switches: boolean): Row[] => [
  ["What runs on it", switches ? `Nothing yet. ${CONNECTION}` : BEFORE.connection],
  [
    "What you earn",
    switches
      ? `Nothing yet. Today only a Mac earns, with an Apple chip and ${memory} GB of memory.`
      : BEFORE.othersEarn,
  ],
];

/**
 * What an owner agrees to, before he gets the command. Once he has it, the same words fold
 * up, so that the command is the one thing on the page.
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
      <dl className="space-y-3">
        {(system === "mac" ? mac : others)(switches).map(([what, text]) => (
          <div key={what} className="sm:grid sm:grid-cols-[8.5rem_1fr] sm:gap-4">
            <dt className="font-medium">{what}</dt>
            <dd className="text-muted-foreground">{text}</dd>
          </div>
        ))}
      </dl>
      {system === "mac" ? (
        <details className="mt-3">
          <summary className="cursor-pointer py-1 font-medium underline underline-offset-2">
            Memory, disk and your internet line
          </summary>
          <ul className="mt-2 list-disc space-y-1 pl-5 text-muted-foreground">
            {macDetails(switches).map((line) => (
              <li key={line}>{line}</li>
            ))}
          </ul>
        </details>
      ) : null}
      <p className="mt-3">
        With the {download ? "download or the command" : "command"} you accept the{" "}
        <Link href="/terms#owners" className="underline">
          terms for owners
        </Link>
        .
      </p>
    </>
  );
  const box = "rounded-md border border-border bg-card p-4 text-sm";
  return folded ? (
    <details className={box}>
      <summary className="cursor-pointer font-medium">What you agreed to</summary>
      <div className="mt-3">{words}</div>
    </details>
  ) : (
    <section aria-labelledby="conditions-heading" className={box}>
      <h2 id="conditions-heading" className="mb-3 text-base font-semibold">
        Before you begin
      </h2>
      {words}
    </section>
  );
}
