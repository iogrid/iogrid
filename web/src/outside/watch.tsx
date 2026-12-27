"use client";

import * as React from "react";

import { Button, Phone } from "@/design";
import { SHOWN } from "@/outside/shown";

/** An Android opens in so many seconds. */
const SECONDS = 40;
/** Until the count of so many seconds is over, this happens. */
const STEPS: [number, string][] = [
  [30, "A Mac takes it"],
  [10, "The phone starts"],
  [0, "It opens"],
];

const TO_BUY: [string, boolean][] = [
  ["Tomatoes", true],
  ["Bread", true],
  ["Olive oil", false],
  ["Milk", false],
  ["Coffee", false],
];

/** An app of nobody, on a phone: what the public page shows. */
const ShoppingList = () => (
  <div className="ap">
    <i className="isl eye" />
    <div className="stat">
      <span>14:26</span>
      <span>Wi-Fi</span>
    </div>
    <div className="h">
      <b>Shopping list</b>
      <span>3 left to buy</span>
    </div>
    <ul>
      {TO_BUY.map(([thing, bought]) => (
        <li key={thing} className={bought ? "y" : undefined}>
          <i>
            {bought ? (
              <svg viewBox="0 0 24 24" fill="none" stroke="#fff" strokeWidth="3.4" strokeLinecap="round" strokeLinejoin="round">
                <path d="M5 12.5l4.5 4.5L19 7.500" />
              </svg>
            ) : null}
          </i>
          <span>{thing}</span>
        </li>
      ))}
    </ul>
    <div className="add">
      <span>Add something</span>
      <span>Add</span>
    </div>
  </div>
);

/**
 * The phone of the public page, with its buttons. "Watch one open" counts down on it, ten times
 * faster, and says so. `left`: seconds; 0 is its home screen, null the app.
 */
export function Watch({ size, children, below }: { size: number; children: React.ReactNode; below: React.ReactNode }) {
  const [left, setLeft] = React.useState<number | null>(null);
  const [seen, setSeen] = React.useState(false);
  const phone = React.useRef<HTMLDivElement>(null);
  React.useEffect(() => {
    if (left === null) return;
    const timer = setTimeout(() => setLeft(left > 0 ? left - 1 : null), left > 0 ? 100 : 1_500);
    return () => clearTimeout(timer);
  }, [left]);
  const open = () => {
    setSeen(true);
    setLeft(SECONDS);
  };
  // The first look leads here with "See one open": then it opens, without a second press.
  React.useEffect(() => {
    const led = (e: MouseEvent) => {
      if (e.target instanceof Element && e.target.closest(`a[href$="#${SHOWN}"]`)) open();
    };
    document.addEventListener("click", led);
    return () => document.removeEventListener("click", led);
  }, []);
  const now = STEPS.findIndex(([until]) => (left ?? 0) > until);
  return (
    <>
      <div className="acts">
        {children}
        <Button
          look="word"
          onClick={() => {
            open();
            phone.current?.scrollIntoView?.({ block: "nearest" });
          }}
        >
          Watch one open
        </Button>
      </div>
      {seen ? (
        <p className="vh" role="status">
          {left === null ? "It is open." : "An Android opens."} Shown ten times faster: it takes about {SECONDS} seconds.
        </p>
      ) : null}
      {below}
      <div className="cut" ref={phone}>
        <div className="pic">
          <Phone kind="android" size={size} apps={["Shopping list", "Notes"]}>
            {left === null ? (
              <ShoppingList />
            ) : left === 0 ? undefined : (
              <div className="count">
                <span className="num">{left}</span>
                <span className="s">seconds</span>
                <ol>
                  {STEPS.map(([, step], i) => (
                    <li key={step} data-at={i < now ? "done" : i === now ? "now" : undefined}>
                      {step}
                    </li>
                  ))}
                </ol>
                <p>
                  Ten times faster here.
                  <br />
                  It takes about {SECONDS} seconds.
                </p>
              </div>
            )}
          </Phone>
        </div>
      </div>
    </>
  );
}

/** The same phone, small and still. */
export const SmallPhone = ({ size }: { size: number }) => (
  <Phone kind="android" size={size}>
    <ShoppingList />
  </Phone>
);
