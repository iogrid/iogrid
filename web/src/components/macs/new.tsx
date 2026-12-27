import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { ButtonLink, Details, Foot, Head, MacDrawing, PLACES, Row, Rows, Section } from "@/design";
import { BEFORE } from "@/content/before-switches";
import { MAC_NEEDS, OWNER_PHONE } from "@/content/products";
import { LINE_IS_YOURS } from "@/content/products";
import { ask } from "@/lib/door";
import { Gives } from "./gives";

/** The ways that lead to a Mac in the account: which Mac, what it would bring, and the program. */
export const NEW = {
  which: `${PLACES.macs}/new`,
  gets: `${PLACES.macs}/new/gets`,
  small: `${PLACES.macs}/new/small`,
  pc: `${PLACES.macs}/new/pc`,
  get: `${PLACES.macs}/new/get`,
} as const;

/** Who looks at it: these pages are for everybody. While ioGrid is closed, whoever is not signed in needs an invitation. */
export interface Visitor {
  signedIn: boolean;
  closed: boolean;
  /** See programHasSwitches(). */
  switches: boolean;
}

/** One thing is decided here, so a mobile shows neither the bar nor the foot (mac.css). */
const Page = ({ children }: { children: React.ReactNode }) => (
  <main id="page" tabIndex={-1} className="io one outline-none">
    {children}
  </main>
);

const { memory, macos, phones, android, withXcode, withoutXcode } = MAC_NEEDS;

/** /macs/new */
export function WhichMac({ switches }: Pick<Visitor, "switches">) {
  const option = (href: string, drawing: React.ReactNode, title: string, more: string) => (
    <li>
      <Link className="bigopt" href={href as Route}>
        <span className="bm">{drawing}</span>
        <span>
          <b>{title}</b>
          <small>{more}</small>
        </span>
      </Link>
    </li>
  );
  return (
    <Page>
      <Head tone="sun" title="Which computer is it?">
        <ul className="bigopts">
          {option(NEW.gets, <MacDrawing look="mini" width={168} lit />, `A Mac with ${memory} GB of memory or more`, "Can earn today")}
          {option(NEW.small, <MacDrawing look="book" width={128} />, `A Mac with ${phones.memory} GB of memory`, switches ? "Can earn today, with Android phones" : "Welcome today, earns later")}
          {option(`${NEW.pc}?on=windows`, <MacDrawing look="tower" width={84} />, "A Windows PC", "Welcome today, earns later")}
          {option(`${NEW.pc}?on=linux`, <MacDrawing look="linux" width={140} />, "A Linux computer", "Welcome today, earns later")}
        </ul>
        <div className="mt-7 max-w-[40rem]">
          <Details title="I do not know">
            At the Mac, press the apple at the top left, then “About This Mac”. The line “Memory” says it. You can also go on: ioGrid looks for you when it is
            connected. <Link href={NEW.gets as Route}>Go on</Link>
          </Details>
        </div>
        <p className="small soft mt-5 max-w-[40rem]">
          To earn, a Mac needs an Apple chip (M1 or newer) and macOS {macos} or newer. Windows and Linux computers can be connected too, and earn nothing yet.
        </p>
      </Head>
      <Foot />
    </Page>
  );
}

function Go({ signedIn, closed, word = "Connect my Mac", to = NEW.get }: Omit<Visitor, "switches"> & { word?: string; to?: string }) {
  if (signedIn || !closed) {
    return (
      <ButtonLink className="wide-m" href={to}>
        {word}
      </ButtonLink>
    );
  }
  return (
    <>
      <ButtonLink className="wide-m" href={ask("mac")}>
        Ask for an invitation
      </ButtonLink>
      <ButtonLink look="word" href={to}>
        I have one
      </ButtonLink>
    </>
  );
}

/** /macs/new/gets: by the price list, and it says so. */
export function WhatItBrings(visitor: Visitor) {
  return (
    <Page>
      <Head tone="sun" title="What it would bring" back={{ href: NEW.which, word: "Another Mac" }}>
        <Gives>
          <Go {...visitor} />
        </Gives>
      </Head>
      <Section title="Before you say yes">
        <Rows>
          <Row
            title="You choose what runs on it"
            more={`Phones and apps of people whom you do not know. Each one runs in a computer of its own inside your Mac, which is deleted afterwards. ${visitor.switches ? "What you do not switch on never runs." : BEFORE.connection}`}
          />
          <Row title="You pause it with one press" more="From any device. It goes on while you work at the Mac, so pause it when you need all of it." />
          <Row
            title="It needs room"
            more={!visitor.switches ? `${BEFORE.macNeeds} ${BEFORE.macDisk}` : `Android phones take ${android.taken} GB of the disk, iPhones ${withXcode.taken} to ${withoutXcode.taken}. To begin, ${android.free} GB have to be free for Android, and ${withXcode.free} to ${withoutXcode.free} for iPhones. You choose at the Mac.`}
          />
          <Row title="It has to be awake" more="A Mac that sleeps takes no work. First it gets ready, for an hour or more, and then we look at it, within a day." />
          <Row title="You can stop at any time" more="Take it out here from any device, and remove the program at the Mac with one line. What it earned stays yours." />
        </Rows>
      </Section>
      <Foot />
    </Page>
  );
}

