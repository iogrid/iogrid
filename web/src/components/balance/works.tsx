"use client";

import * as React from "react";

import { ButtonLink, Device, Row, Rows, type Os } from "@/design";
import { ask } from "@/lib/door";
import { useHere } from "@/lib/use-here";
import { ANDROID_STEPS, type Here } from "@/lib/vpn";

type Name = "Android" | "iPhone";
/** Something that can use a month today. A computer cannot: somebody signs in there. `here`: it is what stands in front of him. */
export interface Works {
  name: Name;
  here: boolean;
}

interface Words {
  os: Os;
  here: string;
  /** How somebody gets the VPN there, said before he pays. */
  before: string;
  /** What he does there with the code, for Android in the words of its app (mobile/android, strings.xml). */
  after: string;
  way: [word: string, href: string];
}
const WORDS: Record<Name, Words> = {
  Android: {
    os: "android",
    here: "This Android phone",
    before: "For everybody, at once.",
    after: "Open ioGrid, tap what is left of your free 2 GB, and choose “I have a month on another device”. Type or paste the code.",
    way: ["Get the app", `/vpn#${ANDROID_STEPS}`],
  },
  iPhone: {
    os: "ios",
    here: "This iPhone",
    before: "With the ioGrid app, which is by invitation.",
    after: "Open ioGrid, then the wallet, and choose “I have a month on another device”. Scan the picture, or paste the code.",
    way: ["Ask for the app", ask("vpn")],
  },
};

/** Where a month works today: first what is in front of somebody. `android`: its app is there (src/lib/hosts.ts). */
export function useWorks(android: boolean, guess: Here | null): Works[] {
  const here = useHere(guess);
  return (["Android", "iPhone"] as const)
    .filter((name) => android || name !== "Android")
    .map((name) => ({ name, here: name === here }))
    .sort((a, b) => Number(b.here) - Number(a.here));
}

const called = (name: Name) => (name === "iPhone" ? `the ${name}` : name);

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

const onAndroid = (works: Works[]) => works.some((w) => w.name === "Android");

/** Stands before somebody takes a code, and before he buys GRID for it. */
export const WorksToday = ({ works }: { works: Works[] }) => (
  <div className="mb-4" data-testid="today">
    <h2 className="h3">Where it works today</h2>
    <Each works={works} say="before" />
    {onAndroid(works) ? null : <p className="soft small mt-2">Not on Android yet.</p>}
  </div>
);

/** The same in one sentence, beside the button that pays. */
export const worksOn = (works: Works[]) =>
  `It works today ${onAndroid(works) ? "on Android, and " : ""}on the iPhone with the ioGrid app, which is by invitation.`;

/** What somebody does with the code, once it is paid. */
export const UseIt = ({ works }: { works: Works[] }) => <Each works={works} say="after" />;
