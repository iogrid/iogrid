"use client";

import * as React from "react";

import { Phone as Drawn } from "@/design";
import { MEANS, SIZE, type PhoneSize } from "@/lib/phone-size";

interface Props {
  /** Those that the service has, the smallest first. */
  all: PhoneSize[];
  now: PhoneSize;
  label?: string;
  disabled?: boolean;
  onPick(size: PhoneSize): void;
}

/** How large it shall be: each of them drawn to scale beside the others, and one sentence about the one that is taken. */
export function Sizes({ all, now, label = "How large?", disabled, onPick }: Props) {
  const name = React.useId();
  return (
    <fieldset className="sizes" disabled={disabled}>
      <legend>{label}</legend>
      <div>
        {all.map((size) => (
          <label key={size} className="size">
            <input type="radio" name={name} value={size} checked={size === now} onChange={() => onPick(size)} />
            <span>
              <Drawn kind="android" form={size} />
              <b>{SIZE[size]}</b>
            </span>
          </label>
        ))}
      </div>
      <p className="small soft" aria-live="polite">
        {MEANS[now]}
      </p>
    </fieldset>
  );
}