/** /macs/new/small: what it can do and what it brings, before anything is downloaded. */
export function SmallMac(visitor: Visitor) {
  if (visitor.switches) {
    return (
      <Page>
        <Head
          tone="sun"
          title="Welcome, small Mac."
          back={{ href: NEW.which, word: "Another Mac" }}
          picture={<MacDrawing look="book" width={300} />}
          lead={`With ${phones.memory} GB it runs Android phones that others use in their browser, one at a time, and earns with them. Building apps and iPhones need ${memory}.`}
        >
          <div className="row acts1">
            <Go {...visitor} />
          </div>
        </Head>
        <Section title="Before you say yes">
          <Rows>
            <Row title="What it brings" more={`A phone brings you ${OWNER_PHONE}. This is test money today, and on some days nobody comes.`} />
            <Row
              title="It stays your Mac"
              more={`While a phone runs, it takes ${phones.memoryInUse} GB of memory and up to ${phones.processorsInUse} processors. No new one begins while macOS is short of memory. You pause it with one press, from any device.`}
            />
            <Row
              title="Strangers use the phone, not your Mac"
              more="Each phone runs in a computer of its own inside your Mac, which is deleted afterwards. You switch it on yourself, at the Mac."
            />
            <Row title="It needs room" more={`Android phones take ${android.taken} GB of the disk. To begin, ${android.free} GB have to be free.`} />
            <Row title="It has to be awake" more="A Mac that sleeps takes no work. First it gets ready, for an hour or more, and then we look at it, within a day." />
          </Rows>
        </Section>
        <Foot />
      </Page>
    );
  }
  return (
    <Page>
      <Head
        tone="sun"
        title="Welcome, small Mac."
        back={{ href: NEW.which, word: "Another Mac" }}
        picture={<MacDrawing look="book" width={300} />}
        lead={`With ${phones.memory} GB it can earn nothing yet: phones and app builds need ${memory}.`}
      >
        <div className="row acts1">
          <Go {...visitor} word="Connect it today" />
        </div>
        <p className="small soft mt-4">{BEFORE.macConnection}</p>
      </Head>
      <Foot />
    </Page>
  );
}

/** /macs/new/pc: a Windows PC or a Linux computer. It can be connected, and nothing runs on it yet. */
export function Pc({ on, ...visitor }: Visitor & { on: "windows" | "linux" }) {
  const windows = on === "windows";
  const it = windows ? "Windows PC" : "Linux computer";
  return (
    <Page>
      <Head
        tone="sun"
        title={`Welcome, ${it}.`}
        back={{ href: NEW.which, word: "Another computer" }}
        picture={<MacDrawing look={windows ? "tower" : "linux"} width={windows ? 190 : 260} />}
        lead="Nothing runs on it yet, so it earns nothing today. Connect it now, and it is there on the day the first work comes."
      >
        <div className="row acts1">
          <Go {...visitor} word={`Connect my ${it}`} to={`${NEW.get}?system=${windows ? "win" : "linux"}`} />
          <ButtonLink look="word" href="/soon/box">
            Tell me when it can earn
          </ButtonLink>
        </div>
      </Head>
      <Section title="What it will do">
        <Rows>
          <Row title="Programs of others" more="Not open yet. Each one runs in a locked part of the computer, which is deleted afterwards." />
          <Row title="AI models" more="Not open yet, and only with a graphics card that is strong enough." />
          <Row title="Your internet line" more={`Not open yet, and it asks for a yes of its own. ${LINE_IS_YOURS}`} />
          <Row title="Never iPhones" more="Apple allows them only on a Mac." />
        </Rows>
      </Section>
      <Section title="One switch, and it stays yours">
        <Rows>
          <Row title="You do not choose between kinds of work" more="You share the computer, and ioGrid brings it the work that it can do." />
          <Row title="You pause it with one press" more="From any device." />
          <Row title="You can stop at any time" more="Take it out here, and remove the program with one line." />
        </Rows>
      </Section>
      <Foot />
    </Page>
  );
}

/** /macs/new/get on a phone: the program has to be on the Mac. */
export function GoOnAtTheMac({ address, email }: { address: string; email: string }) {
  return (
    <Page>
      <Head tone="sun" title="Go on at your Mac." lead="This is a phone, and ioGrid has to be on the Mac. Open this address there:">
        <p className="mt-6 break-all text-[clamp(1.75rem,9vw,2.75rem)] font-bold leading-tight tracking-tight" style={{ fontFamily: "var(--fd)" }}>
          {address}
        </p>
      </Head>
      <Section title="Then">
        <ol className="ol mt-6">
          <li>
            <b>Sign in there</b>
            <p className="soft break-words">With {email || "the same address as here"}.</p>
          </li>
          <li>
            <b>Get ioGrid, and choose what the Mac may do</b>
            <p className="soft">It asks for the password of your Mac once.</p>
          </li>
          <li>
            <b>It gets ready</b>
            <p className="soft">For an hour or more. You see here how far it is.</p>
          </li>
        </ol>
        <p className="mt-6">
          <ButtonLink look="word" href={`${NEW.get}?here=1`}>
            Show it on this screen all the same
          </ButtonLink>
        </p>
      </Section>
      <Foot />
    </Page>
  );
}
