"use client";

import * as React from "react";

import { VPN } from "@/content/products";
import { ButtonLink, type ButtonLinkProps } from "@/design";
import { useHere } from "@/lib/use-here";
import { LINUX_STEPS, MAC_STEPS, type Here } from "@/lib/vpn";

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

interface FirstButtonProps {
  /** What his request said. */
  guess: Here | null;
  /** The package for the Mac, or "". */
  mac: string;
  /** Where one asks for the app of the iPhone, and how the button there is called. */
  invite: string;
  asks: string;
}

/** The first button of /vpn, for the device in front of somebody. */
export function FirstButton({ guess, mac, invite, asks }: FirstButtonProps) {
  const device = useHere(guess);
  const [button, note] =
    device === "iPhone" ? [<ButtonLink key="iphone" className="go" href={invite}>{asks}</ButtonLink>, "For the iPhone, by invitation today."]
    : device === "Mac" && mac ? [<MacDownload key="mac" className="go" href={mac} />, VPN.macNeeds]
    : device === "Linux" ? [<ButtonLink key="linux" className="go" href={`#${LINUX_STEPS}`}>Get it for Linux</ButtonLink>, VPN.linuxNeeds]
    : [<ButtonLink key="any" className="go" href="#devices">See your device</ButtonLink>, `For ${mac ? "the Mac and Linux" : "Linux"}, and for the iPhone by invitation.`];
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
