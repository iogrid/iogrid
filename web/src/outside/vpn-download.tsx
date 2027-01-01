"use client";

import * as React from "react";

import { VPN } from "@/content/products";
import { ButtonLink, type ButtonLinkProps } from "@/design";
import { ANDROID_STEPS, MAC_STEPS, thisGuest, type Guest } from "@/lib/vpn";

/** What comes after the click. The browser loads the file beside it, because the page stays. */
function show(place: string) {
  const steps = document.getElementById(place);
  steps?.scrollIntoView?.();
  steps?.querySelector("h2")?.focus({ preventScroll: true });
}

type Props = Omit<ButtonLinkProps, "plain" | "onClick" | "children">;

/** The package with the VPN alone. */
export const MacDownload = (props: Props) => (
  <ButtonLink {...props} plain onClick={() => show(MAC_STEPS)}>
    Download for Mac
  </ButtonLink>
);

/** The app, without a store. */
export const AndroidDownload = (props: Props) => (
  <ButtonLink {...props} plain onClick={() => show(ANDROID_STEPS)}>
    Download for Android
  </ButtonLink>
);

/** The first button of /vpn, for the device in front of somebody. `guess`: what his request said. `mac`, `android`: the package, or "". */
export function FirstButton({ guess, mac, android, invite }: { guess: Guest | null; mac: string; android: string; invite: string }) {
  const [device, setDevice] = React.useState(guess);
  React.useEffect(() => setDevice(thisGuest()), []);
  const open = [mac && "the Mac", android && "Android"].filter(Boolean).join(" and ");
  const [button, note] =
    device === "iPhone" ? [<ButtonLink key="iphone" className="go" href={invite}>Ask for an invitation</ButtonLink>, "For the iPhone, by invitation today."]
    : device === "Mac" && mac ? [<MacDownload key="mac" className="go" href={mac} />, VPN.macNeeds]
    : device === "Android" && android ? [<AndroidDownload key="android" className="go" href={android} />, VPN.androidNeeds]
    : [<ButtonLink key="any" className="go" href="#devices">See your device</ButtonLink>, open ? `For ${open}, and for the iPhone by invitation.` : "For the iPhone, by invitation today."];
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
