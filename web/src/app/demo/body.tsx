"use client";

import * as React from "react";

import { BODIES, type Frame } from "@/lib/demo/body";
import type { Platform } from "@/lib/platform";

/**
 * Whose body the picture lies in. Nothing: it fills the screen of a mobile. The picture itself is made further up
 * (player.tsx), and only what stands around it knows how much room there is.
 */
const Held = React.createContext<Frame | undefined>(undefined);
export const HeldIn = Held.Provider;
export const useHeld = () => React.useContext(Held);

/** Its measures, for the rules of design/open-phone.css. The shape of the picture comes from the picture (edges.ts). */
export const measures = (kind: Frame) => {
  const { side, top, bottom, corner, round = corner + side } = BODIES[kind];
  return { "--side": side, "--top": top, "--bottom": bottom, "--corner": corner, "--round": round } as React.CSSProperties;
};

/** Whose it is: an iPhone is turned to the right, an Android phone to the left. */
export const systemOf = (kind: Frame): Platform => (kind === "tablet" || kind === "android" ? "android" : "ios");

/**
 * The phone behind its picture: a neutral one of our own for each kind. It is only seen, and nothing of it can be pressed but the Home button that
 * a small iPhone has below its picture: it does what "Home" above the phone does, for whoever has a mouse or a finger there.
 */
export const Shell = ({ kind, onHome }: { kind: Frame; onHome(): void }) => (
  <div className={`op-shell ${kind === "tablet" ? "android tablet" : kind.replace("ios-", "ios ")}`} aria-hidden="true">
    <i />
    <i />
    <i />
    {kind === "ios" || kind === "ios-small" || kind === "ios-large" ? <i /> : null}
    {/* The camera, where the picture does not have it. */}
    {kind === "ios" || kind === "ios-large" ? null : <b />}
    {/* The keys stay with the picture. */}
    {kind === "ios-small" ? <button type="button" tabIndex={-1} onPointerDown={(e) => e.preventDefault()} onMouseDown={(e) => e.preventDefault()} onClick={onHome} /> : null}
  </div>
);
