"use client";

import * as React from "react";

import { ButtonLink, Device, Row, Rows, type Os } from "@/design";
import { ask } from "@/lib/door";
import { listed } from "@/lib/machine";
import { useHere } from "@/lib/use-here";
import { ANDROID_STEPS, LINUX_PAGE, MAC_STEPS, type Here } from "@/lib/vpn";

type Name = "Mac" | "Android" | "Linux" | "iPhone";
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
  /**
   * What he does there with the code. For the Mac in the words of its menu (installer/macos/statusbar, Panel.swift), for
   * Android in those of its app (mobile/android, strings.xml).
   */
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
  Android: {
    os: "android",
    here: "This Android phone",
    before: "For everybody, at once.",
    after: "Open ioGrid, tap what is left of your free 2 GB, and choose “I have a month on another device”. Type or paste the code.",
    way: ["Get the app", `/vpn#${ANDROID_STEPS}`],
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

/** What can use a month besides Linux and the iPhone: a Mac, and Android once its app is there. */
export type Uses = Partial<Record<"Mac" | "Android", boolean>>;

/** Where a month works today: first what is in front of somebody, then what everybody gets at once. */
export function useWorks(uses: Uses, guess: Here | null): Works[] {
  const here = useHere(guess);
  return (["Mac", "Android", "Linux", "iPhone"] as const)
    .filter((name) => name === "Linux" || name === "iPhone" || uses[name])
    .map((name) => ({ name, here: name === here }))
    .sort((a, b) => Number(b.here) - Number(a.here));
}

const called = (name: Name) => (name === "Mac" || name === "iPhone" ? `the ${name}` : name);

const Each = ({ works, say }: { works: Works[]; say: "before" | "after" }) => (
  <Rows label="Where a month works" className="devices">
    {works.map(({ name, here }) => {
      const words = WORDS[name];
      const [word, href] = words.way;
      return (
        <Row key={name} picture={<Device os={words.os} />} title={here ? words.here : name} more={words[say]}>
          <ButtonLink look="word" href={href} about={`for ${called(name)}`}>
            {word}
          </ButtonLink>
        </Row>
      );
    })}
  </Rows>
);

const without = (works: Works[]) => (["Mac", "Android"] as const).filter((name) => works.every((one) => one.name !== name));

/** Stands before somebody takes a code, and before he buys GRID for it. */
export const WorksToday = ({ works }: { works: Works[] }) => (
  <div className="mb-4" data-testid="today">
    <h2 className="h3">Where it works today</h2>
    <Each works={works} say="before" />
    <p className="soft small mt-2">Not on {listed([...without(works).map(called), "Windows"])} yet.</p>
  </div>
);

/** The same in one sentence, beside the button that pays. */
export const worksOn = (works: Works[]) =>
  `It works today on ${listed(works.filter(({ name }) => name !== "iPhone").map(({ name }) => called(name)))}, and on the iPhone with the ioGrid app, which is by invitation.`;

/** What somebody does with the code, once it is paid. */
export const UseIt = ({ works }: { works: Works[] }) => <Each works={works} say="after" />;
