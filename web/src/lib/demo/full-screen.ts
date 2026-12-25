import * as React from "react";

/**
 * The whole screen of a phone, without the browser's own bars. The browsers of Android give it
 * in a touch. Safari on an iPhone gives it to no page: there the page fills what Safari leaves,
 * and only from the Home Screen it has no bars (page.tsx).
 */

export const isFull = () => Boolean(document.fullscreenElement);

export const mayBeFull = () => document.fullscreenEnabled === true;

/**
 * Safari on an iPad gives it with a button of its own on the picture, and a swipe down ends it.
 * That is worse than its bars, so there it is only for whoever asks for it in the menu.
 */
export const isApple = () => "standalone" in navigator;

/** Opened from the Home Screen of an iPhone or iPad: the page is under the phone's clock and battery. */
export const fromHomeScreen = () => (navigator as { standalone?: boolean }).standalone === true;

/** Never waited for, and a no changes nothing: the page fills the screen as far as it can without it. */
export async function goFull(): Promise<void> {
  if (!mayBeFull() || isFull()) return;
  try {
    await document.documentElement.requestFullscreen({ navigationUI: "hide" });
  } catch {
    // Not now, or not here.
  }
}

export async function leaveFull(): Promise<void> {
  if (!isFull()) return;
  try {
    await document.exitFullscreen();
  } catch {
    // It has ended already.
  }
}

/**
 * Holds the phone upright or sideways, which a browser allows only in full screen. It is no loss
 * where it says no: then the visitor turns his phone himself.
 */
export async function hold(to: "portrait" | "landscape"): Promise<void> {
  try {
    await (screen.orientation as unknown as { lock(to: string): Promise<void> }).lock(to);
  } catch {
    // Not now, or not here.
  }
}

/** The phone lies on its side. Not from the shape of the page alone: a keyboard makes that lower. */
const isSideways = () => (screen.orientation ? screen.orientation.type.startsWith("landscape") : window.innerWidth > window.innerHeight);
const watchTurns = (changed: () => void) => {
  window.addEventListener("resize", changed);
  screen.orientation?.addEventListener("change", changed);
  return () => {
    window.removeEventListener("resize", changed);
    screen.orientation?.removeEventListener("change", changed);
  };
};
export const useSideways = () => React.useSyncExternalStore(watchTurns, isSideways, () => false);

const watch = (changed: () => void) => {
  document.addEventListener("fullscreenchange", changed);
  return () => document.removeEventListener("fullscreenchange", changed);
};
export const useFull = () => React.useSyncExternalStore(watch, isFull, () => false);
