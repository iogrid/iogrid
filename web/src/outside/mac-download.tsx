"use client";

import * as React from "react";

import { VPN } from "@/content/products";
import { ButtonLink, type ButtonLinkProps } from "@/design";
import { MAC_STEPS, thisDevice, type Kind } from "@/lib/vpn";

/** What comes after the click. The browser loads the file beside it, because the page stays. */
function showSteps() {
  const steps = document.getElementById(MAC_STEPS);
  steps?.scrollIntoView?.();
  steps?.querySelector("h2")?.focus({ preventScroll: true });
}

/** The package with the VPN alone. */
export const MacDownload = (props: Omit<ButtonLinkProps, "plain" | "onClick" | "children">) => (
  <ButtonLink {...props} plain onClick={showSteps}>
    Download for Mac
  </ButtonLink>
);

/** The first button of /vpn, for the device in front of somebody. `guess`: what his request said. `mac`: the package, or "". */
export function FirstButton({ guess, mac, invite }: { guess: Kind | null; mac: string; invite: string }) {
  const [device, setDevice] = React.useState(guess);
  React.useEffect(() => setDevice(thisDevice()), []);
  const [button, note] =
    device === "iPhone" ? [<ButtonLink key="iphone" className="go" href={invite}>Ask for an invitation</ButtonLink>, "For the iPhone, by invitation today."]
    : device === "Mac" && mac ? [<MacDownload key="mac" className="go" href={mac} />, VPN.macNeeds]
    : [<ButtonLink key="any" className="go" href="#devices">See your device</ButtonLink>, mac ? "For the Mac, and for the iPhone by invitation." : "For the iPhone, by invitation today."];
  return (
    <>
      <div className="row">
        {button}
        <ButtonLink look="line" href="#places">
          See all places
        </ButtonLink>
      </div>
      <p className="soft small">{note}</p>
    </>
  );
}
