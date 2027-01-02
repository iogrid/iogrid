import type { Metadata } from "next";

import { OWNER_PERCENT, TEST_MONEY } from "@/content/products";
import { ButtonLink, Details, Field, Flow, Device, Section } from "@/design";
import { isClosed } from "@/lib/closed";
import { ask, door, MY } from "@/lib/door";
import { ComeIn } from "@/outside/come-in";
import { Outside } from "@/outside/frame";
import { WhatAPhoneCosts } from "@/outside/sections";
import { Uses } from "@/outside/uses";
import { Watch } from "@/outside/watch";

export const metadata: Metadata = {
  title: "A phone in your browser",
  description: "By invitation: an Android in your browser, an iPhone later, with your own app or without one. It runs on somebody’s Mac. Test money today.",
};

/** What somebody wants a second phone for. */
const USES = ["Try your app on a phone you do not own.", "Show it to a friend with a link.", "Keep a second phone."];

/** The phones, for whoever does not know them yet: how one opens, what it is good for, what it costs, and what is asked often. */
export default function PhonePage() {
  const closed = isClosed();
  return (
    <Outside>
      <div className="page-top line" />
      <div className="stage pub">
        <Field tone="night" on aria-label="A phone in your browser">
          <h1>A phone in your browser.</h1>
          <ul className="say">
            {USES.map((use) => (
              <li key={use}>{use}</li>
            ))}
          </ul>
          <Watch
            size={6.5}
            below={<p className="pr">0.5 GRID, 4 cents, for each of the first 20 minutes of a day. Then nearly nothing.</p>}
          >
            {closed ? (
              <ButtonLink href={ask("phone")}>Ask for an invitation</ButtonLink>
            ) : (
              <ButtonLink href={door(MY.phones)}>Open a phone</ButtonLink>
            )}
          </Watch>
        </Field>
        <div className="plate">
          <p className="cost">
            <b className="num">0.5</b>
            <span>GRID, 4 cents, for each of the first 20 minutes of a day. Then nearly nothing.</span>
          </p>
        </div>
        <Field tone="sun" on aria-label="Your Mac earns">
          <h2>Your Mac earns while it rests.</h2>
          <p className="say">Other people’s phones run on it. You get {OWNER_PERCENT}{"\u00a0"}% of what they pay.</p>
          <div className="acts">
            <ButtonLink href={closed ? ask("mac") : MY.newMac} about={closed ? "with my Mac" : undefined}>
              {closed ? "Ask for an invitation" : "Share my Mac"}
            </ButtonLink>
          </div>
          <div className="macp">
            <Device os="mac" />
          </div>
        </Field>
        <div className="lk a field night on">
          <Flow kind="o" on />
        </div>
        <div className="lk b field sun on">
          <Flow kind="i" on />
        </div>
      </div>

      <section className="sec">
        <Uses />
      </section>

      <WhatAPhoneCosts />

      <Section title="Asked often">
        <div style={{ marginTop: 16 }}>
          <Details title="Which apps can I bring?">
            Your own app, as a file, and only if you like: the phone has a browser without it, and an app can come later. For Android it
            ends in .apk. For an iPhone it is a .zip that your tool builds for ioGrid: an app made for a real iPhone does not run here.
          </Details>
          <Details title="Is there an App Store on it?">No, and no Play Store. You bring your own app as a file. One that you bought in a store does not run on it.</Details>
          <Details title="Can it make calls?">No. It has the internet, but no phone number and no text messages.</Details>
          <Details title="What is GRID?">
            The money inside ioGrid. 1 GRID stands for 0.08 dollars. {TEST_MONEY}
          </Details>
          <Details title="Why do the first 20 minutes cost more?">
            To start a phone is the hard part for a Mac. Once it runs, it costs next to nothing to leave it on. Each phone has a day of
            its own: 24 hours from its first minute. The next day begins with 20 dear minutes again.
          </Details>
          <Details title="Can the owner of the Mac look into my phone?">
            We look at each Mac before others may use it. Still, it is somebody’s computer: someone who tries hard could look in. Use no
            passwords there that matter elsewhere.
          </Details>
        </div>
      </Section>

      <ComeIn closed={closed} wants="phone" />
    </Outside>
  );
}
