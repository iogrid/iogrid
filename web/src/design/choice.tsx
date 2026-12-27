"use client";

import * as React from "react";

import { cn } from "@/lib/utils";

/** Some choices, one of them is taken. */
export function Choices({ label, className, children }: { label: string; className?: string; children: React.ReactNode }) {
  return (
    <fieldset className={cn("pick", className)}>
      <legend className="vh">{label}</legend>
      {children}
    </fieldset>
  );
}

export interface ChoiceProps extends Omit<React.InputHTMLAttributes<HTMLInputElement>, "type" | "title"> {
  name: string;
  value: string;
  title: React.ReactNode;
  /** The second line: what it means, or why it cannot be taken. */
  more?: React.ReactNode;
  kind?: "radio" | "checkbox";
  /** What it is, seen before it is read: the sign of a system. */
  picture?: React.ReactNode;
}

/** One of them, as a card. */
export function Choice({ title, more, kind = "radio", picture, className, ...rest }: ChoiceProps) {
  return (
    <label className={cn("opt", className)}>
      <input type={kind} {...rest} />
      <span>
        {picture}
        <span>
          <b>{title}</b>
          {more ? <small>{more}</small> : null}
        </span>
      </span>
    </label>
  );
}

export interface OneOfProps<T extends string> {
  label: string;
  /** Undefined until it is known which one is taken. */
  now?: T;
  all: { value: T; word: string }[];
  onPick: (value: T) => void;
}

/** A few words side by side, one of them holds. */
export function OneOf<T extends string>({ label, now, all, onPick }: OneOfProps<T>) {
  return (
    <div className="seg3" role="group" aria-label={label}>
      {all.map(({ value, word }) => (
        <button key={value} type="button" aria-pressed={value === now} onClick={() => onPick(value)}>
          {word}
        </button>
      ))}
    </div>
  );
}

export interface SwitchProps extends Omit<React.ButtonHTMLAttributes<HTMLButtonElement>, "onChange"> {
  on: boolean;
  /** What it switches. Stands beside it for whoever sees it, and is its name for everybody else. */
  label: string;
  onSwitch?: (on: boolean) => void;
}

/** On is a bar at the right, off a ring at the left. */
export function Switch({ on, label, onSwitch, className, ...rest }: SwitchProps) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={on}
      aria-label={label}
      className={cn("sw", className)}
      onClick={() => onSwitch?.(!on)}
      {...rest}
    />
  );
}

export interface StepperProps {
  value: number;
  min: number;
  max: number;
  step?: number;
  small?: boolean;
  /** What is counted: "GRID", "hours". */
  of: string;
  onValue: (value: number) => void;
}

/** Less, how many, more. */
export function Stepper({ value, min, max, step = 1, small, of, onValue }: StepperProps) {
  const to = (n: number) => onValue(Math.min(max, Math.max(min, n)));
  return (
    <div className={cn("stepper", small && "sm")} role="group" aria-label={of}>
      <button type="button" aria-label={`Less ${of}`} disabled={value <= min} onClick={() => to(value - step)}>
        −
      </button>
      <span className="num" aria-live="polite">
        {value}
      </span>
      <button type="button" aria-label={`More ${of}`} disabled={value >= max} onClick={() => to(value + step)}>
        +
      </button>
    </div>
  );
}
