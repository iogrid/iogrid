import * as React from "react";

import { ButtonLink, Row, Rows } from "@/design";
import { macVpnUpdatesItself } from "@/lib/hosts";
import { MAC_STEPS } from "@/lib/vpn";
import { MacPicture } from "./pictures";

const STEPS = [
  ["Open the file", "It is called “iogrid-vpn.pkg” and lies in your downloads."],
  ["Press “Continue”", "Your Mac asks for its password once, because all of its internet goes through the VPN while it is on."],
  ["Sign in", "Your email, then the six digits from the mail. Then press the switch."],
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
        {macVpnUpdatesItself() ? (
          <Row
            title="New versions come by themselves"
            more="Your Mac fetches each one and goes on with it. Is yours still called “ioGrid VPN”? Download the package and open it over the old one, this one time."
          />
        ) : null}
        <Row title="You can take it away again" more="Choose “Uninstall ioGrid…” in its menu. What is large can stay on this Mac for the next time." />
        <Row
          title="Your Mac can do more"
          more="The app grows with what you switch on under “This Mac”. Only what is open today stands there, and nothing is shared before your yes."
        >
          <ButtonLink look="line" small href="/providers">
            Share your Mac
          </ButtonLink>
        </Row>
      </Rows>
    </div>
  </section>
);
