"use client";

import * as React from "react";

import { BODIES, type Frame } from "@/lib/demo/body";

/**
 * Whose body the picture lies in. Nothing: it fills the screen of a mobile. The picture itself is made further up
 * (player.tsx), and only what stands around it knows how much room there is.
 */
const Held = React.createContext<Frame | undefined>(undefined);
export const HeldIn = Held.Provider;
export const useHeld = () => React.useContext(Held);

/** Its measures, for the rules of design/open-phone.css. The shape of the picture comes from the picture (edges.ts). */
export const measures = (kind: Frame) => {
  const { side, top, bottom, corner } = BODIES[kind];
  return { "--side": side, "--top": top, "--bottom": bottom, "--corner": corner } as React.CSSProperties;
};

/** The phone behind its picture: a neutral one of our own for each kind. It is only seen: nothing of it can be pressed. */
export const Shell = ({ kind }: { kind: Frame }) => (
  <div className={`op-shell ${kind === "tablet" ? "android tablet" : kind}`} aria-hidden="true">
    <i />
    <i />
    <i />
    {kind === "ios" ? <i /> : <b />}
  </div>
);
