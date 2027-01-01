"use client";

import * as React from "react";

import { ButtonLink, Device, Row, Rows, type Os } from "@/design";
import { ask } from "@/lib/door";
import { useHere } from "@/lib/use-here";
import { LINUX_PAGE, MAC_STEPS, type Here } from "@/lib/vpn";

type Name = "Mac" | "Linux" | "iPhone";
/** Something that can use a month today. `here`: it is what stands in front of somebody. */
export interface Works {
  name: Name;
  here: boolean;
}

interface Words {
  os: Os;
  here: string;
  /** How somebody gets the VPN there, said before he pays. */
  before: string;
  /** What he does there with the code. For the Mac in the words of its menu (installer/macos/statusbar, Panel.swift). */
  after: string;
  way: [word: string, href: string];
}
const WORDS: Record<Name, Words> = {
  Mac: {
    os: "mac",
    here: "This Mac",
    before: "For everybody, at once.",
    after: "Click the sign of ioGrid at the top of the screen, and choose “I have a month on another device”. Paste the code.",
    way: ["Get the app", `/vpn#${MAC_STEPS}`],
  },
  Linux: {
    os: "linux",
    here: "This computer with Linux",
    before: "For everybody, at once. It is a command today.",
    after: "Type “iogrid-vpn month” in a terminal, and paste the code.",
    way: ["Get the command", LINUX_PAGE],
  },
  iPhone: {
    os: "ios",
    here: "This iPhone",
    before: "With the ioGrid app, which is by invitation.",
    after: "Open ioGrid, then the wallet, and choose “I have a month on another device”. Scan the picture, or paste the code.",
    way: ["Ask for the app", ask("vpn")],
  },
};

/** Where a month works today: first what is in front of somebody, then what everybody gets at once. `mac`: a Mac can use one. */
export function useWorks(mac: boolean, guess: Here | null): Works[] {
  const here = useHere(guess);
  return (["Mac", "Linux", "iPhone"] as const)
    .filter((name) => mac || name !== "Mac")
    .map((name) => ({ name, here: name === here }))
    .sort((a, b) => Number(b.here) - Number(a.here));
}

const Each = ({ works, say }: { works: Works[]; say: "before" | "after" }) => (
  <Rows label="Where a month works" className="devices">
    {works.map(({ name, here }) => {
      const words = WORDS[name];
      const [word, href] = words.way;
      return (
        <Row key={name} picture={<Device os={words.os} />} title={here ? words.here : name} more={words[say]}>
          <ButtonLink look="word" href={href} about={`for ${name === "Linux" ? name : `the ${name}`}`}>
            {word}
          </ButtonLink>
        </Row>
      );
    })}
  </Rows>
);

/** Stands before somebody takes a code, and before he buys GRID for it. */
export const WorksToday = ({ works }: { works: Works[] }) => (
  <div className="mb-4" data-testid="today">
    <h2 className="h3">Where it works today</h2>
    <Each works={works} say="before" />
    <p className="soft small mt-2">Not on {works.some(({ name }) => name === "Mac") ? "" : "the Mac, "}Windows and Android yet.</p>
  </div>
);

/** The same in one sentence, beside the button that pays. */
export const worksOn = (works: Works[]) =>
  `It works today on ${works.some(({ name }) => name === "Mac") ? "the Mac and on " : ""}Linux, and on the iPhone with the ioGrid app, which is by invitation.`;

/** What somebody does with the code, once it is paid. */
export const UseIt = ({ works }: { works: Works[] }) => <Each works={works} say="after" />;
