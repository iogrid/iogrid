import * as React from "react";

import { MAC_USES_MONTH } from "@/content/products";
import { ButtonLink, Row, Rows } from "@/design";
import { macVpnUpdatesItself } from "@/lib/hosts";
import { MAC_STEPS } from "@/lib/vpn";
import { MacPicture } from "./pictures";

const STEPS = [
  ["Open the file", "It is called “iogrid-vpn.pkg” and lies in your downloads."],
  ["Press “Continue”", "Your Mac asks for its password once, because all of its internet goes through the VPN while it is on."],
  ["Switch it on", "The sign of ioGrid is at the top of the screen, a lightning bolt in a circle. Click it, choose a place and press the switch."],
] as const;

/** What comes after "Download for Mac", in the words of the package itself (installer/macos/vpn/Resources). */
export const MacSteps = () => (
  <section className="sec" id={MAC_STEPS}>
    <h2 className="h1" tabIndex={-1}>
      Three steps on your Mac.
    </h2>
    <ol className="cards">
      {STEPS.map(([title, more], i) => (
        <li key={title} className="one1 plain runs">
          <div className="tx">
            <p className="num">{i + 1}</p>
            <h3>{title}</h3>
            <p>{more}</p>
          </div>
          <MacPicture step={i as 0 | 1 | 2} />
        </li>
      ))}
    </ol>
    <div className="two mt-7">
      <h3 className="h2">Once it is there.</h3>
      <Rows>
        {MAC_USES_MONTH ? (
          <Row title="Use your month here" more="Click the sign, choose “I have a month on another device”, and paste the code of your month." />
        ) : null}
        {macVpnUpdatesItself() ? (
          <Row
            title="New versions come by themselves"
            more="Your Mac fetches each one and goes on with it. The menu shows its number beside “ioGrid VPN”. If there is no number, yours is an older one: download the package and open it over the old one, this one time."
          />
        ) : null}
        <Row title="You can take it away again" more="Click the sign, then the three dots, then “Remove the VPN from this Mac…”." />
        <Row
          title="If this Mac shares"
          more="It can go on sharing its internet while the VPN is on. Phones and app builds for others have no internet on it then, so switch the VPN off for them."
        />
        <Row
          title="Your Mac can do more"
          more="This small package shares nothing. With the whole ioGrid your Mac opens phones and builds apps for others, by invitation. Sharing your internet and your graphics card is coming, each only after your yes."
        >
          <ButtonLink look="line" small href="/providers">
            Share your Mac
          </ButtonLink>
        </Row>
      </Rows>
    </div>
  </section>
);
