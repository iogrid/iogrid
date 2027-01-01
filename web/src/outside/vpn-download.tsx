"use client";

import * as React from "react";

import { VPN } from "@/content/products";
import { ButtonLink, type ButtonLinkProps } from "@/design";
import { useHere } from "@/lib/use-here";
import { ANDROID_STEPS, LINUX_STEPS, MAC_STEPS, type Here } from "@/lib/vpn";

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

interface FirstButtonProps {
  /** What his request said. */
  guess: Here | null;
  /** The package for each, or "". */
  mac: string;
  android: string;
  /** Where one asks for the app of the iPhone, and how the button there is called. */
  invite: string;
  asks: string;
}

/** The first button of /vpn, for the device in front of somebody. */
export function FirstButton({ guess, mac, android, invite, asks }: FirstButtonProps) {
  const device = useHere(guess);
  const files = [mac && "the Mac", android && "Android"].filter(Boolean).join(", ");
  const [button, note] =
    device === "iPhone" ? [<ButtonLink key="iphone" className="go" href={invite}>{asks}</ButtonLink>, "For the iPhone, by invitation today."]
    : device === "Mac" && mac ? [<MacDownload key="mac" className="go" href={mac} />, VPN.macNeeds]
    : device === "Android" && android ? [<AndroidDownload key="android" className="go" href={android} />, VPN.androidNeeds]
    : device === "Linux" ? [<ButtonLink key="linux" className="go" href={`#${LINUX_STEPS}`}>Get it for Linux</ButtonLink>, VPN.linuxNeeds]
    : [<ButtonLink key="any" className="go" href="#devices">See your device</ButtonLink>, `For ${files ? `${files} and Linux` : "Linux"}, and for the iPhone by invitation.`];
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
