"use client";

import * as React from "react";

import { phoneDay, GRID_DOLLARS } from "@/content/products";

const grid = (n: number) => n.toLocaleString("en-US", { maximumFractionDigits: 2 });

/** How many hours a day somebody has his phone open, and what that comes to. */
export function PriceBox() {
  const [hours, setHours] = React.useState(1);
  const day = phoneDay(hours * 60);
  const words = hours === 24 ? "all day" : hours === 1 ? "1 hour a day" : `${hours} hours a day`;
  return (
    <div className="card pbox">
      <div className="stepper" role="group" aria-label="Hours a day">
        <button type="button" aria-label="Less" disabled={hours <= 1} onClick={() => setHours(hours - 1)}>
          −
        </button>
        <p className="hh">
          <b>{words}</b>
        </p>
        <button type="button" aria-label="More" disabled={hours >= 24} onClick={() => setHours(hours + 1)}>
          +
        </button>
      </div>
      <div aria-live="polite">
        <p className="sum">
          <b className="num">{Math.round(day * 30 * GRID_DOLLARS)}</b>
          <span>dollars a month</span>
        </p>
        <p className="soft">
          {grid(day * 30)} GRID, {grid(day)} a day
        </p>
      </div>
    </div>
  );
}
