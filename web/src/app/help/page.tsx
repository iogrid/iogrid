import type { Metadata, Route } from "next";
import Link from "next/link";

import { ASK_FOR_INVITATION as WRITE_TO_US } from "@/content/products";
import { ButtonLink, Details, Head, Section } from "@/design";
import { door, MY } from "@/lib/door";
import { linuxVpnHasSign, windowsVpnDownloadUrl } from "@/lib/hosts";
import { Outside } from "@/outside/frame";

export const metadata: Metadata = {
  title: "Help",
  description: "What to do when a Mac is silent, a phone does not open, or a payment does not come, and how we protect your things.",
};

/** What protects whom. Each sentence is held by a file of this repository, which docs/SECURITY.md names. */
const PROTECTED: [string, string][] = [
  [
    "Your app and your phone",
    "Each phone and each app build has a computer of its own inside a Mac, made for it and deleted afterwards. A secret that you give to a build is locked on our side, goes to the one Mac that needs it, and is deleted when the build ends.",
  ],
  [
    "The home where a Mac stands",
    "You say what may run on your Mac: what you do not switch on never runs. You see what kind of work it was, how long it took and how much data, and you can pause your Mac at any time.",
  ],
  [
    "Your account",
    "You sign in with a mail, so there is no password to steal. You see where you are signed in, and can end each of these. The wallet that gets your GRID can be changed only in the first five minutes after you have signed in with a mail.",
  ],
  [
    "The program on a Mac",
    "The installer compares it with its published checksum before it installs it. Each change of ours is checked for parts with known holes, and all parts are checked once a day.",
  ],
];

export default function HelpPage() {
  return (
    <Outside>
      <Head title="What is wrong?" />
      <section className="sec" style={{ paddingTop: 0 }}>
        <div className="two">
          <div>
            <Details title="A Mac of mine is silent">
              It sleeps, is off or has no internet. When it is back it goes on by itself, and what it earned is safe.{" "}
              <Link href={door(MY.macs) as Route}>Look at it</Link>
            </Details>
            <Details title="My GRID are used up">
              The phone pauses, and what is saved of it is kept at least 30 days for nothing.{" "}
              <Link href={door(MY.balance) as Route}>Buy GRID</Link>, and it goes on.
            </Details>
            <Details title="I paid, and nothing came">
              Usually it takes a minute. It cannot get lost. <Link href={door(MY.balance) as Route}>See where it is</Link>
            </Details>
            <Details title="A phone does not open">
              Open it once more. A phone that did not open costs nothing.
            </Details>
            <Details title="The VPN does not connect">
              Go to another place: a light on the globe, or the list in the menu of a Mac{windowsVpnDownloadUrl() ? " or a Windows PC" : ""}.{" "}
              {linuxVpnHasSign() ? "On Linux, open “ioGrid VPN” from your programs. In a terminal there" : "On Linux"}, “iogrid-vpn places” shows
              them all, and “iogrid-vpn status” says what is on. If none connects, try it once without the WLAN: some networks let
              no VPN through.
              In a hotel with a login page, sign in there first, then switch the VPN on.{" "}
              <Link href={"/vpn" as Route}>What the VPN does</Link>
            </Details>
            <Details title="The code does not come">
              Look in the spam folder. With several mails, the newest code counts. It is good for 10 minutes, in the browser where you
              asked for it. While ioGrid is open for invited people only, a code comes only when you are invited.
            </Details>
            <Details title="Why does my Mac earn less after 20 minutes?">
              To start a phone is the hard part, so the first 20 minutes of its day bring 0.43 GRID each. Once it runs it hardly needs
              your Mac, and brings 0.01 a minute. When others open an app by a link, each minute brings 0.43. It is test money: it pays
              here, and is not real money yet.
            </Details>
          </div>
          <div>
            <h2>Write to us</h2>
            <p style={{ margin: "14px 0 18px" }}>Say what happened, and on which phone or Mac.</p>
            <ButtonLink href={WRITE_TO_US} plain>
              Write to us
            </ButtonLink>
          </div>
        </div>
      </section>
      <Section title="How your things are protected" className="end">
        <div id="security" style={{ marginTop: 16 }}>
          {PROTECTED.map(([title, text]) => (
            <Details key={title} title={title}>
              {text}
            </Details>
          ))}
          <Details title="I have found a hole">
            Write to <a href="mailto:security@iogrid.org">security@iogrid.org</a> what you did and what happened, so that we can repeat
            it. Tell nobody else before it is repaired. Try it with your own account and your own Mac only: the Macs of others stand in
            their homes. Do not try to overload ioGrid.
          </Details>
        </div>
        <p style={{ marginTop: 18 }}>
          <Link href={"https://github.com/iogrid/iogrid/blob/main/docs/SECURITY.md" as Route}>Where each of these stands in our code</Link>
        </p>
      </Section>
    </Outside>
  );
}
