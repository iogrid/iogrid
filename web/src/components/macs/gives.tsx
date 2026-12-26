"use client";

import * as React from "react";

import { Details, Stepper } from "@/design";
import { dayOf, FIRST_MINUTES, GRID_PRICE, OWNER_MINUTE, OWNER_PERCENT, OWNER_PHONE, OWNER_SHARE } from "@/content/products";

/** What an owner gets of so many minutes of one phone in one day. */
const brings = (minutes: number) => (dayOf(minutes) * OWNER_PERCENT) / 100;
const AN_HOUR = brings(60);
const ALL_DAY = brings(24 * 60);
const DOLLARS = Number.parseFloat(GRID_PRICE);

/** How many people a day, and what that comes to by the price list. It begins with one person. */
export function Gives({ children }: { children: React.ReactNode }) {
  const [people, setPeople] = React.useState(1);
  const month = people * AN_HOUR * 30;
  return (
    <div className="two mt-4">
      <div>
        <p className="lead">How many people a day, with a phone for an hour each?</p>
        <div className="row mt-5">
          <Stepper value={people} min={1} max={10} of="people a day" onValue={setPeople} />
          <span>{people === 1 ? "person" : "people"} a day</span>
        </div>
        <p className="soft mt-6">
          This is our price list, not a promise. ioGrid is new: on some days nobody comes. What your Mac uses of electricity is not taken off.
        </p>
      </div>
      <div className="gives">
        <p>
          <span className="num" data-testid="a-month">
            {Math.round(month).toLocaleString("en-US")}
          </span>
        </p>
        <p className="gl2" role="status">
          <b>GRID a month,</b> {Math.round(month * DOLLARS)} dollars in test money
        </p>
        <p className="gl3">
          One person who stays all day brings {ALL_DAY.toFixed(2)} a day, not 24 times as much as for an hour: the first {FIRST_MINUTES} minutes bring nearly
          all of it.
        </p>
        <div className="row acts1">{children}</div>
        <div className="mt-6">
          <Details title="How it is counted">
            A phone brings you {OWNER_PHONE}. An app that is built brings you {OWNER_MINUTE} a minute. That is {OWNER_SHARE} of what is paid for it, in
            GRID on a test network. What you use yourself on your own Mac costs nothing and brings nothing. GRID is test money today: it pays here, and has no value
            elsewhere yet.
          </Details>
        </div>
      </div>
    </div>
  );
}
