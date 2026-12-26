import * as React from "react";
import Link from "next/link";

import { MAC_NEEDS, NO_LIMIT, OWNER_MINUTE, OWNER_SHARE, PRODUCTS } from "@/content/products";
import type { SystemId } from "@/lib/pairing";

type Row = [what: string, text: string];

const { macos, memory, memoryInUse, withXcode, withoutXcode } = MAC_NEEDS;

const MAC: Row[] = [
  [
    "What runs on it",
    "Apps of people whom you do not know: your Mac builds them, or runs them on a phone that a customer uses in the browser. Each one runs in a closed virtual machine, which is deleted afterwards. You are asked first, and a no leaves all of it off.",
  ],
  [
    "What it needs",
    `An Apple chip, macOS ${macos} or newer, ${memory} GB of memory and ${withXcode.free} GB of free space; ${withoutXcode.free} GB if Xcode is not on it. A smaller Mac earns nothing today.`,
  ],
  [
    "What you earn",
    `${OWNER_MINUTE} a minute. A customer pays ${PRODUCTS.iosBuild.price}, and ${OWNER_SHARE} of it is yours. A phone counts from the moment its customer sees it: its start, a minute or two, earns nothing. GRID is on a test network and has no value today.`,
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

const MAC_DETAILS = [
  `While a build or a phone runs, it takes ${memoryInUse} GB of memory and most of the processors.`,
  `It keeps ${withXcode.taken} GB of the disk for good, up to ${withoutXcode.taken} GB if Xcode is not on the Mac.`,
  "The work uses your internet line, but it reaches neither your Mac nor the other devices in your home.",
  "Two tools are installed for it, Tart and Softnet. Softnet, which keeps the work away from your home network, gets administrator rights.",
  `${NO_LIMIT} Shared internet traffic is not paid yet.`,
];

const OTHERS: Row[] = [
  ["What runs on it", NO_LIMIT],
  [
    "What you earn",
    `Nothing yet: shared internet traffic is not paid yet. Today only a Mac earns, with an Apple chip and ${memory} GB of memory.`,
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
}: {
  system: SystemId;
  folded: boolean;
  /** Whether there is a file to download too. */
  download: boolean;
}) {
  const words = (
    <>
      <dl className="space-y-3">
        {(system === "mac" ? MAC : OTHERS).map(([what, text]) => (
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
            {MAC_DETAILS.map((line) => (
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
